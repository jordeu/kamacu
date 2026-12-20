package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestWaitForChangeWakesForAnotherSession(t *testing.T) {
	s, who := fixture(t)
	create(t, s, who, "own")
	// The first read observes our own question under the service lock. Make
	// the next writer race the handoff from that read to the blocking select.
	read := make(chan struct{})
	lookup := s.lookup
	var once sync.Once
	s.lookup = func(id string) Session {
		once.Do(func() { close(read) })
		return lookup(id)
	}
	done := make(chan Changes, 1)
	go func() {
		page, err := s.WaitForChange(t.Context(), who.SessionID, 0, 5*time.Second, false)
		if err != nil {
			t.Error(err)
		}
		done <- page
	}()
	select {
	case <-read:
	case <-time.After(3 * time.Second):
		t.Fatal("wait did not read the initial Inbox")
	}
	q := create(t, s, Identity{1, "two"}, "same-task")
	page := <-done
	want := PendingItem{ID: q.ID, Revision: 1, Summary: q.Summary, TaskID: 1, TaskTitle: "Task", ProjectID: 1, ProjectName: "Project"}
	if !page.Changed || len(page.Items) != 1 || page.Items[0] != want || page.NextCursor <= 0 {
		t.Fatal(page)
	}
	start := time.Now()
	timeout, err := s.WaitForChange(t.Context(), who.SessionID, page.NextCursor, 20*time.Millisecond, false)
	if err != nil || timeout.Changed || len(timeout.Items) != 0 || timeout.NextCursor != page.NextCursor || time.Since(start) < 20*time.Millisecond {
		t.Fatal(timeout, err)
	}
}

