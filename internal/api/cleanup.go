package api

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"kamacu/internal/session"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

const adoptedReason = "Kamacu cannot remove an adopted directory"

func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

type adoptedDirectories []string

func loadAdoptedDirectories(ctx context.Context, db *sql.DB) (adoptedDirectories, error) {
	rows, err := db.QueryContext(ctx, "SELECT path FROM adopted_directories")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs adoptedDirectories
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		dirs = append(dirs, path)
	}
	return dirs, rows.Err()
}

// Also protect a parent containing an adopted checkout. Git lists linked
// worktree roots even when the session was run from a subdirectory.
func (dirs adoptedDirectories) protects(path string) bool {
	if len(dirs) == 0 {
		return false
	}
	path = canonicalPath(path)
	for _, root := range dirs {
		if root == path || strings.HasPrefix(root, path+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// BlockedError names the directory requiring manual attention. Kamacu
// never escalates privileges to remove files.
type BlockedError struct{ Path string }

func (e *BlockedError) Error() string { return "blocked: " + e.Path }

// Git can unregister the worktree and partially delete its contents before
// reporting a permission error. Check ignored directories too (for example
// container-owned caches). Unlinking needs write/search access to the parent,
// even for read-only files. WalkDir does not follow directory symlinks.
func checkRemovalAccess(ctx context.Context, root string) error {
	var lastParent string
	return filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return nil // already removed
			}
			return err
		}
		parent := filepath.Dir(path)
		if parent == lastParent {
			return nil
		}
		lastParent = parent
		if err := unix.Access(parent, unix.W_OK|unix.X_OK); err != nil {
			return &fs.PathError{Op: "access", Path: parent, Err: err}
		}
		return ctx.Err()
	})
}

// classifyRemoveBlocked handles both native permission errors from
// checkRemovalAccess and Git stderr if permissions change during removal.
func classifyRemoveBlocked(err error, fallbackPath string) (*BlockedError, bool) {
	if err == nil {
		return nil, false
	}
	var pe *fs.PathError
	if errors.As(err, &pe) && errors.Is(err, fs.ErrPermission) {
		return &BlockedError{Path: pe.Path}, true
	}
	// Stderr-string fallback for the git-shell-out path (verified messages:
	// "warning: could not open directory '<dir>': Permission denied" +
	// "error: failed to delete '<path>': Directory not empty").
	msg := err.Error()
	permBlocked := strings.Contains(msg, "Permission denied") ||
		(strings.Contains(msg, "Directory not empty") && strings.Contains(msg, "failed to delete"))
	if !permBlocked {
		return nil, false
	}
	path := fallbackPath
	if dir := parseCouldNotOpenDir(msg); dir != "" {
		path = dir
	}
	return &BlockedError{Path: path}, true
}

// parseCouldNotOpenDir extracts <dir> from git's `could not open directory
// '<dir>'` line, or "" if absent.
func parseCouldNotOpenDir(msg string) string {
	const marker = "could not open directory '"
	i := strings.Index(msg, marker)
	if i < 0 {
		return ""
	}
	rest := msg[i+len(marker):]
	if j := strings.IndexByte(rest, '\''); j >= 0 {
		return rest[:j]
	}
	return ""
}

// CleanupIdleTaskWorktree is the non-forcing policy shared by Done cleanup
// and task deletion. Callers hold the task lifecycle lock and have verified
// the task is still eligible. Only the linked checkout is removed. Branches
// and repository-wide stashes survive.
func CleanupIdleTaskWorktree(ctx context.Context, db *sql.DB, wt *worktree.Service,
	mgr *session.Manager, client tmux.Client, taskID int64, repo, path string,
) (bool, string, error) {
	entry, err := wt.LinkedEntry(ctx, repo, path)
	if err != nil {
		return false, "", err
	}
	if !entry.CanClean() {
		return false, "locked, detached or unavailable worktree", nil
	}
	base, err := wt.ResolveBase(ctx, repo)
	if err != nil {
		return false, "", err
	}
	n, err := wt.LocalCommitCount(ctx, path, base)
	if err != nil {
		return false, "", err
	}
	if n > 0 {
		return false, "local commits", nil
	}
	return CleanupWorktreeGated(ctx, db, wt, mgr, client, taskID, repo, path, false, false)
}

// cleanupSessionCount includes detached tmux survivors once, even if they
// still have an attached PTY in the manager. An inconclusive probe returns
// the confirmed count and an error. It cannot authorize removal.
func cleanupSessionCount(ctx context.Context, db *sql.DB, mgr *session.Manager, client tmux.Client, id int64) (int, error) {
	var count int
	for _, info := range mgr.ListByTask(id) {
		if info.Status == session.StatusRunning {
			count++
		}
	}
	names, err := store.TaskTmuxNames(ctx, db, id)
	if err != nil {
		return count, err
	}
	for _, name := range names {
		if mgr.HasLiveTmux(name) {
			continue
		}
		alive, err := client.HasSession(ctx, name)
		if err != nil {
			return count, err
		}
		if alive {
			count++
		}
	}
	return count, nil
}

