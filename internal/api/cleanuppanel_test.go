package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// stubPRState is a spy PRStateGetter for the panel tests: it returns a mapped
// state per (repo, number) and records every call so a test can assert the
// panel called gh only for github_pr rows and never for a manual/orphan row.
// A missing key returns an error, exercising the degrade-don't-break path.
type stubPRState struct {
	mu     sync.Mutex
	repo   string         // optional expected GitHub repository
	states map[int]string // pr_number -> "OPEN"|"CLOSED"|"MERGED"
	calls  int
	err    error // when set, every call returns this error (gh absent)
}

func (s *stubPRState) PRState(ctx context.Context, repo string, n int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.repo != "" && repo != s.repo {
		return "", fmt.Errorf("invalid GitHub repository %q", repo)
	}
	if s.err != nil {
		return "", s.err
	}
	if st, ok := s.states[n]; ok {
		return st, nil
	}
	return "", fmt.Errorf("no state for PR #%d", n)
}

// newCleanupPanelServer wires the worktree-cleanup panel routes over a migrated
// temp DB, a worktree.Service, an empty session.Manager, a zero-value tmux
// client (no live tmux), and the supplied PRStateGetter spy.
func newCleanupPanelServer(t *testing.T, pr PRStateGetter) (*httptest.Server, *testWorktreeEnv) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	wt := worktree.NewService(t.TempDir())
	mgr := session.NewManager()
	mux := http.NewServeMux()
	WorktreeCleanupRoutes(mux, db, wt, mgr, tmux.Client{}, pr)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		db.Close()
	})
	return srv, &testWorktreeEnv{db: db, wt: wt, mgr: mgr}
}

