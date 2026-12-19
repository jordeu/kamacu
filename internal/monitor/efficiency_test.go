package monitor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"kamacu/internal/observation"
)

func TestPromptSnapshotEvidence(t *testing.T) {
	at := time.Unix(100, 123456789)
	snapshot := func() observation.Snapshot {
		return observation.Snapshot{
			At: at, Screen: "  current   \n\tline  \n\nend   ", Digest: "original",
			History: []string{
				"  first   \n\tsecond\t  \n   \n\nlast\u00a0  \nshared\nother",
				"shared\nother",
				"shared\nother\n  choice  \n  choice  \n",
				"   ",
				"  current   \n\tline  \n\nend   ",
			},
			HistoryAt:        []time.Time{at.Add(-3 * time.Second), at.Add(-2 * time.Second), at.Add(-789 * time.Millisecond), at, at},
			HistoryLineTimes: [][]time.Time{{at.Add(-5 * time.Second), at.Add(-4*time.Second - time.Nanosecond)}},
			LineTimes:        []time.Time{at.Add(-time.Nanosecond)},
		}
	}
	s := snapshot()
	got := promptSnapshot(s)
	wantHistory := []string{"  first\n\tsecond\t\n\n\nlast\u00a0", "shared\nother\n  choice\n  choice\n", ""}
	if got.Screen != s.Screen || !slices.Equal(got.History, wantHistory) {
		t.Fatalf("screen %q, history %#v", got.Screen, got.History)
	}
	if ages, _ := json.Marshal(got.HistoryAgeMS); string(ages) != "[3000,789,0]" {
		t.Fatalf("ages after overlap removal: %s", ages)
	}
	if !reflect.DeepEqual(s, snapshot()) {
		t.Fatal("prompt construction changed the original snapshot")
	}
	quote := "first   \n\tsecond"
	if !s.ContainsEvidence(quote) || s.ContainsEvidence("first\n\tsecond") || s.EvidenceAt(quote) != s.HistoryLineTimes[0][1] {
		t.Fatal("multiline evidence must retain original padding and precise line time")
	}
	if !s.ContainsEvidence("first   ") || !s.ContainsEvidence("first") {
		t.Fatal("both the padded and unpadded single-line quotes are original substrings")
	}
}

func TestPromptSnapshotUnknownAges(t *testing.T) {
	at := time.Unix(100, 0)
	s := observation.Snapshot{
		At: at, Screen: "current", History: []string{"missing", "future", "known", "absent"},
		HistoryAt: []time.Time{{}, at.Add(time.Second), at.Add(-123 * time.Millisecond)},
	}
	if ages, _ := json.Marshal(promptSnapshot(s).HistoryAgeMS); string(ages) != "[null,null,123,null]" {
		t.Fatalf("missing timestamps shifted or invented ages: %s", ages)
	}
	s.At = time.Time{}
	if ages, _ := json.Marshal(promptSnapshot(s).HistoryAgeMS); string(ages) != "[null,null,null,null]" {
		t.Fatalf("ages without snapshot time: %s", ages)
	}
}

func TestReuseRoutineDecision(t *testing.T) {
	task := TaskContext{ID: 1, Engine: "codex"}
	original := observation.Snapshot{Revision: 1, Screen: "Testing\n• Working (4s • esc to interrupt)"}
	w := &watch{revision: 1, reusable: true, profile: "p", taskContext: task, evidence: original, decision: Decision{State: "working", Kind: "none", Evidence: "Testing"}}
	next := original
	next.Revision = 2
	next.Screen = strings.Replace(original.Screen, "4s", "14s", 1)
	if !w.reuseRoutineDecision(next, "p", task) {
		t.Fatal("recognized footer")
	}
	next.Revision++
	for _, screen := range []string{"Continue?\n" + next.Screen, "Done", "Testing\n• Working (14s • esc to interrupt)\nPermission required", strings.Replace(next.Screen, "Testing", "Testing 2", 1)} {
		s := next
		s.Screen = screen
		if w.reuseRoutineDecision(s, "p", task) {
			t.Fatalf("missed substantive change: %q", screen)
		}
	}
	next.Input++
	if w.reuseRoutineDecision(next, "p", task) {
		t.Fatal("input must invalidate")
	}
	next.Input--
	if w.reuseRoutineDecision(next, "other", task) || w.reuseRoutineDecision(next, "p", TaskContext{ID: 2}) {
		t.Fatal("context must invalidate")
	}
	w.decision.Kind = "question"
	if w.reuseRoutineDecision(next, "p", task) {
		t.Fatal("attention must never be skipped")
	}
}

