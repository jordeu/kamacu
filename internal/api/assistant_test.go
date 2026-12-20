package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/codex"
	"kamacu/internal/session"
)

func TestAssistantSettings(t *testing.T) {
	srv, mgr, db := newGlobalSessionServer(t)
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: "/bin/true"})
	url := srv.URL + "/api/assistant"
	var claude, codex int64
	for engine, id := range map[string]*int64{"claude": &claude, "codex": &codex} {
		if err := db.QueryRow("SELECT id FROM agents WHERE engine=?", engine).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	status, cfg := doJSON(t, "GET", url, nil)
	if status != 200 || cfg["agent"].(map[string]any)["engine"] != "claude" {
		t.Fatal(status, cfg)
	}
	prompts := cfg["prompts"].(map[string]any)
	if prompts[fmt.Sprint(claude)] != "/voice call" || prompts[fmt.Sprint(codex)] != "/voice" {
		t.Fatal(prompts)
	}
	for _, req := range []map[string]any{
		{"agent_id": claude, "prompt": " hello\nthere "}, {"agent_id": codex, "prompt": ""},
	} {
		if status, out := doJSON(t, "PUT", url, req); status != 200 {
			t.Fatal(status, out)
		}
	}
	for _, req := range []map[string]any{
		{"agent_id": 999999, "prompt": "hi"}, {"agent_id": claude}, {"agent_id": claude, "prompt": "a\x1b[201~"},
		{"agent_id": claude, "prompt": "x\r"}, {"agent_id": claude, "prompt": strings.Repeat("x", 4097)},
	} {
		if status, out := doJSON(t, "PUT", url, req); status != 400 {
			t.Fatal(status, out)
		}
	}
	h := sessionHandlers{db: db, mgr: mgr}
	saved, err := h.loadAssistant(t.Context())
	if err != nil || saved.Agent.ID != codex || saved.Prompts[claude] != "hello\nthere" || saved.Prompts[codex] != "" {
		t.Fatalf("configuration changed on failed write: %+v %v", saved, err)
	}

	status, custom := doJSON(t, "POST", srv.URL+"/api/agents", map[string]string{"name": "Custom", "command": "/bin/cat"})
	if status != http.StatusCreated {
		t.Fatal(status, custom)
	}
	if status, out := doJSON(t, "PUT", url, map[string]any{"agent_id": custom["id"], "prompt": ""}); status != 200 {
		t.Fatal(status, out)
	}
	remove := fmt.Sprintf("%s/api/agents/%v", srv.URL, custom["id"])
	if status, out := doJSON(t, "DELETE", remove, nil); status != http.StatusConflict || !strings.Contains(fmt.Sprint(out), "assistant") {
		t.Fatal(status, out)
	}
	if status, out := doJSON(t, "PUT", url, map[string]any{"agent_id": codex, "prompt": "/voice"}); status != 200 {
		t.Fatal(status, out)
	}
	if status, out := doJSON(t, "DELETE", remove, nil); status != http.StatusNoContent {
		t.Fatal(status, out)
	}
}

func TestAssistantConcurrentStart(t *testing.T) {
	srv, mgr, _ := newGlobalSessionServer(t)
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec cat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: bin})
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{"scope":"assistant","kind":"agent","terminal_only":true}`))
			w := httptest.NewRecorder()
			<-start
			srv.Config.Handler.ServeHTTP(w, r)
			results <- w
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.Code == http.StatusConflict {
		a, b = b, a
	}
	if a.Code != http.StatusCreated || b.Code != http.StatusConflict || len(mgr.ListAssistant()) != 1 {
		t.Fatalf("competing starts: %d %s, %d %s", a.Code, a.Body, b.Code, b.Body)
	}
}

func TestHeadlessAssistantPrompt(t *testing.T) {
	srv, mgr, _ := newGlobalSessionServer(t)
	bin := filepath.Join(t.TempDir(), "claude")
	// Like the browser fixture, the CLI won't display its composer until a
	// terminal answers a cursor query. No terminal is connected to the phone.
	script := `#!/bin/bash
