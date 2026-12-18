package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/session"
)

func TestDiffFeedback(t *testing.T) {
	srv, _, mgr := newDiffServer(t)
	taskID, wt := provisionTaskWithWorktree(t, srv, gitRepoWithCommit(t))
	url := fmt.Sprintf("%s/api/tasks/%d/diff", srv.URL, taskID)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(wt, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "hello\nworld\n")
	write("hidden.yml", "cache: true\n")
	status, d := doJSON(t, "GET", url, nil)
	if status != 200 || d["feedback"] != nil {
		t.Fatal(status, d)
	}

	// A local PTY captures the actual paste/submit, with no external agent.
	dir := t.TempDir()
	s, err := mgr.Spawn(session.SpawnOpts{
		TaskID: taskID, Kind: session.KindAgent, AgentEngine: "custom", Cwd: dir,
		AgentArgs: []string{"sh", "-c", "stty -echo; printf '❯ '; exec cat > received"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(4 * time.Second)
	for !strings.Contains(s.Observation().Screen, "❯") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(s.Observation().Screen, "❯") {
		t.Fatal("no agent prompt")
	}
	state := func(name string) {
		s.SetMonitorStatus(session.MonitorStatus{State: name, ObservedAt: time.Now()})
	}
	version := d["files"].([]any)[0].(map[string]any)["reviewHash"].(string)
	note := diffNote{Path: "file.txt", Version: version, Side: "new", Start: 2, End: 2, Quote: "world", Intent: "question", Text: "Keep this?"}
	message := "Review file.txt, new line 2\n> world\nKeep this?"
	req := map[string]any{"base": d["base"], "mergeBase": d["mergeBase"], "message": message, "notes": []diffNote{note}, "sessionId": s.Info().ID}
	reject := func(want int) {
		t.Helper()
		if code, b := doJSON(t, "POST", url+"/feedback", req); code != want || s.Observation().Input != 0 {
			t.Fatalf("want %d without input, got %d %v (inputs %d)", want, code, b, s.Observation().Input)
		}
	}
	state("working")
	reject(409)
	state("waiting")
	reject(409)
	state("idle")
	if code, b := doJSON(t, "POST", fmt.Sprintf("%s/api/tasks/%d/diff/feedback", srv.URL, taskID+1), req); code != 409 || s.Observation().Input != 0 {
		t.Fatal("sent to another task", code, b)
	}
	req["sessionId"] = "missing"
	reject(409)
	req["sessionId"] = s.Info().ID
	req["message"] = "unsafe\x1b[201~"
	reject(400)
	req["message"] = message
	invalid := note
	invalid.Start = -1
	req["notes"] = []diffNote{invalid}
	reject(400)
	invalid = note
	invalid.Path = "hidden.yml"
	invalid.Version = d["files"].([]any)[1].(map[string]any)["reviewHash"].(string)
	invalid.Side = "old" // No such side for a newly added file.
	req["notes"] = []diffNote{note, invalid}
	reject(409)
	req["notes"] = []diffNote{note}
	req["mergeBase"] = "outdated"
	reject(409)
	req["mergeBase"] = d["mergeBase"]
	write("file.txt", "hello\n") // Left the patch.
	reject(409)
	write("file.txt", "hello\nelsewhere\n")
	reject(409)
	if code, b := doJSON(t, "GET", url+"/content?path=file.txt&version="+version, nil); code != 409 {
		t.Fatal(code, b)
	}
	if _, b := doJSON(t, "GET", url, nil); b["feedback"] != nil {
		t.Fatal("rejected sends created a checkpoint")
	}

	write("file.txt", "hello\nworld\n")
	code, b := doJSON(t, "POST", url+"/feedback", req)
	if code != 200 || b["warning"] != nil || s.Observation().Input != 1 {
		t.Fatalf("send: %d %#v, input %d", code, b, s.Observation().Input)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(dir, "received"))
		if string(data) == "\x1b[200~"+message+"\x1b[201~\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal got %q", data)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The saved comparison includes even an unannotated, filtered-out file.
	write("file.txt", "hello\ncorrected\n")
	if err := os.Remove(filepath.Join(wt, "hidden.yml")); err != nil {
		t.Fatal(err)
	}
	write("new.go", "package something\n")
	_, current := doJSON(t, "GET", url, nil)
	saved := current["feedback"].(map[string]any)
	hashes := saved["files"].(map[string]any)
	if len(hashes) != 2 || hashes["hidden.yml"] == nil || hashes["file.txt"] != version || saved["sessionId"] != s.Info().ID ||
		saved["mergeBase"] != d["mergeBase"] || saved["notes"].([]any)[0].(map[string]any)["quote"] != "world" {
		t.Fatal(saved)
	}
	if current["files"].([]any)[0].(map[string]any)["reviewHash"] == version {
		t.Fatal("changed file did not get a new version")
	}
}
