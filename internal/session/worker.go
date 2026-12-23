package session

import (
	"context"
	"crypto/sha256"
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
	"strings"
	"sync"
	"time"

	"github.com/armon/circbuf"
	"github.com/creack/pty"
	"github.com/google/uuid"

	"kamacu/internal/observation"
	"kamacu/internal/projectcontext"
)

// WorkerMeta is the identity needed to recover an existing terminal. Only
// this type is written to disk, and only on exit. Never persist launch
// arguments, environment, credentials, terminal contents or user input.
type WorkerMeta struct {
	Info                                         Info
	ProjectID                                    int64
	TaskCreatedAt, Cwd, ContextDir               string
	ClaudeSessionID, PiSessionID, CodexSessionID string
	CodexResumeLast                              bool
	AntigravitySessionID                         string
	CaptureID                                    bool
	Seq, Ordinal                                 int
}

type workerLaunch struct {
	Dir                  string
	Meta                 WorkerMeta
	Path                 string
	Args, Env, ExtraArgs []string
	Version              string
}

func (meta WorkerMeta) session() *Session {
	info := meta.Info
	ring, _ := circbuf.NewBuffer(1 << 20)
	s := &Session{
		isolationID: info.IsolationID,
		id:          info.ID, taskID: info.TaskID, projectID: meta.ProjectID, contextDir: meta.ContextDir,
		label: info.Label, global: info.Global, assistantID: info.AssistantID, kind: info.Kind, engine: info.Engine,
		claudeSessionID: meta.ClaudeSessionID, codexSessionID: meta.CodexSessionID, agyID: meta.AntigravitySessionID,
		cwd: meta.Cwd, codexResumeLast: meta.CodexResumeLast,
		seq: meta.Seq, createdAt: info.CreatedAt, status: StatusRunning,
		ring: ring, conns: make(map[string]chan []byte), done: make(chan struct{}),
		pumpDone: make(chan struct{}), termGrace: 5 * time.Second,
		lastWinsize:   pty.Winsize{Rows: 24, Cols: 80},
		stopRequested: info.StopRequested, exitSource: info.ExitSource, monitor: info.Monitor,
	}
	if s.kind == KindAgent && s.monitor.State == "" {
		s.monitor = MonitorStatus{State: "unknown", Health: "unavailable", Detail: "Waiting for first terminal observation"}
	}
	return s
}

// The process holding the PTY also owns the plugin directory and the
// renderer. Neither depends on the lifetime of a particular HTTP server.
func (s *Session) startPTY(cmd *exec.Cmd, extraArgs []string) error {
	if s.isolationID == "" && s.kind == KindAgent && (s.engine == "" || s.engine == "claude") {
		plugin, cleanup, err := projectcontext.ClaudePlugin(s.contextDir)
		if err != nil {
			slog.Warn("Claude skill discovery unavailable", "task", s.taskID, "error", err)
		} else if plugin != "" {
			cmd.Args = append(cmd.Args, "--plugin-dir", plugin)
			s.onExit = cleanup
		}
		cmd.Args = append(cmd.Args, extraArgs...)
	}
	ptmx, err := pty.StartWithSize(cmd, &s.lastWinsize)
	if err != nil {
		if s.onExit != nil {
			s.onExit()
		}
		return fmt.Errorf("start pty: %w", err)
	}
	s.cmd, s.ptmx = cmd, ptmx
	if s.kind == KindAgent {
		s.observer = observation.NewForEngine(int(s.lastWinsize.Cols), int(s.lastWinsize.Rows), s.engine)
		s.lastActivity = time.Now()
	}
	return nil
}

// RunWorker runs exactly one terminal. The parent creates the private socket
// and queues its connection before exec, so even a crash during launch leaves
// either a discoverable worker or no agent at all. stdin is the listener.
func RunWorker() error {
	ln, err := net.FileListener(os.Stdin)
	if err != nil {
		return err
	}
	_ = os.Stdin.Close()
	listener, ok := ln.(*net.UnixListener)
	if !ok {
		return errors.New("missing Unix listener")
	}
	socket := listener.Addr().String()
	defer os.Remove(socket)
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(workerTimeout))
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	_ = listener.SetDeadline(time.Time{})
	_ = conn.SetDeadline(time.Now().Add(workerTimeout))
	var launch workerLaunch
	if err := gob.NewDecoder(conn).Decode(&launch); err != nil {
		return err
	}
	if launch.Version != workerService {
		_ = gob.NewEncoder(conn).Encode("session protocol mismatch, restart the server")
		return errors.New("incompatible session protocol")
	}
	if filepath.Base(socket) != launch.Meta.Info.ID+".sock" || len(launch.Args) == 0 {
		return errors.New("invalid session launch")
	}
	s := launch.Meta.session()
	cmd := &exec.Cmd{Path: launch.Path, Args: launch.Args, Env: launch.Env, Dir: launch.Meta.Cwd}
	if launch.Meta.Info.IsolationID != "" {
		if !filepath.IsAbs(launch.Dir) {
			return errors.New("missing private VM directory")
		}
		cmd.Dir = launch.Dir
	}
	if err := s.startPTY(cmd, launch.ExtraArgs); err != nil {
		_ = gob.NewEncoder(conn).Encode(err.Error())
		return err
	}
	meta := launch.Meta
	// A recovering server only needs to verify the launch credential.
	var tokenHash [sha256.Size]byte
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, "KAMACU_HOOK_TOKEN="); ok && v != "" {
			tokenHash = sha256.Sum256([]byte(v))
		}
	}
	_ = gob.NewEncoder(conn).Encode("")
	_ = conn.SetDeadline(time.Time{})

	cleanup := s.onExit
	s.onExit = func() {
		if cleanup != nil {
			cleanup()
		}
		s.recordExit(socket, meta)
	}
	go s.pump()
	go s.waitExit()

	// A disconnected server only releases its subscription. The pump keeps
	// draining the PTY, including when no server is running.
	var connections sync.WaitGroup
	serve := func(c net.Conn) {
		defer c.Close()
		id := uuid.NewString()
		defer s.Detach(id)
		bridge := &workerBridge{session: s, meta: meta, tokenHash: tokenHash, output: s.AttachTerminal(id)}
		server := rpc.NewServer()
		if err := server.RegisterName(workerService, bridge); err != nil {
			return
		}
		server.ServeConn(c)
	}
	connections.Go(func() { serve(conn) })
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() { serve(c) })
		}
	}()
	<-s.Done()
	// The exit record is now available to any new server. Let existing
	// subscribers drain final output and finish process-group cleanup.
	listener.Close()
	<-accepted
	finished := make(chan struct{})
	go func() { connections.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
	}
	return nil
}

