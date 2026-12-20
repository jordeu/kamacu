package isolation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const RuntimeVersion = "1.42.0"

type Manager struct {
	ctx          context.Context
	db           *sql.DB
	root, helper string
	client       *http.Client
	active       sync.Map // task ID -> *machine. Mutations serialized by Kamacu's task lifecycle lock.
}

func New(ctx context.Context, db *sql.DB, dbPath string) *Manager {
	helper, _ := os.Executable()
	return &Manager{ctx: ctx, db: db, root: dbPath + ".isolation", helper: helper, client: secureClient()}
}

type Status struct {
	Supported bool   `json:"supported"`
	Detail    string `json:"detail"`
}

func preflight(ctx context.Context) (string, error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return "", errors.New("the SmolVM pilot requires Linux x86-64")
	}
	if err := checkKVM(); err != nil {
		return "", err
	}
	bin, err := installed("smolvm")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "HOME=/nonexistent", "SMOL_NO_HOT_RELOAD=1"}
	cmd.Dir = "/"
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "smolvm "+RuntimeVersion {
		return "", errors.New("install the tested SmolVM " + RuntimeVersion + " Linux distribution first")
	}
	return bin, nil
}

func Check(ctx context.Context) Status {
	if _, err := preflight(ctx); err != nil {
		return Status{false, err.Error()}
	}
	return Status{true, "SmolVM " + RuntimeVersion + " and KVM detected. A task boot checks the guest and monitor."}
}

type machine struct {
	review                   *reviewed
	reviewOnly               bool
	owner                    *Manager
	plan                     Plan
	id, dir, sockets, binary string
	broker                   *broker
}

type Launch struct {
	Cmd          *exec.Cmd
	Machine      string
	Conversation string
}

type machineRecord struct {
	ID              string
	Initialized     bool
	NeedsStop       bool
	Expires         int64
	ConnectionStamp string
	Files, Hidden   int
	Fingerprint     string
	Conversation    string
}

func (m *Manager) record(ctx context.Context, id int64) (machineRecord, error) {
	var r machineRecord
	err := m.db.QueryRowContext(ctx, `SELECT machine_id,initialized,fingerprint,conversation,needs_stop,lease_until,connection_stamp,staged_files,excluded_files FROM task_machines WHERE task_id=?`, id).Scan(&r.ID, &r.Initialized, &r.Fingerprint, &r.Conversation, &r.NeedsStop, &r.Expires, &r.ConnectionStamp, &r.Files, &r.Hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err == nil && uuid.Validate(r.ID) != nil {
		return r, errors.New("invalid VM identity")
	}
	return r, err
}

func (m *Manager) lookup(p Plan, id, bin string) (*machine, error) {
	if !filepath.IsAbs(m.root) || strings.ContainsAny(m.root, ":,\n\r") || uuid.Validate(id) != nil {
		return nil, errors.New("unsupported VM storage path")
	}
	dir := filepath.Join(m.root, id)
	// sockaddr_un is limited to 108 bytes. Use an owner-only directory,
	// independent of worktree length and never mounted as a directory.
	sockets := filepath.Join("/tmp", fmt.Sprintf("kamacu-vm-%d-%s", os.Getuid(), id))
	for _, path := range []string{m.root, dir, sockets} {
		if err := privateDir(path); err != nil {
			return nil, err
		}
	}
	return &machine{owner: m, plan: p, id: id, dir: dir, sockets: sockets, binary: bin}, nil
}

func (v *machine) command(ctx context.Context, op string, args ...string) *exec.Cmd {
	argv := []string{"--state-dir", filepath.Join(v.dir, "state"), "--error-format", "json", "machine", op, "--name", "task"}
	cmd := exec.CommandContext(ctx, v.binary, append(argv, args...)...)
	cmd.Dir = v.dir
	cmd.Env = []string{"HOME=" + v.dir, "LANG=C.UTF-8", "PATH=/usr/bin:/bin", "TERM=xterm-256color",
		"SMOL_NO_HOT_RELOAD=1", "SMOLVM_LANDLOCK=enforce", "SMOLVM_SECCOMP=enforce",
		"TMPDIR=" + v.dir + "/tmp", "XDG_RUNTIME_DIR=" + v.sockets, "XDG_DATA_HOME=" + v.dir + "/data", "XDG_CACHE_HOME=" + v.dir + "/cache", "XDG_CONFIG_HOME=" + v.dir + "/config"}
	// The standard installer keeps the matching guest rootfs here. Changing
	// HOME and --state-dir must not make SmolVM reach into the user's inventory.
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, _ := os.UserHomeDir()
		data = filepath.Join(home, ".local/share")
	}
	root := filepath.Join(data, "smolvm", "agent-rootfs")
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		cmd.Env = append(cmd.Env, "SMOLVM_AGENT_ROOTFS="+root)
	}
	return cmd
}

