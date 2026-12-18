package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/subcommands"
	"golang.org/x/sys/unix"

	"kamacu/internal/update"
)

// The original serve PID stays attached to the terminal or service manager.
// Only an explicit replacement from its child causes a restart. In particular,
// a crash or ordinary stop must not turn into a respawn loop.
func supervise(ctx context.Context, addr string, args []string) subcommands.ExitStatus {
	path, err := update.Executable()
	if err != nil {
		slog.Error("locating Kamacu", "error", err)
		return subcommands.ExitFailure
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return serveChildren(ctx, path, addr, args)
}

func serveChildren(ctx context.Context, path, addr string, args []string) subcommands.ExitStatus {
	// Keep the port reserved between generations, including ephemeral ports.
	// Incoming connections can queue while the new process recovers sessions.
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Error("starting Kamacu listener", "error", err)
		return subcommands.ExitFailure
	}
	socket, err := listener.(*net.TCPListener).File()
	listener.Close()
	if err != nil {
		slog.Error("retaining Kamacu listener", "error", err)
		return subcommands.ExitFailure
	}
	defer socket.Close()
	var pending *update.Replacement
	for {
		next, ready, err := runServer(ctx, path, args, socket, pending)
		if pending != nil && !ready {
			slog.Error("updated server failed to start, restoring previous binary", "error", err)
			if err := pending.Rollback(path); err != nil {
				slog.Error("restoring Kamacu", "backup", pending.Backup, "error", err)
				return subcommands.ExitFailure
			}
			if ctx.Err() == nil {
				pending = nil
				continue
			}
		}
		if ctx.Err() != nil {
			return subcommands.ExitSuccess
		}
		if next != nil {
			pending = next
			continue
		}
		if err != nil {
			slog.Error("server stopped", "error", err)
			return subcommands.ExitFailure
		}
		return subcommands.ExitSuccess
	}
}

// A private socket carries exactly two messages per child: its running version
// once it is ready to serve, and optionally a replacement before exit.
// Both directions close on exec so session workers cannot hold either end open.
func runServer(ctx context.Context, path string, args []string, listener *os.File, pending *update.Replacement) (*update.Replacement, bool, error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, false, err
	}
	unix.CloseOnExec(pair[0])
	unix.CloseOnExec(pair[1])
	parent := os.NewFile(uintptr(pair[0]), "kamacu-parent")
	defer parent.Close()
	child := os.NewFile(uintptr(pair[1]), "kamacu-server")
	cmd := exec.CommandContext(ctx, path, append([]string{"__serve"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{child, listener}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Start()
	child.Close()
	if err != nil {
		return nil, false, err
	}

	decoder := json.NewDecoder(parent)
	var running string
	kill := func() { _ = cmd.Process.Kill() }
	if pending != nil {
		// A broken update must not leave a manual installation offline.
		timer := time.AfterFunc(2*time.Minute, kill)
		err = decoder.Decode(&running)
		if !timer.Stop() || running != pending.Version {
			err = fmt.Errorf("expected Kamacu %s, got %q", pending.Version, running)
		}
	} else {
		err = decoder.Decode(&running)
	}
	if err != nil {
		kill()
		_ = cmd.Wait()
		return nil, false, err
	}
	if pending != nil {
		if err := pending.Commit(); err != nil {
			slog.Warn("removing previous Kamacu binary", "error", err)
		}
	}

	var next update.Replacement
	if err := decoder.Decode(&next); err != nil {
		return nil, true, cmd.Wait()
	}
	// The child drains HTTP and detaches workers before the new server takes
	// the database lock. Bound the wait even if a background service hangs.
	timer := time.AfterFunc(20*time.Second, kill)
	_ = cmd.Wait()
	timer.Stop()
	if next.Backup == "" || next.Version == "" {
		return nil, true, errors.New("incomplete Kamacu replacement")
	}
	return &next, true, nil
}

func supervisorSocket() *os.File {
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	socket := os.NewFile(3, "kamacu-supervisor")
	// A SIGKILL to the parent cannot be forwarded. EOF still stops its
	// server, releasing the listener and database for the next invocation.
	go func() {
		var b [1]byte
		_, _ = socket.Read(b[:])
		os.Exit(1)
	}()
	return socket
}

func inheritedListener() (net.Listener, error) {
	file := os.NewFile(4, "kamacu-listener")
	defer file.Close()
	return net.FileListener(file)
}
