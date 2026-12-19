package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"kamacu/internal/inbox"
)

func TestMuteSkipsPendingAndIncomingNotifications(t *testing.T) {
	ctx := context.Background()
	s, model, _, source := fixture(t)
	first := seed(t, s, source, event())
	if _, err := s.DB.Exec(`UPDATE projects SET notifications_muted=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	next := event()
	next.Repository, next.Version = "ACME/Repo", "v2"
	if err := s.ingest(ctx, source, Batch{Account: "alice", Checkpoint: "new", Events: []Event{next}}); err != nil {
		t.Fatal(err)
	}
	sources, err := s.Sources(ctx)
	if err != nil || len(sources) != 1 || sources[0].PendingEvents != 0 || sources[0].Checkpoint != "new" {
		t.Fatalf("source checkpoint or count: %+v, %v", sources, err)
	}
	page, err := s.ListRaw(ctx, "archived", 0)
	if err != nil || len(page.Items) != 2 || page.PendingCount != 0 {
		t.Fatalf("archived: %+v, %v", page, err)
	}
	for _, item := range page.Items {
		if !item.Muted || !item.CurrentlyMuted || len(item.Decisions) != 0 {
			t.Fatalf("expected muted archive without decisions: %+v", item)
		}
		if err := s.SetRawStatus(ctx, item.ID, "pending"); !errors.Is(err, ErrMuted) {
			t.Fatalf("unexpected replay result: %v", err)
		}
	}
	if _, err := s.RequestProcessing(ctx); !errors.Is(err, ErrNoPending) {
		t.Fatalf("manual run: %v", err)
	}
	if _, err := s.Inbox.PublishNotification(ctx, first, source.Name, next.URL, ask()); !errors.Is(err, inbox.ErrConflict) {
		t.Fatalf("direct publication should reject muted events: %v", err)
	}
	setAutomaticInterval(t, s, "5m")
	now := time.Now()
	scheduleAt(t, s, now)
	scheduleAt(t, s, now.Add(5*time.Minute))
	if batchCount(t, s) != 0 || len(model.prompts) != 0 || s.Providers["github"].(*fakeProvider).enrichCalls != 0 {
		t.Fatal("muted notifications reached processing")
	}
	if _, err := s.DB.Exec(`UPDATE projects SET notifications_muted=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	seed(t, s, source, next) // overlapping polls cannot requeue ignored versions
	next.Version = "v3"
	latest := seed(t, s, source, next)
	page, err = s.ListRaw(ctx, "pending", 0)
	if err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].ID != latest {
		t.Fatalf("unexpected backlog after unmute: %+v, %v", page, err)
	}
	model.respond = func(prompt string) (any, error) {
		return finalResponse(inputSnapshot(t, prompt), true), nil
	}
	if p := processAgent(t, s); p.Status != "completed" || p.ActionCount != 1 || p.NotificationCount != 1 {
		t.Fatalf("new activity after unmute: %+v", p)
	}
	if err := s.SetRawStatus(ctx, first, "pending"); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListRaw(ctx, "pending", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Muted || page.Items[0].CurrentlyMuted {
		t.Fatalf("explicit replay: %+v, %v", page, err)
	}
}

func TestMuteKeepsExistingInboxMessagesAndBlocksRequeue(t *testing.T) {
	ctx := context.Background()
	s, model, _, source := fixture(t)
	model.respond = func(prompt string) (any, error) {
		return finalResponse(inputSnapshot(t, prompt), true), nil
	}
	id := seed(t, s, source, event())
	if p := processAgent(t, s); p.Status != "completed" || p.ActionCount != 1 {
		t.Fatal(p)
	}
	if _, err := s.DB.Exec(`UPDATE workspaces SET notifications_muted=1`); err != nil {
		t.Fatal(err)
	}
	e := event()
	e.Version = "v2"
	seed(t, s, source, e)
	cards, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
	if err != nil || len(cards.Items) != 1 || cards.Items[0].NotificationID != id {
		t.Fatalf("mute changed the existing Inbox: %+v %v", cards, err)
	}
	if _, err := s.SaveRules(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestProcessing(ctx); !errors.Is(err, ErrNoPending) {
		t.Fatalf("a rule change requeued notifications while muted: %v", err)
	}
}

func TestMuteInvalidatesRepairPreview(t *testing.T) {
	ctx := context.Background()
	f := newActivityFixture(t)
	oldIncompleteDecision(t, f)
	items, err := f.s.NotificationRepairPreview(ctx)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if _, err := f.s.DB.Exec(`UPDATE projects SET notifications_muted=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RepairNotifications(ctx, items); err == nil {
		t.Fatal("repair requeued a muted notification from a stale preview")
	}
	if items, err := f.s.NotificationRepairPreview(ctx); err != nil || len(items) != 0 {
		t.Fatalf("unexpected repair candidates: %+v %v", items, err)
	}
}

func TestWorkspaceMuteTracksProjectLinksAndIndependentMutes(t *testing.T) {
	s, _, _, source := fixture(t)
	exec := func(query string) {
		t.Helper()
		if _, err := s.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO workspaces(id,name) VALUES(2,'Quiet');
		UPDATE workspaces SET notifications_muted=1 WHERE id=2;
		UPDATE projects SET workspace_id=2 WHERE id=1`)
	var index int64
	check := func(repo string, muted bool) {
		t.Helper()
		e := event()
		index++
		e.ExternalID, e.Repository = formatID(index), repo
		id := seed(t, s, source, e)
		var got bool
		var status, state string
		if err := s.DB.QueryRow(`SELECT muted,raw_status,state FROM notification_events WHERE id=?`, id).Scan(&got, &status, &state); err != nil {
			t.Fatal(err)
		}
		if got != muted || (muted && (status != "archived" || state != "ignored")) || (!muted && status != "pending") {
			t.Fatalf("%s: muted=%v, status=%s, state=%s, want muted=%v", repo, got, status, state, muted)
		}
	}
	check("acme/repo", true)
	check("acme/other", false)
	check("acme/unregistered", false)
	check("", false)
	exec(`UPDATE projects SET notifications_muted=1 WHERE id=1;
		UPDATE workspaces SET notifications_muted=0 WHERE id=2`)
	check("acme/repo", true)
	exec(`UPDATE workspaces SET notifications_muted=1 WHERE id=2;
		UPDATE projects SET notifications_muted=0 WHERE id=1`)
	check("acme/repo", true)
	exec(`UPDATE projects SET github_repo='acme/different' WHERE id=1`)
	check("acme/repo", false)
	check("acme/different", true)
	exec(`INSERT INTO projects(id,name,repo_path,github_repo,workspace_id) VALUES(3,'Shared','/shared','ACME/Different',2);
		UPDATE projects SET workspace_id=1 WHERE id=1`)
	check("acme/different", true)
	exec(`DELETE FROM projects WHERE id=3`)
	check("acme/different", false)
}

func TestDelayedNotificationAndActivityFromMutePeriodStayArchived(t *testing.T) {
	f := newActivityFixture(t)
	ctx := context.Background()
	start := f.now.Add(-time.Hour)
	end := f.now.Add(-5 * time.Minute)
	if _, err := f.s.DB.Exec(`INSERT INTO notification_mute_periods(repository,started_at,ended_at) VALUES('Acme/Repo',?,?)`, start.Unix(), end.Unix()); err != nil {
		t.Fatal(err)
	}
	f.event.Version = start.Format(time.RFC3339)
	f.addReview()
	seed(t, f.s, f.source, f.event)
	if _, err := f.s.RequestProcessing(ctx); !errors.Is(err, ErrNoPending) {
		t.Fatalf("delayed muted notification queued: %v", err)
	}
	// A later update fetches the whole discussion, including a review,
	// inline comments and a mention that arrived during the mute.
	old := activityComment(200, "@alice please fix this", "reviewer", f.event.Version)
	old["html_url"] = f.event.URL + "#issuecomment-200"
	f.event.Version = end.Format(time.RFC3339)
	current := activityComment(201, "New comment", "reviewer", f.event.Version)
	current["html_url"] = f.event.URL + "#issuecomment-201"
	f.comments = []map[string]any{old, current}
	// A read-only rule preview can cache the old discussion but must not
	// reintroduce archived feedback into a later live decision.
	if _, err := f.github.Enrich(context.WithValue(ctx, activityReplayKey{}, true), f.source, f.event); err != nil {
		t.Fatal(err)
	}
	p := f.process(t)
	if p.Status != "completed" || p.NotificationCount != 1 {
		t.Fatalf("new update: %+v", p)
	}
	var raw string
	if err := f.s.DB.QueryRow(`SELECT processor_snapshot FROM notification_batches WHERE id=?`, p.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var snapshot AgentSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	sub := snapshot.Subjects[0]
	if len(sub.Event.ActivityDelta.Activities) != 1 || sub.Event.Evidence[0].Text != "New comment" || sub.ViewerMentioned == nil || *sub.ViewerMentioned {
		t.Fatalf("muted activity resurfaced: %+v", sub)
	}
}

func TestReviewSubmittedAfterUnmuteIncludesEarlierDrafts(t *testing.T) {
	f := newActivityFixture(t)
	ctx := context.Background()
	f.addReview()
	reviews := f.reviews
	f.reviews = nil
	if _, err := f.github.Enrich(ctx, f.source, f.event); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec(`INSERT INTO notification_mute_periods(repository,started_at,ended_at) VALUES('acme/repo',?,?)`, f.now.Unix(), f.now.Add(5*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	f.event.Version = f.now.Format(time.RFC3339)
	f.reviews = reviews
	f.reviews[0]["submitted_at"] = f.event.Version
	fresh, err := f.github.Enrich(ctx, f.source, f.event)
	if err != nil || len(fresh.ActivityDelta.Activities) != 2 {
		t.Fatalf("new review must include its inline comments: %+v %v", fresh.ActivityDelta, err)
	}
}

type muteDuringFetchProvider struct {
	fakeProvider
	service *Service
}

func (p *muteDuringFetchProvider) Enrich(ctx context.Context, source Source, e Event) (Event, error) {
	if e.Repository == "acme/repo" {
		if _, err := p.service.DB.ExecContext(ctx, `UPDATE projects SET notifications_muted=1 WHERE id=1`); err != nil {
			return e, err
		}
	}
	return p.fakeProvider.Enrich(ctx, source, e)
}

func TestMuteDuringBatchPreservesOtherProjects(t *testing.T) {
	for _, when := range []string{"queued", "fetching", "running", "split", "workspace queued", "workspace running"} {
		t.Run(when, func(t *testing.T) {
			ctx := context.Background()
			s, model, _, source := fixture(t)
			if when == "split" {
				if _, err := s.SaveRules(ctx, 1, []NotificationRule{{Text: "Ignore routine updates", Enabled: true}}); err != nil {
					t.Fatal(err)
				}
			}
			seed(t, s, source, event())
			if when == "split" {
				if _, err := s.SaveFutureRules(ctx, 2, nil); err != nil {
					t.Fatal(err)
				}
			}
			other := event()
			other.ExternalID, other.Repository, other.URL = "other", "acme/other", "https://github.com/acme/other/pull/7"
			otherID := seed(t, s, source, other)
			if _, err := s.RequestProcessing(ctx); err != nil {
				t.Fatal(err)
			}
			wholeWorkspace := when == "workspace queued" || when == "workspace running"
			mute := func() {
				query := `UPDATE projects SET notifications_muted=1 WHERE id=1; UPDATE projects SET notifications_muted=0 WHERE id=1`
				if wholeWorkspace {
					query = `UPDATE workspaces SET notifications_muted=1`
				}
				if _, err := s.DB.Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			switch when {
			case "queued", "workspace queued":
				mute()
			case "fetching":
				s.Providers["github"] = &muteDuringFetchProvider{service: s}
			default:
				model.onGenerate = func(string) {
					mute()
					model.onGenerate = nil
				}
			}
			model.respond = func(prompt string) (any, error) {
				return finalResponse(inputSnapshot(t, prompt), true), nil
			}
			if err := s.processNext(ctx); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(ctx)
			if err != nil || status.PendingCount != 0 || status.Processing == nil || status.Processing.Status != "completed" {
				t.Fatalf("unexpected run: %+v, %v", status.Processing, err)
			}
			cards, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			if wholeWorkspace {
				if len(cards.Items) != 0 || status.Processing.ActionCount != 0 {
					t.Fatal("muted batch was published")
				}
				wantCalls := 0
				if when == "workspace running" {
					wantCalls = 1
				}
				if len(model.prompts) != wantCalls {
					t.Fatalf("unexpected model calls: %d", len(model.prompts))
				}
				return
			}
			if len(cards.Items) != 1 || cards.Items[0].NotificationID != otherID || status.Processing.ActionCount != 1 {
				t.Fatalf("expected only the unmuted project's message, got %+v", cards)
			}
			if when == "queued" && s.Providers["github"].(*fakeProvider).enrichCalls != 1 {
				t.Fatal("queued muted event was enriched")
			}
			if when == "fetching" && (len(model.prompts) != 1 || len(inputSnapshot(t, model.prompts[0]).Subjects) != 1) {
				t.Fatal("event muted during retrieval reached the model")
			}
		})
	}
}
