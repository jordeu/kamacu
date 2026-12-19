package audio

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type registryFixture struct {
	dir    string
	agents map[string]int
}

func (r registryFixture) WorkerDirectory() string        { return r.dir }
func (r registryFixture) AgentProcesses() map[string]int { return r.agents }
func (registryFixture) Changes() <-chan struct{}         { return nil }

func testHost(t *testing.T) *linuxHost {
	t.Helper()
	dir, err := os.MkdirTemp("", "kamacu-audio-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h, err := prepareHost(registryFixture{dir: dir, agents: map[string]int{}}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.close)
	return h
}

func TestMigrationConfig(t *testing.T) {
	h := testHost(t)
	agents := h.sessions.AgentProcesses()
	active := uuid.NewString()
	agents[active] = 110
	if _, err := os.Stat(h.route()); !os.IsNotExist(err) {
		t.Fatal("route enabled before user action")
	}
	if _, err := os.Stat(h.legacyPath); !os.IsNotExist(err) {
		t.Fatal("user ALSA config changed at startup")
	}
	if c := h.status(); !c.Available || c.Existing != 0 {
		t.Fatal(c)
	}
	old := uuid.NewString()
	agents[old] = 0
	if c := h.status(); c.Existing != 1 || !c.CanAdopt {
		t.Fatal(c)
	}
	if err := h.install(h.legacyIDs()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(h.legacyPath)
	if err != nil || !strings.Contains(string(data), old) || strings.Contains(string(data), active) {
		t.Fatalf("incorrect scope %q %v", data, err)
	}
	if c := h.status(); c.Existing != 0 {
		t.Fatal(c)
	}
	if err := replaceFile(h.route(), h.routingConfig()); err != nil {
		t.Fatal(err)
	}
	// Recovery recognizes the precise files it created, without overwriting them.
	restored, err := prepareHost(h.sessions, h.dir+"/..")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	if c := restored.status(); c.Existing != 0 {
		t.Fatal(c)
	}
	delete(agents, old)
	restored.cleanup()
	if _, err := os.Stat(h.legacyPath); !os.IsNotExist(err) {
		t.Fatal("left user hook behind")
	}
	if _, err := os.Stat(h.route()); err != nil {
		t.Fatal("removed a live session's route")
	}
	delete(agents, active)
	restored.cleanup()
	if _, err := os.Stat(h.route()); !os.IsNotExist(err) {
		t.Fatal("route still present after last session")
	}
}

func TestPreserveUserConfig(t *testing.T) {
	for _, kind := range []string{"existing", "identical", "edited", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			h := testHost(t)
			old := uuid.NewString()
			h.sessions.AgentProcesses()[old] = 0
			data := "# private config\n"
			if err := os.MkdirAll(filepath.Dir(h.legacyPath), 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "edited":
				if err := h.install([]string{old}); err != nil {
					t.Fatal(err)
				}
				data = h.legacyConfig([]string{old}) + data
				if err := os.WriteFile(h.legacyPath, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			case "existing", "identical":
				if kind == "identical" {
					data = h.legacyConfig([]string{old})
				}
				if err := os.WriteFile(h.legacyPath, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				target := filepath.Join(h.dir, "own-file")
				data = h.legacyConfig([]string{old})
				if err := os.WriteFile(target, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, h.legacyPath); err != nil {
					t.Fatal(err)
				}
			}
			if c := h.status(); c.Existing != 1 || c.CanAdopt {
				t.Fatal(c)
			}
			if err := h.install([]string{old}); err == nil {
				t.Fatal("replaced existing configuration")
			}
			delete(h.sessions.AgentProcesses(), old)
			h.cleanup()
			if b, err := os.ReadFile(h.legacyPath); err != nil || string(b) != data {
				t.Fatal("changed user config", err)
			}
		})
	}
}

func TestRejectImpersonatedAudio(t *testing.T) {
	// The process declares a matching application PID but lacks socket credentials.
	// Inject both directions and ensure the entire graph is muted.
	h := testHost(t)
	h.sessions.AgentProcesses()[uuid.NewString()] = 123
	g := make(topology)
	var batch []object
	msg := `[
 {"id":1,"type":"PipeWire:Interface:Client","info":{"props":{"application.process.id":123,"pipewire.sec.pid":0}}},
 {"id":2,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"kamacu.mic"}}},
 {"id":3,"type":"PipeWire:Interface:Node","info":{"props":{"client.id":1}}},
 {"id":4,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"kamacu.speaker"}}},
 {"id":5,"type":"PipeWire:Interface:Link","info":{"state":"active","input-node-id":3,"output-node-id":2}},
 {"id":6,"type":"PipeWire:Interface:Link","info":{"state":"active","input-node-id":4,"output-node-id":3}}
 ]`
	if err := json.Unmarshal([]byte(msg), &batch); err != nil {
		t.Fatal(err)
	}
	g.update(batch)
	if s := g.routes(h.sessions); s.Warning == "" || len(s.Playing) > 0 || len(s.Listening) > 0 {
		t.Fatalf("unverified client was granted audio %+v", s)
	}
	g.update([]object{{ID: 5}, {ID: 6}})
	if s := g.routes(h.sessions); s.Warning != "" {
		t.Fatal("failed to clear disconnected client")
	}
}

func TestMicrophoneBuffersBriefJitter(t *testing.T) {
	q := make(chan []byte, 5)
	var b jitterBuffer
	read := func(want byte) {
		t.Helper()
		if got := b.read(q, []byte{0})[0]; got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
	}
	read(0)
	q <- []byte{1}
	read(0)
	q <- []byte{2}
	read(1)
	q <- []byte{3}
	read(2)
	q <- []byte{4}
	read(3)
	read(4)
	read(0)
	// A lone frame after underrun still plays within 20 ms.
	q <- []byte{5}
	read(0)
	read(5)
	read(0)
}

func TestRemoveCachedRulesIndividually(t *testing.T) {
	h := testHost(t)
	a := cachedClient{uuid.NewString(), 7351, "example"}
	b := cachedClient{uuid.NewString(), 7352, "example"}
	agents := h.sessions.AgentProcesses()
	agents[a.ID], agents[b.ID] = 0, 0
	m := migration{Sessions: h.legacyIDs(), Cached: []cachedClient{a, b}}
	if err := h.publish(m); err != nil {
		t.Fatal(err)
	}
	first, second := h.clientFile(a), h.clientFile(b)
	if c := h.status(); c.Existing != 0 || !first.intact() || !second.intact() {
		t.Fatalf("missing client rules %+v", c)
	}
	delete(agents, a.ID)
	h.cleanup()
	if _, err := os.Lstat(first.path); !os.IsNotExist(err) || !second.intact() || !h.alsaFile(m).intact() {
		t.Fatal("incorrect cleanup when the first client exited")
	}
	if err := os.WriteFile(second.path, []byte("# manually changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := h.status(); c.Existing != 1 || c.CanAdopt {
		t.Fatal(c)
	}
	delete(agents, b.ID)
	h.cleanup()
	if body, err := os.ReadFile(second.path); err != nil || string(body) != "# manually changed" {
		t.Fatal("edited rule was removed")
	}
	for _, path := range []string{h.legacyPath, h.legacyRecord()} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("left ownership record or ALSA file behind")
		}
	}
}
