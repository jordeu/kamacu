package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/notifications"
	"kamacu/internal/store"
)

func TestNotificationSourceRoutesAndDurableAnswer(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	box := inbox.New(db, func(string) inbox.Session { return inbox.Session{} })
	defer box.Close()
	svc := notifications.New(db, box, nil, nil)
	mux := http.NewServeMux()
	NotificationRoutes(mux, svc)
	delivered := 0
	inboxRoutes(mux, box, "token", func(inbox.Question) error { delivered++; return nil })
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/api/notifications/sources", `{"provider":"github","name":"GitHub","config":{}}`)
	if w.Code != 201 {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	var source notifications.Source
	if err = json.Unmarshal(w.Body.Bytes(), &source); err != nil {
		t.Fatal(err)
	}
	if w = call("POST", "/api/notifications/sources", `{"provider":"github","name":"Duplicate","config":{}}`); w.Code != 400 {
		t.Fatal("duplicate source accepted")
	}
	if w = call("POST", "/api/notifications/sources", `{"provider":"unknown","name":"Other"}`); w.Code != 400 {
		t.Fatal("unknown provider accepted")
	}
	result, err := db.Exec(`INSERT INTO notification_events(source_id,external_id,version,payload,created_at) VALUES(?,'thread','v1','{}',0)`, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	eventID, _ := result.LastInsertId()
	q, err := box.PublishNotification(context.Background(), eventID, "GitHub", "https://github.com/acme/repo/pull/7", inbox.Create{Abstract: "Review requested", Summary: "Review requested", Context: "A new pull request needs review.", Question: "Start review?"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w = call("POST", "/api/inbox/"+q.ID+"/answer", `{"revision":1,"answer":"Start review"}`)
		if w.Code != 200 {
			t.Fatalf("answer: %d %s", w.Code, w.Body.String())
		}
	}
	if delivered != 0 {
		t.Fatal("notification answer delivered to terminal")
	}
	var runs int
	db.QueryRow(`SELECT count(*) FROM notification_runs`).Scan(&runs)
	if runs != 1 {
		t.Fatalf("runs: %d", runs)
	}
	if w = call("PATCH", "/api/notifications/sources/"+source.ID, `{"enabled":false}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = call("GET", "/api/notifications/sources", ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = call("DELETE", "/api/notifications/sources/"+source.ID, ""); w.Code != 204 {
		t.Fatal(w.Body.String())
	}
	if w = call("POST", "/api/notifications/sources", `{"provider":"github","name":"Reconnected","config":{}}`); w.Code != 201 {
		t.Fatalf("reconnect: %s", w.Body.String())
	}
	if _, err = box.Get(context.Background(), q.ID); err != nil {
		t.Fatal("disconnect lost history", err)
	}
}

func TestRawNotificationRoutesAndManualProcessingRequest(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	box := inbox.New(db, func(string) inbox.Session { return inbox.Session{} })
	defer box.Close()
	service := notifications.New(db, box, nil, nil)
	mux := http.NewServeMux()
	NotificationRoutes(mux, service)
	source, err := service.AddSource(context.Background(), "github", "GitHub", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"external_id":"raw-thread","version":"v1","title":"Raw notification","repository":"acme/repo","url":"https://github.com/acme/repo/pull/7"}`
	result, err := db.Exec(`INSERT INTO notification_events(source_id,external_id,version,payload,created_at) VALUES(?,'raw-thread','v1',?,0)`, source.ID, payload)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := result.LastInsertId()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := call("GET", "/api/notifications", "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var page notifications.RawPage
	if err = json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0].Event.Title != "Raw notification" {
		t.Fatalf("raw page: %+v %v", page, err)
	}
	path := fmt.Sprintf("/api/notifications/%d", id)
	for _, status := range []string{"archived", "pending"} {
		w = call("PATCH", path, fmt.Sprintf(`{"status":%q}`, status))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if w = call("GET", "/api/notifications?status=bad", ""); w.Code != 400 {
		t.Fatal("accepted invalid raw view")
	}
	if w = call("GET", "/api/notifications?offset=-1", ""); w.Code != 400 {
		t.Fatal("accepted invalid offset")
	}
	if w = call("PATCH", path, `{"status":"processed"}`); w.Code != 400 {
		t.Fatal("accepted third raw state")
	}
	if _, err = db.Exec(`INSERT INTO projects(name,repo_path,github_repo,notifications_muted) VALUES('Repo','/repo','acme/repo',1)`); err != nil {
		t.Fatal(err)
	}
	if w = call("PATCH", path, `{"status":"pending"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unmute") {
		t.Fatalf("requeued while muted: %d %s", w.Code, w.Body.String())
	}
	if _, err = db.Exec(`UPDATE projects SET notifications_muted=0`); err != nil {
		t.Fatal(err)
	}
	if w = call("PATCH", path, `{"status":"pending"}`); w.Code != http.StatusOK {
		t.Fatalf("replay after unmute: %d %s", w.Code, w.Body.String())
	}
	if _, err = db.Exec(`INSERT INTO monitor_profiles(id,name,backend,model,endpoint) VALUES(88,'Notifications','openai_compatible','test','http://localhost'); UPDATE notification_settings SET profile_id=88 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	w = call("POST", "/api/notifications/process", "")
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	var first notifications.Processing
	json.Unmarshal(w.Body.Bytes(), &first)
	w = call("POST", "/api/notifications/process", "")
	var second notifications.Processing
	json.Unmarshal(w.Body.Bytes(), &second)
	if w.Code != 202 || first.ID != second.ID || first.NotificationCount != 1 {
		t.Fatal("duplicate manual request")
	}
	if w = call("PATCH", path, `{"status":"archived"}`); w.Code != 409 {
		t.Fatal("changed active processing snapshot")
	}
	w = call("GET", "/api/notifications/status", "")
	var status notifications.Status
	json.Unmarshal(w.Body.Bytes(), &status)
	if w.Code != 200 || status.PendingCount != 1 || status.Processing.Status != "queued" {
		t.Fatalf("status: %+v", status)
	}
	// Enqueuing and browsing never need a configured model or create inbox cards.
	cards, err := box.ListWithOrder(context.Background(), nil, false, 0, true)
	if err != nil || len(cards.Items) != 0 {
		t.Fatal("manual request performed inference synchronously")
	}

	if _, err := db.Exec(`INSERT INTO notification_batches(id,parent_batch_id,status,created_at,updated_at,action_count)
		VALUES('chunk',?,'completed',0,0,1)`, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO notification_batch_events(batch_id,event_id,revision)
		SELECT 'chunk',event_id,revision FROM notification_batch_events WHERE batch_id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	w = call("GET", "/api/notifications/batches/"+first.ID, "")
	var details struct {
		Chunks []notifications.Processing `json:"chunks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &details); w.Code != 200 || err != nil || len(details.Chunks) != 1 {
		t.Fatalf("batch details did not include its children: %d %s", w.Code, w.Body.String())
	}
	chunk := details.Chunks[0]
	if chunk.ID != "chunk" || chunk.Status != "completed" || chunk.NotificationCount != 1 || chunk.ActionCount != 1 {
		t.Fatalf("incorrect chunk summary: %+v", chunk)
	}
	w = call("GET", "/api/notifications/batches/chunk?input=1", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"chunks":[]`) {
		t.Fatalf("a child must have independently accessible diagnostics: %d %s", w.Code, w.Body.String())
	}
}

func TestNotificationBatchDetailsExpandOnlyRequestedInput(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "snapshots.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	const parent = `{"tasks":[{"id":42,"description":"original"}],"subjects":[]}`
	const chunk = `{"tasks":[{"id":42,"description":"original"},{"id":7}]}`
	if _, err := db.Exec(`INSERT INTO notification_batches(id,parent_batch_id,status,created_at,updated_at,processor_snapshot)
		VALUES('p',NULL,'failed',1,1,?),('c','p','completed',1,1,?)`, parent, chunk); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NotificationRoutes(mux, notifications.New(db, nil, nil, nil))
	check := func(path string, code int, input string, chunks int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/notifications/batches/"+path, nil))
		if w.Code != code {
			t.Fatalf("%s: got %d, want %d: %s", path, w.Code, code, w.Body)
		}
		if code == 200 {
			var body struct {
				Snapshot json.RawMessage
				Chunks   []notifications.Processing
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || string(body.Snapshot) != input || len(body.Chunks) != chunks {
				t.Fatalf("%s: unexpected batch details: %s, %v", path, w.Body, err)
			}
		}
	}
	check("p?input=1", 200, parent, 1)
	cursor, err := store.PackNextNotificationSnapshot(t.Context(), db, 0)
	if err != nil {
		t.Fatal(err)
	}
	check("p", 200, "{}", 1)
	check("p?input=1", 200, parent, 1)
	check("c?input=1", 200, chunk, 0)
	if _, err := store.PackNextNotificationSnapshot(t.Context(), db, cursor); err != nil {
		t.Fatal(err)
	}
	check("c?input=1", 200, chunk, 0)
	if _, err := db.Exec(`UPDATE notification_snapshots SET checksum=zeroblob(32) WHERE batch_id='p'`); err != nil {
		t.Fatal(err)
	}
	check("p", 200, "{}", 1)
	check("p?input=0", 200, "{}", 1)
	check("p?input=1", 500, "", 0)
	check("c?input=1", 200, chunk, 0)
	check("missing?input=1", 404, "", 0)
}

func TestNotificationRepairRoutesPreviewAndStaleSelection(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "repair.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	box := inbox.New(db, func(string) inbox.Session { return inbox.Session{} })
	defer box.Close()
	svc := notifications.New(db, box, nil, nil)
	mux := http.NewServeMux()
	NotificationRoutes(mux, svc)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
		return w
	}
	source, err := svc.AddSource(context.Background(), "github", "GitHub", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"url":"https://github.com/acme/repo/pull/7","title":"Review feedback","subject_type":"PullRequest"}`
	if _, err = db.Exec(`INSERT INTO notification_events(id,source_id,external_id,version,payload,created_at,raw_status,state) VALUES(1,?,'thread','v1',?,0,'archived','ignored')`, source.ID, payload); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"subjects":[{"source":{"url":"https://github.com/acme/repo/pull/7","evidence_complete":false}}]}`
	if _, err = db.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot) VALUES('old','completed',?,?,?)`, time.Now().UnixMilli(), time.Now().UnixMilli(), snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO notification_batch_events VALUES('old',1,1)`); err != nil {
		t.Fatal(err)
	}
	w := call("GET", "/api/notifications/repair", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var items []notifications.NotificationRepair
	if err = json.Unmarshal(w.Body.Bytes(), &items); err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	body, _ := json.Marshal(map[string]any{"items": items})
	w = call("POST", "/api/notifications/repair", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", "/api/notifications/repair", string(body))
	if w.Code != 409 {
		t.Fatal("stale repair accepted", w.Code, w.Body.String())
	}
	w = call("POST", "/api/notifications/repair", `{"items":[]}`)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	var runs int
	db.QueryRow(`SELECT count(*) FROM notification_runs`).Scan(&runs)
	if runs != 0 {
		t.Fatal("repair started work")
	}
}
