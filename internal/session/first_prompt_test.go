package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kamacu/internal/observation"
)

func TestSendFirstPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, script, want string
		inputs             uint64
	}{
		{"not ready", "sleep 10", "not_ready", 0},
		{"busy", "printf 'Working (esc to interrupt)\\n❯ '; sleep 10", "not_ready", 0},
		{"echo only", "printf '❯ '; cat", "uncertain", 1},
		{"draft", "printf '❯ '; cat", "not_ready", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewManager().Spawn(SpawnOpts{Kind: KindAgent, TaskID: 1, Cwd: t.TempDir(), AgentEngine: "custom", AgentArgs: []string{"sh", "-c", tc.script}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Stop()
			if tc.name == "draft" {
				if err := s.WriteInput([]byte("draft")); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if got := s.SendFirstPrompt(ctx, []byte("hello"), []byte("\r")); got != tc.want || s.Observation().Input != tc.inputs {
				t.Fatalf("got %s, input count %d", got, s.Observation().Input)
			}
		})
	}
}

// A busy frame can disappear before the first readiness poll.
func TestFirstPromptRejectsEarlierWork(t *testing.T) {
	obs := observation.New(100, 30)
	obs.Feed([]byte("• Working (1s • esc to interrupt)\r\n› Ask Codex to do anything"))
	obs.Feed([]byte("\x1b[2J\x1b[H› Ask Codex to do anything"))
	s := &Session{kind: KindAgent, status: StatusRunning, engine: "codex", observer: obs}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if got := s.SendFirstPrompt(ctx, []byte("hello"), []byte("\r")); got != "not_ready" || s.Observation().Input != 0 {
		t.Fatalf("got %s, input count %d", got, s.Observation().Input)
	}
}

// Both callers may see the same empty prompt. Only one can consume it.
func TestSendFirstPromptConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	script := `#!/bin/sh
stty -echo
printf '› Ask Codex to do anything'
read -r line
printf '\n◦ Working (2s • esc to interrupt)\n'
cat
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	s, err := NewManager().Spawn(SpawnOpts{Kind: KindAgent, TaskID: 1, Cwd: dir, AgentEngine: "codex", AgentArgs: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	results := make(chan string, 2)
	for range 2 {
		go func() { results <- s.SendFirstPrompt(ctx, []byte("hello"), []byte("\r")) }()
	}
	counts := map[string]int{}
	for range 2 {
		counts[<-results]++
	}
	if counts["delivered"] != 1 || counts["not_ready"] != 1 || s.Observation().Input != 1 {
		t.Fatalf("results %v, input count %d", counts, s.Observation().Input)
	}
}

func TestFirstPromptWaitsForCodexStartup(t *testing.T) {
	for _, screen := range []string{"loading", "• Starting MCP servers (1s • esc to interrupt)"} {
		t.Run(screen, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "codex")
			script := `#!/bin/bash
stty -echo
printf '%s\n› Ask Codex to do anything' "$STARTUP"
if read -r -t 0.6 early; then exit 1; fi
printf '\033[2J\033[H› Ask Codex to do anything'
read -r line
printf '\n• Working (0s • esc to interrupt)\n'
cat
`
			t.Setenv("STARTUP", screen)
			if err := os.WriteFile(path, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			s, err := NewManager().Spawn(SpawnOpts{Kind: KindAgent, TaskID: 1, Cwd: dir, AgentEngine: "codex", AgentArgs: []string{path}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Stop()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if got := s.SendFirstPrompt(ctx, []byte("hello"), []byte("\r")); got != "delivered" || s.Observation().Input != 1 {
				t.Fatalf("got %s, input count %d", got, s.Observation().Input)
			}
		})
	}
}
