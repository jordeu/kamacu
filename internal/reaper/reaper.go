// Package reaper expires sessions of tasks left in Done, reclaims idle
// Done worktrees and reconciles closed GitHub reviews. Each pass checks
// its own eligibility rules. Disabling session expiry still allows an
// idle Done checkout to be reclaimed. Only review reconciliation may
// remove a task record.
package reaper

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"time"

	"kamacu/internal/api"
	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// defaultTick is how often the reaper scans for expired Done tasks. The window
// is coarse on purpose (research discretion 5-15 min): a Done-TTL measured in
// hours does not need sub-minute precision, and a sparse tick keeps the idle
// cost near zero.
const defaultTick = 10 * time.Minute

// SessionStopper is the slice of the session Manager the reaper needs. Defined
// locally (rather than importing *session.Manager directly into the signature)
// so unit tests can substitute a spy without spawning real PTYs. *session.Manager
// satisfies it.
type SessionStopper interface {
	// StopAllForTask kills every running session of the task (bash + tmux +
	// agent) and blocks until they exit. It never touches claude_session_id.
	StopAllForTask(taskID int64)
	// ListByTask reports the task's sessions so the reaper can skip tasks with
	// nothing running (avoid pointless kills and log noise).
	ListByTask(taskID int64) []session.Info
}

// PRStateGetter is the slice of the github service the reaper's PR pass needs
// (D-02). Defined LOCALLY (exactly like SessionStopper above) so a test injects
// a spy and the real *github.Service satisfies it. Returns "OPEN"|"CLOSED"|
// "MERGED" or an error — a gh failure is warn-and-skip, never a crash (D-03).
type PRStateGetter interface {
	PRState(ctx context.Context, repo string, n int) (string, error)
}

// Reaper runs the maintenance passes at startup and on each tick.
type Reaper struct {
	folders *projectcontext.Folders
	db      *sql.DB
	mgr     SessionStopper
	// NewWithPR supplies the real manager for task lifecycle locks and
	// worktree cleanup. New needs only the SessionStopper interface.
	sessionMgr *session.Manager
	wt         *worktree.Service
	tmuxClient tmux.Client
	pr         PRStateGetter
	tick       time.Duration
	// now is the clock seam (mirrors quota.Config.Now): defaults to time.Now,
	// overridden in tests to make TTL expiry deterministic without sleeps.
	now func() time.Time
}

// New runs session expiry only. Use NewWithPR for all three passes.
func New(db *sql.DB, mgr SessionStopper) *Reaper {
	return &Reaper{db: db, mgr: mgr, tick: defaultTick, now: time.Now}
}

// NewWithPR enables worktree cleanup and optional PR reconciliation.
func NewWithPR(db *sql.DB, mgr *session.Manager, wt *worktree.Service, tmuxClient tmux.Client, pr PRStateGetter, folders ...*projectcontext.Folders) *Reaper {
	var f *projectcontext.Folders
	if len(folders) > 0 {
		f = folders[0]
	}
	return &Reaper{folders: f,
		db:         db,
		mgr:        mgr,
		sessionMgr: mgr,
		wt:         wt,
		tmuxClient: tmuxClient,
		pr:         pr,
		tick:       defaultTick,
		now:        time.Now,
	}
}

// Run drives session expiry, Done worktree cleanup, and PR reconciliation until
// ctx is cancelled (or, in practice, until the process dies — there is no
// graceful shutdown). It runs once immediately at start so a restart promptly
// reaps tasks that were already long-Done and reconciles already-merged PRs,
// rather than waiting a full tick.
func (r *Reaper) Run(ctx context.Context) {
	r.reapOnce(ctx)
	r.cleanupDoneOnce(ctx)
	r.reconcilePRsOnce(ctx)
	ticker := time.NewTicker(r.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.reapOnce(ctx)
			r.cleanupDoneOnce(ctx)
			r.reconcilePRsOnce(ctx)
		}
	}
}

