package session

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Re-exec the test binary exactly as kamacu serve re-execs itself.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "__session" {
		if err := RunWorker(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func persistentManager(t *testing.T, path string) *Manager {
	t.Helper()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManager()
	if err := m.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-m.workers.closed:
		default:
			for _, info := range m.List() {
				if s, ok := m.Get(info.ID); ok {
					s.Stop()
				}
			}
			m.DetachWorkers()
		}
		os.Remove(m.workers.dir)
	})
	return m
}

func recoverWorker(t *testing.T, path, id string) (*Manager, *Session) {
	t.Helper()
	m := persistentManager(t, path)
	err := m.RecoverWorkers(func(meta WorkerMeta) (bool, error) { return meta.Info.ID == id, nil }, func(WorkerMeta, *Session) {})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := m.Get(id)
	if !ok {
		t.Fatalf("missing session %s", id)
	}
	return m, s
}

func TestWorkerReattach(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	if err := NewManager().EnablePersistence(path); err == nil {
		t.Fatal("second server acquired session directory")
	}
	stub := filepath.Join(dir, "agent")
	if err := os.WriteFile(stub, []byte(`#!/bin/bash
stty -echo
echo "$$" >> pid
printf '\033[?2004hready\n'
while IFS= read -rt 25 line; do
  if [[ $line == detach ]]; then
    for i in {1..300}; do [[ -f detached ]] && break; sleep 0.02; done
    echo "while detached $$"
    touch emitted
  else
    printf "got %s %s " "$line" "$$"
    stty size
  fi
done
`), 0700); err != nil {
		t.Fatal(err)
	}
	m.SetAgentConfig(AgentConfig{ClaudeBin: stub, Token: "private-credential", BaseURL: "http://localhost:7333"})
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "claude", TaskID: 42, ProjectID: 9, TaskCreatedAt: "generation", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, 4*time.Second, "ready", func() bool { return s.Observation().Screen == "ready" })
	if err := s.Resize(111, 38, false); err != nil {
		t.Fatal(err)
	}
	s.SetLabel("Review")
	if err := s.WriteInput([]byte("detach\r")); err != nil {
		t.Fatal(err)
	}
	before := s.Observation()
	if before.Input != 1 {
		t.Fatalf("input not observed: %+v", before)
	}
	original := s.Info()
	pid, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	m.DetachWorkers()
	if err := os.WriteFile(filepath.Join(dir, "detached"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "agent ran while detached", func() bool { _, err := os.Stat(filepath.Join(dir, "emitted")); return err == nil })
	m2, s2 := recoverWorker(t, path, original.ID)
	if info := s2.Info(); info.TaskID != 42 || info.Status != StatusRunning || info.Label != "Review" || info.Engine != "claude" || !info.CreatedAt.Equal(original.CreatedAt) || s2.ClaudeSessionID() != s.ClaudeSessionID() {
		t.Fatalf("wrong identity %+v", info)
	}
	if !m2.AcceptWorkerToken("private-credential") || m2.AcceptWorkerToken("wrong") {
		t.Fatal("credential recovery")
	}
	if !bytes.Contains(s2.Snapshot(), []byte("while detached "+strings.TrimSpace(string(pid)))) {
		t.Fatalf("no replay: %q", s2.Snapshot())
	}
	current := s2.Observation()
	if current.Input != 1 || current.Revision <= before.Revision || !current.InputAt.Equal(before.InputAt) || !current.LineTimes[0].Equal(before.LineTimes[0]) {
		t.Fatalf("lost observation before=%+v after=%+v", before, current)
	}
	if err := s2.WriteObserved(before.Revision, before.Input, []byte("stale"), []byte("\r")); !errors.Is(err, ErrObservedChanged) {
		t.Fatalf("stale guard: %v", err)
	}
	if err := s2.WriteObserved(current.Revision, current.Input, []byte("answer"), []byte("\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 4*time.Second, "answer at preserved dimensions", func() bool {
		return strings.Contains(string(s2.Snapshot()), "got answer "+strings.TrimSpace(string(pid))+" 38 111")
	})
	stable := s2.Observation()
	s2.SetMonitorStatus(MonitorStatus{State: "waiting", Health: "ready", ObservedAt: time.Now()})
	m2.DetachWorkers()
	m3, s3 := recoverWorker(t, path, original.ID)
	if obs := s3.Observation(); obs.Input != stable.Input || obs.Revision != stable.Revision || obs.Screen != stable.Screen || s3.Info().AgentStatus != "waiting" {
		t.Fatalf("idle reattach changed evidence: %+v / %+v", obs, s3.Info())
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "pid")); !bytes.Equal(got, pid) {
		t.Fatalf("unexpected second launch: %s", got)
	}
	s3.StopFromTerminal()
	if info := s3.Info(); info.Status != StatusExited || !info.StopRequested || info.ExitSource != "terminal" {
		t.Fatalf("stop: %+v", info)
	}
	if m3.AcceptWorkerToken("private-credential") {
		t.Fatal("credential valid after stop")
	}
	eventually(t, 4*time.Second, "runtime cleanup", func() bool { entries, _ := os.ReadDir(m3.workers.dir); return len(entries) == 0 })
}

