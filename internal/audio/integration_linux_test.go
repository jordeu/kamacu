package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"kamacu/internal/session"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "__session" {
		if err := session.RunWorker(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type recovered struct {
	*session.Manager
	legacy string
}

func (r *recovered) AgentProcesses() map[string]int {
	ids := r.Manager.AgentProcesses()
	if _, ok := ids[r.legacy]; ok {
		ids[r.legacy] = 0
	}
	return ids
}

func tone(hz int) []byte {
	data := make([]byte, frameBytes)
	for i := 0; i < frameBytes/2; i++ {
		binary.LittleEndian.PutUint16(data[2*i:], uint16(int16(8000*math.Sin(2*math.Pi*float64(i*hz)/rate))))
	}
	return data
}

func peak(data []byte) int {
	level := 0
	for i := 0; i+1 < len(data); i += 2 {
		n := int(int16(binary.LittleEndian.Uint16(data[i:])))
		level = max(level, n, -n)
	}
	return level
}

// This test uses real PTYs, two sets of ALSA clients and an isolated
// PipeWire daemon. It never uses the desktop audio socket or hardware.
func audioFixture(t *testing.T, restart bool) (string, *linuxHost, *session.Manager, []string, []*session.Session) {
	t.Helper()
	if os.Getenv("KAMACU_AUDIO_TEST") != "1" {
		t.Skip("set KAMACU_AUDIO_TEST=1 with PipeWire, WirePlumber and alsa-utils installed")
	}
	dir, err := os.MkdirTemp("", "ka-audio-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "PIPEWIRE_RUNTIME_DIR"} {
		t.Setenv(key, dir)
	}
	for _, key := range []string{"ALSA_CONFIG_PATH", "PIPEWIRE_REMOTE", "PIPEWIRE_NODE", "PIPEWIRE_PROPS"} {
		t.Setenv(key, "")
	}
	m := session.NewManager()
	if err := os.WriteFile(filepath.Join(dir, "db"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.EnablePersistence(filepath.Join(dir, "db")); err != nil {
		t.Fatal(err)
	}
	var agents []*session.Session
	t.Cleanup(func() {
		for _, agent := range agents {
			agent.Stop()
		}
		m.DetachWorkers()
	})
	reg := &recovered{Manager: m}
	h, err := prepareHost(reg, dir)
	if err != nil {
		t.Fatal(err)
	}

	var ids []string
	for i := 1; i <= 2; i++ {
		if i == 2 {
			m.SetAgentConfig(session.AgentConfig{ALSAConfig: h.alsaConfig()})
		}
		path := filepath.Join(dir, fmt.Sprint(i))
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "tone"), slices.Repeat(tone(i*500), 1200), 0600); err != nil {
			t.Fatal(err)
		}
		s, err := m.Spawn(session.SpawnOpts{Kind: session.KindAgent, AgentEngine: "custom", TaskID: int64(i), Cwd: path, AgentArgs: []string{"/bin/sh", "-c", `
    read start
    if [ "$start" = cache ]; then exec python3 -u cached.py; fi
    arecord -t raw -q -c1 -r48000 -f S16_LE --buffer-time=40000 --period-time=10000 input &
    aplay -t raw -q -c1 -r48000 -f S16_LE --buffer-time=40000 --period-time=10000 tone &
    wait
  `}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			reg.legacy = s.Info().ID
		}
		ids = append(ids, s.Info().ID)
		agents = append(agents, s)
	}
	slices.Sort(ids)
	if c := h.status(); c.Existing != 1 || !c.CanAdopt {
		t.Fatalf("bad migration: %+v", c)
	}
	if restart {
		x, err := h.connect(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		x.release()
		h.close()
		prev := m.AgentProcesses()
		agents = nil
		m.DetachWorkers()
		m = session.NewManager()
		if err := m.EnablePersistence(filepath.Join(dir, "db")); err != nil {
			t.Fatal(err)
		}
		if err := m.RecoverWorkers(func(session.WorkerMeta) (bool, error) { return true, nil },
			func(_ session.WorkerMeta, s *session.Session) { agents = append(agents, s) }); err != nil {
			t.Fatal(err)
		}
		if len(agents) != 2 || !maps.Equal(prev, m.AgentProcesses()) {
			t.Fatal("restart changed live agents")
		}
		reg.Manager = m
		h, err = prepareHost(reg, dir)
		if err != nil {
			t.Fatal(err)
		}
		if h.graph != nil || h.status().Existing != 0 {
			t.Fatal("restart must preserve routing without automatically sharing")
		}
	}
	m.SetAgentConfig(session.AgentConfig{ALSAConfig: h.alsaConfig()})
	return dir, h, m, ids, agents
}

// Keep libasound loaded between device opens, as Claude does for dictation.
// The first default deliberately points at a nonexistent desktop server.
// A cached client can only reach the private graph via the per-process rule.
func TestPreviouslyOpenedAudio(t *testing.T) {
	dir, h, manager, _, agents := audioFixture(t, false)
	defer h.close()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python 3 is required to exercise the ALSA cache")
	}
	conf := fmt.Sprintf(`pcm.!default { type pipewire server %q }`, filepath.Join(dir, "no-desktop"))
	if err := os.WriteFile(filepath.Join(dir, ".asoundrc"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	const program = `import ctypes as c
pcm = c.c_void_p()
alsa = c.CDLL("libasound.so.2")
def capture():
    return alsa.snd_pcm_open(c.byref(pcm), b"default", 1, 0)
assert capture() < 0
print("cached")
input()
assert capture() == 0
# S16_LE, interleaved, mono, 48 kHz, 40 ms
assert alsa.snd_pcm_set_params(pcm, 2, 3, 1, 48000, 1, 40000) == 0
buf = (c.c_short * 960)()
while True:
    n = alsa.snd_pcm_readi(pcm, buf, len(buf))
    if n < 0:
        alsa.snd_pcm_prepare(pcm)
`
	if err := os.WriteFile(filepath.Join(dir, "1", "cached.py"), []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	legacy := agents[0]
	if err := legacy.WriteInput([]byte("cache\r")); err != nil {
		t.Fatal(err)
	}
	for !bytes.Contains(legacy.Snapshot(), []byte("cached")) {
		if ctx.Err() != nil {
			t.Fatalf("opening initial device: %s", legacy.Snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	x, err := h.connect(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer x.release()
	rules := h.migration().Cached
	id := legacy.Info().ID
	if len(rules) != 1 || rules[0].ID != id || rules[0].PID != manager.AgentProcesses()[id] {
		t.Fatalf("unexpected cached clients %+v", rules)
	}
	if err := legacy.WriteInput([]byte("open\r")); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case route := <-x.states:
			if slices.Equal(route.Listening, []string{id}) {
				return
			}
		case <-ctx.Done():
			t.Fatalf("cached client did not switch: %s", legacy.Snapshot())
		}
	}
}

func TestPrivateGraph(t *testing.T) {
	dir, h, m, ids, agents := audioFixture(t, true)
	defer h.close()
	original := m.AgentProcesses()
	for pass := 1; pass <= 2; pass++ {
		x, err := h.connect(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		if pass == 1 {
			for _, s := range agents {
				if err := s.WriteInput([]byte("go\r")); err != nil {
					t.Fatal(err)
				}
			}
		}
		until := time.After(3 * time.Second)
		var last state
		for !slices.Equal(last.Listening, ids) || !slices.Equal(last.Playing, ids) {
			select {
			case last = <-x.states:
				t.Log("routes", last)
			case <-x.failed:
				t.Fatal("graph died")
			case <-until:
				for _, s := range agents {
					t.Logf("test agent: %q", s.Snapshot())
				}
				t.Fatalf("incomplete routes %+v", last)
			}
		}
		track := func(i int) int {
			data, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(i), "input"))
			if err != nil {
				t.Fatal(err)
			}
			if len(data) < frameBytes*5 {
				t.Fatal("recorder returned no samples")
			}
			return peak(data[len(data)-frameBytes*5:])
		}
		played := 0
		for i := 0; i < 30; i++ {
			latest(x.mic, tone(750))
			time.Sleep(frameTime)
			select {
			case b := <-x.speaker:
				played = max(played, peak(b))
			default:
			}
		}
		if played < 3000 || track(1) < 3000 || track(2) < 3000 {
			t.Fatalf("missing signal speaker=%d mic1=%d mic2=%d", played, track(1), track(2))
		}
		x.release()
		time.Sleep(500 * time.Millisecond)
		if !maps.Equal(original, m.AgentProcesses()) {
			t.Fatal("agents changed between toggles")
		}
		if track(1) != 0 || track(2) != 0 {
			t.Fatalf("leaked old audio %d %d", track(1), track(2))
		}
	}
}

func TestDeviceLossAndNewAgent(t *testing.T) {
	dir, h, m, _, agents := audioFixture(t, false)
	defer h.close()
	h.watch()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	x, err := h.connect(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	original := m.AgentProcesses()
	out, err := privateCommand(ctx, h.dir, "pw-dump", "-N").Output()
	var objects []object
	if err != nil || json.Unmarshal(out, &objects) != nil {
		t.Fatal("could not enumerate private devices", err)
	}
	for _, entry := range objects {
		if entry.Info != nil && entry.Info.Props["node.name"] == "kamacu.mic" && entry.Type == "PipeWire:Interface:Node" {
			if err := privateCommand(ctx, h.dir, "pw-cli", "destroy", fmt.Sprint(entry.ID)).Run(); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	select {
	case <-x.failed:
	case <-ctx.Done():
		t.Fatal("sharing survived device removal")
	}
	x.release()
	if !maps.Equal(original, m.AgentProcesses()) {
		t.Fatal("lost agent during device removal")
	}
	x, err = h.connect(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Spawn(session.SpawnOpts{Kind: session.KindAgent, AgentEngine: "custom", TaskID: 3, Cwd: dir,
		AgentArgs: []string{"arecord", "-q", "-c1", "-f", "S16_LE", "-r48000", "-t", "raw", "new-input"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
listening:
	for {
		select {
		case route := <-x.states:
			if slices.Equal(route.Listening, []string{s.Info().ID}) {
				break listening
			}
		case <-ctx.Done():
			t.Fatal("new session did not start listening", string(s.Snapshot()))
		}
	}
	x.release()
	s.Stop()
	for _, agent := range agents {
		agent.Stop()
	}
	for ctx.Err() == nil {
		_, err1 := os.Stat(h.route())
		_, err2 := os.Stat(h.legacyPath)
		if os.IsNotExist(err1) && os.IsNotExist(err2) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("routes left behind")
}

func TestFailedAdoptionPreservesRoute(t *testing.T) {
	_, h, _, _, _ := audioFixture(t, false)
	defer h.close()
	if err := os.MkdirAll(filepath.Dir(h.legacyPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.legacyPath, []byte("# user\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.connect(t.Context(), true); err == nil {
		t.Fatal("overwrote user config")
	}
	if _, err := os.Stat(h.route()); !os.IsNotExist(err) || h.graph != nil {
		t.Fatal("failed attempt enabled browser routing")
	}
}

func TestAudioLeavesUnrelatedAppsAlone(t *testing.T) {
	dir, h, _, _, _ := audioFixture(t, false)
	defer h.close()
	// A file-backed simulated desktop device lets us detect accidental
	// routing changes without playing anything or accessing a sound card.
	testFile := filepath.Join(dir, "desktop.raw")
	conf := fmt.Sprintf(`pcm.!default { type file slave.pcm "null" file %q format "raw" }`, testFile)
	if err := os.WriteFile(filepath.Join(dir, ".asoundrc"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KAMACU_SESSION_ID", "unrelated")
	check := func(desktop bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "aplay", "-q", "-t", "raw", "-c1", "-f", "S16_LE", "-r48000")
		msg := tone(300)
		cmd.Stdin = bytes.NewReader(msg)
		out, err := cmd.CombinedOutput()
		if !desktop {
			_, fileErr := os.Stat(testFile)
			if err == nil || ctx.Err() != nil || !os.IsNotExist(fileErr) {
				t.Fatalf("missing private device allowed desktop playback: %v %v %s", err, fileErr, out)
			}
			return
		}
		if err != nil {
			t.Fatalf("desktop device failed %v %s", err, out)
		}
		data, err := os.ReadFile(testFile)
		if err != nil || !bytes.HasPrefix(data, msg) {
			t.Fatalf("desktop audio was redirected: %v", err)
		}
		if err := os.Remove(testFile); err != nil {
			t.Fatal(err)
		}
	}
	// Before opting in, a prepared agent retains its local defaults.
	t.Setenv("ALSA_CONFIG_PATH", h.alsaConfig())
	check(true)
	if err := os.Unsetenv("ALSA_CONFIG_PATH"); err != nil {
		t.Fatal(err)
	}
	x, err := h.connect(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	check(true)
	x.release()
	check(true)
	// If the daemon crashes, both launch paths must fail closed even when
	// a working desktop device would otherwise be available.
	h.stopGraph()
	t.Setenv("KAMACU_SESSION_ID", h.legacyIDs()[0])
	check(false)
	t.Setenv("KAMACU_SESSION_ID", "prepared")
	t.Setenv("ALSA_CONFIG_PATH", h.alsaConfig())
	check(false)
}

func TestLostBrowserExpires(t *testing.T) {
	if os.Getenv("KAMACU_AUDIO_TEST") != "1" {
		t.Skip("set KAMACU_AUDIO_TEST=1 for the real heartbeat timeout")
	}
	_, host, url := socketFixture(t)
	c := openSocket(t, url)
	ctx, cancel := context.WithTimeout(t.Context(), timeout+3*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"start"}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	// The network stays up but the tab stops sending heartbeats or samples.
	select {
	case <-host.released:
	case <-ctx.Done():
		t.Fatal("an abandoned browser kept control of the microphone")
	}
}
