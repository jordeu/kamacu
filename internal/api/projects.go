package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kamacu/internal/github"
	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// Project is the JSON shape of a project row (RESEARCH.md Pattern 4).
// Description is NOT NULL ("" when unset). GithubRepo is a pointer so an
// unlinked project serializes as JSON null (distinct from "").
type Project struct {
	AutomationBoardKey string  `json:"automation_board_key"`
	ID                 int64   `json:"id"`
	Name               string  `json:"name"`
	RepoPath           string  `json:"repo_path"`
	Description        string  `json:"description"`
	GithubRepo         *string `json:"github_repo"`
	// Only managed GitHub clones under ~/.kamacu/repos/ get a pre-task
	// fetch and gated removal on deletion. Local folders are user-owned.
	Managed bool `json:"managed"`
	// FromScratch identifies a project started in an empty folder. Like a
	// local checkout, its files belong to the user and survive deletion.
	FromScratch bool `json:"from_scratch"`
	// IconLetters + IconColor are the v1.7 avatar fields (migration 00009, D-12):
	// both plain non-null strings (never null on the wire). New projects get them
	// from deriveLetters(name)+pickColor() at create; pre-existing rows are filled
	// by the startup backfill. Column ORDER here MUST match projectColumns and the
	// scanProject Scan order (they sit between managed and the timestamps).
	IconLetters string `json:"icon_letters"`
	IconColor   string `json:"icon_color"`
	// WorkspaceID is the v1.8 workspace FK (migration 00012, D-10):
	// INTEGER NOT NULL REFERENCES workspaces(id) — always present on the wire,
	// never null (scan straight into int64, no sql.NullInt64). Every project
	// belongs to exactly one workspace; migrated/created rows default to the
	// Personal workspace (id 1). Column ORDER here MUST match projectColumns and
	// the scanProject Scan order (it sits between icon_color and the timestamps).
	WorkspaceID int64 `json:"workspace_id"`
	// A nil AgentID means new tasks inherit the workspace default.
	AgentID            *int64 `json:"agent_id"`
	WorkspaceAgentID   int64  `json:"workspace_agent_id"`
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"updated_at"`
	Pinned             bool   `json:"pinned"`
	NotificationsMuted bool   `json:"notifications_muted"`
}

// projectHandlers carries the gated-delete dependencies (mirrors taskHandlers /
// worktreeHandlers): wt removes the managed clone's linked worktrees, mgr stops
// their sessions, tmuxClient kills detached tmux survivors — all needed by the
// gated managed-clone delete wired in plan 04.
type projectHandlers struct {
	folders    *projectcontext.Folders
	db         *sql.DB
	wt         *worktree.Service
	mgr        *session.Manager
	tmuxClient tmux.Client
}

// validateDirectoryPath expands a leading ~/ and requires an existing absolute directory.
func validateDirectoryPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("path must be absolute")
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path must be absolute")
	}
	abs := filepath.Clean(p)
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", abs)
	}
	return abs, nil
}

func validateRepoPath(p string) (string, error) {
	abs, err := validateDirectoryPath(p)
	if err != nil {
		return "", err
	}
	// handles .git-as-directory AND .git-as-file (worktrees/submodules);
	// arg array only — never sh -c
	cmd := exec.Command("git", "-C", abs, "rev-parse", "--git-dir")
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("not a git repository: %s", abs)
	}
	return abs, nil
}

const projectColumns = `id, name, repo_path, description, github_repo, managed, icon_letters, icon_color, workspace_id, agent_id, created_at, updated_at, pinned,
 (SELECT agent_id FROM workspace_agent_defaults WHERE workspace_id = projects.workspace_id), automation_board_key, from_scratch, notifications_muted`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var repo sql.NullString
	// SQLite returns managed as INTEGER 0/1; scan into an int and map to bool
	// to avoid any modernc bool-scan friction (14-RESEARCH.md §"Wire/scan
	// changes"). Column ORDER must match projectColumns (managed before the
	// timestamps).
	var managedInt int
	// icon_letters/icon_color are TEXT NOT NULL (migration 00009) — scan straight
	// into string (no sql.NullString needed, D-12: never null). workspace_id is
	// INTEGER NOT NULL (migration 00012, D-10) — scan straight into int64 (never
	// null). Order MUST match projectColumns: managed, icon_letters, icon_color,
	// workspace_id, then the timestamps.
	err := row.Scan(&p.ID, &p.Name, &p.RepoPath, &p.Description, &repo, &managedInt, &p.IconLetters, &p.IconColor, &p.WorkspaceID, &p.AgentID, &p.CreatedAt, &p.UpdatedAt, &p.Pinned, &p.WorkspaceAgentID, &p.AutomationBoardKey, &p.FromScratch, &p.NotificationsMuted)
	if repo.Valid {
		p.GithubRepo = &repo.String
	}
	p.Managed = managedInt != 0
	return p, err
}

// list handles GET /api/projects. When ?workspace_id=N is supplied AND parses
// as int, the SELECT is scoped to that workspace (D-02 / MCPPROJ-01); when the
// query param is empty, unparseable, or absent, ALL projects are returned
// (current behavior — backward-compatible; the SPA and Phase 06 callers that
// omit the param are byte-for-byte unchanged). Per the Kamacu convention an
// unparseable value is silently ignored (not a 400).
func (h *projectHandlers) list(w http.ResponseWriter, r *http.Request) {
	wsIDStr := r.URL.Query().Get("workspace_id")
	var rows *sql.Rows
	var err error
	if wsIDStr != "" {
		if wsID, parseErr := strconv.Atoi(wsIDStr); parseErr == nil {
			rows, err = h.db.Query(`SELECT `+projectColumns+` FROM projects WHERE workspace_id = ? ORDER BY name COLLATE NOCASE`, wsID)
		} else {
			// Silently ignore an unparseable value (Kamacu API convention).
			rows, err = h.db.Query(`SELECT ` + projectColumns + ` FROM projects ORDER BY name COLLATE NOCASE`)
		}
	} else {
		rows, err = h.db.Query(`SELECT ` + projectColumns + ` FROM projects ORDER BY name COLLATE NOCASE`)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, projects)
}

// get handles GET /api/projects/{id} — the single-project fetch (Gap 1, the
// third Kamacu endpoint addition Phase 07 ships for MCPPROJ-02). Mirrors
// taskHandlers.get (tasks.go:275-290): pathID parse → SELECT projectColumns →
// 404 on sql.ErrNoRows → writeJSON on hit. Go 1.22 ServeMux longest-pattern-
// wins means /api/projects/{id}/tasks and /api/projects/{id}/github-origin
// still match their more specific paths — no conflict (07-RESEARCH Pitfall 5).
func (h *projectHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := scanProject(h.db.QueryRow(`SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// create handles POST /api/projects. A repo requests a managed clone, a
// repo_path selects a local checkout, and a name alone starts an empty folder.
func (h *projectHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		RepoPath string `json:"repo_path"`
		Repo     string `json:"repo"` // owner/name OR a GitHub URL → repo-first path
		// WorkspaceID lands the new project in the client's active workspace
		// (WSPROJ-02 / D-10). Omitted → the default Personal workspace (D-14
		// baseline). Resolved once below for all project sources.
		WorkspaceID *int64          `json:"workspace_id"`
		AgentID     json.RawMessage `json:"agent_id"` // null inherits, omitted pins the global default
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// Resolve the target workspace up front (D-10): a supplied id is validated,
	// an omitted one falls back to the default Personal workspace.
	wsID, status, werr := h.resolveCreateWorkspaceID(req.WorkspaceID)
	if werr != nil {
		msg := werr.Error()
		if status == http.StatusBadRequest {
			msg = "workspace not found"
		}
		writeError(w, status, msg)
		return
	}
	var agID *int64
	if len(req.AgentID) == 0 {
		id, err := h.defaultAgentID()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		agID = &id
	} else {
		var ok bool
		agID, ok = readAgentID(w, h.db, req.AgentID)
		if !ok {
			return
		}
	}

	if strings.TrimSpace(req.Repo) != "" {
		h.createByRepo(w, r, req.Repo, req.Name, wsID, agID)
		return
	}

	name := strings.TrimSpace(req.Name)
	fromScratch := strings.TrimSpace(req.RepoPath) == ""
	var abs string
	var err error
	if fromScratch {
		if name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		abs, err = newProjectFolder(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not create project folder: "+err.Error())
			return
		}
	} else {
		abs, err = validateRepoPath(req.RepoPath)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		var exists int
		if err := h.db.QueryRow(`SELECT 1 FROM projects WHERE repo_path = ?`, abs).Scan(&exists); err == nil {
			writeError(w, http.StatusConflict, "this repository is already added")
			return
		} else if !errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if name == "" {
			name = filepath.Base(abs)
		}
	}
	p, err := h.insertProject(r.Context(),
		`INSERT INTO projects (name, repo_path, from_scratch, icon_letters, icon_color, workspace_id, agent_id, automation_board_key) VALUES (?, ?, ?, ?, ?, ?, ?, lower(hex(randomblob(16)))) RETURNING `+projectColumns,
		name, abs, fromScratch, deriveLetters(name), pickColor(), wsID, agID)
	if err != nil {
		if fromScratch {
			// Only roll back our own directory, and only while it is empty.
			if removeErr := os.Remove(abs); removeErr != nil {
				slog.Warn("could not remove unused project folder", "path", abs, "error", removeErr)
			}
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

// Allocate a permanent, private folder atomically. The suffix keeps repeated
// names distinct and avoids the numeric directories used for project context.
func newProjectFolder(name string) (string, error) {
	base, err := settings.ExpandHome("~/.kamacu/projects")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, worktree.Slug(name)+"-")
}

// Only use a Git repository in the project folder. The user's home directory
// can itself be a checkout. An unborn branch is fine, but a broken checkout
// or a failed Git command must never silently switch a task to shared edits.
func projectHasCommit(ctx context.Context, path string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(path, ".git")); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, "git", "-C", path, "--git-dir=.git", "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("could not check Git history in %s: %w", path, err)
}

// Publish the new project only after its context is ready. Use the same lock
// order as deletion so a reused ID cannot race an in-progress archive.
func (h *projectHandlers) insertProject(ctx context.Context, query string, args ...any) (Project, error) {
	if h.folders == nil {
		return scanProject(h.db.QueryRowContext(ctx, query, args...))
	}
	unlock, err := h.folders.LockArchive()
	if err != nil {
		return Project{}, err
	}
	defer unlock()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	p, err := scanProject(tx.QueryRowContext(ctx, query, args...))
	if err != nil {
		return Project{}, err
	}
	if err := h.folders.Ensure(p.ID); err != nil {
		return Project{}, err
	}
	return p, tx.Commit()
}

// defaultWorkspaceID resolves the protected default workspace (D-02: identified
// by the is_default flag, rename-proof — not by name "Personal"). Each project
// source uses it before INSERT to set workspace_id (D-09). A missing
// default is surfaced as an error so create 500s rather than silently producing
// a workspace-less project.
func (h *projectHandlers) defaultWorkspaceID() (int64, error) {
	var id int64
	err := h.db.QueryRow(`SELECT id FROM workspaces WHERE is_default = 1`).Scan(&id)
	return id, err
}

// defaultAgentID returns the global default agent id (M001 / R019). New projects
// and projects whose agent is unset land on this agent (the Claude seed on a
// fresh install). Mirrors defaultWorkspaceID.
func (h *projectHandlers) defaultAgentID() (int64, error) {
	var id int64
	err := h.db.QueryRow(`SELECT id FROM agents WHERE is_default = 1`).Scan(&id)
	return id, err
}

// resolveCreateWorkspaceID resolves the workspace a new project lands in
// (WSPROJ-02 / D-10 / T-26-06 mitigation). When req is non-nil it validates the
// requested id (`SELECT 1 FROM workspaces WHERE id = ?`): a non-existent id
// returns (0, 400, err) so the caller can reject with "workspace not found"
// WITHOUT creating a row; any other error returns (0, 500, err). When req is nil
// it falls back to the default Personal workspace via defaultWorkspaceID(),
// mapping a missing default to 500. This is the SINGLE direct defaultWorkspaceID
// call site for all project sources.
func (h *projectHandlers) resolveCreateWorkspaceID(req *int64) (int64, int, error) {
	if req != nil {
		var exists int
		err := h.db.QueryRow(`SELECT 1 FROM workspaces WHERE id = ?`, *req).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, http.StatusBadRequest, err
		}
		if err != nil {
			return 0, http.StatusInternalServerError, err
		}
		return *req, 0, nil
	}
	id, err := h.defaultWorkspaceID()
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	return id, 0, nil
}

// reposBase is the hardcoded managed-clone root (D-02 / Claude's discretion: no
// repos_base setting for v1.4). Clones nest under it as <owner>/<name>.
const reposBase = "~/.kamacu/repos/"

// createByRepo is the repo-first creation path (CKOUT-01). The ordering is the
// research §"Clone-then-Create Ordering" 8-step sequence and is load-bearing for
// atomicity: validate BEFORE any clone, clone BEFORE any row, row only after the
// clone returns exit 0.
func (h *projectHandlers) createByRepo(w http.ResponseWriter, r *http.Request, repoInput, nameInput string, wsID int64, agID *int64) {
	// 1. Parse/canonicalize the ref. The ONLY hard, host-independent reject.
	if _, err := github.ParseRepoRef(repoInput); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 2. gh-validate (RPROJ-05/D-03). Mirror the update handler's degrade block:
	//    a syntactic error → 400; not-verified → 400 (msgRepoNotFound, or
	//    msgGHUnavailable when gh is absent). No clone, no row on any reject.
	canonical, verified, err := github.ValidateRepo(r.Context(), repoInput)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !verified {
		msg := msgRepoNotFound
		if !github.Available() {
			msg = msgGHUnavailable
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	// 3. Compute the managed dest: ~/.kamacu/repos/<owner>/<name>. canonical is
	//    "owner/name", so filepath.Join nests it correctly.
	base, err := settings.ExpandHome(reposBase)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dest := filepath.Join(base, canonical)

	// 4. Dest already on disk → reattach-or-refuse (CKOUT-05/D-10). Never clone
	//    over or clobber an existing dir; on mismatch/non-git it 409s.
	reattached := false
	if _, statErr := os.Stat(dest); statErr == nil {
		if rerr := reattachManaged(r.Context(), dest, canonical); rerr != nil {
			writeError(w, http.StatusConflict, rerr.Error())
			return
		}
		reattached = true
	}

	// 5. Dedup pre-check on dest (mirror the folder branch): an existing row → 409.
	var exists int
	if derr := h.db.QueryRow(`SELECT 1 FROM projects WHERE repo_path = ?`, dest).Scan(&exists); derr == nil {
		writeError(w, http.StatusConflict, "this repository is already added")
		return
	} else if !errors.Is(derr, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, derr.Error())
		return
	}

	// 6. Clone — only when not reattaching. On failure: belt-and-braces remove
	//    (Clone already removed it), surface ONE inline error, NO row (atomicity).
	if !reattached {
		if cerr := github.Clone(r.Context(), canonical, dest); cerr != nil {
			_ = os.RemoveAll(dest)
			writeError(w, http.StatusInternalServerError, cerr.Error())
			return
		}
	}

	// 7. INSERT only now (managed=1, github_repo=canonical — Phase 14 sets it so
	//    Phase 15's form can rely on it; research Open Question 1).
	name := strings.TrimSpace(nameInput)
	if name == "" {
		name = filepath.Base(dest) // = repo name
	}
	// Best-effort GitHub description capture (RPROJ-02 / D-05): persisted
	// server-side so it surfaces (editable) in Project settings later — NOT a
	// dialog field. Degrade-don't-break: a missing/empty/failed read yields ""
	// (the projects.description default) and NEVER blocks create. Applies to
	// both the clone and reattach branches (this is their single INSERT).
	desc := github.RepoDescription(r.Context(), canonical)
	// wsID was resolved by create() (WSPROJ-02 / D-10): the client's active
	// workspace when supplied, else the default Personal workspace. The literal
	// `1` in the VALUES list is the `managed` marker (repo-first clones are
	// Kamacu-owned) — workspace_id gets its own `?` placeholder + wsID arg.
	p, err := h.insertProject(r.Context(),
		`INSERT INTO projects (name, repo_path, github_repo, managed, description, icon_letters, icon_color, workspace_id, agent_id, automation_board_key) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, lower(hex(randomblob(16)))) RETURNING `+projectColumns,
		name, dest, canonical, desc, deriveLetters(name), pickColor(), wsID, agID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 8. Created.
	writeJSON(w, http.StatusCreated, p)
}

// reattachManaged decides whether an already-existing dest can be reused as the
// managed clone for canonical owner/name (CKOUT-05/D-10). It NEVER removes or
// resets the dir (D-11): returning nil means "reuse dest"; a non-nil error (with
// a user-facing message) means "refuse, do not clobber". It is reached only when
// os.Stat(dest) showed the directory already exists.
func reattachManaged(ctx context.Context, dest, canonical string) error {
	// 1. dest must be a git repo (the validateRepoPath check). A stray/user dir
	//    is never clobbered.
	if err := exec.CommandContext(ctx, "git", "-C", dest, "rev-parse", "--git-dir").Run(); err != nil {
		return fmt.Errorf("a directory already exists at %s but is not a git repository", dest)
	}
	// 2. Read origin (the githubOrigin pattern). No origin → can't confirm
	//    ownership, refuse.
	out, err := exec.CommandContext(ctx, "git", "-C", dest, "remote", "get-url", "origin").Output()
	if err != nil {
		return fmt.Errorf("a directory already exists at %s with no origin remote", dest)
	}
	// 3. Canonicalize origin (ParseRepoRef handles ssh + https) and compare
	//    case-insensitively (gh canonicalizes casing). A parse error or mismatch
	//    → refuse without clobbering.
	got, perr := github.ParseRepoRef(strings.TrimSpace(string(out)))
	if perr != nil || !strings.EqualFold(got, canonical) {
		return fmt.Errorf("a different repository is already checked out at %s", dest)
	}
	// 4. Match → reuse. No re-clone, no reset, no fetch (D-11: plan 03's per-task
	//    fetch already provides freshness; a blocking fetch here is forbidden).
	return nil
}

// Hard-block messages for a non-empty github_repo that gh cannot verify
// (GHPRJ-03). The not-found vs no-gh copy is chosen by github.Available().
const (
	msgRepoNotFound  = "Repository not found on GitHub — check the name or your access."
	msgGHUnavailable = "Couldn't verify the repository — the gh CLI isn't available."
)

// update handles PATCH /api/projects/{id} — a PARTIAL update (D-13) of name,
// description, and github_repo. repo_path stays immutable in v1. Fields decode
// into pointers so an OMITTED key is left untouched while an explicit ""
// clears (description) or unlinks (github_repo). A non-empty github_repo is now
// MANDATORY-verified (GHPRJ-03): a syntactically invalid ref OR one that gh
// cannot confirm is rejected (400) and the row is left untouched — only a
// gh-verified, canonicalized ref is persisted. (This reverses the prior
// soft-save: an unverifiable ref no longer saves.)
func (h *projectHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Name               *string `json:"name"`
		Pinned             *bool   `json:"pinned"`
		NotificationsMuted *bool   `json:"notifications_muted"`
		Description        *string `json:"description"`
		GithubRepo         *string `json:"github_repo"`
		IconLetters        *string `json:"icon_letters"`
		IconColor          *string `json:"icon_color"`
		// WorkspaceID transfers the project to another workspace (WSPROJ-01 /
		// D-17): transfer is an optional workspace_id on this same partial-PATCH,
		// NOT a dedicated route. Omitted → left untouched; supplied → validated
		// against the workspaces table before the row is touched.
		WorkspaceID *int64          `json:"workspace_id"`
		AgentID     json.RawMessage `json:"agent_id"` // null inherits, omitted leaves unchanged
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Name == nil && req.Description == nil && req.GithubRepo == nil &&
		req.IconLetters == nil && req.IconColor == nil && req.WorkspaceID == nil &&
		req.AgentID == nil && req.Pinned == nil && req.NotificationsMuted == nil {
		writeError(w, http.StatusBadRequest, "nothing to update")
		return
	}

	var sets []string
	var args []any
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		sets = append(sets, "name = ?")
		args = append(args, name)
	}
	if req.Description != nil {
		if len(*req.Description) > 280 {
			writeError(w, http.StatusBadRequest, "Description is too long.")
			return
		}
		sets = append(sets, "description = ?")
		args = append(args, *req.Description)
	}
	if req.GithubRepo != nil {
		if strings.TrimSpace(*req.GithubRepo) == "" {
			// Explicit "" unlinks → store NULL (no validation).
			sets = append(sets, "github_repo = NULL")
		} else {
			canonical, verified, err := github.ValidateRepo(r.Context(), *req.GithubRepo)
			if err != nil {
				// Syntactically invalid ref → reject with the canonical copy;
				// the row is left untouched.
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if !verified {
				// MANDATORY hard block (GHPRJ-03): gh could not confirm the
				// repo. Reject WITHOUT touching the row — do not append to the
				// sets/args, so the stored link (if any) is preserved.
				msg := msgRepoNotFound
				if !github.Available() {
					msg = msgGHUnavailable
				}
				writeError(w, http.StatusBadRequest, msg)
				return
			}
			// Verified → persist the gh-canonicalized owner/name.
			sets = append(sets, "github_repo = ?")
			args = append(args, canonical)
		}
	}
	if req.IconLetters != nil {
		// D-10: server is the enforcer. Validate (trim/upper/≤2/≥1); an
		// empty/whitespace-only monogram is the lone hard error — reject 400 and
		// leave the row untouched (mirror the github_repo reject idiom above).
		letters, verr := validateIconLetters(*req.IconLetters)
		if verr != nil {
			writeError(w, http.StatusBadRequest, verr.Error())
			return
		}
		sets = append(sets, "icon_letters = ?")
		args = append(args, letters)
	}
	if req.IconColor != nil {
		// D-11: icon_color MUST be a curated-palette member. Off-palette
		// (free-form hex, color name, garbage) is rejected 400 with the row
		// untouched; on a hit the canonical lowercase palette hex is stored.
		color, verr := validateIconColor(*req.IconColor)
		if verr != nil {
			writeError(w, http.StatusBadRequest, verr.Error())
			return
		}
		sets = append(sets, "icon_color = ?")
		args = append(args, color)
	}
	if req.WorkspaceID != nil {
		// WSPROJ-01 / D-17 transfer + T-26-05 mitigation: validate the target
		// workspace exists BEFORE appending (mirror the github_repo reject idiom).
		// A forged/non-existent id → 400 "workspace not found" with the row left
		// untouched (nothing appended to sets/args). The REFERENCES workspaces(id)
		// FK is the backstop; this explicit check gives the clean 400.
		var exists int
		err := h.db.QueryRow(`SELECT 1 FROM workspaces WHERE id = ?`, *req.WorkspaceID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "workspace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		sets = append(sets, "workspace_id = ?")
		args = append(args, *req.WorkspaceID)
	}
	if req.AgentID != nil {
		agentID, ok := readAgentID(w, h.db, req.AgentID)
		if !ok {
			return
		}
		sets = append(sets, "agent_id = ?")
		args = append(args, agentID)
	}

	if req.Pinned != nil {
		sets = append(sets, "pinned = ?")
		args = append(args, *req.Pinned)
	}
	if req.NotificationsMuted != nil {
		sets = append(sets, "notifications_muted = ?")
		args = append(args, *req.NotificationsMuted)
	}

	sets = append(sets, "updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')")
	args = append(args, id)
	query := `UPDATE projects SET ` + strings.Join(sets, ", ") + ` WHERE id = ? RETURNING ` + projectColumns
	p, err := scanProject(h.db.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// githubOrigin handles GET /api/projects/{id}/github-origin — the project
// settings dialog's on-open origin prefill (D-08). git is shelled ONLY here,
// when the dialog opens, never on the project list. It reads the repo's
// `origin` remote and canonicalizes it to owner/name; detection is a
// convenience, so a missing/non-GitHub origin yields an empty suggestion and
// NEVER an error (200 either way). Only an unknown project id 404s.
func (h *projectHandlers) githubOrigin(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var repoPath string
	var fromScratch bool
	err := h.db.QueryRow(`SELECT repo_path, from_scratch FROM projects WHERE id = ?`, id).Scan(&repoPath, &fromScratch)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// arg array only — never sh -c. Nonzero exit means no origin remote.
	args := []string{"-C", repoPath}
	if fromScratch {
		args = append(args, "--git-dir=.git") // never suggest an ancestor's origin
	}
	out, runErr := exec.CommandContext(r.Context(), "git", append(args, "remote", "get-url", "origin")...).Output()
	if runErr != nil {
		writeJSON(w, http.StatusOK, map[string]string{"suggestion": ""})
		return
	}
	suggestion, perr := github.ParseRepoRef(strings.TrimSpace(string(out)))
	if perr != nil {
		// Non-GitHub origin (e.g. GitLab) → empty suggestion, not an error.
		suggestion = ""
	}
	writeJSON(w, http.StatusOK, map[string]string{"suggestion": suggestion})
}

// deleteBlocker is one reason a managed-project delete is refused (CKOUT-03 /
// D-07). The 409 body is { "error": ..., "reasons": [ {kind, target}, ... ] }
// — a STRUCTURED list a Phase 15 cleanup dialog can enumerate (research Open
// Question 3, recommended). Kind is a stable machine token; Target is a
// human-readable subject ("task #N" or "the managed checkout").
type deleteBlocker struct {
	Kind       string `json:"kind"`   // "uncommitted" | "unpushed" | "stash" | "sessions" | "linked_worktree"
	Target     string `json:"target"` // "task #<id>" | "the managed checkout"
	Path       string `json:"path,omitempty"`
	Message    string `json:"message,omitempty"`
	Resolution string `json:"resolution,omitempty"`
}

// projectDeleteBlocker gives users the affected directory and recovery steps.
// Keep the stable kind tokens shared with existing API consumers.
func projectDeleteBlocker(kind, target, path, base string) deleteBlocker {
	b := deleteBlocker{Kind: kind, Target: target, Path: path}
	switch kind {
	case "uncommitted":
		b.Message = "Uncommitted changes or untracked files"
		b.Resolution = "Run git status in this directory. Commit and merge changes you want to keep, or back them up outside this repository before discarding them. Stashing alone will still block deletion."
	case "unpushed":
		b.Message = "Commits not included in " + base
		b.Resolution = "Run git log " + base + "..HEAD in this directory to inspect these commits. Merge work you want to keep into the default branch, then run git fetch origin and retry. Pushing a feature branch alone does not clear this check. Squash or rebase merges may also leave the original commits outside the default branch; back them up before resetting the local branch."
	case "stash":
		b.Message = "Stashed changes (shared across this repository)"
		b.Resolution = "Run git stash list in this directory. Apply and preserve the changes, or back them up outside this repository, then drop the saved stash entries. Stashes in any task can block the entire project."
	case "sessions":
		b.Message = "Running agent or terminal sessions"
		b.Resolution = "Open this task and stop its agent and terminal sessions, including any detached tmux sessions, then retry deletion."
	}
	return b
}

// managedTaskWorktree is a project's task (or PR-review) worktree to gate/remove.
type managedTaskWorktree struct {
	taskID int64
	path   string
}

// delete handles DELETE /api/projects/{id}. An optional {"force":true}
// body opts into discarding local work and stopping sessions for managed projects.
//
//   - Folder project (managed=0): retire agents using its project context and
//     archive the guidance before releasing its ID. The user owns the checkout.
//   - Managed project (managed=1, v1.4 CKOUT-03): a two-pass, all-or-nothing
//     gated removal. The GATE phase computes the four gates
//     (dirty/unpushed/stash/sessions) over EVERY task worktree AND the clone
//     root, mutating nothing; if ANY gate trips it returns 409 with the
//     aggregated reasons and removes NOTHING (D-07). On all-clear the REMOVE
//     phase tears each linked worktree down first, then os.RemoveAll's the clone
//     dir, then deletes the rows (D-08 ordering). The clone root is removed with
//     os.RemoveAll — never `git worktree remove`, which refuses the main
//     worktree (Pitfall 2).
func (h *projectHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	var req struct {
		Force bool `json:"force"`
	}
	if r.Body != nil {
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}

	if h.folders != nil {
		unlock := h.mgr.LockAgentLaunch()
		defer unlock()
		release, err := h.folders.LockArchive()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer release()
	}

	// Managed deletion can remove linked worktrees before the database
	// transaction sees the disk foreign key. Block before any mutation,
	// including forced removal, and serialize against new VM reservations.
	if h.mgr != nil {
		project := h.mgr.VMProjectLock(id)
		project.Lock()
		defer project.Unlock()
	}
	var disk bool
	if err := h.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM task_machines m JOIN tasks t ON t.id=m.task_id WHERE m.project_id=? OR t.project_id=?)", id, id).Scan(&disk); err != nil {
		writeError(w, 500, "could not check project VM storage")
		return
	}
	if disk {
		writeError(w, 409, "review and discard this project’s task VM disks before deleting the project")
		return
	}

	// Load the marker + repo root. The marker is the SINGLE source of truth for
	// "Kamacu owns this dir" — never derive it from the path (data-loss hazard).
	var managed int
	var clone string
	err := h.db.QueryRow(`SELECT managed, repo_path FROM projects WHERE id = ?`, id).Scan(&managed, &clone)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Folder deletion only manages Kamacu-owned resources.
	if managed == 0 {
		h.finishDeletion(w, r.Context(), id, "", nil, false)
		return
	}

	// --- Managed path (CKOUT-03): gated, all-or-nothing removal. ---
	h.deleteManaged(w, r, id, clone, req.Force)
}

// deleteManaged runs the two-pass gated removal of a managed clone (CKOUT-03 /
// D-07 / D-08), or explicit forced removal. It is reached only after
// delete() confirmed managed=1.
func (h *projectHandlers) deleteManaged(w http.ResponseWriter, r *http.Request, id int64, clone string, force bool) {
	ctx := r.Context()
	adopted, err := loadAdoptedDirectories(ctx, h.db)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if adopted.protects(clone) {
		writeError(w, http.StatusConflict, adoptedReason)
		return
	}

	worktrees, err := h.projectWorktrees(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A second, ordinary task can point at an adopted checkout. Block
	// before deleting any sibling worktrees, including on forced deletion.
	for _, wt := range worktrees {
		if wt.path != "" && adopted.protects(wt.path) {
			writeError(w, http.StatusConflict, adoptedReason)
			return
		}
	}
	// The clone's .git is shared by every linked worktree. Never remove it
	// underneath a worktree outside this project's task records, even on force.
	blockers, err := h.unownedProjectWorktrees(ctx, clone, worktrees)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(blockers) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "Project deletion blocked. Resolve the items below, then retry.",
			"reasons": blockers,
		})
		return
	}

	// Explicit force bypasses Git preservation checks, including a missing
	// default branch. Filesystem errors still fail deletion.
	if force {
		h.finishDeletion(w, ctx, id, clone, worktrees, true)
		return
	}

	// Resolve the clone's default branch ONCE (origin/<default>); it is the
	// unpushed gate base for the clone AND every task worktree (they branch off
	// it). A read failure is CONSERVATIVE — treat it as a blocker rather than
	// skipping the unpushed gate (research §"Gated Delete", D-08 safety net).
	defBranch, dberr := h.wt.DefaultBranch(ctx, clone)
	unpushedBase := "origin/" + defBranch

	if dberr == nil && !h.wt.RefResolves(ctx, clone, unpushedBase) {
		dberr = fmt.Errorf("remote default branch does not resolve")
	}

	// === GATE PHASE (compute fresh, mutate NOTHING). ===
	// If origin/<default> could not be resolved we cannot run the unpushed gate
	// safely → conservative blocker; remove nothing.
	if dberr != nil {
		blockers = append(blockers, deleteBlocker{
			Kind: "unpushed", Target: "the managed checkout", Path: clone,
			Message:    "Cannot determine the remote default branch",
			Resolution: "In this directory, run git fetch origin, then git remote set-head origin --auto to restore origin/HEAD, and retry deletion. Check that the origin remote is reachable and has a default branch.",
		})
	}

	for _, wt := range worktrees {
		target := fmt.Sprintf("task #%d", wt.taskID)
		// Session checks include tasks whose worktree was cleaned up or never
		// provisioned. Their agents may still be running in the clone root.
		if count, err := cleanupSessionCount(ctx, h.db, h.mgr, h.tmuxClient, wt.taskID); err != nil || count > 0 {
			path := wt.path
			if path == "" {
				path = clone
			}
			blockers = append(blockers, projectDeleteBlocker("sessions", target, path, unpushedBase))
		}
		if wt.path == "" {
			continue
		}
		if _, statErr := os.Stat(wt.path); os.IsNotExist(statErr) {
			continue
		} else if statErr != nil {
			writeError(w, http.StatusInternalServerError, statErr.Error())
			return
		}
		if dirty, derr := h.wt.DirtyCount(ctx, wt.path); derr != nil {
			writeError(w, http.StatusInternalServerError, derr.Error())
			return
		} else if dirty > 0 {
			blockers = append(blockers, projectDeleteBlocker("uncommitted", target, wt.path, unpushedBase))
		}
		// Unpushed gate: origin/<default>..HEAD, NO fetch (network-free,
		// conservative — research Open Question 2). dberr already blocked above
		// if the base is unknown; only run rev-list when we have a base.
		if dberr == nil {
			if unpushed, uerr := h.wt.UnpushedCount(ctx, wt.path, unpushedBase); uerr != nil {
				writeError(w, http.StatusInternalServerError, uerr.Error())
				return
			} else if unpushed > 0 {
				blockers = append(blockers, projectDeleteBlocker("unpushed", target, wt.path, unpushedBase))
			}
		}
		if stash, serr := h.wt.StashCount(ctx, wt.path); serr != nil {
			writeError(w, http.StatusInternalServerError, serr.Error())
			return
		} else if stash > 0 {
			blockers = append(blockers, projectDeleteBlocker("stash", target, wt.path, unpushedBase))
		}
	}

	// Clone-root gates (D-08 safety net): the clone IS a worktree for the gates.
	// A missing clone dir is unusual for a managed project; gate it only when
	// present (RemoveAll would be a no-op anyway).
	if _, statErr := os.Stat(clone); statErr == nil {
		if dirty, derr := h.wt.DirtyCount(ctx, clone); derr != nil {
			writeError(w, http.StatusInternalServerError, derr.Error())
			return
		} else if dirty > 0 {
			blockers = append(blockers, projectDeleteBlocker("uncommitted", "the managed checkout", clone, unpushedBase))
		}
		if dberr == nil {
			if unpushed, uerr := h.wt.UnpushedCount(ctx, clone, unpushedBase); uerr != nil {
				writeError(w, http.StatusInternalServerError, uerr.Error())
				return
			} else if unpushed > 0 {
				blockers = append(blockers, projectDeleteBlocker("unpushed", "the managed checkout", clone, unpushedBase))
			}
		}
		if stash, serr := h.wt.StashCount(ctx, clone); serr != nil {
			writeError(w, http.StatusInternalServerError, serr.Error())
			return
		} else if stash > 0 {
			blockers = append(blockers, projectDeleteBlocker("stash", "the managed checkout", clone, unpushedBase))
		}
	}

	// ANY blocker → 409 with the structured reason list. REMOVE NOTHING (D-07).
	if len(blockers) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "Project deletion blocked. Resolve the items below, then retry.",
			"reasons": blockers,
		})
		return
	}

	h.finishDeletion(w, ctx, id, clone, worktrees, false)
}