// seedProjectFull inserts a project with icon fields and returns its id.
func seedProjectFull(t *testing.T, db *sql.DB, name, repo string) int64 {
	t.Helper()
	res, err := db.Exec(
		`INSERT INTO projects (name, repo_path, github_repo, icon_letters, icon_color) VALUES (?, ?, 'test/repo', ?, ?)`,
		name, repo, "PR", "#123456")
	if err != nil {
		t.Fatalf("seed project: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

// seedTaskFull inserts a task with status/source/pr fields and a worktree path.
func seedTaskFull(t *testing.T, db *sql.DB, projectID int64, title, status, branch, wtPath, source string, prNumber int, prBase string) int64 {
	t.Helper()
	var pn any
	if prNumber > 0 {
		pn = prNumber
	}
	var pb any
	if prBase != "" {
		pb = prBase
	}
	res, err := db.Exec(
		`INSERT INTO tasks (project_id, title, status, position, branch, worktree_path, source, pr_number, pr_base_ref)
		 VALUES (?, ?, ?, 1.0, ?, ?, ?, ?, ?)`,
		projectID, title, status, branch, wtPath, source, pn, pb)
	if err != nil {
		t.Fatalf("seed task: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

// addLinkedWorktree adds a linked worktree on a new branch to a repo, returning
// its path. Uses the package's isolated-config helper hygiene.
func addLinkedWorktree(t *testing.T, repo, branch string) string {
	t.Helper()
	wtPath := filepath.Join(t.TempDir(), branch)
	full := append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=test@test"},
		"worktree", "add", wtPath, "-b", branch)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s: %v\n%s", branch, err, out)
	}
	return wtPath
}

// projectGroupsFromList parses the GET /api/worktrees response into typed
// helpers a test can assert on without re-deriving the JSON shape each time.
type listResp struct {
	Unregistered []unregisteredFolder `json:"unregistered"`
	Projects     []struct {
		ProjectID   int64  `json:"project_id"`
		ProjectName string `json:"project_name"`
		IconLetters string `json:"icon_letters"`
		IconColor   string `json:"icon_color"`
		Worktrees   []struct {
			Repo                string  `json:"repo"`
			Path                string  `json:"path"`
			TaskID              int64   `json:"task_id"`
			Classification      string  `json:"classification"`
			Association         *string `json:"association"`
			PRState             *string `json:"pr_state"`
			Branch              string  `json:"branch"`
			Dirty               int     `json:"dirty"`
			Unpushed            *int    `json:"unpushed"`
			Stash               int     `json:"stash"`
			Blocked             bool    `json:"blocked"`
			BlockedPath         *string `json:"blocked_path"`
			Sessions            int     `json:"sessions"`
			SessionsUnavailable bool    `json:"sessions_unavailable"`
		} `json:"worktrees"`
	} `json:"projects"`
	Counts struct {
		Total    int `json:"total"`
		Orphaned int `json:"orphaned"`
	} `json:"counts"`
}

func getList(t *testing.T, srv *httptest.Server) listResp {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/worktrees")
	if err != nil {
		t.Fatalf("GET /api/worktrees: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/worktrees status = %d, want 200", resp.StatusCode)
	}
	var out listResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	return out
}

// TestWorktreeCleanupListClassifies is the core union+classify test: a repo with
// one referenced task worktree + one orphan (git-listed, no task) yields one
// project group with 2 rows (referenced task_id>0, orphan task_id==0); the main
// worktree is absent; counts reflect the non-main rows and orphan subset.
func TestWorktreeCleanupListClassifies(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Alpha", repo)

	// Referenced worktree: a linked worktree with a matching task row. status
	// "done" makes it a cleanup candidate so it is shown (WTREE-01 refinement:
	// the panel lists only candidates; an in-progress referenced row is hidden).
	refPath := addLinkedWorktree(t, repo, "feature")
	seedTaskFull(t, env.db, pid, "Do the thing", "done", "feature", refPath, "manual", 0, "")

	// Orphan worktree: a linked worktree with NO task row.
	_ = addLinkedWorktree(t, repo, "orphan-branch")

	resp := getList(t, srv)
	if len(resp.Projects) != 1 {
		t.Fatalf("projects = %d, want 1; %+v", len(resp.Projects), resp)
	}
	g := resp.Projects[0]
	if g.ProjectName != "Alpha" || g.IconLetters != "PR" {
		t.Errorf("group meta = %q/%q, want Alpha/PR", g.ProjectName, g.IconLetters)
	}
	if len(g.Worktrees) != 2 {
		t.Fatalf("worktrees = %d, want 2 (referenced + orphan, main excluded); %+v", len(g.Worktrees), g.Worktrees)
	}
	var sawRef, sawOrphan bool
	for _, wt := range g.Worktrees {
		if filepath.Clean(wt.Path) == filepath.Clean(repo) {
			t.Errorf("main worktree leaked into rows: %s", wt.Path)
		}
		switch wt.Classification {
		case "referenced":
			sawRef = true
			if wt.TaskID == 0 {
				t.Errorf("referenced row has task_id 0")
			}
			if wt.Association == nil || *wt.Association != "Task: Do the thing" {
				t.Errorf("referenced association = %v, want %q", wt.Association, "Task: Do the thing")
			}
		case "orphan":
			sawOrphan = true
			if wt.TaskID != 0 {
				t.Errorf("orphan row has task_id %d, want 0", wt.TaskID)
			}
			if wt.Association != nil {
				t.Errorf("orphan association = %v, want null", *wt.Association)
			}
		default:
			t.Errorf("unexpected classification %q for %s", wt.Classification, wt.Path)
		}
	}
	if !sawRef || !sawOrphan {
		t.Errorf("classification coverage: referenced=%v orphan=%v", sawRef, sawOrphan)
	}
	if resp.Counts.Total != 2 {
		t.Errorf("counts.total = %d, want 2", resp.Counts.Total)
	}
	if resp.Counts.Orphaned != 1 {
		t.Errorf("counts.orphaned = %d, want 1", resp.Counts.Orphaned)
	}
}

// TestWorktreeCleanupListStalePointer: a task row whose worktree_path is not in
// its repo's git list is a STALE row (task_id>0), with no dirty/unpushed
// computed (dir gone).
func TestWorktreeCleanupListStalePointer(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Beta", repo)

	// A task pointing at a path that was never a git-registered worktree.
	gonePath := filepath.Join(t.TempDir(), "gone")
	staleID := seedTaskFull(t, env.db, pid, "Vanished", "done", "stale-branch", gonePath, "manual", 0, "")

	resp := getList(t, srv)
	if len(resp.Projects) != 1 {
		t.Fatalf("projects = %d, want 1", len(resp.Projects))
	}
	rows := resp.Projects[0].Worktrees
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 stale row; %+v", len(rows), rows)
	}
	r := rows[0]
	if r.Classification != "stale" {
		t.Errorf("classification = %q, want stale", r.Classification)
	}
	if r.TaskID != staleID {
		t.Errorf("stale task_id = %d, want %d", r.TaskID, staleID)
	}
	if r.Dirty != 0 || r.Unpushed != nil {
		t.Errorf("stale row computed flags: dirty=%d unpushed=%v, want 0/null (dir gone)", r.Dirty, r.Unpushed)
	}
	if resp.Counts.Total != 1 || resp.Counts.Orphaned != 0 {
		t.Errorf("counts = %d total / %d orphaned, want 1 / 0", resp.Counts.Total, resp.Counts.Orphaned)
	}
}

// TestWorktreeCleanupListDirtyFlag: a referenced DONE task with 2 uncommitted
// files reports dirty=2; the base resolves so unpushed is a number (0), not null.
// status "done" keeps the row a cleanup candidate (shown) even though it is
// dirty — a done-but-dirty referenced row stays shown as a manual force-remove
// candidate (WTREE-01 refinement).
func TestWorktreeCleanupListDirtyFlag(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Gamma", repo)
	wtPath := addLinkedWorktree(t, repo, "dirty-branch")
	seedTaskFull(t, env.db, pid, "Messy", "done", "dirty-branch", wtPath, "manual", 0, "")

	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(wtPath, name), []byte("x\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	resp := getList(t, srv)
	rows := resp.Projects[0].Worktrees
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Dirty != 2 {
		t.Errorf("dirty = %d, want 2", rows[0].Dirty)
	}
	if rows[0].Unpushed == nil {
		t.Errorf("unpushed = null, want a number (base resolvable in a real repo)")
	}
}

// TestWorktreeCleanupListUnpushedNullDegrade: an orphan worktree checked out on
// a DETACHED HEAD has no branch base to diff against, so its row lists with
// unpushed:null while the GET stays 200 (a resolution failure degrades one row's
// flag, never the whole GET). This exercises the null branch of unpushedBase.
func TestWorktreeCleanupListUnpushedNullDegrade(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Delta", repo)

	// A detached orphan worktree: `git worktree add --detach <path>` checks out
	// HEAD with no branch. It has no task row (orphan) and no branch (detached),
	// so unpushedBase returns ("", false) → unpushed:null.
	wtPath := filepath.Join(t.TempDir(), "detached-orphan")
	full := append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=test@test"},
		"worktree", "add", "--detach", wtPath)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add --detach: %v\n%s", err, out)
	}

	resp := getList(t, srv)
	rows := resp.Projects[0].Worktrees
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1; %+v", len(rows), rows)
	}
	if rows[0].Classification != "orphan" {
		t.Errorf("classification = %q, want orphan", rows[0].Classification)
	}
	if rows[0].Unpushed != nil {
		t.Errorf("unpushed = %d, want null (detached orphan has no base)", *rows[0].Unpushed)
	}
	// The GET returned 200 with the row intact — the degrade path did not 500.
}

// TestWorktreeCleanupListPRStateLowercased: a github_pr row whose PRState returns
// "MERGED" emits pr_state "merged" (lowercase, matching the frontend type), and
// PRState errors leave pr_state null with no 500.
func TestWorktreeCleanupListPRStateLowercased(t *testing.T) {
	pr := &stubPRState{states: map[int]string{42: "MERGED"}}
	srv, env := newCleanupPanelServer(t, pr)
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Epsilon", repo)
	wtPath := addLinkedWorktree(t, repo, "pr-branch")
	seedTaskFull(t, env.db, pid, "Review", "in_review", "pr-branch", wtPath, "github_pr", 42, "main")

	resp := getList(t, srv)
	rows := resp.Projects[0].Worktrees
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].PRState == nil || *rows[0].PRState != "merged" {
		t.Errorf("pr_state = %v, want %q (lowercased from MERGED)", rows[0].PRState, "merged")
	}
	if pr.calls == 0 {
		t.Errorf("PRState was never called for a github_pr row")
	}
}

// TestWorktreeCleanupListPRStateAbsentDegrades: with a gh-absent spy, a github_pr
// row's PRState errors, so under the WTREE-01 refinement the row is HIDDEN
// (gh-unconfirmed ⇒ treated as still-active ⇒ hidden, degrade-don't-break). Its
// project has no other rows, so the group is omitted, counts.total is 0, and the
// GET stays 200 (a gh failure hides one row, never a broken chip / 500).
func TestWorktreeCleanupListPRStateAbsentDegrades(t *testing.T) {
	pr := &stubPRState{err: fmt.Errorf("gh not installed")}
	srv, env := newCleanupPanelServer(t, pr)
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Zeta", repo)
	wtPath := addLinkedWorktree(t, repo, "pr-branch")
	seedTaskFull(t, env.db, pid, "Review", "in_review", "pr-branch", wtPath, "github_pr", 99, "main")

	resp := getList(t, srv)
	if len(resp.Projects) != 0 {
		t.Fatalf("projects = %d, want 0 (gh-unconfirmed PR row hidden, empty group omitted); %+v", len(resp.Projects), resp.Projects)
	}
	if resp.Counts.Total != 0 {
		t.Errorf("counts.total = %d, want 0 (row hidden)", resp.Counts.Total)
	}
	// The GET returned 200 (getList asserts status 200) — degrade did not 500.
}