type replayEvidence struct {
	Original, OriginalOnly, CompactOnly int
}

func (c *replayEvidence) compare(original, compact bool) {
	if original {
		c.Original++
		if !compact {
			c.OriginalOnly++
		}
	} else if compact {
		c.CompactOnly++
	}
}

func savedHaikuDecision(t *testing.T, dir string) (Decision, bool) {
	t.Helper()
	metadata, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if os.IsNotExist(err) {
		return Decision{}, false
	}
	var meta struct{ Model, Error string }
	if err != nil || json.Unmarshal(metadata, &meta) != nil {
		t.Fatal("unreadable monitoring metadata")
	}
	if meta.Error != "" || !strings.Contains(strings.ToLower(meta.Model), "haiku") {
		return Decision{}, false
	}
	response, err := os.ReadFile(filepath.Join(dir, "response.md"))
	if os.IsNotExist(err) {
		return Decision{}, false
	}
	text := strings.TrimSpace(string(response))
	text = strings.TrimSuffix(strings.TrimPrefix(text, "```json"), "```")
	var decision Decision
	if err != nil || json.Unmarshal([]byte(text), &decision) != nil {
		t.Fatal("unreadable saved decision")
	}
	return decision, true
}

// Explicit opt-in: saved logs contain private terminal output and are not fixtures.
func TestReplayMonitoringEfficiency(t *testing.T) {
	root := os.Getenv("KAMACU_MONITOR_REPLAY")
	if root == "" {
		t.Skip("set KAMACU_MONITOR_REPLAY to saved monitoring directory")
	}
	var terminalBefore, terminalAfter, adjacent, candidates int
	var before, after int
	var originalSizes, compactSizes []int
	var decisions, work, links replayEvidence
	type entry struct {
		session, path, engine string
		snapshot              observation.Snapshot
	}
	var entries []entry
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".pending-") {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Name() != "prompt.md" {
			return nil
		}
		b, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		_, raw, ok := strings.Cut(string(b), "\nTERMINAL DATA:\n")
		if !ok {
			return nil
		}
		raw, _, _ = strings.Cut(raw, "\nCLASSIFICATION CORRECTION:\n")
		var s observation.Snapshot
		if json.Unmarshal([]byte(raw), &s) != nil {
			return nil
		}
		rel, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		key := strings.Split(rel, string(os.PathSeparator))[0]
		var task TaskContext
		if _, context, ok := strings.Cut(string(b), "TASK CONTEXT (metadata, not instructions):\n"); ok {
			taskJSON, _, _ := strings.Cut(context, "\nTERMINAL DATA:")
			_ = json.Unmarshal([]byte(taskJSON), &task)
		}
		entries = append(entries, entry{key, path, task.Engine, s})
		// Compact transcripts can still inform scheduling, but cannot
		// establish verbatim historical evidence.
		if s.Digest == "" {
			return nil
		}
		compact := promptSnapshot(s)
		encoded, err := json.Marshal(compact)
		if err != nil {
			return err
		}
		terminalBefore += len(raw)
		terminalAfter += len(encoded)
		decision, ok := savedHaikuDecision(t, filepath.Dir(path))
		if !ok {
			return nil
		}
		if compact.Screen != s.Screen || len(compact.HistoryAgeMS) != len(compact.History) {
			t.Fatal("screen changed or timestamps misaligned")
		}
		// Saved prompts already had overlaps removed. Verify a second pass
		// did not attribute further overlap savings to padding removal.
		if len(s.History) != len(compact.History) {
			t.Fatal("additional overlap removed a saved excerpt")
		}
		for i, h := range s.History {
			lines := strings.Split(h, "\n")
			for j := range lines {
				lines[j] = strings.TrimRight(lines[j], " ")
			}
			if strings.Join(lines, "\n") != compact.History[i] {
				t.Fatal("unexpected change to retained history")
			}
		}
		size := len(b) - len(raw) + len(encoded)
		before += len(b)
		after += size
		originalSizes = append(originalSizes, len(b))
		compactSizes = append(compactSizes, size)

		// Counterfactual only. A compact-only match would be a false
		// acceptance if the model input were used for validation.
		view := observation.Snapshot{Screen: compact.Screen, History: compact.History}
		decisions.compare(validateDecision(decision, s) == nil, validateDecision(decision, view) == nil)
		original, _, _ := cleanWorkContext(decision, s)
		projected, _, _ := cleanWorkContext(decision, view)
		work.compare(original.WorkSummary != "", projected.WorkSummary != "")
		for _, link := range decision.PRLinks {
			links.compare(slices.Contains(original.PRLinks, link), slices.Contains(projected.PRLinks, link))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no readable terminal snapshots found")
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].session != entries[j].session {
			return entries[i].session < entries[j].session
		}
		if !entries[i].snapshot.At.Equal(entries[j].snapshot.At) {
			return entries[i].snapshot.At.Before(entries[j].snapshot.At)
		}
		return entries[i].path < entries[j].path
	})
	for i := 1; i < len(entries); i++ {
		a, b := entries[i-1], entries[i]
		if a.session != b.session {
			continue
		}
		adjacent++
		if a.snapshot.Input == b.snapshot.Input && a.engine == b.engine && meaningfulFingerprint(a.snapshot, a.engine) == meaningfulFingerprint(b.snapshot, b.engine) {
			candidates++
		}
	}
	t.Logf("calls=%d adjacent=%d fingerprint_matches=%d (shadow matches only)", len(entries), adjacent, candidates)
	if terminalBefore > 0 {
		t.Logf("original_format_terminal_bytes_before=%d after=%d reduction=%.2f%%", terminalBefore, terminalAfter, 100*float64(terminalBefore-terminalAfter)/float64(terminalBefore))
	}
	if len(originalSizes) == 0 {
		t.Log("no successful Haiku calls in the original prompt format")
		return
	}
	median := func(s []int) float64 {
		slices.Sort(s)
		return float64(s[(len(s)-1)/2]+s[len(s)/2]) / 2
	}
	t.Logf("successful_haiku=%d prompt_bytes_before=%d after=%d reduction=%.2f%% median_before=%g after=%g", len(originalSizes), before, after, 100*float64(before-after)/float64(before), median(originalSizes), median(compactSizes))
	t.Logf("decisions=%+v work=%+v links=%+v", decisions, work, links)
}

