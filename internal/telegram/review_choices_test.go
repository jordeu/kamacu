package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/inboxaction"
)

func TestTelegramReviewChoicesQueueOnlySelectedPRs(t *testing.T) {
	review := func(id, label string, prs ...int64) inbox.Option {
		return inbox.Option{ID: id, Label: label, Action: &inboxaction.Sequence{Version: 1, Actions: []inboxaction.Action{{ID: "review", Kind: "start_reviews", ProjectID: 1, PRNumbers: prs}}, Guards: inboxaction.Guards{ReviewSeed: "Saved review prompt"}}}
	}
	mixed := review("mixed", "Review then close the session", 1360)
	mixed.Action.Actions = append(mixed.Action.Actions, inboxaction.Action{ID: "close", Kind: "close_session", ProjectID: 1, TaskID: 1, SessionID: "s"})
	opts := []inbox.Option{
		review("both", "Review both PRs", 1360, 1361), mixed,
		review("second", "Review only PR 1361", 1361),
		{ID: "ignore", Label: "Leave these updates alone", Action: &inboxaction.Sequence{Version: 1, Actions: []inboxaction.Action{{ID: "ignore", Kind: "ignore"}}}},
		{ID: "guess", Label: "Start review"},
	}
	for _, tc := range []struct {
		name, data string
		want       int
	}{{"both", "0", 0}, {"subset", "2", 2}, {"ignore", "3", 3}, {"reactivated", "0", 0}, {"read after commit failed", "2", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := pairedService(t)
			raw, err := json.Marshal(opts)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,origin,kind,delivery_mode,created_at,updated_at,heartbeat_at)
                VALUES('wave','','notice','request','Two Wave PRs','Details','Which PRs?',?,'pending','notification','question','notification',1,1,1)`, string(raw))
			if err != nil {
				t.Fatal(err)
			}
			s.respond = func(ctx context.Context, r inbox.Response, _ inbox.AnswerGuard) (inbox.Result, error) {
				if tc.name == "reactivated" {
					later := time.Now().Add(time.Hour)
					for _, until := range []*time.Time{&later, nil} {
						if _, err := s.inbox.SetSnooze(ctx, r.ID, r.Revision, until); err != nil {
							t.Fatal(err)
						}
					}
				}
				out, err := s.inbox.AnswerUser(ctx, r)
				if tc.name == "read after commit failed" && out.Outcome == "accepted" && err == nil {
					return inbox.Result{Outcome: "accepted"}, errors.New("reload failed")
				}
				return out, err
			}
			var keyboard struct {
				Text   string
				Markup struct {
					Rows [][]button `json:"inline_keyboard"`
				} `json:"reply_markup"`
			}
			s.client.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if err := json.NewDecoder(req.Body).Decode(&keyboard); err != nil {
					return nil, err
				}
				return telegramReply(200, `{"ok":true,"result":{"message_id":88}}`), nil
			})
			if _, err = s.deliver(t.Context(), s.client); err != nil {
				t.Fatal(err)
			}
			wantRows := [][]button{{{Text: opts[0].Label, Data: "0"}}, {{Text: opts[2].Label, Data: "2"}}, {{Text: opts[3].Label, Data: "3"}}}
			if !reflect.DeepEqual(keyboard.Markup.Rows, wantRows) {
				t.Fatalf("keyboard: %+v", keyboard.Markup.Rows)
			}
			if !strings.Contains(keyboard.Text, "Kamacu inbox for the other choices") {
				t.Fatal(keyboard.Text)
			}
			var u update
			if err = json.Unmarshal([]byte(`{"callback_query":{"data":"1"}}`), &u); err != nil {
				t.Fatal(err)
			}
			for _, data := range []string{"1", "4"} {
				u.Callback.Data = data
				msg, err := s.answer(t.Context(), u, 88)
				if err != nil || !strings.Contains(msg, "unavailable") {
					t.Fatalf("unsupported selection %s: %q, %v", data, msg, err)
				}
			}
			msg, err := s.answer(t.Context(), update{Message: &message{Text: "start everything"}}, 88)
			if err != nil || !strings.Contains(msg, "button") {
				t.Fatalf("unexpected text reply: %q, %v", msg, err)
			}
			u.Callback.Data = tc.data
			msg, err = s.answer(t.Context(), u, 88)
			if tc.name == "reactivated" {
				if err != nil || !strings.Contains(msg, "no longer pending") {
					t.Fatal(msg, err)
				}
				var runs int
				if err := db.QueryRow("SELECT count(*) FROM notification_runs").Scan(&runs); err != nil || runs != 0 {
					t.Fatal("stale tap queued a review", runs, err)
				}
				return
			}
			if err != nil || !strings.Contains(msg, "queued") {
				t.Fatal(msg, err)
			}
			var action, state string
			if err = db.QueryRow("SELECT action,state FROM notification_runs WHERE id='wave'").Scan(&action, &state); err != nil {
				t.Fatal(err)
			}
			var saved inboxaction.Sequence
			if err = json.Unmarshal([]byte(action), &saved); err != nil || state != "queued" || !reflect.DeepEqual(saved, *opts[tc.want].Action) {
				t.Fatal(state, saved, err)
			}
			q, err := s.inbox.Get(t.Context(), "wave")
			if err != nil || q.AnswerSource != "inbox" {
				t.Fatal(q.AnswerSource, err)
			}
			msg, err = s.answer(t.Context(), u, 88)
			if err != nil || !strings.Contains(msg, "no longer pending") {
				t.Fatal("duplicate callback", msg, err)
			}
		})
	}
}