// TestWorktreeCleanupListShowsOnlyCandidates asserts the WTREE-01 refinement
// (user decision reversing "list every worktree" → "list only cleanup
// candidates"): GET /api/worktrees returns ONLY cleanup-candidate worktrees and
// hides active-work rows.
//
// SHOWN (candidates): orphan, stale pointer, referenced-done task, referenced
// github_pr whose PRState is MERGED or CLOSED.
// HIDDEN (active work): referenced manual task not done (in_progress),
// referenced github_pr whose PRState is OPEN, and a github_pr whose PRState
// lookup errors (gh-unconfirmed ⇒ treated as still-active ⇒ hidden).
// Also: a project whose worktrees are all hidden is omitted from projects, and
// counts.total equals the number of shown rows.
func TestWorktreeCleanupListShowsOnlyCandidates(t *testing.T) {
	pr := &stubPRState{states: map[int]string{
		10: "MERGED", // shown
		11: "CLOSED", // shown
		20: "OPEN",   // hidden (active)
		// 21 has no mapping → PRState errors → hidden (gh-unconfirmed)
	}}
	srv, env := newCleanupPanelServer(t, pr)

	// Alpha: a mix of shown + hidden rows.
	repoA := gitRepoWithCommit(t)
	pidA := seedProjectFull(t, env.db, "Alpha", repoA)

	// SHOWN: orphan (git-listed, no task).
	orphanPath := addLinkedWorktree(t, repoA, "orphan-wt")

	// SHOWN: stale pointer (task path not in git's list).
	stalePath := filepath.Join(t.TempDir(), "gone")
	seedTaskFull(t, env.db, pidA, "Vanished", "in_progress", "stale-branch", stalePath, "manual", 0, "")

	// SHOWN: referenced manual task, status done.
	donePath := addLinkedWorktree(t, repoA, "done-wt")
	seedTaskFull(t, env.db, pidA, "Finished", "done", "done-wt", donePath, "manual", 0, "")

	// SHOWN: referenced github_pr, PRState MERGED.
	mergedPath := addLinkedWorktree(t, repoA, "merged-wt")
	seedTaskFull(t, env.db, pidA, "Merged PR", "in_review", "merged-wt", mergedPath, "github_pr", 10, "main")

	// SHOWN: referenced github_pr, PRState CLOSED.
	closedPath := addLinkedWorktree(t, repoA, "closed-wt")
	seedTaskFull(t, env.db, pidA, "Closed PR", "in_review", "closed-wt", closedPath, "github_pr", 11, "main")

	// HIDDEN: referenced manual task, status in_progress (active work).
	wipPath := addLinkedWorktree(t, repoA, "wip-wt")
	seedTaskFull(t, env.db, pidA, "In progress", "in_progress", "wip-wt", wipPath, "manual", 0, "")

	// HIDDEN: referenced github_pr, PRState OPEN (active work).
	openPath := addLinkedWorktree(t, repoA, "open-wt")
	seedTaskFull(t, env.db, pidA, "Open PR", "in_review", "open-wt", openPath, "github_pr", 20, "main")

	// HIDDEN: referenced github_pr whose PRState lookup errors (gh-unconfirmed).
	errPath := addLinkedWorktree(t, repoA, "err-wt")
	seedTaskFull(t, env.db, pidA, "Unknown PR", "in_review", "err-wt", errPath, "github_pr", 21, "main")

	// Beta: only active-work rows → project group must be omitted entirely.
	repoB := gitRepoWithCommit(t)
	pidB := seedProjectFull(t, env.db, "Beta", repoB)
	betaWIP := addLinkedWorktree(t, repoB, "beta-wip")
	seedTaskFull(t, env.db, pidB, "Beta WIP", "in_progress", "beta-wip", betaWIP, "manual", 0, "")

	resp := getList(t, srv)

	// Beta has zero shown rows → omitted; only Alpha remains.
	if len(resp.Projects) != 1 {
		t.Fatalf("projects = %d, want 1 (Beta omitted — all rows hidden); %+v", len(resp.Projects), resp.Projects)
	}
	g := resp.Projects[0]
	if g.ProjectName != "Alpha" {
		t.Fatalf("shown project = %q, want Alpha (Beta must be omitted)", g.ProjectName)
	}

	shown := map[string]string{} // clean path -> classification
	for _, wt := range g.Worktrees {
		shown[filepath.Clean(wt.Path)] = wt.Classification
	}

	wantShown := map[string]string{
		filepath.Clean(orphanPath): "orphan",
		filepath.Clean(stalePath):  "stale",
		filepath.Clean(donePath):   "referenced",
		filepath.Clean(mergedPath): "referenced",
		filepath.Clean(closedPath): "referenced",
	}
	for p, cls := range wantShown {
		got, ok := shown[p]
		if !ok {
			t.Errorf("candidate row missing from list: %s (want classification %q)", p, cls)
			continue
		}
		if got != cls {
			t.Errorf("row %s classification = %q, want %q", p, got, cls)
		}
	}

	for _, p := range []string{wipPath, openPath, errPath, betaWIP} {
		if _, in := shown[filepath.Clean(p)]; in {
			t.Errorf("active-work row wrongly shown: %s", p)
		}
	}

	if len(g.Worktrees) != len(wantShown) {
		t.Errorf("shown rows = %d, want %d (only candidates); rows=%v", len(g.Worktrees), len(wantShown), shown)
	}

	// counts.total counts only shown rows; counts.orphaned only shown orphans.
	if resp.Counts.Total != len(wantShown) {
		t.Errorf("counts.total = %d, want %d (shown rows only)", resp.Counts.Total, len(wantShown))
	}
	if resp.Counts.Orphaned != 1 {
		t.Errorf("counts.orphaned = %d, want 1 (only the shown orphan)", resp.Counts.Orphaned)
	}
}

// --- Task 2: remove / clean-eligible / clear-pointer ---

// postJSON POSTs a JSON body and returns (status, decoded map). A non-JSON body
// (204/empty) yields an empty map.
func postJSON(t *testing.T, url string, body any) (int, map[string]any) {
	t.Helper()
	return doJSON(t, "POST", url, body)
}

// TestWorktreeCleanupRemove: a clean referenced worktree removed via the shared
// gated path returns 204 and the task's worktree columns are nulled.
func TestWorktreeCleanupRemove(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Alpha", repo)
	wtPath := addLinkedWorktree(t, repo, "feature")
	id := seedTaskFull(t, env.db, pid, "Do it", "done", "feature", wtPath, "manual", 0, "")

	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": wtPath, "task_id": id, "force": true, "stop_sessions": true,
	})
	if status != http.StatusNoContent {
		t.Fatalf("remove status = %d, want 204; body=%v", status, body)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree dir still present after remove: %v", err)
	}
	br, wp := taskColsFor(t, env.db, id)
	if br != "" || wp != "" {
		t.Errorf("task columns not nulled after remove: branch=%q worktree_path=%q", br, wp)
	}
}

