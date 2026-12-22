package artifact

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	account "kamacu/internal/kamacuaccount"
)

// Sharing is separate from publishing. Nothing syncs in the background.
// A single mutation at a time pins the chosen server, account and revision.
type Sharing struct {
	Artifacts *Service
	Transport http.RoundTripper
	mu        sync.Mutex
	sessionMu sync.Mutex
}

func NewSharing(s *Service) *Sharing {
	return &Sharing{Artifacts: s}
}

type ShareTarget struct {
	ServiceURL string `json:"service_url"`
	Account    string `json:"account,omitempty"`
}

type Share struct {
	ID         string `json:"id"`
	TaskID     int64  `json:"task_id"`
	ArtifactID string `json:"artifact_id"`
	Title      string `json:"title"`
	Revision   string `json:"revision"`
	CreatedAt  string `json:"created_at"`
	ServiceURL string `json:"service_url"`
	Confirmed  bool   `json:"confirmed"`
	URL        string `json:"url,omitempty"` // creation only
}

// ShareOverview is for the local board only. MCP sees the links without
// the account email, limits or login state.
type ShareOverview struct {
	Target       ShareTarget      `json:"target"`
	Shares       []Share          `json:"shares"`
	Plan         string           `json:"plan,omitempty"`
	Usage        *account.Sharing `json:"usage,omitempty"`
	AccountError string           `json:"account_error,omitempty"`
}

var (
	ErrShareChanged = errors.New("artifact or sharing settings changed. Reload and confirm the current version")
	ErrSharingBusy  = errors.New("another share operation is running. Please retry shortly")
)

func (s *Sharing) server(ctx context.Context) (string, error) {
	var raw string
	err := s.Artifacts.DB.QueryRowContext(ctx, "SELECT server_url FROM cloud_settings WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return account.DefaultServer, nil
	}
	if err != nil {
		return "", err
	}
	return account.NormalizeServer(raw)
}

func (s *Sharing) Configure(ctx context.Context, raw string) error {
	url, err := account.NormalizeServer(raw)
	if err != nil {
		return err
	}
	if !s.mu.TryLock() {
		return ErrSharingBusy
	}
	defer s.mu.Unlock()
	current, err := s.session()
	if err != nil {
		return err
	}
	if current.Token != "" && current.Server != url {
		return errSignedIn
	}
	_, err = s.Artifacts.DB.ExecContext(ctx, `INSERT INTO cloud_settings(id,server_url) VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET server_url=excluded.server_url`, url)
	return err
}

func (s *Sharing) Target(ctx context.Context) (ShareTarget, error) {
	sess, err := s.current(ctx)
	return sess.target(), err
}

func (s *Sharing) Overview(ctx context.Context, artifactID string) (ShareOverview, error) {
	sess, err := s.current(ctx)
	if err != nil {
		return ShareOverview{}, err
	}
	out := ShareOverview{Target: sess.target(), Shares: []Share{}}
	if sess.Token == "" {
		return out, nil
	}
	info, err := s.client(sess.Server).Account(ctx, sess.Token)
	if err != nil {
		err = s.accountError(sess, err)
		if errors.Is(err, account.ErrLogin) {
			out.Target.Account = ""
		}
		out.AccountError = err.Error()
		return out, nil
	}
	current, err := s.current(ctx)
	if err != nil || current != sess {
		return ShareOverview{}, ErrShareChanged
	}
	out.Plan, out.Usage = info.Plan, &info.Sharing
	out.Shares, err = s.links(ctx, sess, info.Shares, artifactID)
	return out, err
}

func (s *Sharing) List(ctx context.Context, artifactID string) ([]Share, error) {
	out, err := s.Overview(ctx, artifactID)
	if err != nil {
		return nil, err
	}
	if out.AccountError != "" {
		return nil, errors.New(out.AccountError)
	}
	return out.Shares, nil
}

func newShare(server string, link account.Link) Share {
	return Share{
		ID: link.ID, Title: "Shared snapshot", CreatedAt: link.CreatedAt.UTC().Format(time.RFC3339Nano),
		ServiceURL: server, Confirmed: link.Confirmed,
	}
}

// A different server or account can return the same ID. Never reuse local
// task labels across either boundary.
func (sess localSession) scope() string {
	key := sha256.Sum256([]byte(sess.Server + "\n" + sess.Email))
	return hex.EncodeToString(key[:])
}

