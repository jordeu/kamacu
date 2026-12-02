package monitor

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"

	"kamacu/internal/observation"
	"kamacu/internal/pi"
)

// Only the complete, recognized Codex progress footer is normalized. Numbers,
// clocks and spinner-like characters in arbitrary agent output are evidence.
var generationFooter = regexp.MustCompile(`(?m)^([ \t]*• Working \()[0-9]+(?:m [0-9]+s|s)( • esc to interrupt\)[ \t]*)$`)

// Claude's present-tense status has an ellipsis; its completed "Worked for"
// footer deliberately does not match. Keep the verb and effort text meaningful.
var claudeGeneration = regexp.MustCompile(`^([✻✽✶✳✢·]) ([\p{L}]+)… \(([0-9]+m )?[0-9]+s(?: · [↓↑↕] [0-9]+(?:\.[0-9]+)?[km]? tokens)?( · thinking with [a-z]+ effort)?\)$`)

// Only the last matching status for this engine is UI. Earlier status-shaped
// lines may be quoted examples or command output and must remain meaningful.
func generationLine(screen, engine string) int {
	lines := strings.Split(screen, "\n")
	if engine == "pi" {
		return pi.WorkingLine(lines)
	}
	last := -1
	fenced := false
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || i < max(0, len(lines)-8) {
			continue
		}
		if (engine == "codex" && generationFooter.MatchString(line)) || (engine == "claude" && claudeGeneration.MatchString(line)) {
			last = i
		}
	}
	return last
}

func normalizedScreen(screen, engine string) string {
	index := generationLine(screen, engine)
	if index < 0 {
		return screen
	}
	lines := strings.Split(screen, "\n")
	line := lines[index]
	switch engine {
	case "pi":
		lines[index] = "── <spinner> Working ──"
		if timer := pi.ElapsedLine(lines, index); timer >= 0 {
			lines[timer] = "Elapsed <elapsed>"
		}
	case "codex":
		lines[index] = generationFooter.ReplaceAllString(line, "${1}<elapsed>${2}")
	case "claude":
		if m := claudeGeneration.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			lines[index] = "<spinner> " + m[2] + "… (<progress>" + m[4] + ")"
		}
	}
	return strings.Join(lines, "\n")
}

func activeGeneration(screen, engine string) bool { return generationLine(screen, engine) >= 0 }

// Only a recognized current dialog can accelerate or preempt inference.
// Historical menus, conversational text and log/code keywords are analyzed by
// the normal quiet-period scheduler or the generation fallback.
type attentionEvidence struct{ current string }

func (a attentionEvidence) present() bool { return a.current != "" }

func newAttention(old, current attentionEvidence) bool {
	return current.present() && current.current != old.current
}

func attentionFingerprint(s observation.Snapshot, engine string) attentionEvidence {
	return attentionEvidence{current: dialogFingerprint(s.Screen, engine)}
}

const typingDebounce = time.Second

const generationFallback = 30 * time.Second
const terminalQuietPeriod = 2 * time.Second

// observeScheduling runs even while inference is busy, retaining urgent changes
// until a worker actually starts. Meaningful quiet time ignores known UI clocks.
func observeScheduling(w *watch, s observation.Snapshot, profile string, task TaskContext, now time.Time) {
	if w.observedRevision != 0 && w.observedRevision == s.Revision && w.observedInput == s.Input && w.observedProfile == profile && w.observedTask == task {
		w.confirmGenerationStop(s, now)
		return
	}
	content := meaningfulFingerprint(s, task.Engine)
	active := activeGeneration(s.Screen, task.Engine)
	signals := attentionFingerprint(s, task.Engine)
	if w.observedRevision == 0 {
		w.observationStarted = now
		w.lastChange = now
		w.urgent = signals.present()
		if s.Input > 0 && (s.InputAt.IsZero() || now.Sub(s.InputAt) < typingDebounce) {
			noteTyping(w, s, now)
		}
	} else {
		if content != w.observedContent {
			w.lastChange = now
		}
		if s.Input != w.observedInput {
			noteTyping(w, s, now)
			w.retryAfter = time.Time{}
			w.resetStaleBackoff()
		}
		if profile != w.observedProfile || task != w.observedTask {
			w.urgent = true
			w.retryAfter = time.Time{}
			w.resetStaleBackoff()
		}
		if newAttention(w.observedSignals, signals) {
			w.urgent = true
		}
	}
	if newAttention(w.observedSignals, signals) && !w.lastInputAt.IsZero() && s.At.After(w.lastInputAt) {
		w.freshDialog = true
	}
	w.observedRevision = s.Revision
	w.observedInput, w.observedProfile, w.observedTask = s.Input, profile, task
	w.observedContent, w.observedSignals = content, signals
	if active {
		w.generating = true
		w.generationMissingAt = time.Time{}
		w.generationStopped = false
	} else if w.generating {
		if w.generationMissingAt.IsZero() {
			w.generationMissingAt = now
		}
		w.confirmGenerationStop(s, now)
	}
}

