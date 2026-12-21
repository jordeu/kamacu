package session

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"kamacu/internal/observation"
)

const agyRule = "────────────────────────────────"
const agyEditor = agyRule + "\n> \n" + agyRule + "\n"
const agyIdle = agyEditor + "? for shortcuts   Gemini Helium · high"
const agyBusy = "⣟  Working...\n" + agyEditor + "esc to cancel   Gemini Helium · high"

func TestAntigravityTitleAndExit(t *testing.T) {
	const id = "33e225c3-4013-4f15-a217-fd56288c61db"
	const other = "33002362-0691-463d-b04b-a14dcb483fbb"
	meta := WorkerMeta{Info: Info{Kind: KindAgent, Engine: "antigravity"}, CaptureID: true}
	s := meta.session()
	var settings struct {
		Title struct{ Type, Command string }
	}
	if err := json.Unmarshal([]byte(AntigravitySettings()), &settings); err != nil || settings.Title.Type != "command" {
		t.Fatal(settings, err)
	}
	cmd := exec.Command("sh", "-c", settings.Title.Command)
	cmd.Stdin = strings.NewReader(`{"session_id":"` + other + `","conversation_id": "` + id + `","cwd":"/private/example","agent_state":"working"}`)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "Antigravity "+id {
		t.Fatalf("title command: %q, %v", out, err)
	}
	s.broadcastLocked([]byte("Antigravity " + other + "\r\nagy --conversation=" + other + "\r\n"))
	if got := s.AntigravitySessionID(); got != "" {
		t.Fatal("accepted plain text", got)
	}
	for _, b := range []byte("\x1b]2;" + strings.TrimSpace(string(out)) + "\x07") {
		s.broadcastLocked([]byte{b})
	}
	s.broadcastLocked([]byte("\x1b]2;Antigravity " + other + "\x07"))
	if got := s.AntigravitySessionID(); got != id {
		t.Fatal(got)
	}
	// Recover the worker's pinned ID even after the title scrolled out.
	s.broadcastLocked([]byte(strings.Repeat("x", 1<<20)))
	if got := s.workerMeta(meta).session().AntigravitySessionID(); got != id {
		t.Fatal(got)
	}

	const footer = "\r\nResume with -c (or command below):\r\nagy --conversation=" + id + "\r\n"
	for _, tc := range []struct{ suffix, want string }{
		{"", id}, {"not an exit", ""},
	} {
		s := meta.session()
		s.broadcastLocked([]byte(footer + tc.suffix))
		if s.AntigravitySessionID() != "" {
			t.Fatal("accepted footer while running")
		}
		s.status = StatusExited
		if got := s.AntigravitySessionID(); got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestAntigravityEditorAndGeneration(t *testing.T) {
	const tip = "⣷  Generating..\n└ Tip: Press ctrl+b to send a long task to the background.\n" + agyEditor + "esc to cancel"
	for _, tc := range []struct {
		screen     string
		idle, busy bool
	}{
		{"  All done\n\n" + agyIdle, true, false},
		{strings.Replace(agyIdle, "> ", "> draft", 1), false, false},
		{"\n> \n? for shortcuts", false, false},
		{agyEditor + "> /add-dir\n↑/↓ Navigate · enter Select\n? for shortcuts", false, false},
		{agyBusy, false, true},
		{tip, false, true},
		{strings.Replace(tip, "Generating", "Reading file", 1), false, true},
		{strings.Replace(tip, "Generating", "Calling MCP tool", 1) + " · ⚑ 1 needs you", false, false},
		{"⣟  Working...\n" + agyIdle, true, false},
		{"Allow calling this tool?\n> 1. Yes, allow tool call\n  2. No, deny tool call\n↑/↓ Navigate · tab Amend\nesc to cancel", false, false},
	} {
		if got := pendingInputPrompt("antigravity", observation.Snapshot{Screen: tc.screen}); got != tc.idle {
			t.Errorf("ready = %t for %q", got, tc.screen)
		}
		if got := GenerationLine(tc.screen, "antigravity") >= 0; got != tc.busy {
			t.Errorf("busy = %t for %q", got, tc.screen)
		}
		if GenerationLine(tc.screen, "custom") >= 0 {
			t.Errorf("affected another engine: %q", tc.screen)
		}
	}
	next := strings.Replace(agyBusy, "⣟  Working...", "⣽  Loading.", 1)
	if NormalizedScreen(agyBusy, "antigravity") != NormalizedScreen(next, "antigravity") {
		t.Fatal("spinner repaint counted as output")
	}
}

func TestAntigravityFirstPrompt(t *testing.T) {
	const trust = "Do you trust the contents of this project?\n> Yes, I trust this folder\n  No, exit\n↑/↓ Navigate · enter Confirm"
	for _, tc := range []struct {
		name, screen, want string
		inputs             uint64
	}{
		{"trust", trust, "not_ready", 0},
		{"generating", agyBusy, "not_ready", 0},
		{"ready", agyIdle, "delivered", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewManager().Spawn(SpawnOpts{Kind: KindAgent, TaskID: 1, Cwd: t.TempDir(), AgentEngine: "antigravity", AgentArgs: []string{
				"sh", "-c", `printf '%s' "$1"; read -r line; [ "$line" = "hello" ] && printf '\033[2J\033[H%s' "$2"; cat`, "sh", tc.screen, agyBusy,
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Stop()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if got := s.SendFirstPrompt(ctx, []byte("hello"), []byte("\r")); got != tc.want || s.Observation().Input != tc.inputs {
				t.Fatalf("delivery=%s, input=%d screen=%q", got, s.Observation().Input, s.Observation().Screen)
			}
		})
	}
}
