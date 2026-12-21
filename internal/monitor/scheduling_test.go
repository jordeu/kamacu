package monitor

import (
	"strings"
	"testing"
	"time"

	"kamacu/internal/observation"
	"kamacu/internal/session"
)

func TestGenerationRecognitionAndNormalization(t *testing.T) {
	const agyEditor = "\n───────────────────\n> \n───────────────────\nesc to cancel   Gemini Helium · high"
	for _, tc := range []struct{ engine, before, after string }{
		{"antigravity", "⢿  Generating..." + agyEditor, "⣽  Working.." + agyEditor},
		{"codex", "• Working (4s • esc to interrupt)", "• Working (1m 4s • esc to interrupt)"},
		{"claude", "✢ Scampering… (8s · ↓ 109 tokens)", "✻ Scampering… (3m 11s · ↓ 2.9k tokens)"},
		{"claude", "✢ Hatching… (5s · thinking with medium effort)", "✶ Hatching… (27s · ↓ 2.5k tokens · thinking with medium effort)"},
	} {
		if !activeGeneration(tc.before, tc.engine) || !activeGeneration(tc.after, tc.engine) {
			t.Fatalf("unrecognized: %s", tc.before)
		}
		if session.NormalizedScreen(tc.before, tc.engine) != session.NormalizedScreen(tc.after, tc.engine) {
			t.Fatalf("cosmetic progress changed content: %s", tc.before)
		}
	}
	for _, screen := range []string{"✻ Worked for 12s · done 2:24 PM", "• Working (4s • esc to interrupt)\n" + strings.Repeat("new output\n", 9), "Quoted: ✢ Scampering… (8s · ↓ 109 tokens)", "Tests passed: 4s", "✢ Unknown layout (8s)"} {
		if activeGeneration(screen, "claude") || activeGeneration(screen, "codex") {
			t.Fatalf("false generation: %q", screen)
		}
	}
	if activeGeneration("• Working (4s • esc to interrupt)", "custom") {
		t.Fatal("custom engine incorrectly deferred")
	}
	if session.NormalizedScreen("Total 109 tokens", "codex") == session.NormalizedScreen("Total 110 tokens", "codex") {
		t.Fatal("arbitrary counters normalized")
	}
}

func TestAntigravityDialogHints(t *testing.T) {
	const trust = "Do you trust the contents of this project?\n> Yes, I trust this folder\n  No, exit\n↑/↓ Navigate · enter Confirm"
	const approval = "kamacu/get_task\n\nAllow calling this tool?\n> 1. Yes, allow tool call\n  2. No, deny tool call\n\n  ↑/↓ Navigate · tab Amend\nesc to cancel   Gemini Helium · low · ⚑ 1 needs you"
	const idle = "\n───────────────────\n> \n───────────────────\n? for shortcuts   Gemini Helium · high"
	for _, screen := range []string{trust, approval} {
		if dialogFingerprint(screen, "antigravity") == "" || activeGeneration(screen, "antigravity") {
			t.Fatalf("missed permission: %q", screen)
		}
		if dialogFingerprint(screen+idle, "antigravity") != "" || dialogFingerprint(screen, "custom") != "" {
			t.Fatalf("matched historical permission: %q", screen)
		}
	}
	if got := conversationalChoices("Continue?\n1. Yes\n2. No"+idle, "Continue?"); len(got) != 2 || got[1] != "2. No" {
		t.Fatal(got)
	}
}

