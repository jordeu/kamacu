package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"kamacu/internal/api"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
)

func TestListTasksLargeBoard(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,name,repo_path) VALUES (7,'one','/one'),(8,'two','/two')`); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", maxBodyBytes/2)
	if _, err := db.Exec(`INSERT INTO tasks(id,project_id,title,description,status,position) VALUES
		(1,7,'Unrelated',?,'done',1),
		(2,7,'Old report',?,'done',2),
		(3,7,'CAFÉ & 50% failure','','todo',1),
		(4,7,'Another','café & 50% κόσμος [v1.0]','todo',1),
		(5,8,'Other project','café & 50%','in_review',1)`, long, long+" Café & 50%"); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	api.Routes(mux, db, nil, nil, tmux.Client{})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := &bridge{base: srv.URL, client: srv.Client()}
	for _, args := range []string{`{}`, `{"project_id":7}`} {
		res, err := b.listTasks(t.Context(), newCallToolRequest(json.RawMessage(args)))
		if err != nil || !res.IsError {
			t.Fatalf("expected actionable tool error for %s, got %v", args, err)
		}
		msg := res.Content[0].(*sdk.TextContent).Text
		for _, hint := range []string{"query", "status", "compact", "limit", "offset"} {
			if !strings.Contains(msg, hint) || strings.Contains(msg, "kamacu bridge") {
				t.Fatalf("unexpected guidance: %s", msg)
			}
		}
	}

	for _, tc := range []struct {
		args string
		ids  []int
	}{
		{`{"project_id":7,"compact":true}`, []int{1, 2, 3, 4}},
		{`{"project_id":7,"query":"café & 50%","compact":true}`, []int{2, 3, 4}},
		{`{"query":"café & 50%","compact":true}`, []int{2, 5, 3, 4}},
		{`{"project_id":7,"status":["todo"],"compact":true}`, []int{3, 4}},
		{`{"status":["done","todo"],"query":"café & 50%","compact":true,"offset":1,"limit":1}`, []int{3}},
		{`{"compact":true,"offset":5}`, []int{}},
		{`{"query":"ΚΌΣΜΟΣ [v1.0]","compact":true}`, []int{4}},
		{`{"query":"[v1.0]","compact":true}`, []int{4}},
		{`{"offset":2,"limit":1}`, []int{5}},
		{`{"query":"failure","limit":1}`, []int{3}},
	} {
		res, err := b.listTasks(t.Context(), newCallToolRequest(json.RawMessage(tc.args)))
		if err != nil || res.IsError {
			t.Fatalf("%s: %v, %v", tc.args, res, err)
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &rows); err != nil || rows == nil || len(rows) != len(tc.ids) {
			t.Errorf("%s: got %d rows, want %v, err=%v", tc.args, len(rows), tc.ids, err)
			continue
		}
		for i, row := range rows {
			if row["id"] != float64(tc.ids[i]) || row["project_id"] == nil || row["title"] == nil || row["status"] == nil {
				t.Fatalf("%s: unexpected task at index %d, id=%v", tc.args, i, row["id"])
			}
			if strings.Contains(tc.args, "compact") {
				if len(row) != 4 {
					t.Fatalf("%s: compact task has %d fields", tc.args, len(row))
				}
			} else if row["description"] == nil {
				t.Fatal("full task missing description")
			}
		}
	}
	if _, err := b.listTasks(t.Context(), newCallToolRequest(json.RawMessage(`{"status":[],"compact":true}`))); err == nil || !strings.Contains(err.Error(), "status") {
		t.Errorf("empty status filter should fail, got %v", err)
	}
	for _, args := range []string{`{"limit":0}`, `{"offset":-1}`, `{"project_id":7,"status":["unknown"]}`} {
		if _, err := b.listTasks(t.Context(), newCallToolRequest(json.RawMessage(args))); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
			t.Fatalf("%s: expected HTTP 400, got %v", args, err)
		}
	}
}
