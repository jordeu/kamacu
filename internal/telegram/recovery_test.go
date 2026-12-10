package telegram

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

func pairedService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	questions := inbox.New(db, func(string) inbox.Session { return inbox.Session{Live: true, Global: true} })
	t.Cleanup(questions.Close)
	s := New(t.Context(), db, questions, nil, filepath.Join(dir, "token"))
	t.Cleanup(s.Close)
	if _, err = db.Exec("UPDATE telegram_config SET enabled=1,chat_id=42,user_id=42,bot='test'"); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func observeQuestion(t *testing.T, s *Service, key string) inbox.Question {
	t.Helper()
	q, err := s.inbox.Observe(t.Context(), inbox.Identity{SessionID: key}, inbox.Create{Key: key, Abstract: key, Summary: key, Question: "Continue?", Context: "Choose an answer"}, "question", "text", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	return q.Question
}

func telegramReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestRejectedPayloadDoesNotBlockLaterItems(t *testing.T) {
	s, db := pairedService(t)
	first := observeQuestion(t, s, "first")
	observeQuestion(t, s, "second")
	var delivered []string
	s.client.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		var m struct{ Text string }
		if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
			return nil, err
		}
		delivered = append(delivered, m.Text)
		if len(delivered) == 1 {
			return telegramReply(400, `{"ok":false}`), nil
		}
		return telegramReply(200, fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, len(delivered))), nil
	})
	for range 2 {
		if _, err := s.deliver(t.Context(), s.client); err != nil {
			t.Fatal(err)
		}
	}
	status, err := s.Status(t.Context())
	if err != nil || status.Issue == "" || len(delivered) != 2 || !strings.Contains(delivered[1], "second") {
		t.Fatal(status, delivered, err)
	}
	if _, err = db.Exec("UPDATE inbox_questions SET revision=revision+1 WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.deliver(t.Context(), s.client); err != nil {
		t.Fatal(err)
	}
	status, err = s.Status(t.Context())
	if err != nil || status.Issue != "" || len(delivered) != 3 || !strings.Contains(delivered[2], "first") {
		t.Fatal(status, delivered, err)
	}
}

func TestInFlightSendCannotBindToReactivatedQuestion(t *testing.T) {
	s, db := pairedService(t)
	q := observeQuestion(t, s, "unstable")
	s.client.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		for _, hide := range []bool{true, false} {
			if err := s.inbox.HideObserved(t.Context(), "unstable", hide); err != nil {
				t.Fatal(err)
			}
		}
		return telegramReply(200, `{"ok":true,"result":{"message_id":100}}`), nil
	})
	if _, err := s.deliver(t.Context(), s.client); err != nil {
		t.Fatal(err)
	}
	var queued bool
	if err := db.QueryRow("SELECT message_id IS NULL FROM telegram_messages WHERE question_id=?", q.ID).Scan(&queued); err != nil || !queued {
		t.Fatal("old send consumed new delivery", err)
	}
}

func TestWebAnswerInvalidatesTelegramReply(t *testing.T) {
	s, db := pairedService(t)
	q := observeQuestion(t, s, "web-first")
	if _, err := db.Exec("UPDATE telegram_messages SET message_id=100 WHERE question_id=?", q.ID); err != nil {
		t.Fatal(err)
	}
	out, err := s.inbox.Answer(t.Context(), nil, q.ID, q.Revision, "From the browser", "")
	if err != nil || out.Outcome != "accepted" {
		t.Fatal(out, err)
	}
	// No responder is installed. A stale message must be rejected before
	// either a typed reply or an answer button can reach terminal delivery.
	for _, raw := range []string{`{"message":{"text":"From Telegram"}}`, `{"callback_query":{"data":"0"}}`} {
		var u update
		if err = json.Unmarshal([]byte(raw), &u); err != nil {
			t.Fatal(err)
		}
		notice, err := s.answer(t.Context(), u, 100)
		if err != nil || !strings.Contains(notice, "no longer pending") {
			t.Fatal(notice, err)
		}
	}
	got, err := s.inbox.Get(t.Context(), q.ID)
	if err != nil || got.Answer != "From the browser" {
		t.Fatal(got, err)
	}
}

func TestMissingCredentialAndRetriableDisconnect(t *testing.T) {
	s, _ := pairedService(t)
	if _, err := s.Configure(t.Context(), "disable", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Configure(t.Context(), "enable", ""); err == nil {
		t.Fatal("enabled without a token")
	}
	st, err := s.Status(t.Context())
	if err != nil || st.Enabled || !st.Paired {
		t.Fatal(st, err)
	}
	// A nonempty directory makes removal fail even for a privileged test runner.
	if err = os.Mkdir(s.credential, 0700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(s.credential, "entry")
	if err = os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Configure(t.Context(), "disconnect", ""); err == nil {
		t.Fatal("cleanup failure was hidden")
	}
	st, err = s.Status(t.Context())
	if err != nil || st.Enabled || st.Bot == "" {
		t.Fatal("disconnect can no longer be retried", st, err)
	}
	if err = os.Remove(child); err != nil {
		t.Fatal(err)
	}
	st, err = s.Configure(t.Context(), "disconnect", "")
	if err != nil || st.Paired || st.Bot != "" {
		t.Fatal(st, err)
	}
}

func TestCallbackRateLimitPreservesRetry(t *testing.T) {
	calls := 0
	bot := client{base: "https://example.invalid", token: "123:test", http: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasSuffix(req.URL.Path, "/answerCallbackQuery") {
			t.Fatal("sent a second message during flood control")
		}
		return telegramReply(429, `{"ok":false,"parameters":{"retry_after":17}}`), nil
	})}}
	s := &Service{}
	err := s.feedback(t.Context(), bot, 42, "callback", "Answer submitted.")
	var api *apiError
	if !errors.As(err, &api) || api.retry != 17*time.Second || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestFailedEnableDoesNotLeaveCredential(t *testing.T) {
	s, db := pairedService(t)
	if _, err := s.Configure(t.Context(), "disconnect", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_enable BEFORE UPDATE OF enabled ON telegram_config
        WHEN NEW.enabled=1 BEGIN SELECT RAISE(ABORT,'simulated write failure'); END`); err != nil {
		t.Fatal(err)
	}
	s.client.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/getMe") {
			return telegramReply(200, `{"ok":true,"result":{"is_bot":true,"username":"example_bot"}}`), nil
		}
		return telegramReply(200, `{"ok":true,"result":{"url":""}}`), nil
	})
	if _, err := s.Configure(t.Context(), "enable", "123:local"); err == nil {
		t.Fatal("expected database write failure")
	}
	if _, err := os.Stat(s.credential); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential was left on disk", err)
	}
	st, err := s.Status(t.Context())
	if err != nil || st.Enabled || st.Bot != "" {
		t.Fatal(st, err)
	}
}
