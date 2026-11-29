package inbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestInboxSnoozeLifecycle(t *testing.T) {
	s, who := fixture(t)
	ctx := context.Background()
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	q := create(t, s, who, "defer")
	other := create(t, s, Identity{1, "two"}, "keep")
	until := now.Add(time.Hour)

	if _, err := s.SetSnooze(ctx, q.ID, q.Revision, &now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("snooze in the past: %v", err)
	}
	if out, err := s.SetSnooze(ctx, q.ID, q.Revision+1, &until); err != nil || out.Outcome != "stale_revision" || out.Question.SnoozedUntil != nil {
		t.Fatalf("stale snooze: %+v, %v", out, err)
	}
	out, err := s.SetSnooze(ctx, q.ID, q.Revision, &until)
	if err != nil || out.Outcome != "snoozed" || out.Question.Status != "pending" || out.Question.SnoozedUntil == nil || *out.Question.SnoozedUntil != until.UnixMilli() {
		t.Fatalf("snooze: %+v, %v", out, err)
	}
	page, err := s.ListWithOrder(ctx, nil, false, 0, true)
	if err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].ID != other.ID {
		t.Fatalf("pending page: %+v, %v", page, err)
	}
	page, err = s.ListSnoozed(ctx, 0, true)
	if err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].ID != q.ID {
		t.Fatalf("snoozed page: %+v, %v", page, err)
	}
	queue, err := s.CatchUp(ctx)
	if err != nil || len(queue) != 1 || queue[0].ID != other.ID {
		t.Fatalf("catch-up while snoozed: %+v, %v", queue, err)
	}

	now = until
	page, err = s.ListWithOrder(ctx, nil, false, 0, true)
	if err != nil || page.PendingCount != 2 || len(page.Items) != 2 || page.Items[0].ID != q.ID || page.Items[0].SnoozedUntil != nil {
		t.Fatalf("pending page after deadline: %+v, %v", page, err)
	}
}

func TestInboxSnoozeDoesNotResurrectInvalidMessages(t *testing.T) {
	s, who := fixture(t)
	ctx := context.Background()
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	stopped := create(t, s, who, "stops")
	resolved := create(t, s, Identity{1, "two"}, "superseded")
	if _, err := s.db.Exec(`UPDATE inbox_questions SET origin='observer' WHERE id=?`, resolved.ID); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour)
	for _, q := range []Question{stopped, resolved} {
		if out, err := s.SetSnooze(ctx, q.ID, q.Revision, &until); err != nil || out.Outcome != "snoozed" {
			t.Fatalf("snooze: %+v, %v", out, err)
		}
	}
	if err := s.SupersedeObserved(ctx, resolved.SessionID); err != nil {
		t.Fatal(err)
	}
	s.lookup = func(sid string) Session { return Session{Live: sid != stopped.SessionID} }
	now = until
	queue, err := s.CatchUp(ctx)
	if err != nil || len(queue) != 0 {
		t.Fatalf("catch-up after deadline: %+v, %v", queue, err)
	}
	for id, reason := range map[string]string{stopped.ID: "session_stopped", resolved.ID: "superseded"} {
		q, err := s.Get(ctx, id)
		if err != nil || q.Status != "unanswered" || q.Reason != reason || q.SnoozedUntil != nil {
			t.Fatalf("invalid message: %+v, %v", q, err)
		}
	}
}

func TestInboxSnoozeProtectsCompletionFromStaleBrowserActions(t *testing.T) {
	s, who := fixture(t)
	ctx := context.Background()
	out, err := s.Complete(ctx, who, Create{Key: "complete", Abstract: "Done", Summary: "Done", Context: "Verified"})
	if err != nil {
		t.Fatal(err)
	}
	q := out.Question
	snapshot, err := s.PendingCompletions(ctx, who.TaskID)
	if err != nil || len(snapshot) != 1 || snapshot[0].ID != q.ID {
		t.Fatalf("completion snapshot: %+v, %v", snapshot, err)
	}

	until := s.now().Add(time.Hour)
	if out, err = s.SetSnooze(ctx, q.ID, q.Revision, &until); err != nil || out.Outcome != "snoozed" {
		t.Fatalf("snooze: %+v, %v", out, err)
	}
	if completions, err := s.PendingCompletions(ctx, who.TaskID); err != nil || len(completions) != 0 {
		t.Fatalf("snoozed completion snapshot: %+v, %v", completions, err)
	}
	for _, act := range []struct {
		name string
		run  func() (Result, error)
	}{
		{"dismiss", func() (Result, error) { return s.Dismiss(ctx, q.ID, snapshot[0].Revision) }},
		{"requeue", func() (Result, error) { return s.Requeue(ctx, q.ID, q.Revision) }},
		{"answer", func() (Result, error) { return s.Answer(ctx, nil, q.ID, q.Revision, "Continue", "") }},
	} {
		if out, err = act.run(); err != nil || out.Outcome != "already_snoozed" || out.Question.SnoozedUntil == nil {
			t.Fatalf("stale %s: %+v, %v", act.name, out, err)
		}
	}
	// The originating agent can still resolve the underlying message.
	if out, err = s.Answer(ctx, &who, q.ID, q.Revision, "Resolved in terminal", ""); err != nil || out.Outcome != "accepted" || out.Question.SnoozedUntil != nil {
		t.Fatalf("terminal resolution: %+v, %v", out, err)
	}
}
