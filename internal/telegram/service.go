package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kamacu/internal/inbox"
)

type Status struct {
	Enabled bool   `json:"enabled"`
	Bot     string `json:"bot"`
	Paired  bool   `json:"paired"`
	Issue   string `json:"issue,omitempty"`
	PairURL string `json:"pair_url,omitempty"`
}

type Service struct {
	ctx        context.Context
	db         *sql.DB
	inbox      *inbox.Service
	respond    inbox.Responder
	credential string
	client     client
	mu         sync.Mutex // serializes settings changes and worker lifecycle
	cancel     context.CancelFunc
	workers    sync.WaitGroup

	issueMu sync.Mutex
	issues  [2]string // polling and outbound delivery recover independently
}

func New(ctx context.Context, db *sql.DB, questions *inbox.Service, respond inbox.Responder, credential string) *Service {
	return &Service{ctx: ctx, db: db, inbox: questions, respond: respond, credential: credential, client: client{
		base: "https://api.telegram.org", http: &http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}}
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	var st Status
	var deferred bool
	err := s.db.QueryRowContext(ctx, `SELECT enabled,bot,chat_id!=0,
        EXISTS(SELECT 1 FROM telegram_messages WHERE message_id IS NULL AND retry_at!=0)
        FROM telegram_config WHERE id=1`).Scan(&st.Enabled, &st.Bot, &st.Paired, &deferred)
	s.issueMu.Lock()
	st.Issue = s.issues[0]
	if st.Issue == "" {
		st.Issue = s.issues[1]
	}
	s.issueMu.Unlock()
	if deferred && st.Issue == "" {
		st.Issue = "Telegram rejected an inbox item. Kamacu will retry it in five minutes and continue sending other items."
	}
	return st, err
}

func (s *Service) setIssue(worker int, err error) {
	s.issueMu.Lock()
	defer s.issueMu.Unlock()
	s.issues[worker] = ""
	if err != nil {
		s.issues[worker] = err.Error()
	}
}

func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.Status(s.ctx)
	if err != nil {
		s.setIssue(0, err)
		return
	}
	if st.Enabled {
		s.startLocked()
	}
}

func (s *Service) startLocked() {
	bot, err := s.savedClient()
	if err != nil {
		s.setIssue(0, err)
		return
	}
	s.runLocked(bot)
}

func (s *Service) savedClient() (client, error) {
	raw, err := os.ReadFile(s.credential)
	if err != nil || !tokenPattern.Match(raw) {
		return client{}, errors.New("Bot credential is unavailable. Disconnect and configure the bot again.")
	}
	bot := s.client
	bot.token = string(raw)
	return bot, nil
}

func (s *Service) runLocked(bot client) {
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancel = cancel
	s.workers.Go(func() { s.loop(ctx, 0, bot, s.receive) })
	s.workers.Go(func() { s.loop(ctx, 1, bot, s.deliver) })
}

func (s *Service) stopLocked() {
	if s.cancel != nil {
		s.cancel()
		s.workers.Wait()
		s.cancel = nil
	}
	s.setIssue(0, nil)
	s.setIssue(1, nil)
}

func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

