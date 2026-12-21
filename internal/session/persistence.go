package session

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"kamacu/internal/observation"
)

type workerPool struct {
	dir        string
	lock       *os.File
	executable string
	systemd    bool
	closed     chan struct{}
	readers    sync.WaitGroup
}

// EnablePersistence takes an exclusive server lock before discovery. Two
// servers must never both publish inbox actions or drive the same terminal.
// The lock belongs to serve, not the workers, and is released on process exit.
func (m *Manager) EnablePersistence(dbPath string) error {
	path, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	dir := path + ".sessions"
	// Darwin's sockaddr_un has room for only 103 pathname bytes. Use a
	// private, deterministic short path for deeply nested database paths.
	if len(dir)+len("/00000000-0000-0000-0000-000000000000.sock") > 103 {
		sum := sha256.Sum256([]byte(path))
		dir = fmt.Sprintf("/tmp/kamacu-%d-%x", os.Getuid(), sum[:16])
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	lock := os.NewFile(uintptr(fd), dir)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || int(stat.Uid) != os.Getuid() || stat.Mode&0077 != 0 {
		lock.Close()
		return fmt.Errorf("session directory must be private and owned by this user: %s", dir)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return fmt.Errorf("locking sessions (is another server using this database?): %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		lock.Close()
		return err
	}
	m.workers = &workerPool{dir: dir, lock: lock, executable: exe, systemd: inUserService(), closed: make(chan struct{})}
	return nil
}

// setsid handles a foreground server or launchd process group. A systemd
// user service also needs a separate scope: restart kills its entire cgroup.
func inUserService() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	data, _ := os.ReadFile("/proc/self/cgroup")
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(line, "/user@") && strings.HasSuffix(line, ".service") && !strings.HasPrefix(filepath.Base(line), "user@") {
			return true
		}
	}
	return false
}

// DetachWorkers closes only this server's subscriptions. It never signals a PTY.
func (m *Manager) DetachWorkers() {
	if m.workers == nil {
		return
	}
	close(m.workers.closed)
	m.mu.Lock()
	for _, s := range m.sessions {
		if s.remote != nil {
			s.remote.disconnect()
		}
	}
	m.mu.Unlock()
	m.workers.readers.Wait()
	_ = m.workers.lock.Close()
}

func (m *Manager) spawnWorker(launch workerLaunch) (*Session, error) {
	p := m.workers
	socket := filepath.Join(p.dir, launch.Meta.Info.ID+".sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	file, err := listener.File()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Queue the launch before handing the listener to the child. Recovery
	// connections can only arrive after this one and cannot start a second PTY.
	conn, err := net.DialTimeout("unix", socket, workerTimeout)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(p.executable, "__session")
	if p.systemd {
		cmd = exec.Command("systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit=kamacu-"+launch.Meta.Info.ID, p.executable, "__session")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = stripKamacuEnv(os.Environ())
	if launch.Meta.Info.IsolationID != "" {
		cmd.Dir = launch.Dir
		cmd.Env = append([]string(nil), launch.Env...)
		if p.systemd {
			for _, name := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
				if value := os.Getenv(name); value != "" {
					cmd.Env = append(cmd.Env, name+"="+value)
				}
			}
		}
	}
	cmd.Stdin = file
	if err := cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	go cmd.Wait()
	listener.SetUnlinkOnClose(false)
	_ = listener.Close()
	_ = file.Close()
	_ = conn.SetDeadline(time.Now().Add(workerTimeout))
	if err := gob.NewEncoder(conn).Encode(launch); err != nil {
		conn.Close()
		return nil, err
	}
	var problem string
	if err := gob.NewDecoder(conn).Decode(&problem); err != nil {
		conn.Close()
		// If only the acknowledgement was lost, adopt the worker that
		// already owns this launch instead of inviting a duplicate retry.
		if s, _, attachErr := m.attachWorker(socket, nil); attachErr == nil {
			return s, nil
		}
		return nil, fmt.Errorf("starting session worker: %w", err)
	}
	if problem != "" {
		conn.Close()
		return nil, errors.New(problem)
	}
	s, _, err := m.attachWorker(socket, conn)
	return s, err
}

// RecoverWorkers runs before the inbox, reaper and HTTP routes can observe the
// registry. Only a refused/missing socket is definitely stale. Never replace
// a slow or incompatible live process with a second agent.
func (m *Manager) RecoverWorkers(valid func(WorkerMeta) (bool, error), restored func(WorkerMeta, *Session)) error {
	dir := m.workers.dir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		id := strings.TrimSuffix(entry.Name(), ext)
		if (ext != ".sock" && ext != ".exit") || uuid.Validate(id) != nil || seen[id] {
			continue
		}
		seen[id] = true
		socket := filepath.Join(dir, id+".sock")
		s, meta, err := m.attachWorker(socket, nil)
		offline := workerGone(err)
		if err != nil {
			if !offline {
				return fmt.Errorf("recovering terminal %s: %w", id, err)
			}
			meta, err = readExit(socket)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					slog.Warn("ignoring unreadable terminal exit record", "session", id, "error", err)
				}
				continue
			}
			s = meta.session()
			s.finishRemote(meta.Info)
		}
		ok, err := valid(meta)
		if err != nil {
			return err
		}
		if !ok {
			s.Stop()
			if offline {
				_ = os.Remove(exitPath(socket))
			} else {
				_ = m.Remove(id)
			}
			continue
		}
		if offline {
			m.register(s)
		}
		m.mu.Lock()
		m.seq = max(m.seq, meta.Seq)
		if s.kind == KindBash {
			switch {
			case s.global:
				m.globalCounter = max(m.globalCounter, meta.Ordinal)
			case s.taskID == 0:
				m.counter = max(m.counter, meta.Ordinal)
			default:
				m.taskCounters[s.taskID] = max(m.taskCounters[s.taskID], meta.Ordinal)
			}
		}
		m.mu.Unlock()
		restored(meta, s)
		if offline {
			_ = os.Remove(exitPath(socket))
		}
		slog.Info("recovered terminal", "session", s.id, "status", s.Info().Status, "task", s.taskID)
	}
	return nil
}

func workerGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

// A worker publishes its exit before closing the listener. Only a refused
// Unix socket is safe to unlink. Leave unrelated files and symlinks alone.
func dialWorker(socket string) (net.Conn, error) {
	fi, err := os.Lstat(socket)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return nil, os.ErrNotExist
	}
	conn, err := net.DialTimeout("unix", socket, workerTimeout)
	if errors.Is(err, syscall.ECONNREFUSED) {
		_ = os.Remove(socket)
	}
	return conn, err
}

func exitPath(socket string) string { return strings.TrimSuffix(socket, ".sock") + ".exit" }

func readExit(socket string) (WorkerMeta, error) {
	var meta WorkerMeta
	path := exitPath(socket)
	fi, err := os.Lstat(path)
	if err != nil {
		return meta, err
	}
	if !fi.Mode().IsRegular() {
		return meta, os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return meta, err
	}
	if err = json.Unmarshal(data, &meta); err != nil {
		return meta, err
	}
	if meta.Info.ID+".sock" != filepath.Base(socket) || meta.Info.Status != StatusExited || meta.Info.ExitCode == nil {
		return meta, errors.New("invalid session exit record")
	}
	return meta, nil
}

// AcceptWorkerToken permits the original MCP credential only while its
// owner is live. Workers provide only a checksum over the private socket.
func (m *Manager) AcceptWorkerToken(token string) bool {
	if token == "" {
		return false
	}
	hash := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.remote != nil && subtle.ConstantTimeCompare(s.remote.tokenHash[:], hash[:]) == 1 {
			select {
			case <-s.done:
				continue
			default:
				return true
			}
		}
	}
	return false
}

type remoteSession struct {
	pool      *workerPool
	socket    string
	tokenHash [sha256.Size]byte
	mu        sync.RWMutex
	client    *rpc.Client
	obs       observation.Snapshot // protected by Session.mu
}

func (r *remoteSession) disconnect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		_ = r.client.Close()
		r.client = nil
	}
}

// MarkConversationCaptured stops discovery from replacing a saved ID on restart.
func (s *Session) MarkConversationCaptured() {
	if s.remote != nil {
		_, _ = s.command(WorkerCommand{Op: "captured"})
	}
}

func openWorker(socket string, conn net.Conn) (*rpc.Client, WorkerHello, error) {
	_ = conn.SetDeadline(time.Now().Add(workerTimeout))
	client := rpc.NewClient(conn)
	var hello WorkerHello
	err := client.Call(workerService+".Open", struct{}{}, &hello)
	if err == nil && hello.Meta.Info.ID+".sock" != filepath.Base(socket) {
		err = errors.New("worker identity mismatch")
	}
	if err != nil {
		client.Close()
		return nil, hello, err
	}
	_ = conn.SetDeadline(time.Time{})
	return client, hello, nil
}

func (m *Manager) attachWorker(socket string, conn net.Conn) (*Session, WorkerMeta, error) {
	if conn == nil {
		var err error
		conn, err = dialWorker(socket)
		if err != nil {
			return nil, WorkerMeta{}, err
		}
	}
	client, hello, err := openWorker(socket, conn)
	if err != nil {
		// The agent can exit between dial and Open, or the initial stream
		// can overflow. Retry the handshake once, never the launch.
		if conn, err = dialWorker(socket); err == nil {
			client, hello, err = openWorker(socket, conn)
		}
	}
	if err != nil {
		return nil, WorkerMeta{}, err
	}
	s := hello.Meta.session()
	s.agentPID = hello.AgentPID
	s.remote = &remoteSession{pool: m.workers, socket: socket, tokenHash: hello.TokenHash, client: client}
	s.applyUpdate(hello.Update)
	m.register(s)
	m.workers.readers.Go(func() { s.readWorker(client) })
	return s, hello.Meta, nil
}

// WorkerDirectory is the private directory locked by this server. Each
// persistent session has a listener named <session id>.sock in this directory.
func (m *Manager) WorkerDirectory() string {
	if m.workers == nil {
		return ""
	}
	return m.workers.dir
}