func (s *Sharing) links(ctx context.Context, sess localSession, links []account.Link, filter string) ([]Share, error) {
	result := make([]Share, 0, len(links))
	if len(links) == 0 {
		return result, nil
	}
	ids := make([]string, len(links))
	for i, link := range links {
		ids[i] = link.ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.Artifacts.DB.QueryContext(ctx, `SELECT id,task_id,artifact_id,title,revision FROM cloud_artifact_sources
		WHERE scope=? AND id IN (SELECT value FROM json_each(?))`, sess.scope(), string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hints := make(map[string]Share)
	for rows.Next() {
		var hint Share
		if err := rows.Scan(&hint.ID, &hint.TaskID, &hint.ArtifactID, &hint.Title, &hint.Revision); err != nil {
			return nil, err
		}
		hints[hint.ID] = hint
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, link := range links {
		share := newShare(sess.Server, link)
		if hint, ok := hints[link.ID]; ok {
			share.TaskID, share.ArtifactID, share.Title, share.Revision = hint.TaskID, hint.ArtifactID, hint.Title, hint.Revision
		}
		if filter == "" || filter == share.ArtifactID {
			result = append(result, share)
		}
	}
	return result, nil
}

// The board confirms the server and account it showed. MCP can only use
// the current signed-in account. Both have to name the exact revision.
func (s *Sharing) Create(ctx context.Context, task int64, id, revision string, expected *ShareTarget) (Share, error) {
	if !s.mu.TryLock() {
		return Share{}, ErrSharingBusy
	}
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	a, err := s.Artifacts.get(ctx, task, id)
	if err != nil {
		return Share{}, err
	}
	if revision == "" || a.Revision != revision {
		return Share{}, ErrShareChanged
	}
	sess, err := s.signedIn(ctx, expected)
	if err != nil {
		return Share{}, err
	}
	data, err := packSnapshot(ctx, filepath.Join(s.Artifacts.Root, "revisions", a.Revision))
	if err != nil {
		return Share{}, err
	}

	// Preflight without sending artifact bytes. The server independently
	// enforces ownership and quotas across devices.
	client := s.client(sess.Server)
	info, err := client.Account(ctx, sess.Token)
	if err != nil {
		return Share{}, s.accountError(sess, err)
	}
	q := info.Sharing
	if q.Used.Links >= q.Limits.Links || q.Used.Daily >= q.Limits.Daily || int64(len(data)) > q.Limits.Bytes-q.Used.Bytes {
		return Share{}, account.ErrQuota
	}
	current, err := s.current(ctx)
	if err != nil {
		return Share{}, err
	}
	if current != sess {
		return Share{}, ErrShareChanged
	}
	fresh, err := s.Artifacts.get(ctx, task, id)
	if err != nil {
		return Share{}, err
	}
	if fresh.Revision != a.Revision || fresh.Title != a.Title {
		return Share{}, ErrShareChanged
	}
	created, err := client.Create(ctx, sess.Token, data)
	if err != nil {
		return Share{}, s.accountError(sess, err)
	}

	share := newShare(sess.Server, created.Link)
	share.TaskID, share.ArtifactID, share.Title, share.Revision = task, id, a.Title, revision
	// Even if the caller disconnected, keep a local label. The account
	// inventory is authoritative and can always be used to revoke.
	_, err = s.Artifacts.DB.Exec(`INSERT INTO cloud_artifact_sources(scope,id,task_id,artifact_id,title,revision)
		VALUES(?,?,?,?,?,?)`, sess.scope(), share.ID, task, id, a.Title, revision)
	if err != nil {
		return Share{}, account.ErrUnknown
	}
	share.URL = sess.Server + account.LinkPath + created.Token
	return share, nil
}

func (s *Sharing) Revoke(ctx context.Context, id string, expected *ShareTarget) error {
	if !account.ValidID.MatchString(id) {
		return ErrNotFound
	}
	if !s.mu.TryLock() {
		return ErrSharingBusy
	}
	defer s.mu.Unlock()
	sess, err := s.signedIn(ctx, expected)
	if err != nil {
		return err
	}
	err = s.client(sess.Server).Revoke(ctx, sess.Token, id)
	if errors.Is(err, account.ErrMissing) {
		return ErrNotFound
	}
	if err != nil {
		return s.accountError(sess, err)
	}
	_, err = s.Artifacts.DB.Exec("DELETE FROM cloud_artifact_sources WHERE scope=? AND id=?", sess.scope(), id)
	return err
}
