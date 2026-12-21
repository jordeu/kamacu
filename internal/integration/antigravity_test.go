package integration

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestAntigravityEmptyConfigAndUserFiles(t *testing.T) {
	for _, initial := range []string{"", `{"mcpServers":{"other":{"command":"other"}}}`} {
		m := testManager(t)
		dir := filepath.Join(m.home, ".gemini", "config")
		config := filepath.Join(dir, "mcp_config.json")
		instructions := filepath.Join(dir, "AGENTS.md")
		write(t, config, []byte(initial))
		user := []byte("Use Go.\n")
		write(t, instructions, user)
		out, err := m.Enable(t.Context(), "antigravity")
		if err != nil || !out.Available || !out.Managed || !out.Enabled {
			t.Fatal(out, err)
		}
		var servers struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		}
		if err := json.Unmarshal(read(t, config), &servers); err != nil {
			t.Fatal(err)
		}
		if got := string(servers.Servers["kamacu"]); got != `{"args":["mcp","serve"],"command":"/usr/local/bin/kamacu"}` {
			t.Fatal(got)
		}
		if _, err := m.Disable(t.Context(), "antigravity"); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(read(t, instructions), user) || (initial != "" && !bytes.Contains(read(t, config), []byte(`"other"`))) {
			t.Fatal("user configuration changed")
		}
	}
}

func TestAntigravityPreservesConflictingRegistration(t *testing.T) {
	for _, setting := range []string{`"disabled":true`, `"env":{"KAMACU_TASK_ID":"stale"}`} {
		m := testManager(t)
		config := filepath.Join(m.home, ".gemini", "config", "mcp_config.json")
		existing := []byte(`{"mcpServers":{"kamacu":{"command":"/usr/local/bin/kamacu","args":["mcp","serve"],` + setting + `}}}`)
		write(t, config, existing)
		if out, err := m.Enable(t.Context(), "antigravity"); err == nil || out.Enabled || !bytes.Equal(read(t, config), existing) {
			t.Fatalf("changed conflicting registration: %+v %v", out, err)
		}
	}
}
