package audio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"kamacu/internal/session"
)

type registry interface {
	AgentProcesses() map[string]int
	WorkerDirectory() string
	Changes() <-chan struct{}
}

// The server owns an isolated graph. The public desktop graph, its default
// devices, and its session manager are never modified.
type linuxHost struct {
	sessions   registry
	dir        string
	legacyPath string
	mu         sync.Mutex
	graph      *graph
	closed     chan struct{}
	wg         sync.WaitGroup
}

func newBackend(m *session.Manager) (backend, string) {
	if os.Getenv("ALSA_CONFIG_PATH") != "" || os.Getenv("PIPEWIRE_REMOTE") != "" || os.Getenv("PIPEWIRE_NODE") != "" {
		return nil, "This server already overrides the ALSA or PipeWire device."
	}
	for _, bin := range []string{"pipewire", "wireplumber", "pw-dump"} {
		if _, err := exec.LookPath(bin); err != nil {
			return nil, "Browser audio requires PipeWire, WirePlumber and pw-dump on the server."
		}
	}
	if _, err := os.Stat("/usr/share/alsa/alsa.conf"); err != nil || !hasALSAPlugin() {
		return nil, "Browser audio requires ALSA with the PipeWire plugin."
	}
	config, err := os.UserConfigDir()
	if err != nil || m.WorkerDirectory() == "" {
		return nil, "No private session directory for browser audio."
	}
	h, err := prepareHost(m, config)
	if err != nil {
		slog.Warn("browser audio unavailable", "error", err)
		return nil, "Could not prepare the private audio directory."
	}
	return h, ""
}

// ALSA loads the PipeWire PCM plugin at device-open time. The server and
// command-line utilities can be installed without it.
func hasALSAPlugin() bool {
	const plugin = "libasound_module_pcm_pipewire.so"
	if dir := os.Getenv("ALSA_PLUGIN_DIR"); dir != "" {
		fi, err := os.Stat(filepath.Join(dir, plugin))
		return err == nil && fi.Mode().IsRegular()
	}
	for _, root := range []string{"/usr/lib*/alsa-lib", "/usr/lib/*/alsa-lib", "/usr/local/lib*/alsa-lib", "/usr/local/lib/*/alsa-lib"} {
		if matches, _ := filepath.Glob(filepath.Join(root, plugin)); len(matches) > 0 {
			return true
		}
	}
	return false
}

func prepareHost(m registry, config string) (*linuxHost, error) {
	h := &linuxHost{sessions: m, dir: filepath.Join(m.WorkerDirectory(), "audio"), legacyPath: filepath.Join(config, "alsa", "asoundrc"), closed: make(chan struct{})}
	if strings.ContainsAny(h.dir, "\n\r:") || len(h.socket()) >= 108 {
		return nil, errors.New("unsupported audio path")
	}
	if err := os.Mkdir(h.dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	fi, err := os.Lstat(h.dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil, errors.New("audio directory must be private")
	}
	// ALSA runs these load hooks in order when an application opens audio.
	// Absent a route, new agents see their normal system and user settings.
	cfg := fmt.Sprintf("</usr/share/alsa/alsa.conf>\n@hooks [ { func load files [ %q ] errors false } ]\n", h.route())
	if err := replaceFile(h.alsaConfig(), cfg); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *linuxHost) alsaConfig() string   { return filepath.Join(h.dir, "agent.conf") }
func (h *linuxHost) route() string        { return filepath.Join(h.dir, "route.conf") }
func (h *linuxHost) socket() string       { return filepath.Join(h.dir, "pipewire-0") }
func (h *linuxHost) legacyRecord() string { return filepath.Join(h.dir, "legacy.json") }

// An explicit private server prevents falling back to hardware, even when
// the browser disconnects or the daemon is down. ALSA opens both directions.
func (h *linuxHost) routingConfig() string {
	return fmt.Sprintf("pcm.!default { type pipewire server %q capture_node \"kamacu.mic\" playback_node \"kamacu.speaker\" }\n", h.socket())
}

func replaceFile(path, body string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".kamacu-audio-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(body); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (h *linuxHost) connect(ctx context.Context, adopt bool) (*exchange, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.graph != nil && h.graph.stopped() {
		h.stopGraph()
	}
	created := h.graph == nil
	if created {
		g, err := startGraph(ctx, h.dir, h.sessions)
		if err != nil {
			slog.Warn("starting browser audio", "error", err)
			return nil, err
		}
		h.graph = g
	}
	// A refused or failed migration must leave a previously local agent
	// using its original devices. Publish the route only after setup succeeds.
	installed := false
	connected := false
	defer func() {
		if !connected {
			if installed {
				h.cleanupMigration(nil)
			}
			if created {
				h.stopGraph()
			}
		}
	}()
	if adopt && h.status().Existing > 0 {
		ids := h.legacyIDs()
		if len(ids) > 0 {
			if err := h.install(ids); err != nil {
				return nil, setupError("Could not include earlier sessions. Your existing ALSA settings were preserved.")
			}
			installed = true
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := replaceFile(h.route(), h.routingConfig()); err != nil {
		return nil, err
	}
	// Invalidate alsa-lib's cache for programs which opened a device before
	// the route existed and keep the library loaded across calls.
	now := time.Now()
	_ = os.Chtimes(h.alsaConfig(), now, now)
	g := h.graph
	x := newExchange()
	x.failed = g.done
	x.release = func() {
		g.current.CompareAndSwap(x, nil)
		h.cleanup()
	}
	g.current.Store(x)
	connected = true
	return x, nil
}

func (h *linuxHost) stopGraph() {
	if g := h.graph; g != nil {
		g.stop()
		h.graph = nil
	}
}

// Begin watching only after RecoverSessions has reattached live workers.
func (h *linuxHost) watch() {
	h.wg.Go(func() {
		for {
			changed := h.sessions.Changes()
			h.cleanup()
			select {
			case <-h.closed:
				return
			case <-changed:
			}
		}
	})
}

func (h *linuxHost) cleanup() {
	h.mu.Lock()
	defer h.mu.Unlock()
	agents := h.sessions.AgentProcesses()
	h.cleanupMigration(agents)
	if len(agents) == 0 && (h.graph == nil || h.graph.current.Load() == nil) {
		h.stopGraph()
		_ = os.Remove(h.route())
	}
}

func (h *linuxHost) close() {
	close(h.closed)
	h.wg.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopGraph()
}