// TestWorktreeCleanupRemoveRejectsUnenumeratedPath (CR-01) asserts the remove
// handler validates (repo, path) against the enumerated set: a request whose
// path is NOT a real, enumerated worktree returns 404 "no such worktree" and
// nulls NO DB columns. The pre-fix handler force-removed an arbitrary body path
// and nulled the client's task_id independently.
func TestWorktreeCleanupRemoveRejectsUnenumeratedPath(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Alpha", repo)

	// A real, healthy worktree + task that must remain untouched.
	realPath := addLinkedWorktree(t, repo, "real")
	victim := seedTaskFull(t, env.db, pid, "Victim", "done", "real", realPath, "manual", 0, "")

	// A path that is NOT an enumerated worktree of this (or any) project.
	bogusPath := filepath.Join(t.TempDir(), "not-a-worktree")

	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": bogusPath, "task_id": victim, "force": true, "stop_sessions": true,
	})
	if status != http.StatusNotFound {
		t.Fatalf("remove of unenumerated path status = %d, want 404; body=%v", status, body)
	}
	// The victim task's columns must be intact — the mismatched request must not
	// null an unrelated (or any) task.
	br, wp := taskColsFor(t, env.db, victim)
	if br == "" || wp == "" {
		t.Errorf("victim task columns nulled by an unenumerated-path remove: branch=%q worktree_path=%q", br, wp)
	}
	// The real worktree must still be on disk (nothing removed).
	if _, err := os.Stat(realPath); err != nil {
		t.Errorf("real worktree removed by an unenumerated-path request: %v", err)
	}
}

// TestWorktreeCleanupRemoveNullsMatchedTaskNotBodyTaskID (CR-01) asserts the
// null-columns UPDATE targets the task of the MATCHED enumerated worktree, NOT
// the client-supplied task_id. A body whose path matches worktree A but whose
// task_id names an unrelated task B must remove A and null A's columns, leaving
// B's columns fully intact.
func TestWorktreeCleanupRemoveNullsMatchedTaskNotBodyTaskID(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Beta", repo)

	// Worktree A (the real remove target) with task A.
	pathA := addLinkedWorktree(t, repo, "wt-a")
	taskA := seedTaskFull(t, env.db, pid, "Task A", "done", "wt-a", pathA, "manual", 0, "")

	// Worktree B with task B — an UNRELATED live worktree the client wrongly names.
	pathB := addLinkedWorktree(t, repo, "wt-b")
	taskB := seedTaskFull(t, env.db, pid, "Task B", "done", "wt-b", pathB, "manual", 0, "")

	// Request removes A's path but (maliciously/erroneously) names task B.
	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": pathA, "task_id": taskB, "force": true, "stop_sessions": true,
	})
	if status != http.StatusNoContent {
		t.Fatalf("remove status = %d, want 204; body=%v", status, body)
	}
	// A was removed and A's columns nulled (derived from the matched worktree).
	if _, err := os.Stat(pathA); !os.IsNotExist(err) {
		t.Errorf("worktree A not removed: %v", err)
	}
	brA, wpA := taskColsFor(t, env.db, taskA)
	if brA != "" || wpA != "" {
		t.Errorf("matched task A columns not nulled: branch=%q worktree_path=%q", brA, wpA)
	}
	// B — the client's mismatched task_id — must be FULLY intact (its worktree
	// still exists on disk and its DB columns untouched).
	brB, wpB := taskColsFor(t, env.db, taskB)
	if brB == "" || wpB == "" {
		t.Errorf("unrelated task B columns nulled from client task_id: branch=%q worktree_path=%q", brB, wpB)
	}
	if _, err := os.Stat(pathB); err != nil {
		t.Errorf("worktree B removed — the wrong tree was destroyed: %v", err)
	}
}

// TestWorktreeCleanupRemoveOrphanTaskIDZero (CR-01) asserts an ENUMERATED orphan
// worktree (no task row) still removes with taskID=0 after path validation — the
// validation admits real orphans, only the null-columns UPDATE is skipped.
func TestWorktreeCleanupRemoveOrphanTaskIDZero(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Gamma", repo)

	// An orphan: a git-listed worktree with NO task row.
	orphanPath := addLinkedWorktree(t, repo, "orphan")

	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": orphanPath, "task_id": 0, "force": true, "stop_sessions": true,
	})
	if status != http.StatusNoContent {
		t.Fatalf("orphan remove status = %d, want 204; body=%v", status, body)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Errorf("orphan worktree not removed: %v", err)
	}
}

// TestWorktreeCleanupBlocked: a permission-blocked shell (a mode-000 subdir git
// can't delete) returns HTTP 200 with {outcome:"blocked", path:...}, NOT a 500,
// and does NOT --force (the tree survives).
func TestWorktreeCleanupBlocked(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: mode-000 does not block removal")
	}
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Beta", repo)
	wtPath := addLinkedWorktree(t, repo, "blocked-branch")
	id := seedTaskFull(t, env.db, pid, "Blocked", "done", "blocked-branch", wtPath, "manual", 0, "")

	blocked := filepath.Join(wtPath, ".db")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatalf("mkdir blocked: %v", err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "x"), []byte("secret\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chmod(blocked, 0o000); err != nil {
		t.Fatalf("chmod 000: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })

	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": wtPath, "task_id": id, "force": true, "stop_sessions": true,
	})
	if status != http.StatusOK {
		t.Fatalf("blocked remove status = %d, want 200 (not 500); body=%v", status, body)
	}
	if body["outcome"] != "blocked" {
		t.Errorf("outcome = %v, want %q", body["outcome"], "blocked")
	}
	if body["path"] == nil || body["path"] == "" {
		t.Errorf("blocked response missing offending path: %v", body)
	}
	// Refuse before invoking Git. A failed Git removal can leave a shell
	// directory even after it has already deleted the registration.
	if _, err := env.wt.LinkedEntry(t.Context(), repo, wtPath); err != nil {
		t.Fatal("blocked removal lost Git registration", err)
	}
	gitIn(t, wtPath, "rev-parse", "--verify", "HEAD")
}