func (v *machine) run(ctx context.Context, op string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	cmd := v.command(ctx, op, args...)
	out, diag := limitedBuffer{limit: 16 << 20}, limitedBuffer{limit: 64 << 10}
	cmd.Stdout = &out
	cmd.Stderr = &diag
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SmolVM %s: %w", op, ctx.Err())
		}
		// Never send guest output or host paths from the CLI to the browser.
		var problem struct{ Error struct{ Code string } }
		if json.Unmarshal(diag.Bytes(), &problem) == nil && safeName.MatchString(problem.Error.Code) {
			return nil, fmt.Errorf("SmolVM %s failed (%s)", op, problem.Error.Code)
		}
		return nil, fmt.Errorf("SmolVM %s failed: %w", op, err)
	}
	return out.Bytes(), nil
}

func (v *machine) guest(ctx context.Context, args ...string) ([]byte, error) {
	return v.run(ctx, "exec", append([]string{"--stream", "--"}, asWorker(args...)...)...)
}

func (v *machine) status(ctx context.Context) (int, error) {
	out, err := v.run(ctx, "status", "--json")
	if err != nil {
		return 0, err
	}
	var status struct {
		Name, State string
		PID, Ports  int
		Labels      map[string]string
	}
	if json.Unmarshal(out, &status) != nil || status.Name != "task" || status.Labels["kamacu"] != v.id || status.Ports != 0 {
		return 0, errors.New("private VM inventory does not match this task")
	}
	if strings.EqualFold(status.State, "stopped") || strings.EqualFold(status.State, "created") {
		return 0, nil
	}
	if !strings.EqualFold(status.State, "running") || status.PID <= 1 {
		return 0, errors.New("VM is not ready, check its private inventory")
	}
	return status.PID, nil
}

func (v *machine) prepare(ctx context.Context, c connections) error {
	for _, dir := range []string{"tmp", "state", "cache", "data", "config"} {
		if err := privateDir(filepath.Join(v.dir, dir)); err != nil {
			return err
		}
	}
	input := filepath.Join(v.dir, "input")
	tools := filepath.Join(v.dir, "tools")
	p := v.plan
	manifest, err := stage(ctx, p.Dir, filepath.Join(input, "project"), p.Repo, p.Access)
	if err != nil {
		return err
	}
	if err = writeJSON(filepath.Join(v.dir, "baseline.json"), manifest); err != nil {
		return err
	}
	if _, err = v.owner.db.ExecContext(ctx, "UPDATE task_machines SET staged_files=?,excluded_files=? WHERE machine_id=?", len(manifest.Files), manifest.Hidden, v.id); err != nil {
		return err
	}
	if p.Access.Reference != 0 {
		if _, err = stage(ctx, p.ReferenceRoot, filepath.Join(input, "reference"), p.ReferenceRoot, p.ReferenceAccess); err != nil {
			return err
		}
	}
	if p.Access.Packages {
		if err = v.owner.packages(ctx, filepath.Join(input, "packages"), c); err != nil {
			return err
		}
	}
	engine := ""
	if p.Access.Model {
		engine = p.Engine
	}
	if err = stageTools(ctx, tools, engine, v.owner.helper, p.Access); err != nil {
		return err
	}
	args := []string{"--cpus", "2", "--mem", "2048", "--storage", "4", "--overlay", "2", "--label", "kamacu=" + v.id,
		"-v", tools + ":/opt/tools:ro", "-v", input + ":/opt/input:ro"}
	for _, name := range []string{"ops", "model"} {
		if _, ok := v.broker.sockets[name]; ok {
			args = append(args, "--mount-socket", filepath.Join(v.sockets, name+".sock")+":/run/kamacu/"+name+".sock")
		}
	}
	if _, err = v.run(ctx, "create", args...); err != nil {
		return err
	}
	return nil
}

