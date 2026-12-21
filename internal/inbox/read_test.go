package inbox

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestInboxReadCanceledWhileWaitingForConnection(t *testing.T) {
	s, _ := fixture(t)
	conn, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var stats ReadStats
	ctx, cancel := context.WithTimeout(WithReadStats(t.Context(), &stats), 20*time.Millisecond)
	defer cancel()
	if _, err := s.CatchUp(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for pool: %v", err)
	}
	if stats.PoolWait <= 0 || stats.SQL != 0 || stats.Reconcile != 0 {
		t.Fatalf("pool wait counted as query work: %+v", stats)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	// Reconciliation must expire stopped sessions without a second checkout.
	insertCatchUpMessage(t, s, "stopped", 1, "agent", "pending", 1, false)
	retry, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	items, err := s.CatchUp(WithReadStats(retry, &stats))
	if err != nil || len(items) != 0 || stats.Reconcile <= 0 || stats.SQL <= 0 {
		t.Fatalf("retry: %d items, %+v, %v", len(items), stats, err)
	}
}

func TestQuestionBoardMatchesAutomationScope(t *testing.T) {
	s, _ := fixture(t)
	s.lookup = func(string) Session { return Session{Live: true} }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE projects SET github_repo='Org/One',automation_board_key='one' WHERE id=1;
		INSERT INTO projects(id,name,repo_path,github_repo,automation_board_key) VALUES
		(2,'Second','/second','org/two','two'),(3,'Shared','/a','org/shared','a'),(4,'Shared','/b','ORG/SHARED','b');
		INSERT INTO tasks(id,project_id,title,position) VALUES(3,2,'Second task',0);
		INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at) VALUES('s','github','GitHub','{}','',0);
		INSERT INTO notification_events(id,source_id,external_id,version,payload,created_at) VALUES
		(1,'s','1','v','{"repository":"ORG/ONE"}',1),(2,'s','2','v','{"repository":"org/two"}',2),
		(3,'s','3','v','{"repository":"org/missing"}',3),(4,'s','4','v','{"repository":"Org/Shared"}',4),
		(5,'s','5','v','{"repository":"org/one"}',5)`)
	cases := []struct {
		id       string
		task     any
		fallback any
		links    []int
		events   []int
		board    int64
	}{
		{"direct", 1, nil, nil, nil, 1},
		{"scratch", nil, nil, nil, nil, 0},
		{"linked", nil, nil, []int{1, 2}, nil, 1},
		{"multi-board", nil, nil, []int{1, 3}, nil, 0},
		{"direct-conflict", 1, nil, []int{3}, nil, 0},
		{"fallback", nil, 2, nil, nil, 2},
		{"group-overrides-fallback", nil, 2, []int{1, 2}, []int{1, 5}, 1},
		{"group-conflict", nil, 1, nil, []int{1, 2}, 0},
		{"unknown-with-link", nil, nil, []int{1}, []int{1, 3}, 0},
		{"fallback-conflict", nil, 2, []int{1}, nil, 0},
		{"shared-repo", nil, 4, nil, nil, 0},
	}
	for i, tc := range cases {
		origin := "notification"
		if tc.task != nil || tc.id == "scratch" {
			origin = "agent"
		}
		insertCatchUpMessage(t, s, tc.id, tc.task, origin, "pending", i, false)
		exec(`UPDATE inbox_questions SET notification_id=? WHERE id=?`, tc.fallback, tc.id)
		for _, task := range tc.links {
			exec(`INSERT INTO notification_task_links(question_id,task_id,role,source,evidence) VALUES(?,?,'review','test','proof')`, tc.id, task)
		}
		for _, event := range tc.events {
			exec(`INSERT INTO notification_question_events VALUES(?,?)`, tc.id, event)
		}
	}
	exec(`INSERT INTO notification_runs(id,attention_question_id,updated_at) VALUES('fallback','linked',1);
		INSERT INTO inbox_agent_decisions(id,question_id,question_revision,config,decision,outcome,created_at)
		VALUES('d','linked',1,'{}','{"reason":"review later"}','skip',1)`)
	got, err := s.CatchUp(t.Context())
	if err != nil || len(got) != len(cases) {
		t.Fatalf("got %d questions: %v", len(got), err)
	}
	for i, tc := range cases {
		q := got[i]
		var board int64
		var key string
		err := s.db.QueryRow(`SELECT COALESCE(p.id,0),COALESCE(p.automation_board_key,'')
			FROM inbox_questions q LEFT JOIN automation_message_scope scope ON scope.question_id=q.id
			LEFT JOIN projects p ON p.id=scope.project_id WHERE q.id=?`, tc.id).Scan(&board, &key)
		if err != nil || board != tc.board || q.ID != tc.id || q.AutomationProjectID != board || q.AutomationBoardKey != key {
			t.Fatalf("%s: got %s board %d/%q, view returned %d/%q, want %d: %v", tc.id, q.ID, q.AutomationProjectID, q.AutomationBoardKey, board, key, tc.board, err)
		}
		if len(q.LinkedTasks) != len(tc.links) {
			t.Fatalf("%s: links %v", tc.id, q.LinkedTasks)
		}
		for j, link := range q.LinkedTasks {
			if link.TaskID != int64(tc.links[j]) || link.Role != "review" || link.Evidence != "proof" {
				t.Fatalf("%s: link %+v", tc.id, link)
			}
		}
		if tc.id == "linked" && (q.AttentionSourceID != "fallback" || q.AssessmentReason != "review later") {
			t.Fatalf("lost attention source or assessment: %+v", q)
		}
	}
}

func TestInboxReadOrderAndPageBoundaries(t *testing.T) {
	s, _ := fixture(t)
	s.lookup = func(string) Session { return Session{Live: true} }
	ctx := t.Context()
	var pending, closed, snoozed []string
	for i := range 100 {
		// Different insertion and lexical order, with equal timestamps.
		id := fmt.Sprintf("%02d", i*37%100)
		pending = append(pending, "pending-"+id)
		insertCatchUpMessage(t, s, "pending-"+id, 1, "agent", "pending", 1, false)
		if i < 51 {
			closed = append(closed, "closed-"+id)
			snoozed = append(snoozed, "snoozed-"+id)
			insertCatchUpMessage(t, s, "closed-"+id, 1, "agent", "answered", 1, i == 0)
			insertCatchUpMessage(t, s, "snoozed-"+id, 1, "agent", "pending", 1, false)
		}
	}
	insertCatchUpMessage(t, s, "hidden", 1, "agent", "pending", 1, true)
	insertCatchUpMessage(t, s, "staged", 1, "agent", "pending", 1, false)
	if _, err := s.db.Exec(`UPDATE inbox_questions SET queue_position=1, publishing=(id='staged'),
		answer=CASE WHEN status='answered' THEN id ELSE '' END,
		snoozed_until=CASE WHEN id LIKE 'snoozed-%' THEN ? END`, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	pass, err := s.CatchUp(ctx)
	if err != nil || len(pass) != 100 {
		t.Fatalf("catch-up returned %d items: %v", len(pass), err)
	}
	for _, oldest := range []bool{true, false} {
		for view, ids := range map[string][]string{"pending": pending, "archived": closed, "snoozed": snoozed} {
			want := slices.Clone(ids)
			if !oldest {
				if view != "snoozed" {
					slices.Sort(want)
				}
				slices.Reverse(want)
			}
			for _, offset := range []int{0, 50, 100} {
				page, err := s.list(ctx, nil, view, offset, oldest)
				end := min(offset+50, len(want))
				if err != nil || page.PendingCount != 100 || page.HasMore != (end < len(want)) || len(page.Items) != max(0, end-offset) {
					t.Fatalf("%s oldest=%t offset=%d: %d items, pending=%d more=%t err=%v", view, oldest, offset, len(page.Items), page.PendingCount, page.HasMore, err)
				}
				for i, q := range page.Items {
					if q.ID != want[offset+i] || (view == "archived" && q.Answer != q.ID) {
						t.Fatalf("%s oldest=%t offset=%d: got %s, answer %q, want %s", view, oldest, offset+i, q.ID, q.Answer, want[offset+i])
					}
				}
				if view == "pending" && oldest && !reflect.DeepEqual(page.Items, pass[offset:end]) {
					t.Fatalf("page %d differs from catch-up", offset)
				}
			}
		}
	}
}

func TestInboxReadSkipsOffPageEvidence(t *testing.T) {
	s, _ := fixture(t)
	for i := range 53 {
		insertCatchUpMessage(t, s, fmt.Sprintf("q%02d", i), nil, "notification", "pending", i, false)
	}
	// Older event payloads can be malformed. Resolving either board outside
	// the requested window would fail the entire query.
	if _, err := s.db.Exec(`INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at) VALUES('s','github','GitHub','{}','',0);
		INSERT INTO notification_events(id,source_id,external_id,version,payload,created_at,raw_status) VALUES(1,'s','1','v','broken',1,'archived');
		UPDATE inbox_questions SET notification_id=1 WHERE id IN ('q00','q52')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(t.Context(), "q00"); err == nil {
		t.Fatal("expected invalid evidence to fail when selected")
	}
	for _, oldest := range []bool{true, false} {
		page, err := s.ListWithOrder(t.Context(), nil, false, 1, oldest)
		if err != nil || len(page.Items) != 50 || !page.HasMore {
			t.Fatalf("oldest=%t: got %d items: %v", oldest, len(page.Items), err)
		}
	}
	items, err := s.CatchUpPage(t.Context(), 51, 1)
	if err != nil || len(items) != 51 || items[0].ID != "q01" || items[50].ID != "q51" {
		t.Fatalf("catch-up: got %d items: %v", len(items), err)
	}
}