// TestWorktreeCleanupCleanEligibleDryRun: preview with 1 orphan (clean) + 1
// done-clean-referenced + 1 dirty-done-referenced returns exactly the orphan
// (reason "orphaned") and the clean done row (reason "done"); the dirty one is
// excluded (a tripped gate makes it ineligible; bulk never forces).
func TestWorktreeCleanupCleanEligibleDryRun(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Gamma", repo)

	orphanPath := addLinkedWorktree(t, repo, "orphan-wt")

	doneCleanPath := addLinkedWorktree(t, repo, "done-clean")
	seedTaskFull(t, env.db, pid, "Done clean", "done", "done-clean", doneCleanPath, "manual", 0, "")

	dirtyDonePath := addLinkedWorktree(t, repo, "done-dirty")
	seedTaskFull(t, env.db, pid, "Done dirty", "done", "done-dirty", dirtyDonePath, "manual", 0, "")
	if err := os.WriteFile(filepath.Join(dirtyDonePath, "wip.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write dirty: %v", err)
	}

	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", nil)
	if status != http.StatusOK {
		t.Fatalf("dry-run status = %d, want 200; body=%v", status, body)
	}
	itemsRaw, _ := body["items"].([]any)
	byPath := map[string]string{}
	for _, it := range itemsRaw {
		m, _ := it.(map[string]any)
		byPath[filepath.Clean(m["path"].(string))] = m["reason"].(string)
	}
	if len(byPath) != 2 {
		t.Fatalf("preview items = %d, want 2 (orphan + done-clean); got %v", len(byPath), byPath)
	}
	if r := byPath[filepath.Clean(orphanPath)]; r != "orphaned" {
		t.Errorf("orphan reason = %q, want %q", r, "orphaned")
	}
	if r := byPath[filepath.Clean(doneCleanPath)]; r != "done" {
		t.Errorf("done-clean reason = %q, want %q", r, "done")
	}
	if _, in := byPath[filepath.Clean(dirtyDonePath)]; in {
		t.Errorf("dirty-done worktree wrongly eligible: %v", byPath)
	}
}

// TestWorktreeCleanupCleanEligibleExecute: the applied bulk removes the eligible
// set best-effort and reports {removed, skipped}; it removes the orphan + clean
// done rows and leaves the dirty one on disk (never forced).
func TestWorktreeCleanupCleanEligibleExecute(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Delta", repo)

	orphanPath := addLinkedWorktree(t, repo, "orphan-wt")
	doneCleanPath := addLinkedWorktree(t, repo, "done-clean")
	seedTaskFull(t, env.db, pid, "Done clean", "done", "done-clean", doneCleanPath, "manual", 0, "")
	dirtyDonePath := addLinkedWorktree(t, repo, "done-dirty")
	seedTaskFull(t, env.db, pid, "Done dirty", "done", "done-dirty", dirtyDonePath, "manual", 0, "")
	if err := os.WriteFile(filepath.Join(dirtyDonePath, "wip.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write dirty: %v", err)
	}

	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", nil)
	if status != http.StatusOK {
		t.Fatalf("execute status = %d, want 200; body=%v", status, body)
	}
	if body["removed"] != float64(2) {
		t.Errorf("removed = %v, want 2", body["removed"])
	}
	for _, p := range []string{orphanPath, doneCleanPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("eligible worktree not removed: %s", p)
		}
	}
	// The dirty-done worktree was never forced → still on disk.
	if _, err := os.Stat(dirtyDonePath); err != nil {
		t.Errorf("dirty-done worktree removed (forced!) — bulk must never force: %v", err)
	}
}

// TestWorktreeCleanupClearPointer: clearing a stale pointer nulls the task's
// worktree columns, keeps the row, and returns 204.
func TestWorktreeCleanupClearPointer(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Epsilon", repo)
	gonePath := filepath.Join(t.TempDir(), "gone")
	id := seedTaskFull(t, env.db, pid, "Vanished", "done", "kept-branch", gonePath, "manual", 0, "")

	status, body := postJSON(t, srv.URL+"/api/worktrees/clear-pointer", map[string]any{"task_id": id})
	if status != http.StatusNoContent {
		t.Fatalf("clear-pointer status = %d, want 204; body=%v", status, body)
	}
	// The row still exists with worktree_path NULL (D-07 keeps the row + branch).
	var count int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = ?`, id).Scan(&count); err != nil {
		t.Fatalf("count task: %v", err)
	}
	if count != 1 {
		t.Fatalf("task row deleted by clear-pointer, want kept")
	}
	br, wp := taskColsFor(t, env.db, id)
	if wp != "" {
		t.Errorf("worktree_path = %q, want NULL after clear-pointer", wp)
	}
	if br != "" {
		t.Errorf("branch = %q, want NULL after clear-pointer (columns nulled, row kept)", br)
	}
}

func TestWorktreeCleanupClearPointerAfterCheckoutRecreated(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Restored", repo)
	path := filepath.Join(t.TempDir(), "restored")
	id := seedTaskFull(t, env.db, pid, "Back", "done", "restored", path, "manual", 0, "")
	gitIn(t, repo, "worktree", "add", "-b", "restored", path)
	status, body := postJSON(t, srv.URL+"/api/worktrees/clear-pointer", map[string]any{"task_id": id})
	if status != http.StatusConflict {
		t.Fatalf("clear pointer = %d, want conflict, body %v", status, body)
	}
	if branch, got := taskColsFor(t, env.db, id); branch != "restored" || got != path {
		t.Fatalf("lost registered checkout %q %q", branch, got)
	}
}

func TestWorktreeCleanupListWarnings(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	seedProjectFull(t, env.db, "Test", t.TempDir())
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$GIT_TEST_ERROR\" >&2\nexit 129\n"), 0700); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	t.Setenv("GIT_TEST_ERROR", "error: unknown switch `z'")
	getList(t, srv)
	if strings.Contains(logs.String(), "worktree list failed") {
		t.Fatalf("repeated startup warning: %s", logs.String())
	}
	t.Setenv("GIT_TEST_ERROR", "fatal: not a git repository")
	getList(t, srv)
	if !strings.Contains(logs.String(), "not a git repository") {
		t.Fatalf("missing repository warning: %s", logs.String())
	}
}

// TestWorktreeCleanupListNoStaleOnFailedList (WR-01) asserts that a transient
// `git worktree list` FAILURE does NOT fabricate "stale" rows. When List errors
// for a project, gitByPath is empty; the pre-fix code then classified EVERY DB
// task in that project as "stale" (surfacing a metadata-destroying Clear-pointer
// on a false signal). A stale classification must require a SUCCESSFUL list that
// genuinely lacks the path. Here repo_path points at a non-git directory so
// List() errors; the project's task must therefore NOT appear as a stale row.
func TestWorktreeCleanupListNoStaleOnFailedList(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})

	// A directory that is NOT a git repo → List(ctx, notARepo) shells out to
	// `git worktree list` there and returns lerr != nil.
	notARepo := t.TempDir()
	pid := seedProjectFull(t, env.db, "Eta", notARepo)

	// A task with a worktree_path. Its dir exists on disk (so this is not a
	// genuinely-vanished pointer) — the only reason it would be "stale" is the
	// failed list wrongly reporting it absent-in-git.
	wtDir := filepath.Join(t.TempDir(), "wt")
	if err := os.Mkdir(wtDir, 0o755); err != nil {
		t.Fatalf("mkdir wt: %v", err)
	}
	seedTaskFull(t, env.db, pid, "Present", "done", "some-branch", wtDir, "manual", 0, "")

	resp := getList(t, srv)
	for _, g := range resp.Projects {
		for _, wt := range g.Worktrees {
			if wt.Classification == "stale" {
				t.Errorf("stale row fabricated from a failed git list: %+v", wt)
			}
		}
	}
	if resp.Counts.Total != 0 {
		t.Errorf("counts.total = %d, want 0 (failed list must not surface stale rows)", resp.Counts.Total)
	}
}