func TestPiRepaintsReuseRoutineDecisionAndCheckNewEvidence(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "pi"}
	old := observation.Snapshot{Revision: 1, Screen: "Running tests\nElapsed 11m 15s  \n  \n  \n── ⠏ Working ───────────\n  \n───────────────────────\n~/worktrees/project (branch)\n45.3%/272k (auto) model • medium"}
	current := old
	current.Revision++
	current.Screen = strings.NewReplacer("11m 15s", "11m 36s", "⠏", "⠙").Replace(old.Screen)
	current.History = []string{old.Screen}
	if !activeGeneration(current.Screen, task.Engine) || meaningfulFingerprint(old, task.Engine) != meaningfulFingerprint(current, task.Engine) {
		t.Fatal("Pi timer and spinner repaint should be recognized as cosmetic")
	}

	for _, evidence := range []string{"Running tests", "Elapsed 11m 15s  ", "── ⠏ Working ───────────"} {
		d := Decision{State: "working", Kind: "none", Evidence: evidence}
		rebased, ok := rebaseRoutineDecision(d, old, current, task.Engine)
		if !ok || !strings.Contains(current.Screen, rebased.Evidence) {
			t.Fatalf("Pi repaint rejected or retained stale evidence: %+v", rebased)
		}
	}
	w := &watch{reusable: true, revision: old.Revision, profile: "p", taskContext: task, evidence: old,
		decision: Decision{State: "working", Kind: "none", Evidence: "Elapsed 11m 15s"}, lastAttempt: now.Add(-time.Minute)}
	observeScheduling(w, old, "p", task, now)
	observeScheduling(w, current, "p", task, now.Add(time.Second))
	if !w.reuseRoutineDecision(current, "p", task) {
		t.Fatal("persisted Pi decision did not cover the repaint")
	}
	if got := inferenceSchedule(w, false, current, now.Add(time.Second)); got != "" {
		t.Fatal("Pi cosmetic repaint spent another call:", got)
	}

	current.Revision++
	current.Screen = strings.Replace(current.Screen, "11m 36s", "11m 37s", 1)
	if !w.reuseRoutineDecision(current, "p", task) || w.decision.Evidence != "Elapsed 11m 37s" {
		t.Fatal("second Pi repaint did not rebase the updated evidence:", w.decision.Evidence)
	}

	current.Revision++
	current.History = append(current.History, "New output scrolled off screen")
	if w.reuseRoutineDecision(current, "p", task) {
		t.Fatal("Pi repaint hid new history")
	}
	if got := inferenceSchedule(w, true, current, now.Add(time.Second)); got != "fallback" {
		t.Fatal("new evidence did not reach the fallback:", got)
	}
	current.Revision++
	current.Screen = strings.Replace(current.Screen, "── ⠙ Working ───────────\n  ", "───────────────────────\nContinue?", 1)
	observeScheduling(w, current, "p", task, now.Add(2*time.Second))
	confirmed := now.Add(2*time.Second + terminalQuietPeriod)
	observeScheduling(w, current, "p", task, confirmed)
	if got := inferenceSchedule(w, true, current, confirmed); got != "urgent" {
		t.Fatal("Pi leaving generation did not trigger a check after quiet:", got)
	}
}

func TestGenerationSchedulingSequence(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "codex"}
	s := observation.Snapshot{Revision: 1, Screen: "Testing\n• Working (4s • esc to interrupt)"}
	w := &watch{}
	observeScheduling(w, s, "p", task, now)
	if got := inferenceSchedule(w, true, s, now); got != "generation" {
		t.Fatal(got)
	}
	initialChange := w.lastChange
	s.Revision++
	s.Screen = strings.Replace(s.Screen, "4s", "14s", 1)
	observeScheduling(w, s, "p", task, now.Add(10*time.Second))
	if w.lastChange != initialChange {
		t.Fatal("cosmetic frame reset quiet clock")
	}
	if got := inferenceSchedule(w, true, s, now.Add(29*time.Second)); got != "generation" {
		t.Fatal(got)
	}
	if got := inferenceSchedule(w, true, s, now.Add(30*time.Second)); got != "fallback" {
		t.Fatal(got)
	}
	w.lastAttempt = now.Add(30 * time.Second)
	if got := inferenceSchedule(w, true, s, now.Add(31*time.Second)); got != "generation" {
		t.Fatal(got)
	}
	s.Revision++
	s.Screen = "All done\n> "
	observeScheduling(w, s, "p", task, now.Add(32*time.Second))
	if got := inferenceSchedule(w, true, s, now.Add(32*time.Second)); got != "generation" {
		t.Fatal("unconfirmed stop triggered a check:", got)
	}
	confirmed := now.Add(32*time.Second + terminalQuietPeriod)
	observeScheduling(w, s, "p", task, confirmed)
	if got := inferenceSchedule(w, true, s, confirmed); got != "urgent" {
		t.Fatal("completion delayed", got)
	}
	s.Revision++
	s.Screen = "Checking follow-up\n• Working (4s • esc to interrupt)"
	observeScheduling(w, s, "p", task, confirmed.Add(time.Second))
	if got := inferenceSchedule(w, true, s, confirmed.Add(time.Second)); got != "generation" {
		t.Fatal("unlaunched stop check survived resumed generation:", got)
	}
}

