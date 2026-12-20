package isolation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// All operations for a particular task, including Stop and Discard, run
// under the same per-task lock as terminal creation.
type Info struct {
	Enabled         bool       `json:"enabled"`
	Running         bool       `json:"running"`
	NeedsStop       bool       `json:"needsStop"`
	ReviewOnly      bool       `json:"reviewOnly"`
	ID              string     `json:"id,omitempty"`
	Ready           bool       `json:"ready"`
	Resume          bool       `json:"resume"`
	Engine          string     `json:"engine"`
	Model           string     `json:"model,omitempty"`
	ConnectionError string     `json:"connectionError,omitempty"`
	Expires         *time.Time `json:"expires,omitempty"`
	Files           int        `json:"files"`
	Hidden          int        `json:"hidden"`
	Access          Access     `json:"access"`
	Changed         bool       `json:"changed"`
}

func (m *Manager) Info(ctx context.Context, task int64) (Info, error) {
	p, err := Resolve(ctx, m.db, task)
	if err != nil {
		return Info{}, err
	}
	r, err := m.record(ctx, task)
	if err != nil {
		return Info{}, err
	}
	s := Info{Enabled: p.Enabled, ID: r.ID, Ready: r.Initialized, Resume: r.Conversation != "" && p.Engine != "opencode", Engine: p.Engine, Access: p.Access}
	if p.Enabled {
		c, err := m.connections(p)
		if err != nil {
			s.ConnectionError = err.Error()
		} else if p.Access.Model {
			s.Model = c.Model
		}
	}
	if r.ID != "" {
		s.Changed = !p.referenceAllowed() || r.Fingerprint != p.fingerprint()
		s.Files, s.Hidden = r.Files, r.Hidden
		s.NeedsStop = r.NeedsStop
		if a, ok := m.active.Load(task); ok {
			v := a.(*machine)
			s.Running = monitorAlive(v.broker.monitor)
			s.ReviewOnly = v.reviewOnly
			if v.reviewOnly {
				s.Model = ""
				s.ConnectionError = ""
			}
			if len(v.broker.sockets) > 0 && !v.reviewOnly {
				if v.plan.Access.Model {
					s.Model = v.broker.auth.Model
				}
				s.Expires = &v.broker.expires
				if s.Running && !s.Changed && s.Enabled && s.ConnectionError == "" && !v.broker.authorized() {
					s.ConnectionError = "The connection expired, was revoked or changed. Close all tabs and stop the VM to renew it."
				}
			}
		}
	}
	return s, nil
}

// OpenReview never stages new files, renews credentials, or launches an
// interactive process. bind checks the original policy and disk identity.
func (m *Manager) OpenReview(ctx context.Context, task int64, key string) error {
	if key == "" {
		return errors.New("missing private VM identity")
	}
	p, err := Resolve(ctx, m.db, task)
	if err != nil {
		return err
	}
	_, _, err = m.bind(ctx, p, key)
	return err
}

func (m *Manager) ReviewPending(task int64) bool {
	a, ok := m.active.Load(task)
	if !ok {
		return false
	}
	r := a.(*machine).review
	return r != nil && time.Now().Before(r.until)
}

func (m *Manager) IDs() []int64 {
	var out []int64
	m.active.Range(func(k, v any) bool { out = append(out, k.(int64)); return true })
	return out
}