// TestWorktreeCleanupListSinglePRStateCall (WR-02) asserts that a shown
// github_pr row resolves its PR state EXACTLY ONCE across the whole list
// request. The pre-fix code called PRState twice per shown github_pr row
// (isCleanupCandidate→eligibilityReason AND buildRow) — non-atomic, so
// eligibility and displayed pr_state could disagree. One row, MERGED ⇒ one
// gh call; the displayed pr_state must be "merged".
func TestWorktreeCleanupListSinglePRStateCall(t *testing.T) {
	pr := &stubPRState{states: map[int]string{42: "MERGED"}}
	srv, env := newCleanupPanelServer(t, pr)
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Theta", repo)
	wtPath := addLinkedWorktree(t, repo, "pr-branch")
	seedTaskFull(t, env.db, pid, "Review", "in_review", "pr-branch", wtPath, "github_pr", 42, "main")

	resp := getList(t, srv)
	rows := resp.Projects[0].Worktrees
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].PRState == nil || *rows[0].PRState != "merged" {
		t.Errorf("pr_state = %v, want %q", rows[0].PRState, "merged")
	}
	if pr.calls != 1 {
		t.Errorf("PRState calls = %d, want exactly 1 (WR-02: resolve PR state once per row)", pr.calls)
	}
}

// TestWorktreeCleanupCleanEligibleSinglePRStateCall (WR-02) asserts the
// clean-eligible path (which shares enumerate()+eligibilityReason) also makes
// exactly ONE gh call per PR row — computeEligible reads the stored resolution,
// never re-invoking PRState.
func TestWorktreeCleanupCleanEligibleSinglePRStateCall(t *testing.T) {
	pr := &stubPRState{states: map[int]string{7: "MERGED"}}
	srv, env := newCleanupPanelServer(t, pr)
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Iota", repo)
	wtPath := addLinkedWorktree(t, repo, "pr-clean")
	seedTaskFull(t, env.db, pid, "Merged clean", "in_review", "pr-clean", wtPath, "github_pr", 7, "main")

	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", nil)
	if status != http.StatusOK {
		t.Fatalf("dry-run status = %d, want 200; body=%v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("eligible items = %d, want 1 (merged PR, clean); body=%v", len(items), body)
	}
	if pr.calls != 1 {
		t.Errorf("PRState calls = %d, want exactly 1 (WR-02: one gh call per PR row)", pr.calls)
	}
}

// Explicit flags relax only their own gates, and never the task lifecycle gate.
func TestWorktreeCleanupInclusionOptions(t *testing.T) {
	for _, tc := range []struct {
		name            string
		unpushed, dirty bool
		want            int
	}{
		{"defaults", false, false, 0},
		{"unpushed only", true, false, 1},
		{"dirty only despite unrelated stash", false, true, 1},
		{"both", true, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, env := newCleanupPanelServer(t, &stubPRState{})
			repo := gitRepoWithCommit(t)
			pid := seedProjectFull(t, env.db, "Options", repo)
			local := addLinkedWorktree(t, repo, "local")
			seedTaskFull(t, env.db, pid, "Local", "done", "local", local, "manual", 0, "")
			if err := os.WriteFile(filepath.Join(local, "local.txt"), []byte("local"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, local, "add", ".")
			gitIn(t, local, "commit", "-m", "local commit")
			if err := os.WriteFile(filepath.Join(local, "local.txt"), []byte("stash"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, local, "stash", "push", "-m", "keep stash")
			dirty := addLinkedWorktree(t, repo, "dirty")
			seedTaskFull(t, env.db, pid, "Dirty", "done", "dirty", dirty, "manual", 0, "")
			if err := os.WriteFile(filepath.Join(dirty, "unsaved.txt"), []byte("unsaved"), 0o644); err != nil {
				t.Fatal(err)
			}
			active := addLinkedWorktree(t, repo, "active")
			seedTaskFull(t, env.db, pid, "Active", "in_progress", "active", active, "manual", 0, "")
			opts := map[string]any{"include_unpushed": tc.unpushed, "include_dirty": tc.dirty}
			status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", opts)
			if status != 200 {
				t.Fatalf("preview: %d %v", status, body)
			}
			items := body["items"].([]any)
			if len(items) != tc.want {
				t.Fatalf("preview count: %d, want %d", len(items), tc.want)
			}
			opts["targets"] = items
			status, body = postJSON(t, srv.URL+"/api/worktrees/clean-eligible", opts)
			if status != 200 || body["removed"] != float64(tc.want) {
				t.Fatalf("execute: %d %v", status, body)
			}
			if _, err := os.Stat(active); err != nil {
				t.Fatal("active task removed", err)
			}
			gitIn(t, repo, "show-ref", "--verify", "refs/heads/local")
			gitIn(t, repo, "rev-parse", "--verify", "refs/stash")
			if !tc.dirty {
				if _, err := os.Stat(dirty); err != nil {
					t.Fatal("dirty worktree removed without consent", err)
				}
			}
			if !tc.unpushed {
				if _, err := os.Stat(local); err != nil {
					t.Fatal("local commit removed without consent", err)
				}
			}
		})
	}
}

func TestWorktreeCleanupStreamAndPreviewScope(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Stream", repo)
	selected := addLinkedWorktree(t, repo, "selected")
	other := addLinkedWorktree(t, repo, "other")
	changed := addLinkedWorktree(t, repo, "changed")
	if err := os.WriteFile(filepath.Join(changed, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"targets": []map[string]string{{"repo": repo, "path": selected}, {"repo": repo, "path": changed}}})
	resp, err := http.Post(srv.URL+"/api/worktrees/clean-eligible?stream=1", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("response: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	decoder := json.NewDecoder(resp.Body)
	var records []cleanupProgress
	for {
		var p cleanupProgress
		err := decoder.Decode(&p)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, p)
	}
	if len(records) != 3 {
		t.Fatalf("records: %+v", records)
	}
	last := records[len(records)-1]
	if !last.Done || last.Total != 2 || last.Completed != 2 || last.Removed != 1 || last.Skipped != 1 {
		t.Fatalf("final: %+v", last)
	}
	if records[0].Done || records[0].Completed != 1 {
		t.Fatalf("initial: %+v", records[0])
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("worktree outside preview removed", err)
	}
	if _, err := os.Stat(changed); err != nil {
		t.Fatal("newly dirty worktree removed", err)
	}
	if _, err := os.Stat(selected); !os.IsNotExist(err) {
		t.Fatal("selected worktree still exists", err)
	}
}

func TestWorktreeCleanupDirtyOptInDoesNotRequireUnpushedOptIn(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Dirty only", repo)
	dirty := addLinkedWorktree(t, repo, "dirty-only")
	if err := os.WriteFile(filepath.Join(dirty, "unsaved.txt"), []byte("unsaved"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"include_dirty": true})
	if status != 200 || body["removed"] != float64(1) {
		t.Fatalf("execute: %d %v", status, body)
	}
	if _, err := os.Stat(dirty); !os.IsNotExist(err) {
		t.Fatal("dirty worktree not removed", err)
	}
	gitIn(t, repo, "show-ref", "--verify", "refs/heads/dirty-only")
}

func TestWorktreeCleanupDetachedRemainsProtectedWithOptIns(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Detached", repo)
	detached := filepath.Join(t.TempDir(), "detached")
	gitIn(t, repo, "worktree", "add", "--detach", detached)
	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"include_unpushed": true, "include_dirty": true})
	if status != 200 || body["removed"] != float64(0) {
		t.Fatalf("execute: %d %v", status, body)
	}
	if _, err := os.Stat(detached); err != nil {
		t.Fatal("detached worktree removed", err)
	}
}

func TestWorktreeCleanupOptInsNeverStopRunningSession(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Running", repo)
	path := addLinkedWorktree(t, repo, "running")
	id := seedTaskFull(t, env.db, pid, "Running", "done", "running", path, "manual", 0, "")
	if _, err := env.mgr.Spawn(session.SpawnOpts{Cwd: path, TaskID: id, Shell: "/bin/sh"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.mgr.StopAllForTask(id) })
	status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"include_unpushed": true, "include_dirty": true})
	if status != 200 || body["removed"] != float64(0) {
		t.Fatalf("execute: %d %v", status, body)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("running worktree removed", err)
	}
	sessions := env.mgr.ListByTask(id)
	if len(sessions) != 1 || sessions[0].Status != session.StatusRunning {
		t.Fatalf("running session stopped: %+v", sessions)
	}
}