func TestTransientClaudeFooterLossDoesNotTriggerOrCancelInference(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "claude"}
	current := observation.Snapshot{Revision: 1, Screen: "Fetching logs\n✢ Hatching… (5s · thinking with medium effort)"}
	w := &watch{}
	observeScheduling(w, current, "p", task, now)
	w.startAttempt(now)
	working := current.Screen
	frames := []struct {
		screen string
		want   string
	}{
		{"Fetching logs", "generation"},
		{"Fetching more logs", "generation"},
		{working, "generation"},
		{"Continue?\n1. Yes\n2. No\nPress enter to confirm or Esc to cancel", "urgent"},
	}
	for i, frame := range frames {
		at := now.Add(time.Duration(i+1) * time.Second)
		current.Revision++
		current.Screen = frame.screen
		observeScheduling(w, current, "p", task, at)
		if !w.generating {
			t.Fatal("redraw was treated as a confirmed stop")
		}
		if got := inferenceSchedule(w, true, current, at); got != frame.want {
			t.Fatalf("frame %d scheduled %q, want %q", i, got, frame.want)
		}
	}
}

func TestRoutineStaleBackoffYieldsToQuietScreensDialogsAndConfirmedStops(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "claude"}
	base := observation.Snapshot{Revision: 1, Screen: "Checking logs\n✢ Hatching… (5s · thinking with medium effort)"}
	for _, tc := range []struct {
		name, screen, want string
		wait               time.Duration
	}{
		{"streaming", base.Screen, "", time.Second},
		{"native dialog", "Continue?\n1. Yes\n2. No\nPress enter to confirm or Esc to cancel", "urgent", time.Second},
		{"confirmed stop", "All done\n❯", "urgent", 3 * time.Second},
		{"quiet conversational prompt", "Which result should I keep?\n❯", "settled", 3 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &watch{lastAttempt: now.Add(-time.Minute)}
			if tc.name != "quiet conversational prompt" {
				observeScheduling(w, base, "p", task, now)
			}
			for i, want := range []time.Duration{0, 15, 30, 60, 60} {
				if got := w.noteStaleRoutineResult(now); got != want*time.Second {
					t.Fatalf("stale result %d waits %v, want %v", i+1, got, want*time.Second)
				}
			}
			current := observation.Snapshot{Revision: 2, Screen: tc.screen}
			observeScheduling(w, current, "p", task, now.Add(time.Second))
			observeScheduling(w, current, "p", task, now.Add(tc.wait))
			if got := inferenceSchedule(w, true, current, now.Add(tc.wait)); got != tc.want {
				t.Fatalf("scheduled %q, want %q", got, tc.want)
			}
			if tc.name == "streaming" {
				if got := inferenceSchedule(w, true, current, now.Add(time.Minute)); got != "fallback" {
					t.Fatal("routine fallback did not resume after cooldown:", got)
				}
			}
		})
	}
}

