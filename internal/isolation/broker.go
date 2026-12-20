package isolation

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

type broker struct {
	owner   *Manager
	plan    Plan
	machine string
	auth    connections
	pid     atomic.Int64
	monitor *os.File
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	sockets map[string]*net.UnixListener
	limiter *rate.Limiter
	slots   chan struct{}
	expires time.Time
}

// A lease belongs to the whole VM, never to the guest's claimed PID,
// task ID, environment or argv[0]. A new boot needs a new monitor pin.
func (m *Manager) listen(p Plan, key, path string, c connections) (*broker, error) {
	ctx, cancel := context.WithCancel(m.ctx)
	b := &broker{owner: m, plan: p, machine: key, auth: c, ctx: ctx, cancel: cancel, sockets: map[string]*net.UnixListener{},
		slots: make(chan struct{}, 4), limiter: rate.NewLimiter(rate.Limit(0.5), 12), expires: time.Now().Add(time.Hour)}
	for _, name := range []string{"model", "ops"} {
		if (name == "model" && !p.Access.Model) || (name == "ops" && !p.Access.AWS && !p.Access.GitHub) {
			continue
		}
		addr := filepath.Join(path, name+".sock")
		// Only after taking the instance lock and checking the socket directory.
		if st, err := os.Lstat(addr); err == nil && st.Mode()&os.ModeSocket != 0 {
			if err = os.Remove(addr); err != nil {
				b.close()
				return nil, err
			}
		}
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: addr, Net: "unix"})
		if err != nil {
			b.close()
			return nil, err
		}
		b.sockets[name] = ln
		if err = os.Chmod(addr, 0600); err != nil {
			b.close()
			return nil, err
		}
	}
	return b, nil
}

func (b *broker) start(pid int, binary, dir string) error {
	monitor, err := pinMonitor(pid, binary, dir)
	if err != nil {
		return err
	}
	b.monitor = monitor
	b.pid.Store(int64(pid))
	for name, ln := range b.sockets {
		b.wg.Go(func() {
			l := &guardedListener{ln, b}
			if name == "ops" {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					b.wg.Go(func() {
						defer c.Close()
						c.SetDeadline(time.Now().Add(15 * time.Second))
						b.serveOperation(c)
					})
				}
			} else {
				s := &http.Server{Handler: http.HandlerFunc(b.serveModel), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 20 * time.Second,
					WriteTimeout: 4 * time.Minute, MaxHeaderBytes: 32768, BaseContext: func(net.Listener) context.Context { return b.ctx }}
				s.SetKeepAlivesEnabled(false)
				// Serve closes the listener when it returns. close() also cancels
				// every active handler through BaseContext.
				_ = s.Serve(l)
			}
		})
	}
	return nil
}

func (b *broker) close() {
	b.cancel()
	b.pid.Store(0)
	for _, ln := range b.sockets {
		ln.Close()
	}
	b.wg.Wait()
	if b.monitor != nil {
		b.monitor.Close()
	}
}

func (b *broker) attached() bool {
	return b.ctx.Err() == nil && b.pid.Load() > 1 && monitorAlive(b.monitor)
}

func (b *broker) live() bool {
	return time.Now().Before(b.expires) && b.attached()
}

func (b *broker) authorized() bool {
	if !b.live() {
		return false
	}
	p, err := Resolve(b.ctx, b.owner.db, b.plan.Task)
	if err != nil || !p.Enabled || !p.referenceAllowed() || p.fingerprint() != b.plan.fingerprint() {
		return false
	}
	// A changed or removed credentials file cannot silently extend the
	// old grant or switch an existing guest to another account.
	current, err := b.owner.connections(p)
	if err != nil || !reflect.DeepEqual(current, b.auth) {
		return false
	}
	var id string
	if err := b.owner.db.QueryRowContext(b.ctx, "SELECT machine_id FROM task_machines WHERE task_id=? AND needs_stop=1", p.Task).Scan(&id); err != nil || id != b.machine {
		return false
	}
	return b.live()
}

type guardedListener struct {
	*net.UnixListener
	broker *broker
}

func (l *guardedListener) Accept() (net.Conn, error) {
	b := l.broker
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		pid, err := peerPID(c)
		if err != nil || !b.live() || int64(pid) != b.pid.Load() || !b.limiter.Allow() {
			c.Close()
			continue
		}
		select {
		case b.slots <- struct{}{}:
			ctx, cancel := context.WithDeadline(b.ctx, b.expires)
			conn := &limitedConn{Conn: c}
			stop := context.AfterFunc(ctx, func() { c.Close() })
			conn.stop = func() bool { ok := stop(); cancel(); return ok }
			conn.done = func() { <-b.slots }
			return conn, nil
		default:
			c.Close()
		}
	}
}

type limitedConn struct {
	net.Conn
	once sync.Once
	done func()
	stop func() bool
}

func (c *limitedConn) Close() error {
	c.once.Do(func() { c.stop(); c.done() })
	return c.Conn.Close()
}