func TestDonePRVisibleWithoutGitHub(t *testing.T) {
	pr := &stubPRState{err: fmt.Errorf("offline")}
	srv, env := newCleanupPanelServer(t, pr)
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Done PR", repo)
	path := addLinkedWorktree(t, repo, "done-pr")
	seedTaskFull(t, env.db, pid, "Finished", "done", "done-pr", path, "github_pr", 42, "main")
	if err := os.WriteFile(filepath.Join(path, "local.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	resp := getList(t, srv)
	if resp.Counts.Total != 1 || resp.Projects[0].Worktrees[0].Dirty == 0 {
		t.Fatalf("blocked Done PR missing: %+v", resp)
	}
	if pr.calls != 0 {
		t.Fatalf("Done task needs no PR lookup, got %d", pr.calls)
	}
}

// gh -R accepts a GitHub repository, never the local checkout directory.
func TestWorktreeCleanupPRUsesGitHubRepository(t *testing.T) {
	for _, state := range []string{"MERGED", "CLOSED"} {
		t.Run(state, func(t *testing.T) {
			pr := &stubPRState{repo: "owner/project", states: map[int]string{42: state}}
			srv, env := newCleanupPanelServer(t, pr)
			repo := gitRepoWithCommit(t)
			pid := seedProjectFull(t, env.db, "PR project", repo)
			if _, err := env.db.Exec(`UPDATE projects SET github_repo='owner/project' WHERE id=?`, pid); err != nil {
				t.Fatal(err)
			}
			path := addLinkedWorktree(t, repo, "pr-work")
			seedTaskFull(t, env.db, pid, "Review", "in_review", "pr-work", path, "github_pr", 42, "main")
			if err := os.WriteFile(filepath.Join(path, "local.txt"), []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			resp := getList(t, srv)
			if resp.Counts.Total != 1 {
				t.Fatalf("closed PR hidden: %+v", resp)
			}
			row := resp.Projects[0].Worktrees[0]
			if row.Repo != repo || row.Dirty == 0 || row.PRState == nil {
				t.Fatalf("incorrect row: %+v", row)
			}
			status, body := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", map[string]any{"include_dirty": true, "include_unpushed": true})
			items, _ := body["items"].([]any)
			if status != http.StatusOK || len(items) != 1 {
				t.Fatalf("PR not available for bulk cleanup: status=%d body=%v", status, body)
			}
			status, body = postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"include_dirty": true, "include_unpushed": true, "targets": items})
			if status != http.StatusOK {
				t.Fatalf("cleanup failed: status=%d body=%v", status, body)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("PR worktree still exists: %v", err)
			}

		})
	}
}

func TestWorktreeCleanupRemoveLockedCleanWorktree(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Locked", repo)
	path := addLinkedWorktree(t, repo, "locked-clean")
	id := seedTaskFull(t, env.db, pid, "Finished", "done", "locked-clean", path, "manual", 0, "")
	gitIn(t, repo, "worktree", "lock", "--reason", "initializing", path)
	status, body := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{"repo": repo, "path": path, "force": false})
	if status != http.StatusInternalServerError {
		t.Fatalf("expected lock error: %d %v", status, body)
	}
	status, body = postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{"repo": repo, "path": path, "force": true, "stop_sessions": true})
	if status != http.StatusNoContent {
		t.Fatalf("force remove failed: %d %v", status, body)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
	_, wp := taskColsFor(t, env.db, id)
	if wp != "" {
		t.Fatalf("worktree pointer remains: %q", wp)
	}
	gitIn(t, repo, "rev-parse", "--verify", "refs/heads/locked-clean")
}

func TestWorktreeCleanupPublishedTopicWithSharedStash(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Shared stash", repo)
	path := addLinkedWorktree(t, repo, "topic")
	seedTaskFull(t, env.db, pid, "Done", "done", "original", path, "manual", 0, "")
	gitIn(t, path, "commit", "--allow-empty", "-m", "published topic")
	gitIn(t, path, "update-ref", "refs/remotes/origin/topic", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("main WIP"), 0600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "stash", "push")
	stash := gitOut(t, repo, "rev-parse", "refs/stash")
	row := getList(t, srv).Projects[0].Worktrees[0]
	if row.Branch != "topic" || row.Stash != 1 || row.Unpushed == nil || *row.Unpushed != 0 {
		t.Fatalf("misleading cleanup row: %+v", row)
	}
	_, preview := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", nil)
	if items := preview["items"].([]any); len(items) != 1 {
		t.Fatal("published branch excluded by shared stash", preview)
	}
	status, result := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"targets": preview["items"]})
	if status != 200 || result["removed"] != float64(1) {
		t.Fatal(status, result)
	}
	if got := gitOut(t, repo, "rev-parse", "refs/stash"); got != stash {
		t.Fatal("stash changed")
	}
	gitIn(t, repo, "rev-parse", "--verify", "refs/heads/topic")
}