const savedVMReason = "review the task’s VM changes and discard its disk before removing the worktree"

func hasTaskVM(ctx context.Context, db *sql.DB, task int64) (bool, error) {
	var saved bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM task_machines WHERE task_id=?)", task).Scan(&saved)
	return saved, err
}

// CleanupWorktreeGated applies the final ownership, session and dirty checks
// for both user-requested and background removal. A blocked gate returns a
// reason without removing the worktree or clearing its task's pointer.
func CleanupWorktreeGated(
	ctx context.Context, db *sql.DB, wt *worktree.Service,
	mgr *session.Manager, tmuxClient tmux.Client,
	taskID int64, repo, path string,
	stopSessions, force bool,
) (removed bool, reason string, err error) {
	unlock := wt.LockOwnership()
	defer unlock()
	dirs, err := loadAdoptedDirectories(ctx, db)
	if err != nil {
		return false, "", err
	}
	if dirs.protects(path) {
		return false, adoptedReason, nil
	}
	// A checkout provisioned or claimed since enumeration is no longer an
	// orphan. Never stop or remove another task's checkout through this path.
	var otherOwner bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tasks WHERE worktree_path=? AND id<>?)", path, taskID).Scan(&otherOwner); err != nil {
		return false, "", err
	}
	if otherOwner {
		return false, "worktree belongs to another task", nil
	}
	if taskID > 0 {
		var adopted, current, savedVM bool
		if err := db.QueryRowContext(ctx, "SELECT adopted_root IS NOT NULL, worktree_path IS ?, EXISTS(SELECT 1 FROM task_machines WHERE task_id=tasks.id) FROM tasks WHERE id=?", path, taskID).Scan(&adopted, &current, &savedVM); err != nil {
			return false, "", err
		}
		if adopted {
			return false, adoptedReason, nil
		}
		if savedVM {
			return false, savedVMReason, nil
		}
		if !current {
			return false, "task worktree changed", nil
		}
	}
	// Probe here so no caller can accidentally remove a live checkout by
	// supplying a stale session count.
	if !stopSessions && taskID > 0 {
		count, err := cleanupSessionCount(ctx, db, mgr, tmuxClient, taskID)
		if err != nil {
			return false, "", err
		}
		if count > 0 {
			return false, "sessions running", nil
		}
	}
	// Gate 2 (D-33 dirty): never silently destroy uncommitted work. A missing
	// dir counts clean (Remove self-heals; never block cleanup on it).
	dirty := 0
	if _, statErr := os.Stat(path); statErr == nil && !force {
		dirty, err = wt.DirtyCount(ctx, path)
		if err != nil {
			return false, "", err
		}
	}
	if dirty > 0 && !force {
		return false, "worktree has uncommitted changes", nil
	}

	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := checkRemovalAccess(cctx, path); err != nil {
		if be, blocked := classifyRemoveBlocked(err, path); blocked {
			return false, "blocked", be
		}
		return false, "", err
	}
	// Stop FIRST and block through the SIGTERM grace BEFORE remove — this
	// ordering IS the refuse-while-running enforcement (git removes trees under
	// live cwds without error, Pitfall 4).
	// Task zero denotes an orphan worktree, never the global/dev terminals.
	if stopSessions && taskID > 0 {
		// Kill persisted names directly. A failed liveness probe must never
		// hide a detached session, and KillSession tolerates dead names.
		names, err := store.TaskTmuxNames(cctx, db, taskID)
		if err != nil {
			return false, "", err
		}
		mgr.StopAllForTask(taskID)
		for _, name := range names {
			if err := tmuxClient.KillSession(cctx, name); err != nil {
				return false, "", err
			}
		}
	}
	// Honor explicit force even for a clean worktree: Git locks require an
	// override independent of dirty files. Automatic cleanup passes false.
	// The clean-but-submodules single-force fallback lives inside Remove.
	if rerr := wt.Remove(cctx, repo, path, force); rerr != nil {
		// Extension A (D-01): a permission block is a DISTINCT outcome, not a
		// generic error. Detect it BEFORE surfacing the raw error and NEVER retry
		// --force (Pitfall 1). Returns reason=="blocked" + a *BlockedError the
		// handler maps to a 200 {outcome:"blocked", path}.
		if be, blocked := classifyRemoveBlocked(rerr, path); blocked {
			return false, "blocked", be
		}
		return false, "", rerr
	}
	// Clear only this checkout's link. A normal Done task survives cleanup,
	// and an orphan has no task record to update.
	if taskID > 0 {
		if _, uerr := db.Exec(
			`UPDATE tasks SET branch = NULL, worktree_path = NULL, worktree_error = NULL WHERE id = ? AND worktree_path = ? AND adopted_root IS NULL`, taskID, path); uerr != nil {
			return false, "", uerr
		}
	}
	return true, "", nil
}