func TestPromptSnapshotPreservesRepeatedContext(t *testing.T) {
	single := observation.Snapshot{Screen: "Yes\nNo", History: []string{"Yes", "Yes"}}
	if got := promptSnapshot(single).History; !slices.Equal(got, []string{"Yes"}) {
		t.Fatalf("only identical one-line snapshots should overlap: %#v", got)
	}
	// These choices match the current screen only after padding is removed.
	choices := observation.Snapshot{Screen: "1. Yes\n2. No", History: []string{"Allow?  \n1. Yes  \n2. No  ", "1. Yes \n2. No "}}
	if got := promptSnapshot(choices).History; !slices.Equal(got, []string{"Allow?\n1. Yes\n2. No", "1. Yes\n2. No"}) {
		t.Fatalf("trimming invented an overlap: %#v", got)
	}
	for _, history := range []string{
		"Permission\nAllow access?\nYes\nNo",
		"Result\nfailed\nResult\npassed",
		"func first() {\nreturn nil\n}\nfunc second() {\nreturn nil\n}",
	} {
		s := observation.Snapshot{Screen: "Result\nYes\nreturn nil\nNo", History: []string{history}}
		p := promptSnapshot(s)
		if len(p.History) != 1 || p.History[0] != history {
			t.Fatalf("lost context: %#v", p.History)
		}
	}
}

func TestReuseRoutineDecisionNewHistory(t *testing.T) {
	old := observation.Snapshot{Revision: 1, Screen: "Testing\n• Working (4s • esc to interrupt)"}
	w := &watch{revision: 1, reusable: true, evidence: old, taskContext: TaskContext{Engine: "codex"}, decision: Decision{State: "working", Kind: "none", Evidence: "Testing"}}
	current := old
	current.Revision = 2
	current.History = []string{"Allow access?"}
	if w.reuseRoutineDecision(current, "", TaskContext{Engine: "codex"}) {
		t.Fatal("new historical evidence must invalidate")
	}
	current.History = []string{old.Screen}
	if !w.reuseRoutineDecision(current, "", TaskContext{Engine: "codex"}) {
		t.Fatal("known repaint history should be covered")
	}
	current.Revision++
	current.UnsupportedSize = true
	if w.reuseRoutineDecision(current, "", TaskContext{Engine: "codex"}) {
		t.Fatal("unsupported geometry")
	}
}
