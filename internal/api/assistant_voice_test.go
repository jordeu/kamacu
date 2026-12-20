package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/codex"
	"kamacu/internal/session"
)

func waitVoiceScreen(t *testing.T, s *session.Session, text string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !strings.Contains(s.Observation().Screen, text); {
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %q, got %q", text, s.Observation().Screen)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAssistantVoiceRestart(t *testing.T) {
	for _, tc := range []struct{ engine, prompt, composer, hangup string }{
		{"claude", "/voice call", "❯ ", "ctrl+x h to hang up"},
		{"codex", "/voice", "› Ask Codex to do anything", "Voice active"},
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force=%t", tc.engine, force), func(t *testing.T) {
				srv, mgr, db := newGlobalSessionServer(t)
				bin := filepath.Join(t.TempDir(), tc.engine)
				script := `#!/bin/bash
if [[ $1 == mcp ]]; then echo '[]'; exit; fi
stty -echo
printf '%s' 'COMPOSER'
IFS= read -r line || exit 1
[[ $line == 'COMMAND' ]] || exit 2
STOP
touch "$0.ended"
printf '\033[2J\033[HCall ended after a long silence.\n%s' 'COMPOSER'
IFS= read -r line || exit 3
printf '\nrestarted [%s]\n' "$line"
exec cat
`
				stop := ""
				if force {
					stop = "printf '\\n" + tc.hangup + "\\n'\n"
					if tc.engine == "claude" {
						stop += `stty -icanon
IFS= read -rN2 keys || exit 4
[[ $keys == $'\x18h' ]] || exit 5
stty icanon`
					} else {
						stop += `IFS= read -r stop || exit 4
[[ $stop == '/voice stop' ]] || exit 5`
					}
				}
				script = strings.NewReplacer("COMPOSER", tc.composer, "COMMAND", tc.prompt, "STOP", stop).Replace(script)
				if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				var agentID int64
				if err := db.QueryRow("UPDATE agents SET command=? WHERE engine=? RETURNING id", bin, tc.engine).Scan(&agentID); err != nil {
					t.Fatal(err)
				}
				mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: bin, CodexMCPEnvArgs: codex.FeedbackEnvironmentArgs, Token: testHookToken, BaseURL: srv.URL})
				if status, out := doJSON(t, "PUT", srv.URL+"/api/assistant", map[string]any{"agent_id": agentID, "prompt": tc.prompt}); status != 200 {
					t.Fatal(status, out)
				}
				AssistantVoiceRoutes(srv.Config.Handler.(*http.ServeMux), mgr, db, func(connection, id string) (bool, bool, bool) {
					if connection != "current" {
						return false, false, false
					}
					_, err := os.Stat(bin + ".ended")
					active := force && os.IsNotExist(err)
					return active, active, true
				})
				status, info := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent", "scope": "assistant", "headless": true})
				if status != 201 || info["prompt_delivery"] != "submitted" {
					t.Fatal(status, info)
				}
				id := info["id"].(string)
				s, ok := mgr.Get(id)
				if !ok {
					t.Fatal("missing assistant")
				}
				if force {
					waitVoiceScreen(t, s, tc.hangup)
				} else {
					waitVoiceScreen(t, s, "Call ended")
				}
				endpoint := srv.URL + "/api/assistant/voice/restart"
				req := map[string]any{"session_id": id, "connection": "old", "force": false}
				if status, out := doJSON(t, "POST", endpoint, req); status != 409 {
					t.Fatal(status, out)
				}
				req["connection"] = "current"
				req["prompt"] = "/another-command"
				if status, out := doJSON(t, "POST", endpoint, req); status != 400 {
					t.Fatal(status, out)
				}
				delete(req, "prompt")
				if force {
					if status, out := doJSON(t, "POST", endpoint, req); status != 200 || out["prompt_delivery"] != "not_ready" {
						t.Fatal(status, out)
					}
					req["force"] = true
				}
				if s.Observation().Input != 1 {
					t.Fatal("refusal wrote input")
				}
				if status, out := doJSON(t, "POST", endpoint, req); status != 200 || out["prompt_delivery"] != "submitted" {
					t.Fatal(status, out, s.Observation().Screen)
				}
				waitVoiceScreen(t, s, "restarted ["+tc.prompt+"]")
				if status, out := doJSON(t, "POST", endpoint, req); status != 200 || out["prompt_delivery"] != "not_ready" {
					t.Fatal(status, out)
				}
				count := uint64(2)
				if force {
					count++
				}
				if s.Observation().Input != count || len(mgr.ListAssistant()) != 1 || mgr.ListAssistant()[0].ID != id {
					t.Fatal("wrong session or duplicate input")
				}
				s.Stop()
				if status, out := doJSON(t, "POST", endpoint, req); status != 409 {
					t.Fatal(status, out)
				}
			})
		}
	}
}
