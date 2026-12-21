package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

func TestInboxCatchUpRoutes(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "catchup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO projects(id,name,repo_path) VALUES(1,'P','/p')`,
		`INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Task',0)`,
		`INSERT INTO inbox_questions(id,task_id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at,queue_position) VALUES('old',1,'old','old','old','S','C','Q','[]','answered',1,1,1,1),('selected',1,'live','live','current','S','C','Q','[]','pending',2,2,2,2)`,
		`UPDATE inbox_questions SET explanation='CI passed, but the artifact version still needs checking.' WHERE id='selected'`,
	} {
		if _, err = db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	svc := inbox.New(db, func(string) inbox.Session { return inbox.Session{TaskID: 1, Live: true} })
	defer svc.Close()
	mux := http.NewServeMux()
	InboxRoutes(mux, svc, "")
	get := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w
	}
	var queue []inbox.Question
	if err = json.Unmarshal(get("/api/inbox/catch-up", 200).Body.Bytes(), &queue); err != nil || len(queue) != 1 || queue[0].ID != "selected" || queue[0].Explanation != "CI passed, but the artifact version still needs checking." {
		t.Fatal(queue, err)
	}
	get("/api/inbox/catch-up?limit=0", 400)
	get("/api/inbox/catch-up?offset=-1", 400)
	if got := get("/api/inbox/catch-up?offset=1", 200).Body.String(); got != "[]\n" {
		t.Fatal(got)
	}
	var history inbox.Page
	if err = json.Unmarshal(get("/api/inbox/selected/history", 200).Body.Bytes(), &history); err != nil || len(history.Items) != 1 || history.Items[0].ID != "old" || history.Items[0].Explanation != "" {
		t.Fatal(history, err)
	}
	get("/api/inbox/selected/history?offset=-1", 400)
	get("/api/inbox/selected/history?offset=no", 400)
	get("/api/inbox/missing/history", 404)
	get("/api/inbox/selected", 200)
	for _, body := range []string{`{"revision":1}`, `{"revision":1,"until":"tomorrow"}`} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/inbox/selected/snooze", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatal("invalid snooze request", w.Code, w.Body.String())
		}
	}
	for _, step := range []struct {
		until, outcome string
		count          int
	}{
		{`"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"`, "snoozed", 1},
		{"null", "reactivated", 0},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/inbox/selected/snooze", strings.NewReader(`{"revision":1,"until":`+step.until+`}`)))
		var result inbox.Result
		if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Outcome != step.outcome {
			t.Fatal("snooze contract", w.Code, result, err)
		}
		var page inbox.Page
		if err = json.Unmarshal(get("/api/inbox?view=snoozed", 200).Body.Bytes(), &page); err != nil || len(page.Items) != step.count || page.PendingCount != 1-step.count {
			t.Fatal("snoozed page", page, err)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/inbox/selected/dismiss", strings.NewReader(`{"revision":1}`)))
	var result inbox.Result
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Outcome != "dismissed" || result.Question.Status != "dismissed" {
		t.Fatal("dismissal contract", w.Code, result, err)
	}
}

func TestInboxReadDiagnostics(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
		VALUES('secret-id','first','first','first','secret-summary','secret-context','Question','[]','pending',1,1,1),
		('next','second','second','second','secret-other','Context','Question','[]','pending',2,2,2)`); err != nil {
		t.Fatal(err)
	}
	s := inbox.New(db, func(string) inbox.Session { return inbox.Session{Live: true} })
	defer s.Close()
	mux := http.NewServeMux()
	InboxRoutes(mux, s, "")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	for _, tc := range []struct{ path, view string }{
		{"/api/inbox?order=newest&extra=secret-query", "pending"},
		{"/api/inbox?view=archived", "archived"},
		{"/api/inbox?view=snoozed", "snoozed"},
		{"/api/inbox/catch-up?offset=1&limit=1", "catch-up"},
		{"/api/inbox/secret-id/history", "history"},
	} {
		logs.Reset()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != 200 || strings.Contains(logs.String(), "secret") {
			t.Fatalf("%s: status=%d, unexpected log %s", tc.view, w.Code, logs.String())
		}
		if tc.view == "catch-up" {
			var items []inbox.Question
			if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || len(items) != 1 || items[0].ID != "next" {
				t.Fatalf("paged catch-up: %+v %v", items, err)
			}
		}
		var event map[string]any
		if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event["view"] != tc.view || event["response_bytes"] != float64(w.Body.Len()) {
			t.Fatalf("%s: got %v for %d bytes", tc.view, event, w.Body.Len())
		}
		for _, field := range []string{"lock_wait_us", "pool_wait_us", "reconcile_us", "sql_us"} {
			if n, ok := event[field].(float64); !ok || n < 0 || (field == "sql_us" && n == 0) {
				t.Fatalf("%s: bad %s in %v", tc.view, field, event)
			}
		}
	}
}
