package notifications

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBootstrapIncludesFeedbackBeforeLatestThreadUpdate(t *testing.T) {
	f := newActivityFixture(t)
	f.addReview()
	f.reviews[0]["submitted_at"] = f.now.Add(-time.Hour).Format(time.RFC3339)
	fresh, err := f.github.Enrich(context.Background(), f.source, f.event)
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh.ActivityDelta.Activities) != 2 {
		t.Fatalf("earlier unseen review excluded: %+v", fresh.ActivityDelta)
	}
}

func TestRetryPromotesDraftCommentsAfterReviewCatalogRecovers(t *testing.T) {
	f := newActivityFixture(t)
	f.addReview()
	run := f.github.Run
	unavailable := true
	f.github.Run = func(ctx context.Context, args ...string) ([]byte, error) {
		if unavailable && strings.Contains(args[len(args)-1], "/reviews?") {
			return errorResponse(404), errors.New("missing")
		}
		return run(ctx, args...)
	}
	fresh, err := f.github.Enrich(context.Background(), f.source, f.event)
	if err != nil || fresh.ActivityDelta.Complete {
		t.Fatalf("expected partial scan: %+v %v", fresh.ActivityDelta, err)
	}
	unavailable = false
	fresh, err = f.github.Enrich(context.Background(), f.source, f.event)
	if err != nil || !fresh.ActivityDelta.Complete {
		t.Fatalf("retry: %+v %v", fresh.ActivityDelta, err)
	}
	if len(fresh.ActivityDelta.Activities) != 2 {
		t.Fatalf("submitted review comment was left historical: %+v", fresh.ActivityDelta)
	}
	f.s.Providers["github"] = f.github
	if p := f.process(t); p.Status != "completed" {
		t.Fatal(p)
	}
	var done int
	if err = f.s.DB.QueryRow(`SELECT count(*) FROM notification_activity_versions WHERE context_only=0 AND processed_batch_id IS NOT NULL`).Scan(&done); err != nil || done != 2 {
		t.Fatalf("unacknowledged review: %d %v", done, err)
	}
}

func TestDeletedLatestPointerDoesNotBlockAuthoritativeStreams(t *testing.T) {
	f := newActivityFixture(t)
	f.addReview()
	f.event.LatestCommentURL = "https://api.github.com/repos/acme/repo/issues/comments/999"
	run := f.github.Run
	f.github.Run = func(ctx context.Context, args ...string) ([]byte, error) {
		if strings.HasSuffix(args[len(args)-1], "/comments/999") {
			return errorResponse(404), errors.New("deleted")
		}
		return run(ctx, args...)
	}
	f.s.Providers["github"] = f.github
	if p := f.process(t); p.Status != "completed" {
		t.Fatal(p)
	}
	f.failComments = true
	fresh, err := f.github.Enrich(context.Background(), f.source, f.event)
	if err != nil || fresh.ActivityDelta.Complete {
		t.Fatalf("required stream failure was hidden: %+v %v", fresh.ActivityDelta, err)
	}
}

