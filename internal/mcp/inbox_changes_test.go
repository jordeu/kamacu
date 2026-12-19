package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kamacu/internal/api"
	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

func inboxServer(t *testing.T, b *bridge) (*inbox.Service, *mcp.Server) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	box := inbox.New(db, func(id string) inbox.Session {
		return inbox.Session{Live: id == "director" || id == "worker", Global: true}
	})
	t.Cleanup(box.Close)
	mux := http.NewServeMux()
	api.InboxRoutes(mux, box, "test-secret")
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	b.base, b.client, b.token = api.URL, api.Client(), "test-secret"
	return box, newServer("test", b)
}

func observeQuestion(t *testing.T, box *inbox.Service, sessionID, summary string) inbox.Question {
	t.Helper()
	out, err := box.Observe(t.Context(), inbox.Identity{SessionID: sessionID}, inbox.Create{
		Key: "observed", Summary: summary, Abstract: summary, Context: "Decision context", Question: "Proceed?",
	}, "question", "text", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out.Question
}

func TestMCPInboxWaitAndAnswer(t *testing.T) {
	box, srv := inboxServer(t, &bridge{sessionID: "director"})
	app := &testApp{client: connectTools(t, srv, nil)}
	own := observeQuestion(t, box, "director", "Own question")
	ownAnswer := fields{"question_id": own.ID, "revision": own.Revision, "answer": "Yes"}
	app.fail(t, "answer_inbox_message", ownAnswer, "cannot answer its own")
	app.fail(t, "resolve_feedback", ownAnswer, "cannot answer its own")
	if q, err := box.Get(t.Context(), own.ID); err != nil || q.Status != "pending" {
		t.Fatal(q, err)
	}
	start := time.Now()
	timeout := app.call(t, "wait_for_inbox_change", fields{"duration_seconds": 1})
	if timeout["changed"] != false || len(timeout["items"].([]any)) != 0 || time.Since(start) < time.Second {
		t.Fatal(timeout)
	}
	q := observeQuestion(t, box, "worker", "First")
	got := app.call(t, "wait_for_inbox_change", fields{"since": timeout["next_cursor"], "duration_seconds": 1})
	items := got["items"].([]any)
	if got["changed"] != true || len(items) != 1 || items[0].(fields)["id"] != q.ID || items[0].(fields)["context"] != nil {
		t.Fatal(got)
	}
	answer := fields{"question_id": q.ID, "revision": q.Revision, "answer": "Wait for CI"}
	updated := observeQuestion(t, box, "worker", "Updated")
	if out := app.call(t, "answer_inbox_message", answer); out["outcome"] != "stale_revision" {
		t.Fatal(out)
	}
	next := app.call(t, "wait_for_inbox_change", fields{"since": got["next_cursor"], "duration_seconds": 1})
	if next["changed"] != true || next["items"].([]any)[0].(fields)["revision"] != json.Number("2") {
		t.Fatal(next)
	}
	answer["revision"] = updated.Revision
	if out := app.call(t, "answer_inbox_message", answer); out["outcome"] != "accepted" {
		t.Fatal(out)
	}
	saved := app.call(t, "list_inbox", fields{"view": "archived"})["items"].([]any)[0].(fields)
	if saved["answer"] != "Wait for CI" || saved["answer_source"] != "mcp" || saved["answer_session_id"] != "director" || saved["session_id"] != "worker" {
		t.Fatal(saved)
	}
}

func TestMCPInboxLegacySelfAnswer(t *testing.T) {
	box, srv := inboxServer(t, &bridge{sessionID: "director"})
	old, err := box.Create(t.Context(), inbox.Identity{SessionID: "director"}, inbox.Create{
		Key: "legacy", Summary: "Old question", Abstract: "Choice", Context: "Decision context", Question: "Proceed?",
	})
	if err != nil {
		t.Fatal(err)
	}
	box.UseTerminalMonitoring()
	app := &testApp{client: connectTools(t, srv, nil)}
	args := fields{"question_id": old.Question.ID, "revision": old.Question.Revision, "answer": "Yes"}
	for _, name := range []string{"resolve_feedback", "answer_inbox_message"} {
		app.fail(t, name, args, "cannot answer its own")
	}
	if q, err := box.Get(t.Context(), old.Question.ID); err != nil || q.Status != "pending" {
		t.Fatal(q, err)
	}
}

func TestMCPInboxWaitCancellation(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(api.Close)
	cs := connectTools(t, newServer("test", &bridge{base: api.URL, client: api.Client(), readOnly: true}), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "wait_for_inbox_change", Arguments: json.RawMessage(`{"duration_seconds":300}`)})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("wait never reached the server")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled wait left the HTTP request open")
	}
	if err := <-done; err == nil {
		t.Fatal("cancelled wait succeeded")
	}
}