func (v *machine) boot(ctx context.Context, first bool) error {
	pid, err := v.status(ctx)
	if err != nil {
		return err
	}
	if pid == 0 {
		if _, err = v.run(ctx, "start"); err != nil {
			return err
		}
		if pid, err = v.status(ctx); err != nil {
			return err
		}
	}
	if err = v.broker.start(pid, v.binary, v.dir); err != nil {
		return err
	}
	if _, err = v.run(ctx, "exec", "--", "/bin/sh", "-ec", bootstrap); err != nil {
		return fmt.Errorf("bootstrap VM: %w", err)
	}
	if first {
		if _, err = v.guest(ctx, "seed"); err != nil {
			return fmt.Errorf("initialize private Git checkout: %w", err)
		}
	}
	out, err := v.guest(ctx, "check")
	if err != nil || strings.TrimSpace(string(out)) != "ready" {
		return errors.New("guest user, checkout, mount or network check failed")
	}
	if v.plan.Access.Model && !v.reviewOnly {
		if _, err = v.guest(ctx, "ping"); err != nil {
			if _, err = v.run(ctx, "exec", append([]string{"-d", "--"}, asWorker("relay")...)...); err != nil {
				return err
			}
			for i := 0; i < 20; i++ {
				if _, err = v.guest(ctx, "ping"); err == nil {
					break
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err != nil {
				return errors.New("guest model relay did not start")
			}
		}
	}
	return nil
}

func (m *Manager) bind(ctx context.Context, p Plan, reviewID string) (*machine, machineRecord, error) {
	var empty machineRecord
	if !p.Enabled || p.Task <= 0 || p.Project <= 0 || p.Dir == "" {
		return nil, empty, errors.New("invalid isolated task")
	}
	if !p.referenceAllowed() {
		return nil, empty, errors.New("reference access was revoked, remove the reference in Isolation settings")
	}
	r, err := m.record(ctx, p.Task)
	if err != nil {
		return nil, r, err
	}
	if reviewID != "" && (r.ID != reviewID || !r.Initialized || r.NeedsStop) {
		return nil, r, errors.New("offline review needs the same saved, stopped VM")
	}
	if r.ID != "" && r.Fingerprint != p.fingerprint() {
		return nil, r, errors.New("the VM file policy, engine or checkout changed. Restore its previous settings to review the draft, or discard the old VM first")
	}
	if existing, ok := m.active.Load(p.Task); ok {
		v := existing.(*machine)
		if v.reviewOnly {
			return nil, r, errors.New("stop offline review in the VM panel before opening a terminal")
		}
		if v.id != r.ID || !v.broker.attached() {
			return nil, r, errors.New("the VM was revoked or the monitor exited. Close its tabs and stop the VM before restarting")
		}
		return v, r, nil
	}
	if r.ID != "" && !r.Initialized {
		return nil, r, errors.New("incomplete VM setup. Discard its uninitialized disk before retrying")
	}
	if r.NeedsStop {
		return nil, r, errors.New("a previous VM could still be active. Close its tabs and stop it before starting another")
	}
	binary, err := preflight(ctx)
	if err != nil {
		return nil, r, err
	}
	var c connections
	if reviewID == "" {
		c, err = m.connections(p)
		if err != nil {
			return nil, r, err
		}
	}
	fresh := r.ID == ""
	if fresh {
		r.ID = uuid.NewString()
		r.Fingerprint = p.fingerprint()
	}
	v, err := m.lookup(p, r.ID, binary)
	if err != nil {
		return nil, r, err
	}
	if fresh {
		_, err = m.db.ExecContext(ctx, `INSERT INTO task_machines(task_id,machine_id,project_id,created_at,working_dir,fingerprint) VALUES(?,?,?,?,?,?)`, p.Task, r.ID, p.Project, p.Created, p.Dir, r.Fingerprint)
		if err != nil {
			return nil, r, err
		}
	}
	success, attempted := false, false
	defer func() {
		if success {
			return
		}
		if v.broker != nil {
			v.broker.close()
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if attempted {
			// Once boot has started a disk may contain work. Keep its
			// identity even on failure and reconcile before reuse.
			_ = m.Stop(cleanup, p.Task)
		} else if fresh {
			// Staging failed before the VM could start. There is no
			// guest draft yet, so a corrected configuration can retry.
			_ = m.Discard(cleanup, p.Task, v.id)
		}
	}()
	if v.broker, err = m.listen(p, v.id, v.sockets, c); err != nil {
		return nil, r, err
	}
	if reviewID != "" {
		// Satisfy the machine's original socket mappings while denying
		// every connection, including after server recovery.
		v.reviewOnly = true
		v.broker.expires = time.Unix(0, 0)
	}
	if fresh {
		if err = v.prepare(ctx, c); err != nil {
			return nil, r, err
		}
	}
	if err = v.checkPlan(ctx); err != nil {
		return nil, r, err
	}
	// Persist the possible live process before start, including when a
	// request is cancelled while waiting for the hypervisor.
	if _, err = m.db.ExecContext(ctx, "UPDATE task_machines SET needs_stop=1,lease_until=?,connection_stamp=? WHERE machine_id=?", v.broker.expires.Unix(), c.stamp, v.id); err != nil {
		return nil, r, err
	}
	attempted = true
	if err = v.boot(ctx, fresh); err != nil {
		return nil, r, err
	}
	if err = v.checkPlan(ctx); err != nil {
		return nil, r, err
	}
	if fresh {
		if _, err = m.db.ExecContext(ctx, "UPDATE task_machines SET initialized=1 WHERE machine_id=?", v.id); err != nil {
			return nil, r, err
		}
	}
	m.active.Store(p.Task, v)
	success = true
	return v, r, nil
}

func (v *machine) checkPlan(ctx context.Context) error {
	p, err := Resolve(ctx, v.owner.db, v.plan.Task)
	if err != nil || !p.Enabled || !p.referenceAllowed() || p.fingerprint() != v.plan.fingerprint() {
		return errors.New("task or isolation settings changed during launch")
	}
	return nil
}

// Launch is called under the task lifecycle lock. No global worker or
// agent-launch lock should be held while staging files or starting KVM.
func (m *Manager) Launch(ctx context.Context, p Plan, agent, resume bool) (Launch, error) {
	var l Launch
	if agent && resume && p.Engine == "opencode" {
		return l, errors.New("start OpenCode and use its task-local session picker")
	}
	if agent && !p.Access.Model {
		return l, errors.New("no isolated model connection. Enable a project model in Settings → Isolation or open a VM Bash tab")
	}
	v, r, err := m.bind(ctx, p, "")
	if err != nil {
		return l, err
	}
	if err = v.checkPlan(ctx); err != nil {
		return l, err
	}
	if agent && !v.broker.authorized() {
		return l, errors.New("model connection changed or expired. Close the task tabs and stop the VM before restarting")
	}
	engine, mode, id := "bash", "new", ""
	if agent {
		engine = p.Engine
		if resume {
			if r.Conversation == "" {
				return l, errors.New("no private conversation to resume")
			}
			id = r.Conversation
			mode = "resume"
		} else {
			id = uuid.NewString()
		}
	}
	args := asWorker("run", engine, v.broker.auth.Model, mode, id, strconv.FormatInt(p.Task, 10))
	l.Cmd = v.command(context.Background(), "exec", append([]string{"-it", "--"}, args...)...)
	l.Machine = v.id
	l.Conversation = id
	return l, nil
}

func (m *Manager) Remember(ctx context.Context, l Launch) error {
	if l.Conversation == "" {
		return nil
	}
	_, err := m.db.ExecContext(ctx, "UPDATE task_machines SET conversation=? WHERE machine_id=?", l.Conversation, l.Machine)
	return err
}
