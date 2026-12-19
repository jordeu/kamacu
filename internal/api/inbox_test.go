package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kamacu/internal/artifact"
	"kamacu/internal/inbox"
	"kamacu/internal/integration"
	"kamacu/internal/store"
)

func TestInboxHTTPIdentityAndBrowserResolution(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO projects(id,name,repo_path) VALUES(1,'P','/tmp/p')`, `INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Task',0)`} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	svc := inbox.New(db, func(id string) inbox.Session {
		if id == "scratch" {
			return inbox.Session{Global: true, Live: true}
		}
		if id == "live" {
			return inbox.Session{TaskID: 1, Live: true, Revision: 1}
		}
		return inbox.Session{}
	})
	defer svc.Close()
	mux := http.NewServeMux()
	InboxRoutes(mux, svc, "token")
	handler := BrowserOriginGuard(mux, nil, nil)
	call := func(path, token, task, session string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		r.Header.Set("X-Kamacu-Token", token)
		r.Header.Set("X-Kamacu-Task-ID", task)
		r.Header.Set("X-Kamacu-Session-ID", session)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	body := map[string]any{"request_key": "key", "abstract": "Compact message", "summary": "Summary", "context": "Enough context", "question": "Proceed?", "options": []inbox.Option{{ID: "yes", Label: "Yes"}}}
	for _, tc := range []struct {
		token, task, session string
		want                 int
	}{{"", "1", "live", 401}, {"token", "", "live", 403}, {"token", "2", "live", 403}, {"token", "1", "unknown", 403}, {"token", "", "scratch", 403}, {"token", "garbage", "scratch", 403}, {"token", "1", "scratch", 403}, {"token", "0", "live", 403}} {
		if w := call("/api/agent-feedback/ask", tc.token, tc.task, tc.session, body); w.Code != tc.want {
			t.Fatalf("identity %v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if w := call("/api/agent-feedback/ask", "token", "0", "scratch", body); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := call("/api/agent-feedback/ask", "token", "1", "live", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created inbox.Result
	if err = json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	readMessage := func(id string, want int) inbox.Question {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/inbox/"+id, nil))
		if w.Code != want {
			t.Fatalf("read message: %d %s", w.Code, w.Body.String())
		}
		var q inbox.Question
		if want == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil {
				t.Fatal(err)
			}
		}
		return q
	}
	if q := readMessage(created.Question.ID, http.StatusOK); q.ID != created.Question.ID || q.Status != "pending" {
		t.Fatalf("pending message: %+v", q)
	}
	readMessage("missing", http.StatusNotFound)
	readPending := func() inbox.Page {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/inbox", nil))
		var page inbox.Page
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	pageBefore := readPending()
	if len(pageBefore.Items) != 2 || pageBefore.Items[0].SessionID != "scratch" {
		t.Fatalf("pending must default to arrival order: %+v", pageBefore)
	}
	requeuePath := "/api/inbox/" + pageBefore.Items[0].ID + "/requeue"
	for _, tc := range []struct {
		body any
		want int
	}{
		{map[string]any{"revision": 1, "answer": "unexpected"}, 400},
		{map[string]any{"revision": 1}, 200},
	} {
		w := call(requeuePath, "", "", "", tc.body)
		if w.Code != tc.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	pageAfter := readPending()
	if len(pageAfter.Items) != 2 || pageAfter.PendingCount != pageBefore.PendingCount || pageAfter.Items[0].ID != created.Question.ID {
		t.Fatalf("requeue must move to end without resolving: %+v", pageAfter)
	}
	path := "/api/inbox/" + created.Question.ID + "/answer"
	req := httptest.NewRequest("POST", path, bytes.NewBufferString(`{"revision":1,"option_id":"yes"}`))
	req.Header.Set("Origin", "https://evil.invalid")
	blocked := httptest.NewRecorder()
	handler.ServeHTTP(blocked, req)
	if blocked.Code != 403 {
		t.Fatal("cross-origin answer permitted")
	}
	w = call(path, "", "", "", map[string]any{"revision": 1, "option_id": "yes"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = call("/api/agent-feedback/resolve", "token", "1", "live", map[string]any{"question_id": created.Question.ID, "revision": 1, "answer": "No"})
	var resolved inbox.Result
	json.Unmarshal(w.Body.Bytes(), &resolved)
	if w.Code != 200 || resolved.Outcome != "already_resolved" || resolved.Question.Answer != "Yes" {
		t.Fatalf("conflict: %s", w.Body.String())
	}
	if q := readMessage(created.Question.ID, http.StatusOK); q.Status != "answered" || q.Answer != "Yes" {
		t.Fatalf("archived message: %+v", q)
	}
	page, err := svc.List(context.Background(), nil, true, 0)
	if err != nil || page.PendingCount != 1 || len(page.Items) != 1 {
		t.Fatalf("archive: %+v %v", page, err)
	}
}

// Opt-in browser acceptance against the built UI and a real disposable inbox
// API. Other application endpoints are mocked by the browser script.
func TestInboxBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("set KAMACU_BROWSER_TEST=1 and KAMACU_PLAYWRIGHT_PACKAGE")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO projects(id,name,repo_path) VALUES(1,'Kamacu','/tmp/p')`, `INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Improve task navigation',0)`} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	svc := inbox.New(db, func(id string) inbox.Session {
		if id == "scratch-session" {
			return inbox.Session{Global: true, Live: true, Revision: 1}
		}
		if id == "browser-session" {
			return inbox.Session{TaskID: 1, Live: true, Revision: 1}
		}
		return inbox.Session{}
	})
	defer svc.Close()
	mux := http.NewServeMux()
	MonitorRoutes(mux, db, sampleMonitor{})
	ConfigureInboxTaskMoves(svc, db, nil)
	mux.HandleFunc("POST /api/test-monitor/{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("action") == "complete" {
			var body struct {
				Key     string   `json:"key"`
				Actions []string `json:"actions"`
				TaskID  int64    `json:"task_id"`
			}
			if !inboxDecode(w, r, &body) {
				return
			}
			who := inbox.Identity{TaskID: body.TaskID, SessionID: "browser-session"}
			if body.TaskID == 0 {
				who.SessionID = "scratch-session"
			} else {
				if _, err := db.Exec(`UPDATE tasks SET status='in_progress' WHERE id=?`, body.TaskID); err != nil {
					inboxError(w, err)
					return
				}
			}
			options := inbox.CompletionOptions(body.TaskID, "manual", "in_progress", body.Actions)
			out, err := svc.Observe(r.Context(), who, inbox.Create{Key: body.Key, Abstract: "Compact inbox message.", Summary: "Updated inbox completion handling.", Context: "Implemented completion summaries. **Verification:** lifecycle tests passed.", Question: "Work completed", Options: options}, "completion", "terminal", 1, 0)
			if err != nil {
				inboxError(w, err)
				return
			}
			writeJSON(w, 200, out)
			return
		}

		if r.PathValue("action") == "observe" {
			out, err := svc.Observe(r.Context(), inbox.Identity{TaskID: 0, SessionID: "scratch-session"}, inbox.Create{Key: "observed-browser", Abstract: "Continue with the changes?", Summary: "I restricted image uploads to workspace members. All 12 tests passed.", Context: "## Image upload security\n\nI require authentication and workspace membership before accepting uploads.\n\n- Uploads are limited to 8 MiB.\n- All 12 tests passed.\n\n[Review the PR](https://github.com/example/demo/pull/42)", Question: "Continue with the changes?", Options: []inbox.Option{{ID: "choice-1", Label: "1. Yes, continue."}, {ID: "choice-2", Label: "2. Revise the plan."}}}, "question", "text", 1, 0)
			if err != nil {
				inboxError(w, err)
				return
			}
			writeJSON(w, 200, out)
			return
		}
		if err := svc.HideObserved(r.Context(), "scratch-session", r.PathValue("action") == "hide"); err != nil {
			inboxError(w, err)
			return
		}
		w.WriteHeader(204)
	})

	InboxRoutes(mux, svc, "test-token")
	artifacts, err := artifact.New(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ArtifactRoutes(mux, artifacts, "test-token")
	integrationHome := t.TempDir()
	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	IntegrationRoutes(mux, integration.New(integrationHome, filepath.Join(integrationHome, ".config"), "/usr/bin/kamacu"))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		root := "../../web/dist"
		if _, err := os.Stat(filepath.Join(root, r.URL.Path)); err == nil && r.URL.Path != "/" {
			http.FileServer(http.Dir(root)).ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(root, "index.html"))
	})
	srv := httptest.NewServer(BrowserOriginGuard(mux, nil, nil))
	defer srv.Close()
	cmd := exec.Command("node", "../../scripts/inbox-browser-check.cjs", srv.URL)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser acceptance: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}