func TestGenerationUrgentInvalidations(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "claude"}
	base := observation.Snapshot{Revision: 1, Screen: "Testing\n✢ Hatching… (5s · thinking with medium effort)"}
	for _, tc := range []struct {
		name   string
		change func(*observation.Snapshot, *string, *TaskContext)
	}{
		{"question", func(s *observation.Snapshot, _ *string, _ *TaskContext) {
			s.Screen = strings.Replace(s.Screen, "Testing", "Continue?\n1. Yes\n2. No\nEnter to select · ↑/↓ to navigate · Esc to cancel", 1)
		}},
		{"permission", func(s *observation.Snapshot, _ *string, _ *TaskContext) {
			s.Screen = strings.Replace(s.Screen, "Testing", "Allow access\n1. Yes\n2. No\nPress enter to confirm or Esc to cancel", 1)
		}},
		{"native menu", func(s *observation.Snapshot, _ *string, _ *TaskContext) {
			s.Screen = strings.Replace(s.Screen, "Testing", "Choose a route\n1. Keep\n2. Replace\nEnter to select · ↑/↓ to navigate · Esc to cancel", 1)
		}},
		{"input", func(s *observation.Snapshot, _ *string, _ *TaskContext) { s.Input++ }},
		{"profile", func(_ *observation.Snapshot, p *string, _ *TaskContext) { *p = "changed" }},
		{"task", func(_ *observation.Snapshot, _ *string, t *TaskContext) { t.Description = "changed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &watch{}
			s := base
			p := "p"
			task := task
			observeScheduling(w, s, p, task, now)
			w.busy = true
			w.lastAttempt = now
			tc.change(&s, &p, &task)
			s.Revision++
			observeScheduling(w, s, p, task, now.Add(time.Second))
			if got := inferenceSchedule(w, true, s, now.Add(time.Second)); got != "" {
				t.Fatal("scheduled while busy", got)
			}
			w.busy = false
			expected := "urgent"
			if tc.name == "input" {
				expected = "input_settled"
			}
			if got := inferenceSchedule(w, true, s, now.Add(2*time.Second)); got != expected {
				t.Fatal("lost urgent event", got)
			}
			w.retryAfter = now.Add(20 * time.Second)
			if got := inferenceSchedule(w, true, s, now.Add(3*time.Second)); got != "" {
				t.Fatal("ignored failure backoff", got)
			}
		})
	}
}

func TestUnrecognizedGenerationRetainsScheduler(t *testing.T) {
	now := time.Now()
	s := observation.Snapshot{Revision: 2, Screen: "arbitrary streaming output"}
	w := &watch{lastAttempt: now.Add(-6 * time.Second), lastChange: now.Add(-time.Second)}
	if got := inferenceSchedule(w, true, s, now); got != "" {
		t.Fatal(got)
	}
	w.lastChange = now.Add(-3 * time.Second)
	if got := inferenceSchedule(w, true, s, now); got != "settled" {
		t.Fatal(got)
	}
	w.lastAttempt = now.Add(-11 * time.Second)
	w.lastChange = now
	if got := inferenceSchedule(w, true, s, now); got != "settled" {
		t.Fatal(got)
	}
}

func TestCosmeticResultsNeverRebaseAttention(t *testing.T) {
	old := observation.Snapshot{Screen: "Continue?\n• Working (4s • esc to interrupt)"}
	current := old
	current.Screen = strings.Replace(old.Screen, "4s", "14s", 1)
	question := Decision{State: "waiting", Kind: "question", Evidence: "Continue?", Question: "Continue?", InputMode: "text"}
	if _, ok := rebaseRoutineDecision(question, old, current, "codex"); ok {
		t.Fatal("attention reused against new revision")
	}
	routine := Decision{State: "working", Kind: "none", Evidence: "• Working (4s • esc to interrupt)", InputMode: "none"}
	got, ok := rebaseRoutineDecision(routine, old, current, "codex")
	if !ok || !strings.Contains(current.Screen, got.Evidence) {
		t.Fatal("footer evidence not rebased", got, ok)
	}
	current.History = []string{"Permission required"}
	if _, ok := rebaseRoutineDecision(routine, old, current, "codex"); ok {
		t.Fatal("new history accepted")
	}
}

func TestAttentionSignalsIgnoreRepaintHistory(t *testing.T) {
	old := observation.Snapshot{Screen: "Continue?\n• Working (4s • esc to interrupt)"}
	current := observation.Snapshot{Screen: "Continue?\n• Working (14s • esc to interrupt)", History: []string{old.Screen, old.Screen}}
	if attentionFingerprint(old, "codex") != attentionFingerprint(current, "codex") {
		t.Fatal("repaint history created new attention")
	}
	current.History = append(current.History, "Permission required")
	if attentionFingerprint(old, "codex") != attentionFingerprint(current, "codex") {
		t.Fatal("historical keywords became urgent")
	}

}

