package recent

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAntigravityHistory(t *testing.T) {
	root := filepath.Join(testHome(t), ".gemini", "antigravity-cli")
	index := filepath.Join(root, "conversation_summaries.db")
	fixture(t, index, "antigravity.sql")
	db, err := sql.Open("sqlite", index)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0700); err != nil {
		t.Fatal(err)
	}
	const workspace = `["file:///tmp/checkout%20folder","file:///tmp/another"]`
	insert := func(workspaces, title string) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id,title,workspace_uris,last_modified_time)
			VALUES (?,?,?,'2026-12-21 12:39:06.353493208+00:00')`, id, title, workspaces); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "conversations", id+".db"), []byte("native"), 0600); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := insert(workspace, "Example task")
	log := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0700); err != nil {
		t.Fatal(err)
	}
	steps := `{"type":"PLANNER_RESPONSE","content":"private"}
{"type":"USER_INPUT","source":"SYSTEM","content":"<USER_REQUEST>private</USER_REQUEST>"}
{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>\nFix search\n</USER_REQUEST>\n<ADDITIONAL_METADATA>private</ADDITIONAL_METADATA>"}
{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>second turn</USER_REQUEST>"}`
	if err := os.WriteFile(log, []byte(steps), 0600); err != nil {
		t.Fatal(err)
	}
	insert(`["file://remote/tmp/check"]`, "remote")
	insert(`["https://example.org"]`, "remote")
	insert(`[]`, "no workspace")
	insert(`not json`, "broken")
	for _, change := range []string{"parent_conversation_id='parent'", "nesting_depth=1", "app_data_dir='antigravity'", "step_count=0", "last_modified_time='2024-12-01 02:00:00+00:00'"} {
		if _, err := db.Exec("UPDATE conversation_summaries SET "+change+" WHERE conversation_id=?", insert(workspace, "other")); err != nil {
			t.Fatal(err)
		}
	}
	missing := insert(workspace, "deleted")
	if err := os.Remove(filepath.Join(root, "conversations", missing+".db")); err != nil {
		t.Fatal(err)
	}
	if !AntigravityAvailable(id) || AntigravityAvailable(missing) || AntigravityAvailable("../bad") {
		t.Fatal("incorrect native file check")
	}
	result, err := Scan(t.Context(), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	if err != nil || len(result.Warnings) > 0 || len(result.Sessions) != 1 {
		t.Fatalf("history=%+v err=%v", result, err)
	}
	s := result.Sessions[0]
	if s.Engine != "antigravity" || s.ID != id || s.CWD != "/tmp/checkout folder" || s.Summary != "Example task" || s.FirstPrompt != "Fix search" ||
		s.LastActivity.Format(time.RFC3339Nano) != "2026-12-21T12:39:06.353493208Z" {
		t.Fatalf("session=%+v", s)
	}
	if u := result.Usage[s.Engine]; !u.InUse || u.Count != 1 || !u.LastUsed.Equal(s.LastActivity) {
		t.Fatal(u)
	}
	// Never follow a transcript symlink or expose unparsed turn metadata.
	for _, content := range []string{"<USER_REQUEST>unfinished", "private"} {
		step, _ := json.Marshal(map[string]string{"type": "USER_INPUT", "source": "USER_EXPLICIT", "content": content})
		if err := os.WriteFile(log, step, 0600); err != nil {
			t.Fatal(err)
		}
		if got := antigravityPrompt(root, id); got != "" {
			t.Fatal(got)
		}
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(index, log); err != nil {
		t.Fatal(err)
	}
	if got, err := Scan(t.Context(), time.Time{}, map[Key]bool{s.Key: true}); err != nil || len(got.Sessions) != 1 || got.Sessions[0].FirstPrompt != "" || got.Sessions[0].Summary != "Example task" {
		t.Fatal(got, err)
	}
}