func TestScratchpadCompletionClosesSession(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "completion.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	svc := inbox.New(db, func(string) inbox.Session { return inbox.Session{Global: true, Live: true} })
	defer svc.Close()
	stopped := 0
	mux := http.NewServeMux()
	InboxRoutes(mux, svc, "token", func(string) { stopped++ })
	r, err := svc.Complete(context.Background(), inbox.Identity{SessionID: "scratch"}, inbox.Create{Key: "done", Abstract: "Done", Summary: "Done", Context: "Verified"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(inboxAnswer{Revision: r.Question.Revision, OptionID: "exit"})
	for range 2 {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/inbox/"+r.Question.ID+"/answer", bytes.NewReader(raw)))
		if w.Code != 200 || stopped != 1 || len(r.Question.Options) != 1 {
			t.Fatalf("scratchpad close: %d %s stopped=%v", w.Code, w.Body, stopped)
		}
	}
}

func TestInboxTerminalDelivery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("fail=", fail), func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "inbox.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := store.Migrate(db); err != nil {
				t.Fatal(err)
			}
			svc := inbox.New(db, func(string) inbox.Session { return inbox.Session{Global: true, Live: true} })
			defer svc.Close()
			who := inbox.Identity{SessionID: "scratch"}
			calls := 0
			stopped := 0
			mux := http.NewServeMux()
			inboxRoutes(mux, svc, "token", func(q inbox.Question) error {
				calls++
				if q.SessionID != who.SessionID || q.Answer == "" {
					t.Fatalf("wrong recipient/payload: %+v", q)
				}
				if strings.Contains(feedbackMessage(q), "\x1b") {
					t.Fatal("unescaped terminal control")
				}
				if fail {
					return fmt.Errorf("PTY closed")
				}
				return nil
			}, func(string) { stopped++ })
			for _, action := range []string{"text"} {
				created, err := svc.Complete(context.Background(), who, inbox.Create{Key: action, Abstract: "Compact message", Summary: "Done", Context: "Tests passed"})
				if err != nil {
					t.Fatal(err)
				}
				body := inboxAnswer{Revision: created.Question.Revision, OptionID: action}
				if action == "text" {
					body.OptionID = ""
					body.Answer = "line one\n\x1b[201~line two"
				}
				raw, _ := json.Marshal(body)
				before := calls
				for attempt := 0; attempt < 2; attempt++ {
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/inbox/"+created.Question.ID+"/answer", bytes.NewReader(raw)))
					want := 200
					if fail && attempt == 0 {
						want = 502
					}
					if w.Code != want {
						t.Fatalf("%s attempt %d: %d %s", action, attempt, w.Code, w.Body.String())
					}
				}
				expected := before + 1
				if calls != expected {
					t.Fatalf("%s: delivery calls=%d want=%d", action, calls, expected)
				}
				page, err := svc.List(context.Background(), &who, false, 0)
				if err != nil || page.Items[0].Status != "answered" {
					t.Fatalf("answer not durable: %+v %v", page, err)
				}
			}
			if stopped != 0 {
				t.Fatal("text reply stopped session")
			}
		})
	}
}

