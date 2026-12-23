package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/observation"
	"kamacu/internal/presence"
	"kamacu/internal/session"
	"kamacu/internal/store"
)

func startCodexMonitor(t *testing.T, dir string, global bool, args ...string) (*Service, *session.Session) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,name,repo_path) VALUES(1,'Project','/tmp/project');
		INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Report',0);
		UPDATE telegram_config SET enabled=1,chat_id=123`); err != nil {
		t.Fatal(err)
	}
	var taskID int64 = 1
	if global {
		taskID = 0
	}
	mgr := session.NewManager()
	sess, err := mgr.Spawn(session.SpawnOpts{Kind: session.KindAgent, AgentEngine: "codex", AgentArgs: args, TaskID: taskID, Global: global, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Stop() })
	in := inbox.New(db, func(id string) inbox.Session {
		info := sess.Info()
		return inbox.Session{TaskID: taskID, Global: global, Live: info.ID == id && info.Status == session.StatusRunning, Done: sess.Done()}
	})
	in.UseTerminalMonitoring()
	t.Cleanup(in.Close)
	return New(db, mgr, in, presence.NewTracker(), nil), sess
}

func codexFixture(t *testing.T, global bool) (*Service, *session.Session, func(...int)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	bin := filepath.Join(dir, "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'Which format should I use?\\r\\n› Ask Codex to do anything\\r\\n← for agents'\nexec sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	svc, sess := startCodexMonitor(t, dir, global, bin)
	eventually(t, func() bool { return strings.Contains(sess.Observation().Screen, "← for agents") })
	p, err := SaveProfile(t.Context(), svc.DB, Profile{Name: "mock", Backend: "codex_cli"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DB.Exec("UPDATE monitor_settings SET default_profile_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	svc.Classifier = classifierFunc(func(context.Context, Profile, observation.Snapshot) (Decision, error) {
		return Decision{Kind: "question", State: "waiting", Question: "Which format should I use?", Evidence: "Which format should I use?", Summary: "Report format needed", InputMode: "text"}, nil
	})
	raw, err := os.ReadFile("../codex/testdata/queued-0.179.0.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	start := sess.Info().CreatedAt
	at := start.Add(time.Second).UTC().Format("2006-01-02T15:04:05")
	lines := strings.Split(strings.NewReplacer("/work/example", dir, "2026-12-23T06:42:02", at, "2026-12-23T06:42:07", at, "2026-12-23T06:42:11", at).Replace(string(raw)), "\n")
	folder := filepath.Join(dir, "sessions", start.Local().Format("2006/01/02"))
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "rollout-time-01a2a1a2-ace7-7a01-90f9-981abf3e7ba6.jsonl")
	return svc, sess, func(ids ...int) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, i := range ids {
			if _, err := f.WriteString(lines[i] + "\n"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCodexQueueEchoes(t *testing.T) {
	const screen = "Proceed with deployment?\n• Queued follow-up inputs\n? 2 questions\nshift+← to answer"
	w := &codexWatch{pending: true, titles: []string{"Which **format** should I use?"}}
	for _, tt := range []struct {
		kind, evidence string
		want           bool
	}{
		{"question", "2 questions", true},
		{"question", "shift+← to answer", true},
		{"question", "Which format\nshould I use?", true},
		{"question", "Proceed with deployment?", false},
		{"permission", "2 questions", false},
		{"completion", "Which format should I use?", false},
	} {
		if w.duplicate(Decision{Kind: tt.kind, Evidence: tt.evidence}, screen) != tt.want {
			t.Errorf("unexpected duplicate decision for %+v", tt)
		}
	}
}

func TestCodexQueueToInbox(t *testing.T) {
	s, sess, emit := codexFixture(t, false)
	ctx := t.Context()
	sid := sess.Info().ID
	page := func(want int) []inbox.Question {
		t.Helper()
		s.tick(ctx)
		s.jobs.Wait()
		p, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
		if err != nil || len(p.Items) != want {
			t.Fatalf("want %d: %+v %v", want, p, err)
		}
		return p.Items
	}
	emit(0, 1, 2, 3, 4)
	items := page(2)
	first, second := items[0], items[1]
	if first.TaskID != 1 || first.SessionID != sid || first.ProjectID != 1 || first.Origin != "codex" || first.DeliveryMode != "terminal" ||
		first.Question != "Which format should I use?" || len(first.Options) != 2 || first.Options[1].Label != "CSV" ||
		!strings.Contains(first.Context, "Shift+←") || !strings.Contains(first.Explanation, "1. Plain text") ||
		second.Question != "Where should I save the report?" || len(second.Options) != 0 {
		t.Fatal(items)
	}
	for _, opt := range []string{"", "choice-1"} {
		if _, err := s.Inbox.Answer(ctx, nil, first.ID, first.Revision, "reply", opt); !errors.Is(err, inbox.ErrConflict) {
			t.Fatalf("unguarded reply: %v", err)
		}
	}
	if sess.Observation().Input != 0 {
		t.Fatal("wrote to the PTY")
	}
	changes, err := s.Inbox.WaitForChange(ctx, "", 0, 0, false)
	if err != nil || len(changes.Items) != 2 {
		t.Fatal("missing alerts", changes, err)
	}
	telegram := func(want int) {
		t.Helper()
		var count int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM telegram_messages`).Scan(&count); err != nil || count != want {
			t.Fatal("Telegram count", count, err)
		}
	}
	telegram(2)
	// Model results, repaints, replays and a new monitor must not redispatch.
	emit(2, 3, 4)
	s = New(s.DB, s.Sessions, s.Inbox, s.Presence, s.Classifier)
	if got := page(2); got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatal("identities changed")
	}
	if c, err := s.Inbox.WaitForChange(ctx, "", changes.NextCursor, 0, false); err != nil || c.Changed {
		t.Fatal("repeated alert", c, err)
	}
	emit(5, 6)
	if got := page(1)[0]; got.ID != second.ID {
		t.Fatal("lost sibling", got)
	}
	q, err := s.Inbox.Get(ctx, first.ID)
	if err != nil || q.Status != "answered" || q.AnswerSource != "session" || q.AcknowledgedAt == nil || q.Answer != "" {
		t.Fatal(q, err)
	}
	telegram(1)
	until := time.Now().Add(time.Hour)
	if _, err := s.Inbox.SetSnooze(ctx, second.ID, second.Revision, &until); err != nil {
		t.Fatal(err)
	}
	emit(7)
	page(0)
	q, err = s.Inbox.Get(ctx, second.ID)
	if err != nil || q.Status != "unanswered" || q.SnoozedUntil != nil {
		t.Fatal(q, err)
	}
	telegram(0)
}

