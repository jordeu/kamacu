package audio

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed pipewire.conf
var pipewireConfig string

// One mixer per Kamacu instance. Its only devices are two private FIFOs.
// They continue to run silence between browser connections, including while
// a call is in progress. No process has to reopen its devices on a toggle.
type graph struct {
	current atomic.Pointer[exchange]
	done    <-chan struct{}
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func (g *graph) stopped() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
}
func (g *graph) stop() { g.cancel(); g.wg.Wait() }

func privateCommand(ctx context.Context, dir string, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	// Isolate all three clients from the user's audio session and its
	// policy, persistent settings and service activation sockets.
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_RUNTIME_DIR=" + dir,
		"XDG_STATE_HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_CACHE_HOME=" + dir,
		"PIPEWIRE_RUNTIME_DIR=" + dir, "PIPEWIRE_REMOTE=pipewire-0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + dir + "/no-bus",
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + dir + "/no-bus",
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd
}

func (g *graph) run(ctx context.Context, dir string, bin string, args ...string) error {
	cmd := privateCommand(ctx, dir, bin, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	g.wg.Go(func() {
		err := cmd.Wait()
		if ctx.Err() == nil {
			slog.Warn("audio process exited", "process", bin, "error", err)
			g.cancel()
		}
	})
	return nil
}

func startGraph(start context.Context, dir string, sessions registry) (*graph, error) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &graph{cancel: cancel, done: ctx.Done()}
	success := false
	defer func() {
		if !success {
			g.stop()
		}
	}()
	conf := filepath.Join(dir, "private.conf")
	if err := replaceFile(conf, pipewireConfig); err != nil {
		return nil, err
	}
	// The private directory is under the server's exclusive worker lock.
	// Retire stale socket/FIFO names after a crash before testing readiness.
	for _, name := range []string{"pipewire-0", "mic.fifo", "speaker.fifo"} {
		path := filepath.Join(dir, name)
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || fi.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
			return nil, errors.New("unexpected file in audio directory")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	if err := g.run(ctx, dir, "pipewire", "-c", conf); err != nil {
		return nil, err
	}

	deadline, stop := context.WithTimeout(start, 4*time.Second)
	defer stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "pipewire-0")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("private PipeWire daemon exited")
		case <-deadline.Done():
			return nil, deadline.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	if err := g.run(ctx, dir, "wireplumber", "--profile", "policy"); err != nil {
		return nil, err
	}
	updates := make(chan state, 1)
	ready := make(chan struct{})
	if err := g.monitor(ctx, dir, sessions, updates, ready); err != nil {
		return nil, err
	}
	select {
	case <-ready:
	case <-deadline.Done():
		return nil, errors.New("virtual audio devices did not become ready")
	case <-ctx.Done():
		return nil, errors.New("audio routing service exited")
	}
	mic, err := openPipe(filepath.Join(dir, "mic.fifo"))
	if err != nil {
		return nil, err
	}
	speaker, err := openPipe(filepath.Join(dir, "speaker.fifo"))
	if err != nil {
		_ = unix.Close(mic)
		return nil, err
	}
	g.wg.Go(func() {
		defer unix.Close(mic)
		defer unix.Close(speaker)
		defer cancel()
		if err := g.pump(mic, speaker, updates); err != nil {
			slog.Warn("audio devices unavailable", "error", err)
		}
	})
	success = true
	return g, nil
}

func openPipe(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, err
	}
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("expected a FIFO at %s", path)
	}
	return fd, nil
}

func drain(fd int) {
	var scratch [8192]byte
	for {
		n, err := unix.Read(fd, scratch[:])
		if err != nil || n == 0 {
			return
		}
	}
}

func clearFrames(frames chan []byte) {
	for {
		select {
		case <-frames:
		default:
			return
		}
	}
}

// Give the next packet one tick (20 ms) to arrive at the start of a stream
// or after an underrun. A lone packet still plays on the next tick.
type jitterBuffer struct{ started bool }

func (b *jitterBuffer) read(frames chan []byte, silence []byte) []byte {
	if !b.started && len(frames) == 1 {
		b.started = true
		return silence
	}
	select {
	case data := <-frames:
		b.started = true
		return data
	default:
		b.started = false
		return silence
	}
}

func (g *graph) pump(mic, speaker int, updates <-chan state) error {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	var active *exchange
	var route state
	var silence, playback [frameBytes]byte
	filled := 0
	var buffer jitterBuffer
	for {
		select {
		case <-g.done:
			return nil
		case status := <-updates:
			// A new listener shouldn't interrupt an ongoing spoken reply,
			// and starting playback shouldn't discard microphone samples.
			if !slices.Equal(route.Listening, status.Listening) {
				drain(mic)
				buffer = jitterBuffer{}
				if active != nil {
					clearFrames(active.mic)
				}
			}
			if !slices.Equal(route.Playing, status.Playing) {
				drain(speaker)
				filled = 0
				if active != nil {
					clearFrames(active.speaker)
				}
			}
			route = status
			if active != nil {
				latest(active.states, status)
			}
		case <-tick.C:
			if next := g.current.Load(); next != active {
				active = next
				drain(mic)
				drain(speaker)
				filled = 0
				buffer = jitterBuffer{}
				if active != nil {
					latest(active.states, route)
				}
			}
			input := silence[:]
			if active != nil && len(route.Listening) > 0 {
				input = buffer.read(active.mic, silence[:])
			}
			if _, err := unix.Write(mic, input); err == unix.EAGAIN {
				drain(mic)
			} else if err != nil {
				return err
			}
			for {
				n, err := unix.Read(speaker, playback[filled:])
				if err == unix.EAGAIN {
					break
				}
				if err != nil {
					return err
				}
				if n == 0 {
					break
				}
				filled += n
				if filled == len(playback) {
					if active != nil && len(route.Playing) > 0 {
						latest(active.speaker, append([]byte(nil), playback[:]...))
					}
					filled = 0
				}
			}
		}
	}
}
