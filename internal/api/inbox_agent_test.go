package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"kamacu/internal/inboxagent"
	"kamacu/internal/notifications"
	"kamacu/internal/store"
)

func TestInboxAgentConfigurationRoutes(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	s := &inboxagent.Service{DB: db}
	mux := http.NewServeMux()
	InboxAgentRoutes(mux, s)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(raw)))
		return w
	}
	w := call("GET", "/api/inbox-agent/config", nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c inboxagent.Config
	if err = json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if c.ProfileID != nil || len(c.Rules) != 0 {
		t.Fatal("new installs must not answer automatically", c)
	}
	c.Rules = []inboxagent.Rule{{Text: "Only start a rereview in acme/repo when we previously approved that PR.", Enabled: true}}
	w = call("PUT", "/api/inbox-agent/config", c)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("PUT", "/api/inbox-agent/config", c); w.Code != 409 {
		t.Fatal("stale settings overwrote newer rules", w.Code)
	}
	if w = call("PUT", "/api/inbox-agent/config", map[string]any{"interval_seconds": 300}); w.Code != 400 {
		t.Fatal("unexpected periodic setting", w.Code)
	}
	for _, method := range []string{"GET", "POST"} {
		if w = call(method, "/api/inbox-agent/runs", nil); w.Code != 404 {
			t.Fatal("manual processing is exposed", w.Code)
		}
	}
	if w = call("POST", "/api/inbox-agent/config/test", nil); w.Code != 502 {
		t.Fatal("missing model should fail the connection test", w.Code)
	}
	saved, err := s.Config(context.Background())
	if err != nil || saved.Rules[0].ID == "" || saved.Revision != c.Revision+1 {
		t.Fatal(saved, err)
	}
	saved.RepliesPaused = true
	saved.SnoozeReviewPaused = true
	saved, err = s.SaveConfig(context.Background(), saved)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]any
	if err = json.Unmarshal(raw, &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "replies_paused")
	delete(legacy, "snooze_review_paused")
	w = call("PUT", "/api/inbox-agent/config", legacy)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &saved) != nil || !saved.RepliesPaused || !saved.SnoozeReviewPaused {
		t.Fatal("legacy settings save resumed automations", w.Code, w.Body.String())
	}

}

func TestAutomationActivityIsBoardScopedAndGroupsAssessments(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "activity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO projects(id,name,repo_path) VALUES(1,'Payments','/pay'),(2,'Web','/web');
 INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Review',1);
 INSERT INTO inbox_questions(id,task_id,created_session_id,session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at,origin)
 VALUES('review',1,'s','s','review','Review retry behavior','','Resume?','[]','pending',1,1,1,'observer');
 INSERT INTO inbox_agent_decisions(id,question_id,question_revision,config,decision,outcome,created_at)
 VALUES('a','review',1,'{}','{"reason":"Rules A and B disagree"}','skip',2);`)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	automationActivityRoute(mux, db)
	for _, tc := range []struct {
		path string
		want int
	}{{"", 1}, {"?project_id=1", 1}, {"?project_id=2", 0}, {"?offset=30", 0}} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/automations/activity"+tc.path, nil))
		var result struct {
			Items []struct{ ID, Reason, Assessment string }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Items) != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if tc.want == 1 && (result.Items[0].ID != "review" || result.Items[0].Assessment != "skip" || result.Items[0].Reason != "Rules A and B disagree") {
			t.Fatal(result)
		}
	}
}

func TestAutomationRuleScopeSurvivesLegacySettingsWrites(t *testing.T) {
	for _, path := range []string{"/api/inbox-agent/config", "/api/notifications/rules"} {
		t.Run(path, func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "scope.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err = store.Migrate(db); err != nil {
				t.Fatal(err)
			}
			const board = `INSERT INTO projects(id,name,repo_path) VALUES(7,'Review','/review')`
			if _, err = db.Exec(board); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			InboxAgentRoutes(mux, &inboxagent.Service{DB: db})
			notificationRuleRoutes(mux, &notifications.Service{DB: db})
			revision := int64(1)
			save := func(rule map[string]any, want int) store.AutomationScope {
				t.Helper()
				body := map[string]any{"rules": []any{rule}}
				if path == "/api/inbox-agent/config" {
					body["revision"] = revision
					body["context_bytes"], body["output_tokens"], body["timeout_seconds"] = 64000, 1024, 30
				} else {
					body["base_revision"], body["future_only"] = revision, true
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest("PUT", path, bytes.NewReader(mustJSONTest(body))))
				if w.Code != want {
					t.Fatal(w.Code, w.Body.String())
				}
				if want != 200 {
					return store.AutomationScope{}
				}
				var result struct {
					Revision int64
					Rules    []store.AutomationScope
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Rules) != 1 {
					t.Fatal(result, err)
				}
				revision = result.Revision
				return result.Rules[0]
			}
			r := map[string]any{"id": "local", "text": "Handle reviewer feedback", "enabled": true, "project_id": 7}
			initial := save(r, 200)
			if initial.BoardID() != 7 || initial.BoardKey == "" {
				t.Fatal(initial)
			}
			if _, err = db.Exec(`DELETE FROM projects WHERE id=7`); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(board); err != nil {
				t.Fatal(err)
			}
			delete(r, "project_id")
			for _, includeID := range []bool{false, true} {
				if includeID {
					r["project_id"] = 7
				}
				scope := save(r, 200)
				if scope.BoardID() != 7 || scope.BoardKey != initial.BoardKey {
					t.Fatal("scope changed during legacy save", scope)
				}
			}
			r["board_key"] = "stale-board"
			save(r, 400)
			delete(r, "board_key")
			r["project_id"] = 0
			scope := save(r, 200)
			if scope.BoardID() != 0 || scope.BoardKey != "" {
				t.Fatal("explicit all-boards scope was lost", scope)
			}
		})
	}
}