func TestCodexQueueWithUnavailableModelAndPresence(t *testing.T) {
	s, sess, emit := codexFixture(t, true)
	ctx := t.Context()
	sid := sess.Info().ID
	if _, err := s.DB.Exec("UPDATE monitor_settings SET default_profile_id=NULL"); err != nil {
		t.Fatal(err)
	}
	check := func(want int) []inbox.Question {
		t.Helper()
		s.tick(ctx)
		p, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
		if err != nil || len(p.Items) != want {
			t.Fatal(p, err)
		}
		return p.Items
	}
	s.Presence.Heartbeat(presence.Beat{ClientID: "tab", SessionID: sid, Visible: true})
	emit(0, 1, 2, 3, 4)
	check(0)
	s.Presence.Heartbeat(presence.Beat{ClientID: "tab", Visible: false})
	items := check(2)
	if items[0].TaskID != 0 || items[0].SessionID != sid {
		t.Fatal(items)
	}
	if _, err := s.Inbox.Dismiss(ctx, items[0].ID, items[0].Revision); err != nil {
		t.Fatal(err)
	}
	s = New(s.DB, s.Sessions, s.Inbox, s.Presence, s.Classifier)
	if got := check(1)[0]; got.ID != items[1].ID {
		t.Fatal("resurrected dismissed item")
	}
	s.Presence.Heartbeat(presence.Beat{ClientID: "tab", SessionID: sid, Visible: true})
	check(0)
	emit(7)
	check(0)
	s.Presence.Heartbeat(presence.Beat{ClientID: "tab", Visible: false})
	check(0)
}

func TestCodexQueueDiscoveredAfterTerminalQuestion(t *testing.T) {
	s, sess, emit := codexFixture(t, true)
	ctx := t.Context()
	s.tick(ctx)
	s.jobs.Wait()
	page, err := s.Inbox.List(ctx, nil, false, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Origin != "observer" {
		t.Fatal(page, err)
	}
	observed := page.Items[0]
	emit(0, 1, 2, 3, 4)
	s.tick(ctx)
	s.jobs.Wait()
	page, err = s.Inbox.List(ctx, nil, false, 0)
	if err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	updated, err := s.Inbox.Get(ctx, observed.ID)
	if err != nil || updated.Origin != "codex" || updated.DeliveryMode != "terminal" ||
		updated.Revision <= observed.Revision || updated.Status != "pending" || len(updated.Options) != 2 {
		t.Fatal("terminal card replaced instead of updated", updated, err)
	}
	stale, err := s.Inbox.Answer(ctx, nil, observed.ID, observed.Revision, "old reply", "")
	if err != nil || stale.Outcome != "stale_revision" || sess.Observation().Input != 0 {
		t.Fatal("old reply remained actionable", stale, err)
	}
	// An unrelated permission can coexist with both background questions.
	who := inbox.Identity{SessionID: sess.Info().ID}
	out, err := s.Inbox.Observe(ctx, who, inbox.Create{Key: "observer:other", Abstract: "Permission", Question: "Allow access?", Summary: "Permission", Context: "Permission"}, "question", "terminal", 5, 0)
	if err != nil || out.Outcome != "created" {
		t.Fatal(out, err)
	}
	emit(5, 6, 7)
	s.tick(ctx)
	s.jobs.Wait()
	perm, err := s.Inbox.Get(ctx, out.Question.ID)
	if err != nil || perm.Status != "pending" {
		t.Fatal("changed unrelated permission", perm, err)
	}
}

func TestCodexQueuePreservesEarlierDismissal(t *testing.T) {
	s, _, emit := codexFixture(t, true)
	ctx := t.Context()
	s.tick(ctx)
	s.jobs.Wait()
	page, err := s.Inbox.List(ctx, nil, false, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	q := page.Items[0]
	if _, err := s.Inbox.Dismiss(ctx, q.ID, q.Revision); err != nil {
		t.Fatal(err)
	}
	emit(0, 1, 2, 3, 4)
	s.tick(ctx)
	s.jobs.Wait()
	page, err = s.Inbox.List(ctx, nil, false, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Question != "Where should I save the report?" {
		t.Fatal("dismissed a sibling or repeated the first question", page, err)
	}
}
