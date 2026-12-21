package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/session"
)

func TestAssistantResumesPerAgent(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	srv, mgr, db := newGlobalSessionServer(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	script := `#!/bin/bash
if [[ $1 == --version ]]; then echo 1.6.1; exit; fi
if [[ $1 == session && $2 == list ]]; then
  printf '[{"id":"ses_demo","directory":"%s","created":9999999999999}]' "$PWD"
  exit
fi
if [[ $1 == --session-dir && $3 == --session-id ]]; then
  printf '{"type":"session","cwd":"%s","id":"%s"}\n' "$PWD" "$4" > "$2/test_$4.jsonl"
fi
printf 'argv: %s\n' "$*"
if [[ $1 == --no-server && $2 == --settings ]]; then
  printf '\033]2;Antigravity %s\007' "$AGY_TEST_ID"
fi
exec cat
`
	for _, name := range []string{"claude", "codex", "pi", "opencode", "agy", "custom"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: filepath.Join(dir, "claude")})
	status, custom := doJSON(t, "POST", srv.URL+"/api/agents", map[string]string{"name": "Assistant CLI", "command": "custom {{session_id}}"})
	if status != 201 {
		t.Fatal(status, custom)
	}
	start := func(engine string) (*session.Session, string) {
		t.Helper()
		var id int64
		if err := db.QueryRow("SELECT id FROM agents WHERE engine=? ORDER BY id DESC LIMIT 1", engine).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if status, out := doJSON(t, "PUT", srv.URL+"/api/assistant", map[string]any{"agent_id": id, "prompt": ""}); status != 200 {
			t.Fatal(status, out)
		}
		code, info := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]string{"scope": "assistant", "kind": "agent"})
		if code != 201 {
			t.Fatal(engine, code, info)
		}
		s, ok := mgr.Get(info["id"].(string))
		if !ok || uuid.Validate(s.Info().AssistantID) != nil {
			t.Fatal(info)
		}
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			if before, _, ok := strings.Cut(string(s.Snapshot()), "\n"); ok {
				return s, strings.TrimSpace(strings.TrimPrefix(before, "argv: "))
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s didn't start: %q", engine, s.Snapshot())
		return nil, ""
	}
	codexID := uuid.NewString()
	agyID := uuid.NewString()
	t.Setenv("AGY_TEST_ID", agyID)
	keys := map[string]string{}
	engines := []string{"claude", "codex", "custom", "opencode", "pi", "antigravity"}
	for _, engine := range engines {
		s, args := start(engine)
		key := s.Info().AssistantID
		keys[engine] = key
		switch engine {
		case "claude":
			if args != "--session-id "+key {
				t.Fatal(args)
			}
			putGuidance(t, filepath.Join(os.Getenv("HOME"), ".claude", "projects", "demo", key+".jsonl"), "turn")
		case "codex":
			if strings.Contains(args, "resume") {
				t.Fatal(args)
			}
			s.SetCodexSessionID(codexID)
		case "custom":
			if args != key {
				t.Fatal(args)
			}
		case "pi":
			if !strings.HasSuffix(args, " --session-id "+key) {
				t.Fatal(args)
			}
		case "antigravity":
			if !strings.HasPrefix(args, "--no-server --settings ") {
				t.Fatal(args)
			}
			putGuidance(t, filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "conversations", agyID+".db"), "native")
		}
		s.Stop()
	}
	for _, engine := range engines {
		s, args := start(engine)
		key := keys[engine]
		want := map[string]string{
			"antigravity": "--conversation " + agyID,
			"claude":      "--resume " + key, "codex": "resume " + codexID, "custom": key, "opencode": "-s ses_demo", "pi": "--session " + key,
		}
		if s.Info().AssistantID != key || !strings.HasSuffix(args, want[engine]) {
			t.Fatalf("%s got %s %q, want %s %q", engine, s.Info().AssistantID, args, key, want[engine])
		}
		s.Stop()
	}
	var untouched bool
	if err := db.QueryRow(`SELECT claude_session_id IS NULL AND codex_session_id IS NULL AND opencode_session_id IS NULL AND pi_session_id IS NULL AND antigravity_session_id IS NULL FROM global_task`).Scan(&untouched); err != nil || !untouched {
		t.Fatal("assistant overwrote Scratchpad", err)
	}
}

func TestAssistantCodexInterruptedWithoutHook(t *testing.T) {
	_, mgr, db := newGlobalSessionServer(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	h := sessionHandlers{db: db, mgr: mgr}
	agent := globalAgent{Engine: "codex"}
	if err := db.QueryRow("SELECT id FROM agents WHERE engine='codex'").Scan(&agent.ID); err != nil {
		t.Fatal(err)
	}
	original, err := h.assistantConversation(t.Context(), agent)
	if err != nil || original.nativeID != "" {
		t.Fatal(original, err)
	}
	write := func(cwd, source string) string {
		id := uuid.NewString()
		path := filepath.Join(dir, "sessions", "2026", "12", "20", "rollout-time-"+id+".jsonl")
		putGuidance(t, path, fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":%s}}`, id, cwd, source))
		return id
	}
	want := write(original.cwd, `"cli"`)
	write(original.cwd, `{"subagent":"test"}`)
	write(dir, `"cli"`)
	next, err := h.assistantConversation(t.Context(), agent)
	if err != nil || next.nativeID != want || next.id != original.id || next.cwd != original.cwd {
		t.Fatal(next, err)
	}
	if err := assistantCapture(next.id, agent.Engine)(db, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	saved, err := h.assistantConversation(t.Context(), agent)
	if err != nil || saved != next {
		t.Fatal("late capture changed conversation", saved, err)
	}
}