// The bot token lives in an owner-only file beside the instance database.
// Atomic replacement also preserves private permissions on credential rotation.
func (s *Service) saveToken(token string) error {
	f, err := os.CreateTemp(filepath.Dir(s.credential), ".telegram-token-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(token)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.credential)
}

func (s *Service) connectBot(ctx context.Context, bot client) (string, error) {
	if !tokenPattern.MatchString(bot.token) {
		return "", errors.New("Enter the bot token from BotFather.")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var me user
	if err := bot.call(check, "getMe", struct{}{}, &me); err != nil {
		return "", err
	}
	if !me.Bot || me.Username == "" {
		return "", errors.New("Telegram did not identify this bot.")
	}
	var hook struct {
		URL string `json:"url"`
	}
	if err := bot.call(check, "getWebhookInfo", struct{}{}, &hook); err != nil {
		return "", err
	}
	if hook.URL != "" {
		return "", errors.New("This bot already has a webhook. Use a dedicated bot.")
	}
	if err := s.saveToken(bot.token); err != nil {
		return "", errors.New("Could not save the bot credential.")
	}
	return me.Username, nil
}

func (s *Service) Configure(ctx context.Context, action, token string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.Status(ctx)
	if err != nil {
		return Status{}, err
	}
	switch action {
	case "enable":
		if !st.Enabled {
			bot := s.client
			firstSetup := st.Bot == ""
			if firstSetup {
				bot.token = strings.TrimSpace(token)
				st.Bot, err = s.connectBot(ctx, bot)
			} else {
				bot, err = s.savedClient()
			}
			if err != nil {
				return Status{}, err
			}
			if _, err = s.db.ExecContext(ctx, "UPDATE telegram_config SET enabled=1,bot=? WHERE id=1", st.Bot); err != nil {
				if firstSetup {
					if removeErr := os.Remove(s.credential); removeErr != nil && !os.IsNotExist(removeErr) {
						return Status{}, errors.Join(err, removeErr)
					}
				}
				return Status{}, err
			}
			s.runLocked(bot)
		}
		if st.Paired {
			return s.Status(ctx)
		}
		fallthrough
	case "pair":
		return s.pairLink(ctx)
	case "disable", "disconnect":
		s.stopLocked()
		// Restart the saved configuration if the transaction fails.
		err = s.disable(ctx)
		if err != nil && st.Enabled {
			s.startLocked()
		}
		if err != nil {
			return Status{}, err
		}
		if action == "disconnect" {
			if err = os.Remove(s.credential); err != nil && !os.IsNotExist(err) {
				return Status{}, errors.New("Telegram is paused. Could not remove the saved token file. Retry Disconnect after checking its permissions.")
			}
			// Keep the Disconnect control available until the credential has
			// been removed. Retrying is safe even if the previous unlink succeeded.
			if _, err = s.db.ExecContext(ctx, "UPDATE telegram_config SET bot='',chat_id=0,user_id=0,next_update=0,updated_at=0"); err != nil {
				return Status{}, err
			}
		}
		return s.Status(ctx)
	default:
		return Status{}, errors.New("Unknown Telegram settings action.")
	}
}

func (s *Service) disable(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM telegram_messages"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE telegram_config SET enabled=0,pair_hash='',pair_until=0,feedback_update=-1,feedback_text=''"); err != nil {
		return err
	}
	return tx.Commit()
}

func pairHash(nonce string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(nonce))) }

func (s *Service) pairLink(ctx context.Context) (Status, error) {
	st, err := s.Status(ctx)
	if err != nil {
		return Status{}, err
	}
	if !st.Enabled || st.Paired {
		return Status{}, errors.New("Enable an unpaired bot to create a pairing link.")
	}
	nonce := rand.Text()
	result, err := s.db.ExecContext(ctx, "UPDATE telegram_config SET pair_hash=?,pair_until=? WHERE enabled=1 AND chat_id=0", pairHash(nonce), time.Now().Add(10*time.Minute).Unix())
	if err != nil {
		return Status{}, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return s.Status(ctx)
	}
	st.PairURL = "https://t.me/" + st.Bot + "?start=" + nonce
	return st, nil
}

func (s *Service) loop(ctx context.Context, worker int, bot client, step func(context.Context, client) (time.Duration, error)) {
	backoff := time.Second
	for ctx.Err() == nil {
		wait, err := step(ctx, bot)
		if ctx.Err() != nil {
			return
		}
		s.setIssue(worker, err)
		if err != nil {
			wait = backoff
			backoff = min(time.Minute, backoff*2)
			var api *apiError
			if errors.As(err, &api) {
				wait = max(wait, api.retry)
			}
		} else {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