func TestUncertainAndExistingAttentionFallbacks(t *testing.T) {
	now := time.Now()
	s := observation.Snapshot{Screen: "Continue?\n• Working (4s • esc to interrupt)"}
	w := &watch{generating: true, lastAttempt: now.Add(-6 * time.Second), lastChange: now.Add(-3 * time.Second), decision: Decision{State: "waiting", Kind: "question", Evidence: "Continue?"}}
	w.noteStaleRoutineResult(now)
	w.noteStaleRoutineResult(now)
	if got := inferenceSchedule(w, true, s, now); got != "settled" {
		t.Fatal("existing dialog delayed by footer or stale cooldown", got)
	}
	w.generating = false
	w.decision = Decision{State: "unknown", Kind: "none"}
	w.lastAttempt = now.Add(-generationFallback)
	if got := inferenceSchedule(w, false, s, now); got != "fallback" {
		t.Fatal("uncertain stable screen never retried", got)
	}
}

func TestProfileChangeClearsProviderBackoff(t *testing.T) {
	now := time.Now()
	s := observation.Snapshot{Revision: 1, Screen: "Testing\n• Working (4s • esc to interrupt)"}
	task := TaskContext{Engine: "codex"}
	w := &watch{}
	observeScheduling(w, s, "old", task, now)
	w.retryAfter = now.Add(20 * time.Second)
	observeScheduling(w, s, "replacement", task, now.Add(time.Second))
	if got := inferenceSchedule(w, true, s, now.Add(time.Second)); got != "urgent" {
		t.Fatal("new profile inherited old provider backoff", got)
	}
}

func TestOldAttentionDoesNotDisableNewGenerationDeferral(t *testing.T) {
	now := time.Now()
	task := TaskContext{ID: 1, Engine: "codex"}
	screen := observation.Snapshot{Input: 1, Screen: "Continue?\n• Working (4s • esc to interrupt)"}
	for _, tc := range []struct {
		name   string
		change func(*watch, *observation.Snapshot)
	}{
		{"new input", func(w *watch, s *observation.Snapshot) { s.Input++ }},
		{"new profile", func(w *watch, _ *observation.Snapshot) { w.observedProfile = "replacement" }},
		{"new task context", func(w *watch, _ *observation.Snapshot) { w.observedTask.Title = "new objective" }},
		{"old question scrolled away", func(_ *watch, s *observation.Snapshot) { s.Screen = "Testing\n• Working (4s • esc to interrupt)" }},
		{"previous completion", func(w *watch, _ *observation.Snapshot) { w.decision.Kind = "completion"; w.decision.State = "idle" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := screen
			w := &watch{generating: true, input: 1, profile: "p", observedProfile: "p", taskContext: task, observedTask: task, lastAttempt: now.Add(-6 * time.Second), lastChange: now.Add(-3 * time.Second), decision: Decision{State: "waiting", Kind: "question", Evidence: "Continue?"}}
			tc.change(w, &s)
			if got := inferenceSchedule(w, true, s, now); got != "generation" {
				t.Fatal("obsolete attention bypassed generation deferral", got)
			}
		})
	}
}