func (m *Manager) Saved(ctx context.Context) ([]int64, error) {
	rows, err := m.db.QueryContext(ctx, "SELECT task_id FROM task_machines")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (m *Manager) Restore(ctx context.Context, task int64, machineID string) error {
	p, err := Resolve(ctx, m.db, task)
	if err != nil {
		return err
	}
	record, err := m.record(ctx, task)
	if err != nil {
		return err
	}
	if record.ID != machineID || !record.Initialized || !record.NeedsStop || !p.Enabled || !p.referenceAllowed() || record.Fingerprint != p.fingerprint() {
		return errors.New("saved VM identity or policy mismatch")
	}
	// Recovery may rebind the broker for surviving workers, but it must
	// never restart a machine on the strength of a stale worker record.
	bin, err := preflight(ctx)
	if err != nil {
		return err
	}
	v, err := m.lookup(p, machineID, bin)
	if err != nil {
		return err
	}
	pid, err := v.status(ctx)
	if err != nil || pid <= 1 {
		return errors.New("no live machine to recover")
	}
	c, err := m.connections(p)
	if err != nil || record.ConnectionStamp != c.stamp {
		// Keep the terminal and offline draft available. A new account
		// requires a deliberate stop and start, even across a restart.
		c = connections{}
		record.Expires = 0
	}
	v.broker, err = m.listen(p, v.id, v.sockets, c)
	if err != nil {
		return err
	}
	v.broker.expires = time.Unix(record.Expires, 0)
	if err = v.broker.start(pid, bin, v.dir); err != nil {
		v.broker.close()
		return err
	}
	m.active.Store(task, v)
	return nil
}

// Disconnect brokers when the server closes. Persistent workers own the
// terminal processes, so a reconnect can recover the same live machine.
func (m *Manager) Detach(task int64) {
	if v, ok := m.active.LoadAndDelete(task); ok {
		v.(*machine).broker.close()
	}
}

func (m *Manager) Stop(ctx context.Context, task int64) error {
	m.Detach(task)
	r, err := m.record(ctx, task)
	if err != nil || r.ID == "" || !r.NeedsStop {
		return err
	}
	stopped := func() error {
		_, err := m.db.ExecContext(ctx, "UPDATE task_machines SET needs_stop=0,lease_until=0,connection_stamp='' WHERE machine_id=?", r.ID)
		return err
	}
	bin, err := installed("smolvm")
	if err != nil {
		return err
	}
	v, err := m.lookup(Plan{Task: task}, r.ID, bin)
	if err != nil {
		return err
	}
	pid, err := v.status(ctx)
	if err != nil {
		if !r.Initialized && strings.Contains(err.Error(), "(NOT_FOUND)") {
			return stopped()
		}
		return err
	}
	if pid == 0 {
		return stopped()
	}
	if _, err = v.run(ctx, "stop"); err != nil {
		return err
	}
	pid, err = v.status(ctx)
	if err != nil {
		return err
	}
	if pid != 0 {
		return errors.New("SmolVM did not stop gracefully")
	}
	return stopped()
}

func (m *Manager) Discard(ctx context.Context, task int64, id string) error {
	r, err := m.record(ctx, task)
	if err != nil {
		return err
	}
	if id == "" || id != r.ID {
		return errors.New("VM identity changed. Refresh first")
	}
	if err = m.Stop(ctx, task); err != nil {
		return err
	}
	dir := filepath.Join(m.root, id)
	// Quarantine before removing the DB reference. If that fails, restore
	// the old directory. Only an explicit user discard ever removes drafts.
	trash := dir + ".discard"
	if err = os.Rename(dir, trash); err != nil {
		return err
	}
	res, err := m.db.ExecContext(ctx, "DELETE FROM task_machines WHERE task_id=? AND machine_id=?", task, id)
	if err == nil {
		if n, _ := res.RowsAffected(); n != 1 {
			err = sql.ErrNoRows
		}
	}
	if err != nil {
		_ = os.Rename(trash, dir)
		return err
	}
	sockets := filepath.Join("/tmp", fmt.Sprintf("kamacu-vm-%d-%s", os.Getuid(), id))
	_ = os.Remove(sockets)
	return os.RemoveAll(trash)
}

func (m *Manager) Verify(ctx context.Context, id int64, key string) error {
	value, ok := m.active.Load(id)
	if !ok {
		return errors.New("task VM is stopped")
	}
	v := value.(*machine)
	if v.id != key || !v.broker.attached() {
		return errors.New("VM identity changed or access was revoked")
	}
	return v.checkPlan(ctx)
}

// Cancel in-flight streams on revocation, including streams in other tabs.
// Previously staged data remains private to the old disk until discarded.
func (m *Manager) RevokeChanged() {
	m.active.Range(func(k, val any) bool {
		v := val.(*machine)
		if v.checkPlan(m.ctx) != nil {
			v.broker.cancel()
		}
		return true
	})
}
