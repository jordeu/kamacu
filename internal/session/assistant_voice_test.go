package session

import (
	"context"
	"os"
	"testing"
	"time"

	"kamacu/internal/observation"
)

func TestAssistantVoiceGuard(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, screen string
		active, force        bool
		want                 string
	}{
		{"draft", "/voice call", "❯ my draft", false, true, "not_ready"},
		{"permission", "/voice call", "Enter to confirm\r\n❯ ", false, false, "not_ready"},
		{"working", "/voice call", "✳ Thinking… (2s)\r\n❯ ", false, true, "not_ready"},
		{"busy", "/voice call", "esc to interrupt\r\n❯ ", false, false, "not_ready"},
		{"unknown", "/voice call", "Sign in to continue", false, true, "not_ready"},
		{"stale hangup", "/voice call", "Ctrl+X H to hang up\r\n❯ ", true, true, "not_ready"},
		{"listener returned", "/voice call", "❯ \r\nctrl+x h to hang up", true, false, "not_ready"},
		{"command", "/clear", "❯ ", false, true, "not_configured"},
		{"blank", "", "❯ ", false, true, "not_configured"},
		{"prose", "summarize the last week", "❯ ", false, false, "not_configured"},
		{"multiple", "/voice call\n/clear", "❯ ", false, true, "not_configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "pty")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			obs := observation.New(100, 30)
			obs.Feed([]byte(tc.screen))
			s := &Session{kind: KindAgent, assistantID: "one", status: StatusRunning, engine: "claude", observer: obs, ptmx: f}
			route := func() (bool, bool, bool) { return tc.active, false, true }
			if got := s.RestartAssistantVoice(t.Context(), tc.prompt, tc.force, route); got != tc.want || s.Observation().Input != 0 {
				t.Fatal(got, s.Observation().Input)
			}
		})
	}
}

func TestAssistantVoiceInterruptedHangUp(t *testing.T) {
	for _, interrupted := range []string{"keyboard", "disconnect", "cancel", "dialog"} {
		t.Run(interrupted, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "pty")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			obs := observation.New(100, 30)
			obs.Feed([]byte("❯ \r\nListening · ctrl+x h to hang up"))
			s := &Session{kind: KindAgent, assistantID: "one", status: StatusRunning, engine: "claude", observer: obs, ptmx: f}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			checks := 0
			route := func() (bool, bool, bool) {
				checks++
				if checks <= 2 {
					return true, true, true
				}
				if checks == 3 {
					obs.Feed([]byte("\x1b[2J\x1b[H❯ "))
					switch interrupted {
					case "keyboard":
						obs.Input()
					case "disconnect":
						return false, false, false
					case "cancel":
						cancel()
					case "dialog":
						obs.Feed([]byte("\r\nEnter to confirm"))
					}
				}
				return false, false, true
			}
			if got := s.RestartAssistantVoice(ctx, "/voice call", true, route); got != "not_ready" {
				t.Fatal(got)
			}
			if data, err := os.ReadFile(f.Name()); err != nil || string(data) != "\x18h" {
				t.Fatalf("wrote %q: %v", data, err)
			}
		})
	}
}
