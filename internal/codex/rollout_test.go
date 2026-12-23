package codex

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fixtureID = "01a2a1a2-ace7-7a01-90f9-981abf3e7ba6"
const otherID = "01a2a1a2-ace7-7a01-90f9-981abf3e7ba7"

func testRollout(t *testing.T) (Target, string, []string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	start := time.Date(2026, 12, 23, 6, 42, 2, 0, time.UTC)
	dir := filepath.Join(home, "sessions", start.Local().Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return Target{Started: start, CWD: "/work/example"}, filepath.Join(dir, "rollout-2026-12-23T07-42-02-"+fixtureID+".jsonl"), strings.Split(string(queuedFixture), "\n")
}

func writeRollout(t *testing.T, path string, records ...string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(records, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate active modification after the fixture's launch time regardless
	// of the test host's wall clock.
	stamp := time.Date(2026, 12, 24, 1, 1, 0, 0, time.UTC)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func TestRolloutIncremental(t *testing.T) {
	target, path, lines := testRollout(t)
	var r Rollout
	poll := func(want int, changed bool, skips ...Skip) {
		t.Helper()
		if err := r.Poll(t.Context(), target, false, skips); err != nil {
			t.Fatal(err)
		}
		if len(r.Pending) != want || r.Changed != changed {
			t.Fatalf("got %d pending, changed=%v offset=%d, want %d/%v", len(r.Pending), r.Changed, r.offset, want, changed)
		}
		r.Synced()
	}
	poll(0, false)
	writeRollout(t, path, lines[:2]...)
	poll(0, true)
	initial := r.offset
	appendData := func(data string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = f.WriteString(data); err != nil {
			t.Fatal(err)
		}
	}
	appendData(lines[2][:100])
	poll(0, false)
	if r.offset != initial {
		t.Fatal("consumed an incomplete line")
	}
	appendData(lines[2][100:] + "\n" + lines[3] + "\n" + lines[4] + "\n")
	poll(2, true)
	poll(2, false)
	appendData(strings.Repeat("X", maxRecord+63) + "\nmalformed\n" + lines[5] + "\n" + lines[6] + "\n")
	poll(1, true)
	skip := Skip{At: target.Started.Add(10 * time.Second), Count: 1}
	poll(0, true, skip)
	poll(0, false, skip)
	appendData(strings.ReplaceAll(lines[2], "call_ask", "call_next") + "\n")
	poll(2, true, skip)
	appendData(lines[7] + "\n")
	poll(0, true)
	// Truncation and replacement must not leave the reader at an old offset
	// or allow a different identity to claim the original file.
	writeRollout(t, path, lines[:3]...)
	poll(2, true)
	writeRollout(t, path+".new", strings.ReplaceAll(lines[0], fixtureID, otherID), lines[7])
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	poll(2, false)
	writeRollout(t, path, lines...)
	poll(0, true)
}

func TestRolloutDiscovery(t *testing.T) {
	target, path, lines := testRollout(t)
	otherPath := strings.ReplaceAll(path, fixtureID, otherID)
	check := func(target Target, shared bool, want int) {
		t.Helper()
		var r Rollout
		if err := r.Poll(t.Context(), target, shared, nil); err != nil || len(r.Pending) != want {
			t.Fatalf("target=%+v shared=%v got %d, want %d: %v", target, shared, len(r.Pending), want, err)
		}
	}
	for _, badHeader := range []string{
		"garbage", strings.Replace(lines[0], fixtureID, otherID, -1),
		strings.Replace(lines[0], target.CWD, "/other", 1),
		strings.Replace(lines[0], `"cli"`, `"exec"`, 1),
		strings.Replace(lines[0], `"cli"`, `{"subagent":{"thread_spawn":{}}}`, 1),
		strings.Replace(lines[0], "06:42:02.601", "06:41:59.601", 1),
	} {
		writeRollout(t, path, badHeader, lines[2])
		check(target, false, 0)
	}
	writeRollout(t, path, lines[:5]...)
	check(target, false, 2)
	check(target, true, 0)
	writeRollout(t, otherPath, strings.ReplaceAll(lines[0], fixtureID, otherID), lines[2])
	check(target, false, 0)
	// The PTY's own open rollout disambiguates two CLI launches sharing a
	// directory even on a --last resume with no explicit ID.
	if runtime.GOOS == "linux" {
		read, err := os.Open(otherPath)
		if err != nil {
			t.Fatal(err)
		}
		defer read.Close()
		target.PID = os.Getpid()
		check(target, true, 0)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		check(target, true, 2)
		file.Close()
		target.PID = 0
	}
	target.ID = fixtureID
	check(target, true, 2)
	target.ID = "../" + fixtureID
	check(target, false, 0)
}

func TestResumeSkipsEarlierQuestions(t *testing.T) {
	target, path, lines := testRollout(t)
	writeRollout(t, path, lines[:5]...)
	target.Started = target.Started.Add(time.Second)
	target.ID = fixtureID
	var r Rollout
	if err := r.Poll(t.Context(), target, false, nil); err != nil || len(r.Pending) > 0 {
		t.Fatal("picked up stale requests on resume", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	call := bytes.ReplaceAll([]byte(lines[2]+"\n"), []byte("06:42:02."), []byte("06:42:03."))
	if _, err := file.Write(call); err != nil {
		t.Fatal(err)
	}
	if err := r.Poll(t.Context(), target, false, nil); err != nil || len(r.Pending) != 2 {
		t.Fatal("missed request on resume", err)
	}
}

func TestRolloutReplayInterleavesWorkerSkips(t *testing.T) {
	target, path, lines := testRollout(t)
	var r Rollout
	// The user skipped the second question, then answered the first while
	// the server was disconnected. Another call now has the same size.
	skip := Skip{At: target.Started.Add(time.Second), Index: 1, Count: 2}
	writeRollout(t, path, lines[:7]...)
	if err := r.Poll(t.Context(), target, false, []Skip{skip}); err != nil || len(r.Pending) != 0 || !r.Answered["codex:call_ask:0"] {
		t.Fatal(err, r.Queue)
	}
	next := strings.NewReplacer("06:42:02.", "06:42:08.", "call_ask", "call_next").Replace(lines[2])
	writeRollout(t, path, append(lines[:7], next)...)
	var recovered Rollout
	if err := recovered.Poll(t.Context(), target, false, []Skip{skip}); err != nil || len(recovered.Pending) != 2 || recovered.Pending[1].call != "call_next" {
		t.Fatal(err, recovered.Queue)
	}
}