// A TUI can erase its working footer halfway through a redraw. Keep the
// generation cadence until the footer stays absent on a quiet, nonempty screen.
func (w *watch) confirmGenerationStop(s observation.Snapshot, now time.Time) {
	if !w.generationMissingAt.IsZero() && s.Screen != "" &&
		now.Sub(w.generationMissingAt) >= terminalQuietPeriod && now.Sub(w.lastChange) >= terminalQuietPeriod {
		w.generating = false
		w.generationMissingAt = time.Time{}
		w.generationStopped = true
	}
}

func (w *watch) noteStaleRoutineResult(now time.Time) time.Duration {
	w.staleRoutineResults = min(w.staleRoutineResults+1, 4)
	if w.staleRoutineResults < 2 {
		return 0
	}
	delay := (15 * time.Second) << (w.staleRoutineResults - 2)
	w.staleRetryAfter = now.Add(delay)
	return delay
}

func (w *watch) resetStaleBackoff() {
	w.staleRoutineResults = 0
	w.staleRetryAfter = time.Time{}
}

func noteTyping(w *watch, s observation.Snapshot, now time.Time) {
	w.lastInputAt = s.InputAt
	if w.lastInputAt.IsZero() || w.lastInputAt.After(now) {
		w.lastInputAt = now
	}
	w.inputPending = true
	w.freshDialog = false
}

// Called only after acquiring a worker (or modeling a launched replay call).
func (w *watch) startAttempt(now time.Time) {
	w.reusable = false
	w.urgent = false
	w.generationStopped = false
	w.deferred = false
	w.inputPending = false
	w.freshDialog = false
	w.typingDeferred = false
	w.cancelReason = ""
	w.lastAttempt = now
}

func inferenceSchedule(w *watch, stale bool, s observation.Snapshot, now time.Time) string {
	if w.busy || s.UnsupportedSize || s.Screen == "" || now.Before(w.retryAfter) {
		return ""
	}
	urgent := w.urgent || w.generationStopped
	if (stale || w.inputPending || urgent) && !w.lastInputAt.IsZero() && now.Sub(w.lastInputAt) < typingDebounce && !(w.freshDialog && w.observedSignals.present()) {
		return "typing"
	}
	if w.urgent && w.freshDialog {
		return "urgent"
	}
	attention := false
	if !urgent {
		if !w.generationMissingAt.IsZero() && now.Sub(w.generationMissingAt) < terminalQuietPeriod {
			return "generation"
		}
		attention = stale && w.hasVisibleAttention(s)
		// Continue checking existing attention and quiet, non-generating screens
		// that may contain a conversational prompt.
		if !attention && now.Before(w.staleRetryAfter) && (w.generating || now.Sub(w.lastChange) < terminalQuietPeriod) {
			return ""
		}
	}
	if w.inputPending && w.generationMissingAt.IsZero() {
		return "input_settled"
	}
	if urgent {
		return "urgent"
	}
	// A persisted routine decision already covers this Pi frame, including
	// recognized repaints. Use the fallback for new or uncertain evidence.
	if w.observedTask.Engine == "pi" && !stale && w.reusable {
		return ""
	}
	if w.generating && !attention {
		baseline := w.lastAttempt
		if baseline.IsZero() {
			baseline = w.observationStarted
		}
		if now.Sub(baseline) >= generationFallback {
			return "fallback"
		}
		return "generation"
	}
	elapsed := now.Sub(w.lastAttempt)
	if !stale {
		if w.decision.State == "unknown" && elapsed >= generationFallback {
			return "fallback"
		}
		return ""
	}
	if elapsed > 5*time.Second && (now.Sub(w.lastChange) >= terminalQuietPeriod || elapsed > 10*time.Second) {
		return "settled"
	}
	return ""
}

// Existing attention keeps the normal retry cadence even alongside generation.
func (w *watch) hasVisibleAttention(s observation.Snapshot) bool {
	if w.input != s.Input || w.profile != w.observedProfile || w.taskContext != w.observedTask ||
		strings.TrimSpace(w.decision.Evidence) == "" || !strings.Contains(s.Screen, w.decision.Evidence) {
		return false
	}
	switch w.decision.Kind {
	case "question", "permission", "error":
		return true
	case "completion":
		// A retained old completion must not drive checks during new generation.
		return meaningfulFingerprint(w.evidence, w.observedTask.Engine) == meaningfulFingerprint(s, w.observedTask.Engine)
	default:
		return false
	}
}

