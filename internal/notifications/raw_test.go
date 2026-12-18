package notifications

import (
	"context"
	"errors"
	"testing"
	"time"

	"kamacu/internal/settings"
)

func TestProcessingSkipsInactiveSources(t *testing.T) {
	for _, reason := range []string{"removed", "retired but enabled", "paused", "GitHub integration off"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			s, model, _, source := fixture(t)
			waitingID := seed(t, s, source, event())

			// A previous failure must not trigger an alert for unrelated new events.
			failed, err := s.RequestProcessing(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.Exec(`UPDATE notification_batches SET status='failed' WHERE id=?`, failed.ID); err != nil {
				t.Fatal(err)
			}

			provider := "github"
			var resume func() error
			switch reason {
			case "removed":
				err = s.RemoveSource(ctx, source.ID)
			case "retired but enabled":
				_, err = s.DB.Exec(`UPDATE notification_sources SET retired=1 WHERE id=?`, source.ID)
			case "paused":
				provider = "other"
				err = s.EnableSource(ctx, source.ID, false)
				resume = func() error { return s.EnableSource(ctx, source.ID, true) }
			case "GitHub integration off":
				provider = "other"
				err = settings.Set(s.DB, settings.KeyGithubIntegration, "off")
				resume = func() error { return settings.Set(s.DB, settings.KeyGithubIntegration, "on") }
			}
			if err != nil {
				t.Fatal(err)
			}
			s.Providers["other"] = &fakeProvider{}
			active, err := s.AddSource(ctx, provider, "Active", nil)
			if err != nil {
				t.Fatal(err)
			}
			next := event()
			next.ExternalID = "active"
			activeID := seed(t, s, active, next)

			status, err := s.Status(ctx)
			if err != nil || status.PendingCount != 1 || status.FailedBatchPending {
				t.Errorf("status with only the new event eligible: %+v, %v", status, err)
			}
			page, err := s.ListRaw(ctx, "pending", 0)
			if err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].ID != activeID {
				t.Errorf("pending page should contain only event %d: %+v, %v", activeID, page, err)
			}
			sources, err := s.Sources(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, src := range sources {
				if (src.ID == source.ID && src.PendingEvents != 0) || (src.ID == active.ID && src.PendingEvents != 1) {
					t.Errorf("unexpected pending count for %s: %d", src.Name, src.PendingEvents)
				}
			}

			model.respond = func(prompt string) (any, error) {
				return finalResponse(inputSnapshot(t, prompt), true), nil
			}
			batch := processAgent(t, s)
			if batch.Status != "completed" || batch.NotificationCount != 1 || batch.ActionCount != 1 {
				t.Fatalf("active event was not triaged: %+v", batch)
			}
			if _, err := s.RequestProcessing(ctx); !errors.Is(err, ErrNoPending) {
				t.Fatalf("expected no work for the next run, got %v", err)
			}
			setAutomaticInterval(t, s, "5m")
			now := time.Now()
			scheduleAt(t, s, now)
			scheduleAt(t, s, now.Add(5*time.Minute))
			if batchCount(t, s) != 2 {
				t.Fatal("automatic processing retried an inactive source")
			}
			var rawStatus string
			if err := s.DB.QueryRow(`SELECT raw_status FROM notification_events WHERE id=?`, waitingID).Scan(&rawStatus); err != nil || rawStatus != "pending" {
				t.Fatalf("original event was lost or changed: %q, %v", rawStatus, err)
			}

			// Disconnecting the active source must leave its archived history visible.
			if err := s.RemoveSource(ctx, active.ID); err != nil {
				t.Fatal(err)
			}
			archived, err := s.ListRaw(ctx, "archived", 0)
			if err != nil || archived.PendingCount != 0 || len(archived.Items) != 1 || archived.Items[0].ID != activeID {
				t.Fatalf("expected only event %d to be archived: %+v, %v", activeID, archived, err)
			}

			if resume == nil {
				return
			}
			if err := resume(); err != nil {
				t.Fatal(err)
			}
			page, err = s.ListRaw(ctx, "pending", 0)
			if err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].ID != waitingID {
				t.Fatalf("waiting event did not return after resuming: %+v, %v", page, err)
			}
		})
	}
}