func TestHistoryExpiryDoesNotCreateUrgencyOrPreemptInference(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "codex"}
	old := observation.Snapshot{Revision: 1, Screen: "Testing\n• Working (4s • esc to interrupt)", History: []string{"Error: old attempt", "Permission from earlier"}}
	w := &watch{}
	observeScheduling(w, old, "p", task, now)
	w.urgent = false
	w.inflightSignals = w.observedSignals
	current := old
	current.Revision++
	current.Screen = strings.Replace(old.Screen, "4s", "14s", 1)
	current.History = []string{"Permission from earlier"}
	observeScheduling(w, current, "p", task, now.Add(time.Second))
	if w.urgent || newAttention(w.inflightSignals, w.observedSignals) {
		t.Fatal("history expiry preempted inference")
	}
	current.Revision++
	current.History = append(current.History, "New permission required")
	observeScheduling(w, current, "p", task, now.Add(2*time.Second))
	if w.urgent || newAttention(w.inflightSignals, w.observedSignals) {
		t.Fatal("historical keywords preempted inference")
	}
	current.Revision++
	current.Screen = "Allow access?\n1. Yes\n2. No\nPress enter to confirm or Esc to cancel"
	observeScheduling(w, current, "p", task, now.Add(3*time.Second))
	if !w.urgent || !newAttention(w.inflightSignals, w.observedSignals) {
		t.Fatal("new native dialog was missed")
	}
}

func TestNormalizationPreservesStatusExamples(t *testing.T) {
	d := Decision{State: "working", Kind: "none", Evidence: "Testing", InputMode: "none"}
	for _, tc := range []struct{ name, engine, before, after string }{
		{"other engine", "codex", "✢ Hatching… (5s · thinking with medium effort)\nTesting\n• Working (4s • esc to interrupt)", "✢ Hatching… (15s · thinking with medium effort)\nTesting\n• Working (14s • esc to interrupt)"},
		{"earlier status example", "codex", "• Working (4s • esc to interrupt)\nTesting\n• Working (14s • esc to interrupt)", "• Working (8s • esc to interrupt)\nTesting\n• Working (24s • esc to interrupt)"},
		{"fenced example", "codex", "Testing\n```text\n• Working (4s • esc to interrupt)\n```", "Testing\n```text\n• Working (14s • esc to interrupt)\n```"},
		{"unknown engine", "custom", "Testing\n• Working (4s • esc to interrupt)", "Testing\n• Working (14s • esc to interrupt)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, current := observation.Snapshot{Screen: tc.before}, observation.Snapshot{Screen: tc.after}
			if meaningfulFingerprint(old, tc.engine) == meaningfulFingerprint(current, tc.engine) {
				t.Fatal("substantive status example was normalized")
			}
			if _, ok := rebaseRoutineDecision(d, old, current, tc.engine); ok {
				t.Fatal("substantive change reused a routine decision")
			}
		})
	}
	if activeGeneration("```text\n• Working (4s • esc to interrupt)\n```", "codex") {
		t.Fatal("fenced example treated as generation")
	}
}

func TestRebasedEvidenceUsesActualFooter(t *testing.T) {
	old := observation.Snapshot{Screen: "• Working (8s • esc to interrupt)\nTesting\n• Working (4s • esc to interrupt)"}
	current := old
	current.Screen = strings.Replace(old.Screen, "Working (4s", "Working (14s", 1)
	d := Decision{State: "working", Kind: "none", Evidence: "• Working (4s • esc to interrupt)", InputMode: "none"}
	got, ok := rebaseRoutineDecision(d, old, current, "codex")
	if !ok || got.Evidence != "• Working (14s • esc to interrupt)" {
		t.Fatal("quoted progress became detection evidence", got, ok)
	}
}

func TestCompletionRepaintKeepsOrdinaryRetryCadence(t *testing.T) {
	now := time.Now()
	task := TaskContext{Engine: "codex"}
	old := observation.Snapshot{Screen: "All done\n• Working (4s • esc to interrupt)"}
	current := old
	current.Screen = strings.Replace(old.Screen, "4s", "14s", 1)
	w := &watch{generating: true, taskContext: task, observedTask: task, evidence: old, lastAttempt: now.Add(-6 * time.Second), lastChange: now.Add(-3 * time.Second), decision: Decision{State: "idle", Kind: "completion", Evidence: "All done"}}
	if got := inferenceSchedule(w, true, current, now); got != "settled" {
		t.Fatal("unread completion delayed by cosmetic repaint", got)
	}
	current.Screen = "All done\nStarting next step\n• Working (14s • esc to interrupt)"
	if got := inferenceSchedule(w, true, current, now); got != "generation" {
		t.Fatal("old completion disabled deferral of new work", got)
	}
}