func (s *Session) workerMeta(meta WorkerMeta) WorkerMeta {
	meta.Info = s.Info()
	s.mu.Lock()
	meta.CaptureID = meta.CaptureID && !s.idCaptured
	s.mu.Unlock()
	if meta.Info.Engine == "antigravity" && meta.CaptureID {
		meta.AntigravitySessionID = s.AntigravitySessionID()
	}
	return meta
}

func (s *Session) recordExit(socket string, meta WorkerMeta) {
	exit := s.workerMeta(meta)
	exit.Info.Monitor = MonitorStatus{}
	if exit.Info.Engine == "codex" && exit.CaptureID {
		exit.CodexSessionID = CodexSessionIDFromFooter(s.Snapshot())
	}
	// Record a final status for a server that was down at exit. A
	// connected server acknowledges it after consuming the final bytes.
	path := exitPath(socket)
	data, err := json.Marshal(exit)
	if err == nil {
		err = os.WriteFile(path+".tmp", data, 0600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		slog.Warn("recording session exit", "error", err)
	}
}

// Version the RPC service so a new binary never drives an incompatible worker.
const workerService = "TerminalV1"
const workerTimeout = 10 * time.Second

type workerBridge struct {
	session   *Session
	meta      WorkerMeta
	tokenHash [sha256.Size]byte
	output    <-chan []byte
}

type WorkerHello struct {
	// Private runtime identity, never included in WorkerMeta or Info. Workers
	// from before audio support leave AgentPID at zero during recovery.
	AgentPID  int
	Meta      WorkerMeta
	TokenHash [sha256.Size]byte
	Update    WorkerUpdate
}

type WorkerUpdate struct {
	Output      []byte
	Observation observation.Snapshot
	Exit        *Info
	Submitted   time.Time
	Changed     bool
}

func (b *workerBridge) Open(_ struct{}, reply *WorkerHello) error {
	reply.Meta = b.session.workerMeta(b.meta)
	if b.session.kind == KindAgent && b.session.cmd != nil && b.session.cmd.Process != nil {
		reply.AgentPID = b.session.cmd.Process.Pid
	}
	reply.TokenHash = b.tokenHash
	return b.Next(struct{}{}, &reply.Update)
}

// Next batches output already queued by the existing gap-free Attach path.
// A short idle timeout bounds a pending RPC after a server crash.
func (b *workerBridge) Next(_ struct{}, reply *WorkerUpdate) error {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case chunk, ok := <-b.output:
		if !ok {
			info := b.session.Info()
			if info.Status != StatusExited {
				return errors.New("terminal output overflow")
			}
			<-b.session.Done()
			reply.Exit = &info
		}
		reply.Output = chunk[:len(chunk):len(chunk)]
		for n := len(b.output); n > 0; n-- {
			reply.Output = append(reply.Output, (<-b.output)...)
		}
		reply.Observation = b.session.Observation()
	case <-timer.C:
	}
	return nil
}

type WorkerCommand struct {
	Op, Text        string
	Body, Submit    []byte
	Revision, Input uint64
	Cols, Rows      uint16
	Force           bool
	Monitor         MonitorStatus
}

// Keep the final revision/input check, the paste and the submit key together
// in the PTY owner. A broken connection can never cause a write to be retried.
func (b *workerBridge) Command(c WorkerCommand, reply *WorkerUpdate) error {
	s := b.session
	var err error
	switch c.Op {
	case "input":
		err = s.WriteInput(c.Body)
	case "message":
		err = s.WriteMessage(c.Body, c.Submit)
	case "observed":
		reply.Submitted, err = s.submitObserved(c.Revision, c.Input, c.Body, c.Submit, nil)
	case "choice":
		err = s.WriteObservedChoice(c.Revision, c.Input, c.Text)
	case "resize":
		err = s.Resize(c.Cols, c.Rows, c.Force)
	case "label":
		s.SetLabel(c.Text)
	case "monitor":
		s.SetMonitorStatus(c.Monitor)
	case "captured":
		s.mu.Lock()
		s.idCaptured = true
		s.mu.Unlock()
	case "stop":
		s.stop(c.Text)
	case "stop-observed":
		err = s.StopForInbox(context.Background(), c.Input)
	default:
		return errors.New("invalid terminal command")
	}
	if errors.Is(err, ErrObservedChanged) {
		reply.Changed = true
		err = nil
	}
	reply.Observation = s.Observation()
	return err
}