// AgentProcesses returns the PTY leaders of live agents. Keep process
// identities out of browser-facing session snapshots and persisted records.
func (m *Manager) AgentProcesses() map[string]int {
	m.mu.Lock()
	var current []*Session
	for _, s := range m.sessions {
		if s.kind == KindAgent {
			current = append(current, s)
		}
	}
	m.mu.Unlock()
	agents := make(map[string]int, len(current))
	for _, s := range current {
		s.mu.Lock()
		if s.status == StatusRunning {
			pid := s.agentPID
			if s.cmd != nil && s.cmd.Process != nil {
				pid = s.cmd.Process.Pid
			}
			agents[s.id] = pid
		}
		s.mu.Unlock()
	}
	return agents
}

func (s *Session) applyUpdate(update WorkerUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyUpdateLocked(update)
}

func (s *Session) applyUpdateLocked(update WorkerUpdate) {
	// A response to an input RPC can overtake a pending output RPC.
	prev := s.remote.obs
	if update.Observation.Revision >= prev.Revision && update.Observation.Input >= prev.Input {
		s.remote.obs = update.Observation
	}
	if len(update.Output) > 0 {
		s.broadcastLocked(update.Output)
	}
}

func (s *Session) command(c WorkerCommand) (time.Time, error) {
	r := s.remote
	// The output RPC can report exit before a concurrent stop or final
	// keystroke has returned. Drain those replies before closing the client.
	r.mu.RLock()
	defer r.mu.RUnlock()
	client := r.client
	if client == nil {
		return time.Time{}, errors.New("terminal disconnected")
	}
	var update WorkerUpdate
	if err := client.Call(workerService+".Command", c, &update); err != nil {
		return time.Time{}, err
	}
	s.applyUpdate(update)
	if update.Changed {
		return time.Time{}, ErrObservedChanged
	}
	return update.Submitted, nil
}

func (s *Session) readWorker(client *rpc.Client) {
	r := s.remote
	defer r.disconnect()
	for {
		var update WorkerUpdate
		err := client.Call(workerService+".Next", struct{}{}, &update)
		if err == nil {
			s.applyUpdate(update)
			if update.Exit != nil {
				r.disconnect()
				s.finishRemote(*update.Exit)
				_ = os.Remove(exitPath(r.socket))
				return
			}
			continue
		}
		r.disconnect()
		client = s.reconnectWorker()
		if client == nil {
			return
		}
	}
}

// A broken subscription (including queue overflow) is not proof of process
// death. Reattach with a fresh replay, never retry input.
func (s *Session) reconnectWorker() *rpc.Client {
	r := s.remote
	for {
		select {
		case <-r.pool.closed:
			return nil
		case <-time.After(100 * time.Millisecond):
		}
		conn, err := dialWorker(r.socket)
		if workerGone(err) {
			meta, err := readExit(r.socket)
			if err != nil {
				slog.Warn("session worker disappeared", "session", s.id, "error", err)
				code := 1
				meta.Info = Info{ExitCode: &code, ExitSource: "external"}
			}
			if meta.CodexSessionID != "" {
				s.SetCodexSessionID(meta.CodexSessionID)
			}
			if meta.AntigravitySessionID != "" {
				s.mu.Lock()
				s.agyID = meta.AntigravitySessionID
				s.mu.Unlock()
			}
			s.finishRemote(meta.Info)
			if err == nil {
				_ = os.Remove(exitPath(r.socket))
			}
			return nil
		}
		if err != nil {
			continue
		}
		client, hello, err := openWorker(r.socket, conn)
		if err != nil {
			continue
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		select {
		case <-r.pool.closed:
			_ = client.Close()
			return nil
		default:
		}
		// Browser sockets use the existing overflow path to reconnect.
		// Swap replays atomically with respect to a new browser attach.
		s.mu.Lock()
		for id, q := range s.conns {
			delete(s.conns, id)
			close(q)
		}
		s.ring.Reset()
		s.pasteMode = pasteMode{}
		s.agyTail = nil
		if s.agyID == "" {
			s.agyID = hello.Meta.AntigravitySessionID
		}
		s.applyUpdateLocked(hello.Update)
		s.mu.Unlock()
		r.client = client
		return client
	}
}

func (s *Session) finishRemote(info Info) {
	s.mu.Lock()
	s.stopRequested = info.StopRequested
	s.lastInputSource = info.ExitSource
	s.exitSource = info.ExitSource
	s.mu.Unlock()
	// gob omits a pointer to a zero integer.
	code := 0
	if info.ExitCode != nil {
		code = *info.ExitCode
	}
	s.markExited(code)
	if s.onExit != nil {
		s.onExit()
	}
	close(s.done)
}

// Stop is idempotent and can safely cross a reattachment. Cleanup callers
// must never remove a worktree while its agent is still running.
func (s *Session) stopWorker(source string) {
	for {
		if _, err := s.command(WorkerCommand{Op: "stop", Text: source}); err == nil {
			return
		}
		select {
		case <-s.done:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}