func TestLegacySeedUsesLatestAcknowledgedContent(t *testing.T) {
	for _, body := range []string{"original", "edited"} {
		t.Run(body, func(t *testing.T) {
			f := newActivityFixture(t)
			id := seed(t, f.s, f.source, f.event)
			c := activityComment(101, body, "reviewer", f.event.Version)
			f.inline = []map[string]any{c}
			for i, text := range []string{"original", "edited"} {
				batch := "legacy-" + formatID(int64(i))
				ev := SubjectEvidence{URL: c["html_url"].(string), Actor: "reviewer", Text: text, Complete: true}
				snap := mustJSON(AgentSnapshot{Subjects: []AgentSubject{{Event: Event{URL: f.event.URL, EvidenceComplete: true, Evidence: []SubjectEvidence{ev}}}}})
				if _, err := f.s.DB.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot) VALUES(?,'completed',?,?,?)`, batch, time.Now().Add(time.Duration(i)*time.Second).UnixMilli(), time.Now().UnixMilli(), snap); err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.DB.Exec(`INSERT INTO notification_batch_events(batch_id,event_id,revision) VALUES(?,?,1)`, batch, id); err != nil {
					t.Fatal(err)
				}
			}
			fresh, err := f.github.Enrich(context.Background(), f.source, f.event)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if body == "edited" {
				want = 0
			}
			if len(fresh.ActivityDelta.Activities) != want {
				t.Fatalf("latest legacy version not respected: %+v", fresh.ActivityDelta)
			}
		})
	}
}

func TestBootstrapDoesNotReadUnrelatedSnapshots(t *testing.T) {
	f := newActivityFixture(t)
	other := f.event
	other.URL = "https://github.com/acme/repo/pull/42"
	other.ExternalID = "another-thread"
	other.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/42"
	otherID := seed(t, f.s, f.source, other)
	// Malformed JSON makes opening an unrelated snapshot observable without
	// timing the query or filling the test database with large snapshots.
	now := time.Now().UnixMilli()
	if _, err := f.s.DB.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES('unrelated','completed',?,?,'invalid JSON')`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec(`INSERT INTO notification_batch_events VALUES('unrelated',?,1)`, otherID); err != nil {
		t.Fatal(err)
	}
	scope, err := f.github.activityScope(t.Context(), f.source, f.event)
	if err != nil || !scope.bootstrap || len(scope.legacy) != 0 {
		t.Fatalf("new thread read unrelated history: %+v, %v", scope, err)
	}
	if _, err := f.github.activityScope(t.Context(), f.source, other); err == nil || !strings.Contains(err.Error(), "load saved notification history") {
		t.Fatalf("expected a history error for the requested thread, got %v", err)
	}
}

func TestBootstrapRequiresSourceAndSubjectOnTheSameEvent(t *testing.T) {
	f := newActivityFixture(t)
	other := f.event
	other.URL = "https://github.com/acme/repo/pull/42"
	other.ExternalID = "another-thread"
	other.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/42"
	otherID := seed(t, f.s, f.source, other)
	// The requested URL belongs to a different source in this batch.
	if _, err := f.s.DB.Exec(`INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at)
		VALUES('second','github','Second','{}','',0)`); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := f.s.DB.QueryRow(`INSERT INTO notification_events(source_id,external_id,version,payload,created_at)
		VALUES('second','thread',?,?,0) RETURNING id`, f.event.Version, mustJSON(f.event)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	evidence := SubjectEvidence{URL: f.event.URL, Text: "Already handled", Complete: true}
	snapshot := mustJSON(AgentSnapshot{Subjects: []AgentSubject{{Event: Event{
		URL: f.event.URL, EvidenceComplete: true, Evidence: []SubjectEvidence{evidence},
	}}}})
	if _, err := f.s.DB.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES('mixed','completed',1,1,?)`, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec(`INSERT INTO notification_batch_events VALUES('mixed',?,1),('mixed',?,1)`, id, otherID); err != nil {
		t.Fatal(err)
	}
	scope, err := f.github.activityScope(t.Context(), f.source, f.event)
	if err != nil || len(scope.legacy) != 0 {
		t.Fatalf("seeded another source's evidence: %+v, %v", scope, err)
	}
}

func TestBootstrapKeepsEarliestIncompleteUpdateInBatch(t *testing.T) {
	f := newActivityFixture(t)
	batch, _ := oldIncompleteDecision(t, f)
	earlier := f.now.Add(-4 * time.Hour)
	f.event.Version = earlier.Format(time.RFC3339)
	id := seed(t, f.s, f.source, f.event)
	if _, err := f.s.DB.Exec(`INSERT INTO notification_batch_events VALUES(?,?,1)`, batch, id); err != nil {
		t.Fatal(err)
	}
	scope, err := f.github.activityScope(t.Context(), f.source, f.event)
	if err != nil {
		t.Fatal(err)
	}
	if want := earlier.Add(-activityOverlap); !scope.floor.Equal(want) {
		t.Fatalf("history starts at %v, want %v", scope.floor, want)
	}
}

func TestCoverageSummaryPreservesInterstitialProse(t *testing.T) {
	no := false
	prefix := "🧪 Test coverage: 80%\n## Code Coverage Summary\n"
	for _, blocks := range []string{
		"<details>table one</details>\nBuild failed; investigate this warning.\n<details>table two</details>",
		"<details>outer<details>inner</details>table</details>\nBuild failed; investigate this warning.\n<details>table two</details>",
	} {
		e := compactActivityEvidence(SubjectEvidence{Actor: "github-actions[bot]", ViewerMention: &no, Text: prefix + blocks, Complete: true})
		if !strings.Contains(e.Text, "Build failed; investigate this warning.") || strings.Contains(e.Text, "table two") || !e.Summarized {
			t.Fatal(e)
		}
	}
	original := prefix + "<details>unclosed table"
	e := compactActivityEvidence(SubjectEvidence{Actor: "github-actions[bot]", ViewerMention: &no, Text: original, Complete: true})
	if e.Text != original || e.Summarized {
		t.Fatal("malformed report was changed", e)
	}
}