func TestWorktreeCleanupBulkRespectsLocksAndDetachedTasks(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Protected", repo)
	for _, branch := range []string{"locked", "detached"} {
		path := addLinkedWorktree(t, repo, branch)
		seedTaskFull(t, env.db, pid, branch, "done", branch, path, "manual", 0, "")
		if branch == "locked" {
			gitIn(t, repo, "worktree", "lock", path)
		} else {
			gitIn(t, path, "switch", "--detach")
		}
	}
	for _, opts := range []map[string]any{nil, {"include_dirty": true, "include_unpushed": true}} {
		status, result := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", opts)
		if status != 200 || result["removed"] != float64(0) {
			t.Fatal("bulk cleanup bypassed lock or detached checkout", status, result)
		}
	}
}

func TestWorktreeCleanupCannotVerifyDetachedSession(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Unavailable tmux", repo)
	path := addLinkedWorktree(t, repo, "shell")
	id := seedTaskFull(t, env.db, pid, "Done", "done", "shell", path, "manual", 0, "")
	if _, err := env.db.Exec("INSERT INTO tmux_sessions(task_id,n,name) VALUES (?,1,'saved')", id); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	row := getList(t, srv).Projects[0].Worktrees[0]
	if row.Sessions != 0 || !row.SessionsUnavailable {
		t.Fatalf("inconclusive session probe reported as certain: %+v", row)
	}
	if removed, _, err := CleanupIdleTaskWorktree(t.Context(), env.db, env.wt, env.mgr, tmux.Client{}, id, repo, path); removed || err == nil {
		t.Fatal("automatic cleanup ignored failed session check")
	}
	_, preview := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", map[string]any{"include_dirty": true, "include_unpushed": true})
	if len(preview["items"].([]any)) != 0 {
		t.Fatal("bulk cleanup ignored failed session check")
	}
	status, _ := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": path, "stop_sessions": true, "force": true,
	})
	if _, err := os.Stat(path); status != 500 || err != nil {
		t.Fatal("forced cleanup ignored a failed stop", status, err)
	}
}

func TestWorktreeCleanupOrphanLeavesGlobalSessionRunning(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	seedProjectFull(t, env.db, "Orphans", repo)
	path := addLinkedWorktree(t, repo, "orphan")
	sess, err := env.mgr.Spawn(session.SpawnOpts{Cwd: t.TempDir(), Shell: "/bin/sh", Global: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Stop()
	status, result := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{
		"repo": repo, "path": path, "stop_sessions": true, "force": true,
	})
	if status != 204 || sess.Info().Status != session.StatusRunning {
		t.Fatal("orphan removal affected global session", status, result, sess.Info().Status)
	}
}

func TestCleanupUnregisteredFoldersAreReadOnly(t *testing.T) {
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Leftovers", repo)
	base := t.TempDir()
	if err := settings.Set(env.db, settings.KeyWorktreeBase, base); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, filepath.Base(repo))
	makeDir := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	broken := makeDir("broken-1")
	missing := makeDir("missing-2")
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: ../gone\n"), 0600); err != nil {
		t.Fatal(err)
	}
	makeDir("other")
	makeDir("repo-3/.git")
	makeDir("../unrelated/task-7")
	if err := os.Symlink(missing, filepath.Join(dir, "link-4")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec("INSERT INTO adopted_directories(path) VALUES (?)", makeDir("adopted-5")); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(dir, "active-6")
	gitIn(t, repo, "worktree", "add", "-b", "active", active)
	seedTaskFull(t, env.db, pid, "Active", "in_progress", "active", active, "manual", 0, "")

	resp := getList(t, srv)
	found := resp.Unregistered
	if resp.Counts.Total != 0 || len(found) != 2 || found[0] != (unregisteredFolder{broken, "broken_link"}) ||
		found[1] != (unregisteredFolder{missing, "missing_metadata"}) {
		t.Fatalf("unexpected cleanup inventory: %+v", resp)
	}
	_, result := postJSON(t, srv.URL+"/api/worktrees/clean-eligible", map[string]any{"include_dirty": true, "include_unpushed": true})
	if result["removed"] != float64(0) {
		t.Fatal(result)
	}
	for _, folder := range found {
		status, _ := postJSON(t, srv.URL+"/api/worktrees/remove", map[string]any{"repo": repo, "path": folder.Path, "force": true})
		if status != http.StatusNotFound {
			t.Fatal("unregistered path accepted for forced removal", status)
		}
		if _, err := os.Stat(folder.Path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCleanupProtectsIgnoredReadOnlyCacheBeforeGitRemoval(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory write permissions")
	}
	srv, env := newCleanupPanelServer(t, &stubPRState{})
	repo := gitRepoWithCommit(t)
	pid := seedProjectFull(t, env.db, "Cache", repo)
	path := addLinkedWorktree(t, repo, "finished")
	id := seedTaskFull(t, env.db, pid, "Done", "done", "finished", path, "manual", 0, "")
	cache := filepath.Join(path, ".ruff_cache")
	if err := os.Mkdir(cache, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, ".gitignore"), []byte("*\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cache, 0555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(cache, 0755)
	row := getList(t, srv).Projects[0].Worktrees[0]
	if row.Dirty != 0 || !row.Blocked || row.BlockedPath == nil || *row.BlockedPath != cache {
		t.Fatalf("missing blocked warning for a clean checkout: %+v", row)
	}
	_, preview := postJSON(t, srv.URL+"/api/worktrees/clean-eligible?dry_run=1", map[string]any{"include_dirty": true, "include_unpushed": true})
	if len(preview["items"].([]any)) != 0 {
		t.Fatal("blocked checkout included in preview")
	}
	clean := func() (bool, string, error) {
		return CleanupIdleTaskWorktree(t.Context(), env.db, env.wt, env.mgr, tmux.Client{}, id, repo, path)
	}
	if removed, reason, err := clean(); removed || reason != "blocked" || err == nil {
		t.Fatal(removed, reason, err)
	}
	if _, err := env.wt.LinkedEntry(t.Context(), repo, path); err != nil {
		t.Fatal("partial removal lost the Git registration", err)
	}
	if _, err := os.Stat(filepath.Join(path, "file.txt")); err != nil {
		t.Fatal("partial removal lost tracked files", err)
	}
	if err := os.Chmod(cache, 0755); err != nil {
		t.Fatal(err)
	}
	if row := getList(t, srv).Projects[0].Worktrees[0]; row.Blocked {
		t.Fatal("blocked warning did not clear")
	}
	if removed, reason, err := clean(); !removed || err != nil {
		t.Fatal(removed, reason, err)
	}
}