stty -echo -icanon
printf '\033[6n'
IFS= read -rt 3 -d R report || exit 2
[[ $report == $'\033[1;1' ]] || exit 3
printf '\303'
sleep 0.05
printf '\251\033[6n'
IFS= read -rt 3 -d R report || exit 4
[[ $report == $'\033[1;2' ]] || exit 5
stty icanon
printf '\033[2J\033[H❯ '
IFS= read -r line || exit 6
# The temporary terminal must be gone after submitting the command.
stty -icanon
printf '\033[6n'
if IFS= read -rt 0.2 -d R report; then exit 7; fi
printf '\nreceived [%s]\n' "$line"
exec cat
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: bin})
	url := srv.URL + "/api/sessions"
	req := map[string]any{"kind": "agent", "scope": "assistant", "headless": true}
	status, info := doJSON(t, "POST", url, req)
	if status != http.StatusCreated || info["prompt_delivery"] != "submitted" {
		t.Fatal(status, info)
	}
	s, ok := mgr.Get(info["id"].(string))
	if !ok || s.Observation().Input != 1 {
		t.Fatal("terminal reports must not count as user input")
	}
	for deadline := time.Now().Add(time.Second); !strings.Contains(string(s.Snapshot()), "received [/voice call]"); {
		if time.Now().After(deadline) {
			t.Fatalf("got %q", s.Snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAssistantSession(t *testing.T) {
	srv, mgr, db := newGlobalSessionServer(t)
	path := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/bash
stty -echo
printf '❯ '
IFS= read -r line
printf '\nreceived [%s] [%s] [%s] [%s] [%s]\n' "$line" "$KAMACU_SESSION_ID" "$KAMACU_TASK_ID" "$ALSA_CONFIG_PATH" "$PWD"
exec cat
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALSA_CONFIG_PATH", "")
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: path, ALSAConfig: "/test/audio", Token: testHookToken, BaseURL: srv.URL})
	mgr.SetAgentReady(func(int64) error { return errors.New("monitoring disabled") })
	url := srv.URL + "/api/sessions"
	for _, bad := range []map[string]any{
		{"headless": true}, {"scope": "assistant", "kind": "agent", "headless": true, "terminal_only": true},
		{"scope": "assistant"}, {"scope": "assistant", "kind": "agent", "task_id": 22},
		{"scope": "assistant", "kind": "agent", "resume": true}, {"scope": "assistant", "kind": "agent", "send_description": true},
		{"scope": "assistant", "kind": "agent", "reattach_tmux_name": "test"}, {"terminal_only": true},
	} {
		if status, out := doJSON(t, "POST", url, bad); status != 400 {
			t.Fatal(status, out)
		}
	}
	req := map[string]any{"kind": "agent", "scope": "assistant"}
	status, info := doJSON(t, "POST", url, req)
	if status != 201 || info["assistant"] != true || info["global"] != nil || info["prompt_delivery"] != "submitted" {
		t.Fatal(status, info)
	}
	s, ok := mgr.Get(info["id"].(string))
	if !ok || len(mgr.ListGlobal()) != 0 || len(mgr.ListByTask(0)) != 0 {
		t.Fatal("assistant scope collided with other sessions")
	}
	dir, err := assistantDirectory(db, s.Info().AssistantID)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("received [/voice call] [%s] [0] [/test/audio] [%s]", info["id"], dir)
	for deadline := time.Now().Add(time.Second); !strings.Contains(string(s.Snapshot()), want); {
		if time.Now().After(deadline) {
			t.Fatalf("got %q, want %q", s.Snapshot(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if status, data := doJSON(t, "POST", url, req); status != 409 || s.Observation().Input != 1 {
		t.Fatal(status, data, s.Observation().Input)
	}
	if status, data := doJSONList(t, url+"?scope=assistant"); status != 200 || len(data) != 1 || data[0]["id"] != info["id"] {
		t.Fatal(status, data)
	}
	var empty bool
	if err := db.QueryRow("SELECT claude_session_id IS NULL FROM global_task").Scan(&empty); err != nil || !empty {
		t.Fatal("assistant changed Scratchpad resume ID", err)
	}
	putGlobalFolderRoot(t, srv)
	mgr.StopAllForScope()
	if s.Info().Status != session.StatusRunning {
		t.Fatal("closing Scratchpad stopped the assistant")
	}
	s.Stop()
	req["terminal_only"] = true
	status, info = doJSON(t, "POST", url, req)
	if status != 201 || info["prompt_delivery"] != nil || len(mgr.ListAssistant()) != 1 || info["id"] == s.Info().ID {
		t.Fatal(status, info)
	}
	current, ok := mgr.Get(info["id"].(string))
	if !ok || current.Observation().Input != 0 {
		t.Fatal("terminal-only launch submitted input")
	}
}

func TestAssistantCodexStartup(t *testing.T) {
	srv, mgr, db := newGlobalSessionServer(t)
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte(`#!/bin/bash
if [[ $1 == mcp ]]; then
  printf '%s' '[{"name":"kamacu","enabled":true,"transport":{"type":"stdio","command":"kamacu","args":["mcp","serve"]}}]'
  exit
fi
[[ $1 == --no-alt-screen && $* == *mcp_servers.kamacu.env_vars* && $* == *KAMACU_HOOK_TOKEN* ]] || exit 2
[[ $KAMACU_SESSION_ID && $KAMACU_HOOK_BASE && $KAMACU_HOOK_TOKEN && $KAMACU_TASK_ID == 0 ]] || exit 3
stty -echo
printf '• Starting MCP servers (1s • esc to interrupt)\n› Ask Codex to do anything'
if IFS= read -rt 0.6 early; then echo "early input: $early"; exit 4; fi
printf '\033[2J\033[H› Ask Codex to do anything'
IFS= read -r line
printf '\nreceived [%s]\n' "$line"
exec cat
`), 0700); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow("UPDATE agents SET command = ? WHERE engine = 'codex' RETURNING id", bin).Scan(&id); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{CodexMCPEnvArgs: codex.FeedbackEnvironmentArgs, Token: testHookToken, BaseURL: srv.URL})
	if status, out := doJSON(t, "PUT", srv.URL+"/api/assistant", map[string]any{"agent_id": id, "prompt": "/voice"}); status != 200 {
		t.Fatal(status, out)
	}
	status, info := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent", "scope": "assistant"})
	if status != 201 || info["prompt_delivery"] != "submitted" {
		t.Fatal(status, info)
	}
	s, ok := mgr.Get(info["id"].(string))
	if !ok {
		t.Fatal("missing assistant")
	}
	for deadline := time.Now().Add(time.Second); !strings.Contains(string(s.Snapshot()), "received [/voice]"); {
		if time.Now().After(deadline) {
			t.Fatalf("unexpected Codex input: %q", s.Snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s.Observation().Input != 1 {
		t.Fatal("duplicate startup input")
	}
}

func TestAssistantRespectsExplicitChoice(t *testing.T) {
	srv, mgr, db := newGlobalSessionServer(t)
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: filepath.Join(t.TempDir(), "missing")})
	if _, err := db.Exec("UPDATE agents SET command = '/bin/true' WHERE engine = 'codex'"); err != nil {
		t.Fatal(err)
	}
	h := sessionHandlers{db: db, mgr: mgr}
	cfg, err := h.loadAssistant(t.Context())
	if err != nil || cfg.Agent.Engine != "codex" || cfg.CommandAvailable == nil || !*cfg.CommandAvailable {
		t.Fatalf("default: %+v %v", cfg, err)
	}
	if _, err := h.assistantConversation(t.Context(), cfg.Agent); err != nil {
		t.Fatal(err)
	}
	// Installing another CLI later must not switch conversations.
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: "/bin/true"})
	if cfg, err := h.loadAssistant(t.Context()); err != nil || cfg.Agent.Engine != "codex" {
		t.Fatal("lost the original agent", cfg, err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: filepath.Join(t.TempDir(), "missing")})
	var id int64
	if err := db.QueryRow("SELECT id FROM agents WHERE engine='claude'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	status, info := doJSON(t, "PUT", srv.URL+"/api/assistant", map[string]any{"agent_id": id, "prompt": "/voice call"})
	if status != 200 || info["command_available"] != false || info["agent"].(map[string]any)["engine"] != "claude" {
		t.Fatal(status, info)
	}
	status, info = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent", "scope": "assistant"})
	if status != 409 || len(mgr.ListAssistant()) != 0 {
		t.Fatal(status, info)
	}
}
