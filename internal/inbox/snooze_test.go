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

func TestSnoozeReviewHoldsMessageAndPreservesCurrentState(t *testing.T) {
	for _, name := range []string{"archive", "keep", "failed", "resnoozed", "revised", "canceled"} {
		t.Run(name, func(t *testing.T) {
			s, who := fixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			now := time.Unix(1000, 0)
			s.now = func() time.Time { return now }
			q := create(t, s, who, "review")
			calls := 0
			const explanation = "The requested review was already posted."
			s.SetSnoozeReviewer(func(ctx context.Context, selected Question) (string, error) {
				calls++
				if selected.ID != q.ID {
					t.Fatalf("reviewed %s, want %s", selected.ID, q.ID)
				}
				page, err := s.List(ctx, nil, false, 0)
				if err != nil || page.PendingCount != 0 || len(page.Items) != 0 {
					t.Fatalf("message became visible before review: %+v, %v", page, err)
				}
				switch name {
				case "keep":
					return "", nil
				case "failed":
					return explanation, errors.New("unavailable source")
				case "resnoozed":
					later := now.Add(time.Hour)
					if out, err := s.SetSnooze(ctx, q.ID, q.Revision, &later); err != nil || out.Outcome != "snoozed" {
						t.Fatalf("resnooze: %+v, %v", out, err)
					}
				case "revised":
					if _, err := s.db.ExecContext(ctx, `UPDATE inbox_questions SET revision=revision+1 WHERE id=?`, q.ID); err != nil {
						t.Fatal(err)
					}
				case "canceled":
					cancel()
				}
				return explanation, nil
			})
			until := now.Add(time.Minute)
			if out, err := s.SetSnooze(ctx, q.ID, q.Revision, &until); err != nil || out.Outcome != "snoozed" {
				t.Fatalf("snooze: %+v, %v", out, err)
			}
			if err := s.reviewNextSnooze(ctx); err != nil || calls != 0 {
				t.Fatalf("review before the deadline: calls=%d, %v", calls, err)
			}
			if name == "archive" {
				// Manual reactivation must wait for the same check as timer expiry.
				if out, err := s.SetSnooze(ctx, q.ID, q.Revision, nil); err != nil || out.Outcome != "reviewing_snooze" || out.Question.SnoozedUntil == nil {
					t.Fatalf("reactivate: %+v, %v", out, err)
				}
			} else {
				now = until
			}
			if err := s.reviewNextSnooze(ctx); (err != nil) != (name == "failed" || name == "canceled") || calls != 1 {
				t.Fatalf("review outcome: calls=%d, %v", calls, err)
			}
			got, err := s.Get(context.Background(), q.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "archive":
				if got.Status != "unanswered" || got.Reason != "snooze_outdated" || got.SnoozeArchiveReason != explanation || got.SnoozedUntil != nil {
					t.Fatalf("archive: %+v", got)
				}
			case "resnoozed", "canceled":
				if got.Status != "pending" || got.SnoozedUntil == nil {
					t.Fatalf("review overrode a newer snooze or canceled check: %+v", got)
				}
			default:
				if got.Status != "pending" || got.SnoozedUntil != nil {
					t.Fatalf("message did not return to Pending: %+v", got)
				}
			}
		})
	}
}

func TestConcurrentSnoozeReviewsPickDifferentMessages(t *testing.T) {
	s, who := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	first := create(t, s, who, "slow")
	second := create(t, s, Identity{1, "two"}, "fast")
	until := now.Add(time.Minute)
	for _, q := range []Question{first, second} {
		if _, err := s.SetSnooze(ctx, q.ID, q.Revision, &until); err != nil {
			t.Fatal(err)
		}
	}
	now = until
	started := make(chan string, 2)
	release := make(chan struct{})
	s.SetSnoozeReviewer(func(ctx context.Context, q Question) (string, error) {
		started <- q.ID
		if q.ID == first.ID {
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "The original request was already handled.", nil
	})
	firstDone := make(chan error, 1)
	go func() { firstDone <- s.reviewNextSnooze(ctx) }()
	select {
	case id := <-started:
		if id != first.ID {
			t.Fatalf("first worker picked %s", id)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := s.reviewNextSnooze(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-started:
		if id != second.ID {
			t.Fatalf("second worker picked %s", id)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	q, err := s.Get(ctx, second.ID)
	if err != nil || q.Reason != "snooze_outdated" {
		t.Fatalf("second message was held behind the first: %+v, %v", q, err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
}
