package audio

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/google/uuid"
)

// Old workers cannot have ALSA_CONFIG_PATH inserted into their environment.
// Only after an explicit browser opt-in, create a user-level load hook scoped
// to their exact session UUIDs. No user-supplied path is evaluated by ALSA.
func (h *linuxHost) legacyConfig(ids []string) string {
	var b strings.Builder
	b.WriteString("# Kamacu audio for pre-upgrade agents. Removed when these agents exit.\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "kamacu_routes.%s %q\n", id, h.route())
	}
	b.WriteString(`@hooks [
  { func load files [
    { @func refer name {
        @func concat strings [ "kamacu_routes." { @func getenv vars [ KAMACU_SESSION_ID ] default "none" } ]
      } default "/dev/null" }
  ] errors false }
]
`)
	return b.String()
}

func (h *linuxHost) legacyIDs() []string {
	var ids []string
	for id, pid := range h.sessions.AgentProcesses() {
		if pid == 0 && uuid.Validate(id) == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// Some running agents keep alsa-lib's global settings cached across device
// opens. The PipeWire plugin still loads its client rules on each open.
// Match only the exact old PTY leader and executable. New call helpers use
// the session-scoped ALSA hook above, independent of their changing PIDs.
type cachedClient struct {
	ID     string
	PID    int
	Binary string
}

type migration struct {
	Sessions []string
	Cached   []cachedClient
}

// Only run on explicit adoption. Identify old leaders by the worker's
// private listener before checking for an already loaded ALSA library.
func (h *linuxHost) cachedClients(ids []string) []cachedClient {
	agents := make(map[string]int, len(ids))
	for _, id := range ids {
		agents[id] = 0
	}
	sockets := legacySockets(agents, h.sessions.WorkerDirectory())
	if len(sockets) == 0 {
		return nil
	}
	var result []cachedClient
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		if info, err := entry.Info(); err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		parent, leader := parentProcess(pid)
		if !leader {
			continue
		}
		id := workerOwner(parent, sockets)
		if id == "" {
			continue
		}
		proc := filepath.Join("/proc", entry.Name())
		exe, err := os.Readlink(filepath.Join(proc, "exe"))
		if err != nil || !usesALSA(proc) {
			continue
		}
		binary := filepath.Base(strings.TrimSuffix(exe, " (deleted)"))
		// In PipeWire rules, ! and ~ introduce pattern modifiers.
		if binary == "" || strings.HasPrefix(binary, "!") || strings.HasPrefix(binary, "~") {
			continue
		}
		result = append(result, cachedClient{id, pid, binary})
		if len(result) == len(ids) {
			break
		}
	}
	return result
}

func usesALSA(proc string) bool {
	f, err := os.Open(filepath.Join(proc, "maps"))
	if err != nil {
		return false
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		if bytes.Contains(scan.Bytes(), []byte("/libasound.so.")) {
			return true
		}
	}
	return false
}

type userFile struct {
	path, body string
}

func (h *linuxHost) alsaFile(m migration) userFile {
	return userFile{h.legacyPath, h.legacyConfig(m.Sessions)}
}

func (h *linuxHost) clientFile(c cachedClient) userFile {
	config := filepath.Dir(filepath.Dir(h.legacyPath))
	name := filepath.Join(config, "pipewire", "client.conf.d", "99-kamacu-"+c.ID+".conf")
	body := fmt.Sprintf(`# Kamacu audio for a running agent. Removed when it exits.
alsa.rules = [
  { matches = [ { application.process.id = "%d" application.process.binary = %q } ]
    actions = { update-props = { remote.name = %q } }
  }
]
`, c.PID, c.Binary, h.socket())
	return userFile{name, body}
}

// Publish atomically and never replace a file or symlink.
func (file userFile) create() error {
	dir := filepath.Dir(file.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".kamacu-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(file.body); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Link(f.Name(), file.path)
}

func (file userFile) intact() bool {
	f, err := os.OpenFile(file.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != int64(len(file.body)) {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(f, fi.Size()+1))
	return err == nil && string(body) == file.body
}

func (file userFile) remove() {
	if file.intact() {
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			slog.Warn("removing temporary agent audio settings", "error", err)
		}
	}
}

// A private ownership record is required in addition to an exact content
// match. Never treat a user-provided configuration as ours.
func (h *linuxHost) migration() migration {
	raw, err := os.ReadFile(h.legacyRecord())
	var m migration
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return migration{}
	}
	for _, id := range m.Sessions {
		if uuid.Validate(id) != nil {
			return migration{}
		}
	}
	for _, c := range m.Cached {
		if c.PID <= 1 || !slices.Contains(m.Sessions, c.ID) {
			return migration{}
		}
	}
	return m
}

func (h *linuxHost) install(ids []string) error {
	return h.publish(migration{Sessions: ids, Cached: h.cachedClients(ids)})
}

func (h *linuxHost) publish(m migration) error {
	files := []userFile{h.alsaFile(m)}
	for _, c := range m.Cached {
		files = append(files, h.clientFile(c))
	}
	for _, file := range files {
		if _, err := os.Lstat(file.path); !os.IsNotExist(err) {
			return os.ErrExist
		}
	}
	record, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := (userFile{h.legacyRecord(), string(record)}).create(); err != nil {
		return err
	}
	for i, file := range files {
		if err := file.create(); err != nil {
			for _, created := range files[:i] {
				created.remove()
			}
			_ = os.Remove(h.legacyRecord())
			return err
		}
	}
	return nil
}

func (h *linuxHost) status() capabilities {
	c := capabilities{Available: true}
	ids := h.legacyIDs()
	if len(ids) == 0 {
		return c
	}
	c.Existing = len(ids)
	m := h.migration()
	if len(m.Sessions) == 0 {
		_, err := os.Lstat(h.legacyPath)
		c.CanAdopt = os.IsNotExist(err)
		return c
	}
	if !h.alsaFile(m).intact() {
		return c
	}
	for _, id := range ids {
		if slices.Contains(m.Sessions, id) {
			c.Existing--
		}
	}
	for _, client := range m.Cached {
		if slices.Contains(ids, client.ID) && !h.clientFile(client).intact() {
			c.Existing++
		}
	}
	return c
}

func (h *linuxHost) cleanupMigration(agents map[string]int) {
	m := h.migration()
	if len(m.Sessions) == 0 {
		return
	}
	for _, client := range m.Cached {
		if _, alive := agents[client.ID]; !alive {
			h.clientFile(client).remove()
		}
	}
	for _, id := range m.Sessions {
		if _, alive := agents[id]; alive {
			return
		}
	}
	h.alsaFile(m).remove()
	_ = os.Remove(h.legacyRecord())
}