func TestInboxMCPAndBrowserShareOneAnswer(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	svc := inbox.New(db, func(id string) inbox.Session {
		return inbox.Session{Global: true, Live: id == "worker" || id == "director"}
	})
	defer svc.Close()
	mux := http.NewServeMux()
	delivered := make(chan inbox.Question, 2)
	inboxRoutes(mux, svc, "token", func(q inbox.Question) error {
		delivered <- q
		return nil
	})
	item, err := svc.Create(t.Context(), inbox.Identity{SessionID: "worker"}, inbox.Create{
		Key: "race", Abstract: "Choice", Summary: "Which?", Context: "Two choices", Question: "Which?",
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(body, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/inbox/"+item.Question.ID+"/answer", strings.NewReader(body))
		r.Header.Set("X-Kamacu-Token", token)
		mux.ServeHTTP(w, r)
		return w
	}
	const browser = `{"revision":1,"answer":"Browser answer"}`
	const agent = `{"revision":1,"answer":"Agent answer","mcp":{"task_id":0,"session_id":"director"}}`
	if w := call(agent, ""); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, invalid := range []string{"worker", "unknown", ""} {
		if w := call(strings.Replace(agent, "director", invalid, 1), "token"); w.Code != http.StatusForbidden {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, body := range []string{browser, agent} {
		go func() { results <- call(body, "token") }()
	}
	outcomes := map[string]int{}
	for range 2 {
		w := <-results
		var result inbox.Result
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		outcomes[result.Outcome]++
	}
	if outcomes["accepted"] != 1 || outcomes["already_resolved"] != 1 || len(delivered) != 1 {
		t.Fatal(outcomes, len(delivered))
	}
	q, err := svc.Get(t.Context(), item.Question.ID)
	if err != nil || q.Answer != (<-delivered).Answer || q.SessionID != "worker" {
		t.Fatal(q, err)
	}
	if q.Answer == "Agent answer" {
		if q.AnswerSource != "mcp" || q.AnswerSessionID != "director" {
			t.Fatal(q)
		}
	} else if q.AnswerSource != "inbox" || q.AnswerSessionID != "" {
		t.Fatal(q)
	}
}

func TestTaskCompletionSnapshotHTTP(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "snapshot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	svc := inbox.New(db, func(string) inbox.Session { return inbox.Session{Global: true, Live: true} })
	defer svc.Close()
	created, err := svc.Complete(context.Background(), inbox.Identity{SessionID: "scratch"}, inbox.Create{Key: "done", Abstract: "Done", Summary: "Done", Context: "Verified"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	InboxRoutes(mux, svc, "token")
	for _, tc := range []struct {
		task          string
		status, count int
	}{
		{"0", 200, 1}, {"1", 200, 0}, {"-1", 400, 0}, {"invalid", 400, 0},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/inbox/tasks/"+tc.task+"/completions", nil))
		if w.Code != tc.status {
			t.Fatalf("task %s: %d %s", tc.task, w.Code, w.Body.String())
		}
		if tc.status != 200 {
			continue
		}
		var items []inbox.Question
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != tc.count {
			t.Fatalf("task %s: %+v", tc.task, items)
		}
		if tc.count == 1 && (items[0].ID != created.Question.ID || items[0].Revision != created.Question.Revision) {
			t.Fatalf("wrong snapshot: %+v", items)
		}
	}
	// Reading a snapshot alone must not archive its messages.
	q, err := svc.Get(context.Background(), created.Question.ID)
	if err != nil || q.Status != "pending" {
		t.Fatalf("read changed message: %+v, %v", q, err)
	}
}