func TestOfflineExit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	stub := filepath.Join(dir, "agent")
	const conversation = "3b653ed3-2b26-49da-b868-5fcbb531a439"
	if err := os.WriteFile(stub, []byte(`#!/bin/bash
echo ready
for i in {1..300}; do [[ -f detached ]] && break; sleep 0.02; done
echo terminal-private
echo "To continue this session, run codex resume `+conversation+`"
exit 17
`), 0700); err != nil {
		t.Fatal(err)
	}
	m.SetAgentConfig(AgentConfig{Token: "private-credential"})
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "codex", AgentArgs: []string{stub}, CaptureID: true, Global: true, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	m.DetachWorkers()
	if err := os.WriteFile(filepath.Join(dir, "detached"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, 6*time.Second, "worker clean exit", func() bool { _, err := os.Stat(s.remote.socket); return os.IsNotExist(err) })
	data, err := os.ReadFile(exitPath(s.remote.socket))
	if err != nil || bytes.Contains(data, []byte("terminal-private")) || bytes.Contains(data, []byte("private-credential")) {
		t.Fatalf("unexpected exit record: %q %v", data, err)
	}
	m2, s2 := recoverWorker(t, path, s.id)
	if info := s2.Info(); !info.Global || info.Status != StatusExited || info.ExitCode == nil || *info.ExitCode != 17 || s2.CodexSessionID() != conversation || m2.AcceptWorkerToken("private-credential") {
		t.Fatalf("unexpected exit: %+v, %s", info, s2.CodexSessionID())
	}
	if _, err := os.Stat(exitPath(s.remote.socket)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("exit record not consumed")
	}
}

func TestCodexWorkerQueueReattach(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	stub := filepath.Join(dir, "agent")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '• Queued follow-up inputs\\n 2 of 2\\n enter submit   ^] skip'\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "codex", AgentArgs: []string{stub}, CodexResumeLast: true, TaskID: 1, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, 4*time.Second, "question editor", func() bool {
		return strings.Contains(s.Observation().Screen, "^] skip")
	})
	if err = s.WriteInput([]byte("\x1d")); err != nil {
		t.Fatal(err)
	}
	original, id := s.CodexTarget(), s.Info().ID
	m.DetachWorkers()
	_, recovered := recoverWorker(t, path, id)
	target, skips := recovered.CodexTarget(), recovered.Observation().CodexSkips
	if target.CWD != dir || target.PID <= 0 || target.PID != original.PID || !target.ResumeLast ||
		!target.Started.Equal(original.Started) || len(skips) != 1 || skips[0].Index != 1 || skips[0].Count != 2 {
		t.Fatalf("lost Codex session or local skip on reattachment: %+v %+v", target, skips)
	}
}

func TestShellWorkerAndStaleSocket(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	s, err := m.Spawn(SpawnOpts{Cwd: dir, Shell: "/bin/sh", Global: true})
	if err != nil {
		t.Fatal(err)
	}
	s.SetLabel("build")
	socket := filepath.Join(m.workers.dir, uuid.NewString()+".sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
	m.DetachWorkers()
	m2, s2 := recoverWorker(t, path, s.id)
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatal("stale socket not removed")
	}
	if len(m2.ListGlobal()) != 1 || s2.Info().Label != "build" {
		t.Fatal(m2.ListGlobal())
	}
	if err := s2.WriteInput([]byte("echo reattached; exit 0\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s2.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("shell did not exit")
	}
	if info := s2.Info(); info.ExitCode == nil || *info.ExitCode != 0 || !bytes.Contains(s2.Snapshot(), []byte("reattached")) {
		t.Fatalf("shell: %+v, %q", info, s2.Snapshot())
	}
}

func TestWorkerGuardedStop(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "custom", AgentArgs: []string{"/bin/bash", "-c", "echo ready; read -t 25"}, Global: true, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "ready", func() bool { return s.Observation().Screen == "ready" })
	if err := s.WriteInput([]byte("draft")); err != nil {
		t.Fatal(err)
	}
	if err := s.StopForInbox(t.Context(), 0); !errors.Is(err, ErrObservedChanged) {
		t.Fatalf("stale stop accepted: %v", err)
	}
	if err := s.StopForInbox(t.Context(), 1); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	if info := s.Info(); info.Status != StatusExited || !info.StopRequested || info.ExitSource != "external" {
		t.Fatal(info)
	}
}

func TestWorkerRecoveryIgnoresUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	// Never traverse a symlink, block reading a named pipe, or unlink
	// an unrelated file just because the name resembles a worker's.
	regular := filepath.Join(m.workers.dir, uuid.NewString()+".sock")
	corrupt := filepath.Join(m.workers.dir, uuid.NewString()+".exit")
	link := filepath.Join(m.workers.dir, uuid.NewString()+".exit")
	for _, f := range []string{regular, corrupt} {
		if err := os.WriteFile(f, []byte("unrelated"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{regular, corrupt, link} {
		defer os.Remove(f)
	}
	if err := m.RecoverWorkers(func(WorkerMeta) (bool, error) {
		t.Fatal("attempted to recover an invalid worker")
		return false, nil
	}, func(WorkerMeta, *Session) {}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{regular, corrupt, link} {
		if data, err := os.ReadFile(f); err != nil || string(data) != "unrelated" {
			t.Fatalf("recovery modified %s: %q, %v", f, data, err)
		}
	}
}

func TestWorkerReconnectAfterReplayWrap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	const script = `stty -echo
printf '\033[?2004hready'
for i in {1..300}; do [[ -f detached ]] && break; sleep 0.02; done
head -c 1100000 /dev/zero
printf '\r\nwrapped\n'
touch emitted
while IFS= read -rt 25 line; do echo "received $line"; done`
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "custom", Global: true, AgentArgs: []string{"/bin/bash", "-c", script}, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, 4*time.Second, "agent started", func() bool { return s.Observation().Screen == "ready" })
	m.DetachWorkers()
	if err := os.WriteFile(filepath.Join(dir, "detached"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, 8*time.Second, "output emitted", func() bool { _, err := os.Stat(filepath.Join(dir, "emitted")); return err == nil })
	_, s = recoverWorker(t, path, s.id)
	eventually(t, 5*time.Second, "output replayed", func() bool { return strings.HasSuffix(s.Observation().Screen, "wrapped") })
	if len(s.Snapshot()) != 1<<20 || !strings.Contains(s.Observation().Screen, "ready") {
		t.Fatal("worker lost VT state when its byte buffer wrapped")
	}
	q := s.AttachTerminal("old-browser")
	first := <-q
	if !bytes.HasPrefix(first, []byte(enableBracketedPaste)) || bytes.Contains(first, []byte("ready")) {
		t.Fatal("paste mode not restored after startup bytes rolled off")
	}
	s.remote.disconnect()
	select {
	case _, ok := <-q:
		if ok {
			t.Fatal("stale browser subscription survived reconnect")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("worker did not reconnect")
	}
	if next := <-s.AttachTerminal("new-browser"); !bytes.Equal(next, first) {
		t.Fatal("lost or duplicated output when reconnecting to worker")
	}
	if err := s.WriteInput([]byte("online\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 4*time.Second, "input after reconnect", func() bool { return strings.Contains(s.Observation().Screen, "received online") })
}

func TestWorkerKeepsCompletedConversationDiscovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	m := persistentManager(t, path)
	s, err := m.Spawn(SpawnOpts{Kind: KindAgent, AgentEngine: "opencode", AgentArgs: []string{"/bin/bash", "-c", "read -t 25"}, CaptureID: true, Global: true, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			s.MarkConversationCaptured()
		}
		m.DetachWorkers()
		m = persistentManager(t, path)
		var restored *Session
		err := m.RecoverWorkers(func(meta WorkerMeta) (bool, error) { return meta.Info.ID == s.id, nil }, func(meta WorkerMeta, sess *Session) {
			if meta.CaptureID != (i == 0) {
				t.Errorf("discovery pending on restart %d: %v", i, meta.CaptureID)
			}
			restored = sess
		})
		if err != nil || restored == nil {
			t.Fatalf("recovery failed: %v", err)
		}
		s = restored
	}
}

func TestWorkerDirectoryMustBePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	m := persistentManager(t, path)
	m.DetachWorkers()
	if err := os.Chmod(m.workers.dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := NewManager().EnablePersistence(path); err == nil {
		t.Fatal("accepted a public runtime directory")
	}
}