// reapOnce is one scan: read the TTL, find expired Done tasks with running
// sessions, and stop them. It never returns an error and never panics on a bad
// setting — a degraded reaper is always preferable to a crashed goroutine.
func (r *Reaper) reapOnce(ctx context.Context) {
	raw, err := settings.Get(r.db, settings.KeyDoneSessionTTL)
	if err != nil {
		slog.Warn("reaper: reading done_session_ttl", "error", err)
		return
	}
	ttl, disabled, err := settings.ParseDoneSessionTTL(raw)
	if err != nil {
		// A saved value is validated, so this should be unreachable; degrade to
		// disabled rather than crash the goroutine (Pitfall: never let a bad
		// hand-edited row kill reaping for the whole process).
		slog.Warn("reaper: invalid done_session_ttl, reaping disabled this tick", "value", raw, "error", err)
		return
	}
	if disabled {
		return // never / 0 / empty / non-positive -> reaping off (D-91)
	}

	// done_at is stored as millisecond ISO-8601 (strftime '%Y-%m-%dT%H:%M:%fZ'),
	// which sorts chronologically as a string, so a lexical `<` against a cutoff
	// formatted the same way is a correct time comparison — no per-row parsing.
	cutoff := r.now().UTC().Add(-ttl).Format("2006-01-02T15:04:05.000Z")

	// Only materialize candidates that might need a stop. A single manager
	// snapshot avoids scanning every terminal for every historical Done task.
	running := make(map[int64]bool)
	if r.sessionMgr != nil {
		for _, info := range r.sessionMgr.List() {
			if info.Status == session.StatusRunning {
				running[info.TaskID] = true
			}
		}
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, done_at, context_key, EXISTS(SELECT 1 FROM tmux_sessions WHERE task_id=t.id)
		FROM tasks t WHERE status='done' AND done_at < ?`, cutoff)
	if err != nil {
		slog.Warn("reaper: querying expired Done tasks", "error", err)
		return
	}
	var expired []doneTask
	for rows.Next() {
		var t doneTask
		if err := rows.Scan(&t.id, &t.doneAt, &t.generation, &t.hasTmux); err != nil {
			rows.Close()
			slog.Warn("reaper: scanning expired task", "error", err)
			return
		}
		if r.sessionMgr == nil || running[t.id] || t.hasTmux {
			expired = append(expired, t)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("reaper: iterating expired tasks", "error", err)
		return
	}
	for _, t := range expired {
		if ctx.Err() != nil {
			return
		}
		r.expireSessions(ctx, t, ttl)
	}
}

type doneTask struct {
	id                 int64
	doneAt, generation sql.NullString
	hasTmux            bool
	repo, path         string
}

// Recheck under the lifecycle lock. A move out of Done, a new completion
// time or a replacement task using the same numeric ID cancels the old scan.
func (r *Reaper) stillDone(ctx context.Context, t doneTask) bool {
	var current bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM tasks t JOIN projects p ON p.id=t.project_id
		WHERE t.id=? AND t.status='done' AND t.done_at IS ? AND t.context_key IS ?
		AND (?='' OR (t.worktree_path=? AND p.repo_path=? AND t.adopted_root IS NULL)))`,
		t.id, t.doneAt, t.generation, t.path, t.path, t.repo).Scan(&current)
	if err != nil {
		slog.Warn("reaper: checking Done task", "task", t.id, "error", err)
	}
	return err == nil && current
}

func (r *Reaper) expireSessions(ctx context.Context, t doneTask, ttl time.Duration) {
	if r.sessionMgr != nil {
		unlock := r.sessionMgr.LockTaskLifecycle(t.id)
		defer unlock()
	}
	if !r.stillDone(ctx, t) {
		return
	}
	for _, info := range r.mgr.ListByTask(t.id) {
		if info.Status == session.StatusRunning {
			r.mgr.StopAllForTask(t.id)
			slog.Info("reaped Done-TTL sessions", "task", t.id, "ttl", ttl)
			break
		}
	}
	// A detached tmux shell survives its PTY and server restarts. Stop it
	// even when the manager has no sessions. KillSession is idempotent for
	// dead names. Keep the row for retry on an inconclusive/failed stop.
	if !t.hasTmux || r.tmuxClient.Socket == "" {
		return
	}
	names, err := store.TaskTmuxNames(ctx, r.db, t.id)
	if err != nil {
		slog.Warn("reaper: listing expired terminals", "task", t.id, "error", err)
		return
	}
	for _, name := range names {
		if err := r.tmuxClient.KillSession(ctx, name); err != nil {
			// The startup sweep already warns when tmux isn't installed.
			// Keep the identities for retry without warning once per tab.
			if errors.Is(err, exec.ErrNotFound) {
				return
			}
			slog.Warn("reaper: stopping expired terminal", "task", t.id, "name", name, "error", err)
			continue
		}
		if _, err := r.db.ExecContext(ctx, "DELETE FROM tmux_sessions WHERE task_id=? AND name=?", t.id, name); err != nil {
			slog.Warn("reaper: clearing expired terminal", "task", t.id, "error", err)
		}
	}
}

type prCleanupTask struct {
	id         int64
	n          int64
	wtPath     string
	repo       string
	repoDir    string
	generation sql.NullString
}