// projectWorktrees includes every task so session cleanup also covers tasks
// without a worktree. An empty path means there is no directory to remove.
func (h *projectHandlers) projectWorktrees(ctx context.Context, projectID int64) ([]managedTaskWorktree, error) {
	rows, err := h.db.QueryContext(ctx,
		`SELECT id, CASE WHEN adopted_root IS NULL THEN COALESCE(worktree_path, '') ELSE '' END FROM tasks WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []managedTaskWorktree
	for rows.Next() {
		var w managedTaskWorktree
		if err := rows.Scan(&w.taskID, &w.path); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// unownedProjectWorktrees protects linked worktrees not covered by the deletion
// confirmation. Removing the clone would destroy their shared Git metadata.
func (h *projectHandlers) unownedProjectWorktrees(ctx context.Context, clone string, tasks []managedTaskWorktree) ([]deleteBlocker, error) {
	if _, err := os.Stat(clone); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := h.wt.List(ctx, clone)
	if err != nil {
		return nil, err
	}
	canonical := func(path string) string {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	owned := map[string]bool{canonical(clone): true}
	for _, task := range tasks {
		if task.path != "" {
			owned[canonical(task.path)] = true
		}
	}
	var blockers []deleteBlocker
	for _, entry := range entries {
		if owned[canonical(entry.Path)] {
			continue
		}
		if _, err := os.Stat(entry.Path); os.IsNotExist(err) {
			continue
		}
		blockers = append(blockers, deleteBlocker{
			Kind: "linked_worktree", Target: "a linked worktree outside this project's tasks", Path: entry.Path,
			Message:    "This worktree still depends on the managed checkout",
			Resolution: "Back up any work you want to keep, then remove this linked worktree using Worktree cleanup or git worktree remove before retrying. Force delete cannot bypass this check because this worktree is outside the project's task records.",
		})
	}
	return blockers, nil
}

// finishDeletion runs only after the managed checkout's eligibility checks.
func (h *projectHandlers) finishDeletion(w http.ResponseWriter, ctx context.Context, id int64, clone string, worktrees []managedTaskWorktree, force bool) {
	err := h.archiveAndDelete(ctx, id, clone, worktrees, force)
	var blocked *projectRemovalBlocker
	switch {
	case errors.As(err, &blocked):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "Project deletion blocked. Resolve the items below, then retry.", "reasons": []deleteBlocker{blocked.reason}})
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "project not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

type projectRemovalBlocker struct{ reason deleteBlocker }

func (b *projectRemovalBlocker) Error() string { return b.reason.Message }

func (h *projectHandlers) archiveAndDelete(ctx context.Context, id int64, clone string, worktrees []managedTaskWorktree, force bool) (err error) {
	if h.folders != nil {
		pending, stageErr := h.folders.StageProjectArchive(ctx, h.db, id)
		if stageErr != nil {
			return fmt.Errorf("archive project context: %w", stageErr)
		}
		if pending != "" {
			defer func() {
				if err != nil {
					// The request may have been cancelled mid-commit. Check the actual row.
					err = errors.Join(err, h.folders.Reconcile(context.Background(), h.db, pending))
				} else if settleErr := h.folders.Finalize(pending); settleErr != nil {
					slog.Warn("project deleted; will finalize context archive on restart", "archive", pending, "error", settleErr)
				}
			}()
		}
	}
	if clone != "" {
		if err := h.stopProjectSessions(ctx, id); err != nil {
			return err
		}
		if err := h.removeLinkedWorktrees(ctx, clone, worktrees, force); err != nil {
			return err
		}
	} else if h.mgr != nil {
		h.mgr.StopForProject(id)
	}
	return h.deleteProjectRows(ctx, id, clone)
}

func (h *projectHandlers) removeLinkedWorktrees(ctx context.Context, clone string, worktrees []managedTaskWorktree, force bool) error {
	for _, wt := range worktrees {
		if wt.path == "" {
			continue
		}
		// stopSessions=true: the gate phase already verified idleness; any
		// session that appeared since is intentionally reaped during teardown
		// (the gate is the user-facing refuse; teardown stops what remains).
		removed, reason, cerr := CleanupWorktreeGated(
			ctx, h.db, h.wt, h.mgr, h.tmuxClient,
			wt.taskID, clone, wt.path, true /*stopSessions*/, force)
		if cerr != nil {
			return cerr
		}
		if !removed {
			return &projectRemovalBlocker{projectDeleteBlocker(gateReasonKind(reason), fmt.Sprintf("task #%d", wt.taskID), wt.path, "")}
		}
	}
	return nil
}

// stopProjectSessions includes tasks without a worktree, so deleting their
// rows cannot leave agents or detached terminals running after deletion.
func (h *projectHandlers) stopProjectSessions(ctx context.Context, projectID int64) error {
	rows, err := h.db.QueryContext(ctx, `SELECT id FROM tasks WHERE project_id = ?`, projectID)
	if err != nil {
		return err
	}
	var taskIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		taskIDs = append(taskIDs, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Kill persisted names directly: a failed liveness probe must not hide a
	// detached session. KillSession is idempotent for sessions already gone.
	rows, err = h.db.QueryContext(ctx, `SELECT name FROM tmux_sessions WHERE task_id IN (SELECT id FROM tasks WHERE project_id = ?)`, projectID)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range taskIDs {
		h.mgr.StopAllForTask(id)
	}
	for _, name := range names {
		if err := h.tmuxClient.KillSession(ctx, name); err != nil {
			return fmt.Errorf("stop terminal %s: %w", name, err)
		}
	}
	return nil
}

// deleteProjectRows clears task terminal records before cascading task deletion.
// Both project types use a transaction so a failed delete leaves all rows intact.
func (h *projectHandlers) deleteProjectRows(ctx context.Context, id int64, clone string) error {
	// Finish the local commit once destructive cleanup begins, even if the HTTP client disconnects.
	ctx = context.WithoutCancel(ctx)
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM tmux_sessions WHERE task_id IN (SELECT id FROM tasks WHERE project_id = ?)`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	// A running agent or editor could recreate the folder after it was staged.
	// Keep the row and the new files together rather than passing them to a reused ID.
	if h.folders != nil {
		path := h.folders.Directory(id)
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("project context was recreated during deletion at %s; retry to archive the new files", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if clone != "" {
		if err := os.RemoveAll(clone); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// gateReasonKind maps the shared CleanupWorktreeGated reason strings to a
// deleteBlocker kind (defensive remove-phase race path only).
func gateReasonKind(reason string) string {
	switch reason {
	case "sessions running":
		return "sessions"
	case "worktree has uncommitted changes":
		return "uncommitted"
	default:
		return "uncommitted"
	}
}

// pathID parses the {id} path value; writes a 400 and returns ok=false on failure.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}