func meaningfulFingerprint(s observation.Snapshot, engine string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(normalizedScreen(s.Screen, engine))))
}

// promptSnapshot removes only contiguous suffix/prefix overlaps between
// consecutive screens. Arbitrary repeated lines may be headings, choices or
// code delimiters whose context must remain intact. Originals remain available
// to validate excerpts and resolve their observation times.
func promptSnapshot(s observation.Snapshot) observation.Snapshot {
	out := s
	out.History = nil
	out.HistoryAt = nil
	out.HistoryLineTimes = nil
	for i, screen := range s.History {
		next := s.Screen
		if i+1 < len(s.History) {
			next = s.History[i+1]
		}
		lines := strings.Split(screen, "\n")
		newer := strings.Split(next, "\n")
		overlap := 0
		for n := min(len(lines), len(newer)); n > 0; n-- {
			// A single blank or generic label is not sufficient evidence of overlap.
			if n < 2 && screen != next {
				continue
			}
			if strings.Join(lines[len(lines)-n:], "\n") == strings.Join(newer[:n], "\n") {
				overlap = n
				break
			}
		}
		remaining := strings.Join(lines[:len(lines)-overlap], "\n")
		if remaining == "" {
			continue
		}
		out.History = append(out.History, remaining)
		at := s.At
		if i < len(s.HistoryAt) {
			at = s.HistoryAt[i]
		}
		out.HistoryAt = append(out.HistoryAt, at)
	}
	return out
}

// Cosmetic reuse is limited to successfully persisted routine decisions. Only
// recognized progress evidence may be rebased onto an actual current line.
func (w *watch) reuseRoutineDecision(s observation.Snapshot, profile string, task TaskContext) bool {
	if s.UnsupportedSize || w.revision == 0 || w.revision == s.Revision || !w.reusable || w.input != s.Input || w.profile != profile || w.taskContext != task {
		return false
	}
	decision, reusable := rebaseRoutineDecision(w.decision, w.evidence, s, task.Engine)
	if !reusable {
		return false
	}
	w.decision, w.evidence, w.revision = decision, s, s.Revision
	return true
}

func rebaseRoutineDecision(d Decision, old, current observation.Snapshot, engine string) (Decision, bool) {
	if old.UnsupportedSize || current.UnsupportedSize || old.Input != current.Input {
		return d, false
	}
	if old.Screen != current.Screen && (!activeGeneration(old.Screen, engine) || !activeGeneration(current.Screen, engine)) {
		return d, false
	}
	if d.Kind != "none" || (d.State != "working" && d.State != "idle") || strings.TrimSpace(d.Evidence) == "" || meaningfulFingerprint(old, engine) != meaningfulFingerprint(current, engine) || !historyCovered(old, current, engine) {
		return d, false
	}
	if strings.Contains(current.Screen, d.Evidence) {
		return d, true
	}
	// Rebase only the actual selected UI line in both snapshots. An earlier
	// quoted status must never become the replacement detection evidence.
	oldIndex, currentIndex := generationLine(old.Screen, engine), generationLine(current.Screen, engine)
	if oldIndex < 0 || currentIndex < 0 {
		return d, false
	}
	oldLines, currentLines := strings.Split(old.Screen, "\n"), strings.Split(current.Screen, "\n")
	evidence := strings.TrimSpace(d.Evidence)
	if engine == "pi" && evidence != strings.TrimSpace(oldLines[oldIndex]) {
		oldIndex = pi.ElapsedLine(oldLines, oldIndex)
		currentIndex = pi.ElapsedLine(currentLines, currentIndex)
	}
	if oldIndex >= 0 && currentIndex >= 0 && evidence == strings.TrimSpace(oldLines[oldIndex]) {
		d.Evidence = strings.TrimSpace(currentLines[currentIndex])
		return d, true
	}
	return d, false
}

// A transient question/error may scroll away between observations even when
// the visible screen returns to the same content. New history is substantive.
func historyCovered(old, current observation.Snapshot, engine string) bool {
	if len(current.History) == 0 {
		return true
	}
	sources := append([]string{old.Screen}, old.History...)
	for i, source := range sources {
		sources[i] = normalizedScreen(source, engine)
	}
	for _, h := range current.History {
		normalized := normalizedScreen(h, engine)
		covered := false
		for _, source := range sources {
			if strings.Contains(source, normalized) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}