// reconcilePRsOnce reads the state of each PR that still has a worktree and,
// if it is MERGED or CLOSED, attempt a conservative gated auto-removal (D-05),
// deleting the task row on success (D-07). It mirrors reapOnce's defensive
// structure: it never returns an error and degrades-don't-breaks on every
// failure (a gh/git hiccup warns and skips that task, never crashing the tick).
//
// Manual tasks are excluded from this pass. Only the separate Done
// cleanup can reclaim their worktrees, and it always keeps the task.
//
// The reaper passes force=false, stopSessions=false to the shared helper, so a
// dirty worktree OR a running/detached session BLOCKS removal (it is never
// forced past, never silently killed). The two extra conservative gates
// (rev-list unpushed against a re-fetched PR head, repo-global stash) live HERE,
// not in the helper (RESEARCH Open Q1), and are evaluated from FRESH git state.
func (r *Reaper) reconcilePRsOnce(ctx context.Context) {
	if r.pr == nil {
		return // PR pass not wired (Done-TTL-only construction / tests)
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT t.id, t.pr_number, t.worktree_path, p.github_repo, p.repo_path, t.context_key
		   FROM tasks t JOIN projects p ON p.id = t.project_id
		  WHERE t.source = 'github_pr'
		    AND t.adopted_root IS NULL
		    AND t.worktree_path IS NOT NULL
		    AND p.github_repo IS NOT NULL`)
	if err != nil {
		slog.Warn("reaper: querying PR review tasks", "error", err)
		return
	}
	var tasks []prCleanupTask
	for rows.Next() {
		var t prCleanupTask
		var n sql.NullInt64
		if err := rows.Scan(&t.id, &n, &t.wtPath, &t.repo, &t.repoDir, &t.generation); err != nil {
			slog.Warn("reaper: scanning PR task", "error", err)
			continue
		}
		t.n = n.Int64
		tasks = append(tasks, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("reaper: iterating PR tasks", "error", err)
		return
	}

	for _, t := range tasks {
		state, err := r.pr.PRState(ctx, t.repo, int(t.n))
		if err != nil {
			slog.Warn("reaper: reading PR state", "task", t.id, "pr", t.n, "error", err)
			continue // degrade-don't-break (D-03)
		}
		if state != "MERGED" && state != "CLOSED" {
			continue // OPEN or unknown -> leave it (D-03)
		}

		// CONSERVATIVE GATE (D-05). Skip on ANY of dirty / unpushed / stash /
		// running session. Computed from FRESH git state.
		// Gate a: dirty.
		if dirty, derr := r.wt.DirtyCount(ctx, t.wtPath); derr != nil {
			slog.Warn("reaper: dirty check", "task", t.id, "error", derr)
			continue
		} else if dirty > 0 {
			slog.Info("reaper: skip PR cleanup — dirty worktree", "task", t.id, "pr", t.n)
			continue
		}
		// Gate b: unpushed/local-only commits. headRefOid is NOT stored, so
		// re-fetch refs/pull/<n>/head (the same fetch CheckoutPR uses; fork-safe)
		// then rev-list FETCH_HEAD..HEAD (Pitfall 1 — porcelain alone misses a
		// committed-but-unpushed fixup).
		//
		// The fetch MUST run IN THE WORKTREE (t.wtPath), not the common repo dir:
		// FETCH_HEAD is a PER-WORKTREE ref (git writes it into the worktree's own
		// git dir), so a fetch in the main repo dir leaves FETCH_HEAD unresolvable
		// from the linked worktree — the subsequent rev-list FETCH_HEAD..HEAD would
		// then error and conservatively skip EVERY merged/closed PR forever. The
		// worktree shares origin's config via the common git dir, so the fetch
		// resolves there. (Verified: fetch-in-repo -> rev-list-in-wt fails; fetch-
		// in-wt -> rev-list-in-wt works.)
		if ferr := r.wt.FetchRef(ctx, t.wtPath, fmt.Sprintf("refs/pull/%d/head", t.n)); ferr != nil {
			slog.Warn("reaper: fetch PR head for unpushed gate", "task", t.id, "pr", t.n, "error", ferr)
			continue // can't verify -> conservative skip
		}
		if unpushed, uerr := r.wt.UnpushedCount(ctx, t.wtPath, "FETCH_HEAD"); uerr != nil {
			slog.Warn("reaper: unpushed check", "task", t.id, "error", uerr)
			continue
		} else if unpushed > 0 {
			slog.Info("reaper: skip PR cleanup — unpushed commits", "task", t.id, "pr", t.n)
			continue
		}
		// Gate c: a stash (repo-global — Pitfall 2; conservative skip is OK).
		if stashes, serr := r.wt.StashCount(ctx, t.wtPath); serr != nil {
			slog.Warn("reaper: stash check", "task", t.id, "error", serr)
			continue
		} else if stashes > 0 {
			slog.Info("reaper: skip PR cleanup — stash present", "task", t.id, "pr", t.n)
			continue
		}
		r.removeClosedReview(ctx, t, state)
	}
}

// GitHub and git checks run outside the launch locks. Revalidate their snapshot
// under the same locks used by project deletion, task deletion and agent launch.
func (r *Reaper) removeClosedReview(ctx context.Context, t prCleanupTask, state string) {
	unlockLaunch := r.sessionMgr.LockAgentLaunch()
	defer unlockLaunch()
	unlockTask := r.sessionMgr.LockTaskLifecycle(t.id)
	defer unlockTask()
	if r.folders != nil {
		unlockContext, err := r.folders.LockArchive()
		if err != nil {
			slog.Warn("reaper: locking PR context", "task", t.id, "error", err)
			return
		}
		defer unlockContext()
	}
	var current bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM tasks t JOIN projects p ON p.id=t.project_id
 WHERE t.id=? AND t.context_key IS ? AND t.source='github_pr' AND t.pr_number=?
 AND t.worktree_path=? AND p.github_repo=? AND p.repo_path=?)`,
		t.id, t.generation, t.n, t.wtPath, t.repo, t.repoDir).Scan(&current)
	if err != nil {
		slog.Warn("reaper: checking PR task identity", "task", t.id, "error", err)
		return
	}
	if !current {
		return
	}
	// The shared gate checks both the manager and detached tmux sessions.
	removed, reason, cerr := api.CleanupWorktreeGated(
		ctx, r.db, r.wt, r.sessionMgr, r.tmuxClient,
		t.id, t.repoDir, t.wtPath, false, false)
	if cerr != nil {
		slog.Warn("reaper: PR worktree cleanup", "task", t.id, "error", cerr)
		return
	}
	if !removed {
		slog.Info("reaper: skip PR cleanup — gate", "task", t.id, "pr", t.n, "reason", reason)
		return
	}

	// D-07: auto-cleanup DELETES the row. FK order (Pitfall 3): the helper
	// verified idleness; clear tmux_sessions rows BEFORE tasks (no
	// CASCADE, FKs ON). Mirror taskHandlers.delete.
	if _, derr := r.db.ExecContext(ctx, `DELETE FROM tmux_sessions WHERE task_id = ?`, t.id); derr != nil {
		slog.Warn("reaper: deleting tmux_sessions rows", "task", t.id, "error", derr)
	}
	if _, derr := r.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, t.id); derr != nil {
		slog.Warn("reaper: deleting PR task row", "task", t.id, "error", derr)
		return
	}
	if r.folders != nil {
		if err := r.folders.Sweep(ctx, r.db); err != nil {
			slog.Warn("cleaning PR context", "error", err)
		}
	}
	slog.Info("reaped merged/closed PR worktree", "task", t.id, "pr", t.n, "state", state)
}

