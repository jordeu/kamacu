package inboxagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/monitor"
	"kamacu/internal/store"
)

type snoozeModel func(context.Context, monitor.Profile, string) string

func (f snoozeModel) GenerateValidatedJSON(ctx context.Context, p monitor.Profile, prompt string, _ any, validate func([]byte) error) ([]byte, error) {
	raw := []byte(f(ctx, p, prompt))
	return raw, validate(raw)
}

func TestReviewSnoozeUsesCurrentRelatedWorkWithoutReplyRules(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"archive", "keep", "old_quote", "schema_key", "source_changed"} {
		t.Run(name, func(t *testing.T) {
			s, _ := setup(t)
			config, err := s.Config(ctx)
			if err != nil {
				t.Fatal(err)
			}
			config.Rules = nil
			if _, err := s.SaveConfig(ctx, config); err != nil {
				t.Fatal(err)
			}
			if err := store.PutPRLink(ctx, s.DB, store.PRLink{TaskID: 1, Repository: "acme/release", Number: 7, Role: "review", Source: "manual", Evidence: "Direct review task", ObservedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			q := inbox.Question{ID: "original", Origin: "notification", Status: "pending", Summary: "Old reminder to start the review", CreatedAt: 1}
			const latest = "Review workspace opened and review already posted"
			const scratch = "Scratchpad confirmed the review was published"
			if err := store.PutSessionPRLink(ctx, s.DB, "scratch", store.PRLink{Repository: "acme/release", Number: 7, Role: "review", Source: "terminal_monitor", Evidence: scratch, ObservedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO inbox_questions(id,task_id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
				VALUES('new',1,'origin','origin','new',?,'context','question','[]','answered',2,2,2)`, latest); err != nil {
				t.Fatal(err)
			}
			fetches := 0
			s.Evidence = func(context.Context, inbox.Question) (json.RawMessage, error) {
				fetches++
				if name == "source_changed" && fetches > 1 {
					return json.RawMessage(`[{"url":"https://github.com/acme/release/pull/7","state":"closed"}]`), nil
				}
				return json.RawMessage(`[{"url":"https://github.com/acme/release/pull/7","state":"open"}]`), nil
			}
			s.Respond = func(context.Context, inbox.Response, inbox.AnswerGuard) (inbox.Result, error) {
				t.Fatal("snooze review attempted to reply")
				return inbox.Result{}, nil
			}
			s.Model = snoozeModel(func(_ context.Context, p monitor.Profile, prompt string) string {
				if p.ID != 1 || !strings.Contains(prompt, latest) || !strings.Contains(prompt, q.Summary) || !strings.Contains(prompt, scratch) {
					t.Fatal("missing model, original message, or later linked task activity")
				}
				switch name {
				case "keep":
					return `{"outcome":"keep","reason":"Still needs attention","evidence":[]}`
				case "old_quote":
					return jsonText(snoozeDecision{"archive", "Work done", []string{q.Summary}})
				case "schema_key":
					return jsonText(snoozeDecision{"archive", "Work done", []string{"related_inbox_updates"}})
				default:
					return jsonText(snoozeDecision{"archive", "Work done", []string{latest}})
				}
			})
			reason, err := s.ReviewSnooze(ctx, q)
			switch name {
			case "archive":
				if err != nil || reason != "Work done" || fetches != 2 {
					t.Fatalf("archive: %q, %v, fetches=%d", reason, err, fetches)
				}
			case "keep":
				if err != nil || reason != "" || fetches != 1 {
					t.Fatalf("keep: %q, %v, fetches=%d", reason, err, fetches)
				}
			case "old_quote", "schema_key":
				if !errors.Is(err, ErrEvidenceQuote) || reason != "" {
					t.Fatalf("archive unsupported by current evidence: %q, %v", reason, err)
				}
			case "source_changed":
				if err == nil || reason != "" {
					t.Fatalf("archive from stale evidence: %q, %v", reason, err)
				}
			}
		})
	}
}