func TestInboxAnswerRechecksRevisionAtCommit(t *testing.T) {
	s, who := fixture(t)
	ctx := t.Context()
	q := create(t, s, who, "revision")
	caller := Identity{1, "two"}
	_, err := s.AnswerUser(ctx, Response{
		ID: q.ID, Revision: q.Revision, Answer: "Yes", MCP: &caller,
		CheckCurrent: func(tx *sql.Tx) error {
			// Simulate a change between the initial read and the answer
			// write. The whole transaction must roll back, including this.
			_, err := tx.ExecContext(ctx, `UPDATE inbox_questions SET revision=revision+1 WHERE id=?`, q.ID)
			return err
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("lost revision accepted: %v", err)
	}
	saved, err := s.Get(ctx, q.ID)
	if err != nil || saved.Status != "pending" || saved.Revision != q.Revision || saved.Answer != "" || saved.AnswerSessionID != "" {
		t.Fatal(saved, err)
	}
}

func TestInboxChangeCursorTracksPublicationAndVisibility(t *testing.T) {
	s, who := fixture(t)
	ctx := t.Context()
	s.now = func() time.Time { return time.UnixMilli(1000) }
	s.SetBeforePublish(func(context.Context, Question) error { return nil })
	c := Create{Key: "observed", Summary: "Which branch?", Context: "Two branches", Abstract: "Choice", Question: "Which?"}
	observe := func() Question {
		t.Helper()
		out, err := s.Observe(ctx, who, c, "question", "text", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return out.Question
	}
	q := observe()
	var cursor int64
	check := func(want ...Question) {
		t.Helper()
		page, err := s.WaitForChange(ctx, "", cursor, 0, false)
		if err != nil || page.Changed != (len(want) > 0) || len(page.Items) != len(want) || page.NextCursor < cursor {
			t.Fatal(page, err)
		}
		for i, w := range want {
			if item := page.Items[i]; item.ID != w.ID || item.Revision != w.Revision || item.Summary != w.Summary {
				t.Fatal(page, w)
			}
		}
		cursor = page.NextCursor
	}
	check() // Staged for the in-app agent.
	second := create(t, s, Identity{2, "other"}, "second")
	check(second)
	if err := s.FinalizePublication(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	check(q)
	c.Summary = "Updated"
	observe()
	c.Summary = "Most recent"
	q = observe()
	check(q)
	check()
	if err := s.HideObserved(ctx, who.SessionID, true); err != nil {
		t.Fatal(err)
	}
	check()
	if err := s.HideObserved(ctx, who.SessionID, false); err != nil {
		t.Fatal(err)
	}
	check(q)
	until := s.now().Add(time.Hour)
	if _, err := s.SetSnooze(ctx, q.ID, q.Revision, &until); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := s.SetSnooze(ctx, q.ID, q.Revision, nil); err != nil {
		t.Fatal(err)
	}
	check(q)
	if _, err := s.Dismiss(ctx, q.ID, q.Revision); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.WaitForChange(ctx, "", cursor, 0, true)
	if err != nil || !snapshot.Changed || len(snapshot.Items) != 1 || snapshot.Items[0].ID != second.ID {
		t.Fatal(snapshot, err)
	}
	check()
}

func TestInboxChangeIncludesNotificationsWithoutASession(t *testing.T) {
	s, who := fixture(t)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at) VALUES('source','github','GitHub','{}','',1);
		INSERT INTO notification_events(id,source_id,external_id,version,payload,created_at) VALUES(1,'source','event','v1','{}',1)`); err != nil {
		t.Fatal(err)
	}
	q, err := s.PublishNotification(ctx, 1, "GitHub", "", Create{Abstract: "Review", Summary: "Review", Context: "Details", Question: "Review?"})
	if err != nil {
		t.Fatal(err)
	}
	for _, caller := range []string{"", who.SessionID} {
		page, err := s.WaitForChange(ctx, caller, 0, 0, false)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != q.ID || page.Items[0].SourceName != "GitHub" || page.Items[0].TaskTitle != "" {
			t.Fatal(caller, page, err)
		}
	}
}

func TestInboxChangeCursorSurvivesPagesDeletesAndRestart(t *testing.T) {
	s, _ := fixture(t)
	s.lookup = func(string) Session { return Session{TaskID: 1, Live: true} }
	s.now = func() time.Time { return time.UnixMilli(1000) }
	var ids []string
	for i := range 52 {
		q := create(t, s, Identity{1, fmt.Sprintf("session-%d", i)}, "same-time")
		ids = append(ids, q.ID)
	}
	first, err := s.WaitForChange(t.Context(), "", 0, 0, false)
	if err != nil || len(first.Items) != 50 {
		t.Fatal(first, err)
	}
	for i, item := range first.Items {
		if item.ID != ids[i] {
			t.Fatalf("item %d: %s", i, item.ID)
		}
	}
	restarted := New(s.db, s.lookup)
	defer restarted.Close()
	last, err := restarted.WaitForChange(t.Context(), "", first.NextCursor, 0, false)
	if err != nil || len(last.Items) != 2 || last.Items[0].ID != ids[50] || last.Items[1].ID != ids[51] {
		t.Fatal(last, err)
	}
	if _, err := s.db.Exec("DELETE FROM inbox_questions"); err != nil {
		t.Fatal(err)
	}
	q := create(t, restarted, Identity{1, "later"}, "next")
	got, err := restarted.WaitForChange(t.Context(), "", last.NextCursor, 0, false)
	if err != nil || len(got.Items) != 1 || got.Items[0].ID != q.ID || got.NextCursor <= last.NextCursor {
		t.Fatal(got, err)
	}
}

func TestInboxWaitCancellationAndBounds(t *testing.T) {
	s, _ := fixture(t)
	for _, args := range []struct {
		since int64
		wait  time.Duration
	}{{-1, 0}, {1, 0}, {0, -1}, {0, 301 * time.Second}} {
		if _, err := s.WaitForChange(t.Context(), "", args.since, args.wait, false); !errors.Is(err, ErrInvalid) {
			t.Fatal(args, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.WaitForChange(ctx, "", 0, time.Minute, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Close()
	if _, err := s.WaitForChange(t.Context(), "", 0, 300*time.Second, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInboxMonitorSkipsCreatorAndCurrentOwnerAfterReopen(t *testing.T) {
	s, creator := fixture(t)
	ctx := t.Context()
	q := create(t, s, creator, "reopen")
	if _, err := s.Dismiss(ctx, q.ID, q.Revision); err != nil {
		t.Fatal(err)
	}
	owner := Identity{1, "two"}
	reopened, err := s.Reopen(ctx, owner, q.ID, q.Revision, true)
	if err != nil || reopened.Outcome != "reopened" {
		t.Fatal(reopened, err)
	}
	for _, caller := range []Identity{creator, owner} {
		page, err := s.WaitForChange(ctx, caller.SessionID, 0, 0, false)
		if err != nil || page.Changed || len(page.Items) != 0 {
			t.Fatal(caller, page, err)
		}
		if _, err := s.PendingQuestion(ctx, q.ID, caller.SessionID); !errors.Is(err, ErrNotFound) {
			t.Fatal(caller, err)
		}
		req := Response{ID: q.ID, Revision: reopened.Question.Revision, Answer: "Yes", MCP: &caller}
		if _, err := s.AnswerUser(ctx, req); !errors.Is(err, ErrSelfAnswer) {
			t.Fatal(caller, err)
		}
	}
}

func TestAssistantCanRelayAnswersButCannotOwnScratchpadQuestions(t *testing.T) {
	s, who := fixture(t)
	lookup := s.lookup
	s.lookup = func(id string) Session {
		if id == "assistant" {
			return Session{Assistant: true, Live: true}
		}
		return lookup(id)
	}
	q := create(t, s, who, "assistant")
	caller := Identity{0, "assistant"}
	if !errors.Is(s.valid(caller), ErrIdentity) {
		t.Fatal("assistant treated as Scratchpad owner")
	}
	res, err := s.AnswerUser(t.Context(), Response{ID: q.ID, Revision: q.Revision, Answer: "Yes", MCP: &caller})
	if err != nil || res.Question.AnswerSource != "mcp" || res.Question.AnswerSessionID != caller.SessionID {
		t.Fatal(res, err)
	}
}