// cleanupDoneOnce reclaims completed task worktrees independently of PR state
// and the session TTL. Unsafe or unverifiable trees remain in the cleanup UI.
func (r *Reaper) cleanupDoneOnce(ctx context.Context) {
	if r.wt == nil || r.sessionMgr == nil {
		return
	}
	rows, err := r.db.QueryContext(ctx, `SELECT t.id, t.worktree_path, p.repo_path, t.done_at, t.context_key
		FROM tasks t JOIN projects p ON p.id=t.project_id
		WHERE t.status='done' AND t.worktree_path IS NOT NULL AND t.adopted_root IS NULL`)
	if err != nil {
		slog.Warn("reaper: listing Done worktrees", "error", err)
		return
	}
	var tasks []doneTask
	for rows.Next() {
		var t doneTask
		if err := rows.Scan(&t.id, &t.path, &t.repo, &t.doneAt, &t.generation); err != nil {
			rows.Close()
			slog.Warn("reaper: scanning Done worktree", "error", err)
			return
		}
		tasks = append(tasks, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("reaper: iterating Done worktrees", "error", err)
		return
	}
	for _, t := range tasks {
		if ctx.Err() != nil {
			return
		}
		r.cleanupDoneTask(ctx, t)
	}
}

func (r *Reaper) cleanupDoneTask(ctx context.Context, t doneTask) {
	unlock := r.sessionMgr.LockTaskLifecycle(t.id)
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !r.stillDone(ctx, t) {
		return
	}
	removed, reason, err := api.CleanupIdleTaskWorktree(ctx, r.db, r.wt, r.sessionMgr, r.tmuxClient, t.id, t.repo, t.path)
	switch {
	case reason == "blocked" || errors.Is(err, exec.ErrNotFound):
		// Permission blocks are visible in Settings and may span many ticks.
		slog.Debug("reaper: skip Done cleanup", "task", t.id, "error", err)
	case err != nil:
		slog.Warn("reaper: Done worktree cleanup", "task", t.id, "error", err)
	case !removed:
		slog.Debug("reaper: skip Done cleanup", "task", t.id, "reason", reason)
	default:
		slog.Info("reaped Done worktree", "task", t.id)
	}
}
