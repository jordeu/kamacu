package api

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kamacu/internal/recent"
)

func (h *taskHandlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	var needed bool
	if err := h.db.QueryRowContext(r.Context(), `SELECT NOT EXISTS(SELECT 1 FROM projects)
		AND NOT EXISTS(SELECT 1 FROM settings WHERE key='setup_complete')`).Scan(&needed); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"needed": needed})
}

type detectedAgent struct {
	recent.Usage
	Engine    string `json:"engine"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Default   bool   `json:"is_default"`
}

type importProposal struct {
	Agents          []detectedAgent    `json:"agents"`
	Suggested       string             `json:"suggested_default"`
	Projects        []*proposedProject `json:"projects"`
	AlreadyImported int                `json:"already_imported"`
	Skipped         int                `json:"skipped"`
	NextOffset      int                `json:"next_offset,omitempty"`
	Warnings        []string           `json:"warnings,omitempty"`
}

type proposedProject struct {
	fromScratch bool
	ProjectID   int64             `json:"project_id,omitempty"`
	WorkspaceID int64             `json:"workspace_id,omitempty"`
	Name        string            `json:"name"`
	Repo        string            `json:"repo,omitempty"`
	RepoPath    string            `json:"repo_path,omitempty"`
	Sessions    []proposedSession `json:"sessions"`
}

type proposedSession struct {
	recent.Session
	RecordedBranch string `json:"recorded_branch,omitempty"`
	checkout       recent.Checkout
}

type sessionOwner struct {
	TaskID      int64 `json:"task_id"`
	ProjectID   int64 `json:"project_id"`
	WorkspaceID int64 `json:"workspace_id"`
}

type importReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Include native Kamacu sessions, archived tasks and the Scratchpad. A zero
// task ID denotes the Scratchpad, which cannot become a board task.
func sessionOwners(ctx context.Context, db importReader) (map[recent.Key]sessionOwner, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id, t.project_id, p.workspace_id,
		t.claude_session_id,t.codex_session_id,t.opencode_session_id,t.pi_session_id,t.antigravity_session_id
		FROM tasks t JOIN projects p ON p.id=t.project_id
		UNION ALL SELECT 0,0,0,claude_session_id,codex_session_id,opencode_session_id,pi_session_id,antigravity_session_id FROM global_task`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[recent.Key]sessionOwner{}
	for rows.Next() {
		var owner sessionOwner
		var ids [5]sql.NullString
		if err := rows.Scan(&owner.TaskID, &owner.ProjectID, &owner.WorkspaceID, &ids[0], &ids[1], &ids[2], &ids[3], &ids[4]); err != nil {
			return nil, err
		}
		for i, engine := range []string{"claude", "codex", "opencode", "pi", "antigravity"} {
			if ids[i].String != "" {
				owners[recent.Key{Engine: engine, ID: ids[i].String}] = owner
			}
		}
	}
	return owners, rows.Err()
}

type checkoutCache map[string]recent.Checkout

func (cache checkoutCache) resolve(ctx context.Context, cwd string) recent.Checkout {
	if c, ok := cache[cwd]; ok {
		return c
	}
	c, _ := recent.Resolve(ctx, cwd)
	cache[cwd] = c
	return c
}

func (cache checkoutCache) session(ctx context.Context, s recent.Session) proposedSession {
	c := cache.resolve(ctx, s.CWD)
	p := proposedSession{Session: s, checkout: c}
	if c.Branch != s.Branch {
		p.RecordedBranch = s.Branch
		p.Branch = c.Branch
	}
	return p
}

type projectIndex map[string]*proposedProject

// A folder project may not have a saved GitHub link yet. Index the actual
// origin too so another clone or linked worktree reuses the same board.
func importProjects(ctx context.Context, db importReader, cache checkoutCache, taskID *int64) (projectIndex, error) {
	// With an explicit target, compare its own project. Two existing
	// boards can legitimately point at different clones with one origin.
	rows, err := db.QueryContext(ctx, `SELECT id,workspace_id,name,repo_path,COALESCE(github_repo,''),from_scratch FROM projects
		WHERE ? IS NULL OR id=(SELECT project_id FROM tasks WHERE id=?) ORDER BY id`, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []*proposedProject
	for rows.Next() {
		p := new(proposedProject)
		if err := rows.Scan(&p.ProjectID, &p.WorkspaceID, &p.Name, &p.RepoPath, &p.Repo, &p.fromScratch); err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	index := projectIndex{}
	for _, p := range projects {
		index[canonicalPath(p.RepoPath)] = p
		if p.Repo != "" {
			index[strings.ToLower(p.Repo)] = p
		}
	}
	for _, p := range projects {
		if p.Repo == "" {
			c := cache.resolve(ctx, p.RepoPath)
			if p.fromScratch && c.Root != canonicalPath(p.RepoPath) {
				continue // A parent checkout isn't this project's origin.
			}
			if c.Root != "" && index[c.Identity()] == nil {
				index[c.Identity()] = p
			}
		}
	}
	return index, ctx.Err()
}

func (idx projectIndex) project(c recent.Checkout) *proposedProject {
	for _, key := range []string{c.Identity(), c.RepoPath, c.Root} {
		if p := idx[key]; p != nil {
			return p
		}
	}
	p := &proposedProject{Name: filepath.Base(c.RepoPath), RepoPath: c.RepoPath}
	if c.Repo != "" {
		p.Name, p.Repo, p.RepoPath = filepath.Base(c.Repo), c.Repo, ""
	}
	idx[c.Identity()] = p
	return p
}

func preferredAgent(a, b detectedAgent) bool {
	if a.Count != b.Count {
		return a.Count > b.Count
	}
	if a.LastUsed != nil && (b.LastUsed == nil || !a.LastUsed.Equal(*b.LastUsed)) {
		return b.LastUsed == nil || a.LastUsed.After(*b.LastUsed)
	}
	if b.LastUsed != nil && a.LastUsed == nil {
		return false
	}
	if a.InUse != b.InUse {
		return a.InUse
	}
	return a.Default && !b.Default
}

// All built-ins are enabled by migrations and startup backfills. Read
// their actual commands, including overrides, using the Agents page's probe.
func (h *taskHandlers) detectAgents(ctx context.Context, result recent.Result, proposal *importProposal) error {
	rows, err := h.db.QueryContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE is_system=1 ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	probe := agentCRUDHandlers{db: h.db, mgr: h.mgr}
	var best detectedAgent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return err
		}
		u := result.Usage[a.Engine]
		if u == nil {
			continue
		}
		available := probe.commandAvailable(a)
		d := detectedAgent{Usage: *u, Engine: a.Engine, Name: a.Name, Installed: available != nil && *available, Default: a.IsDefault}
		proposal.Agents = append(proposal.Agents, d)
		if d.Installed && (best.Engine == "" || preferredAgent(d, best)) {
			best = d
		}
	}
	proposal.Suggested = best.Engine
	return rows.Err()
}

func (h *taskHandlers) previewSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	days := 7
	if raw := query.Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 365 {
			writeError(w, 400, "days must be between 1 and 365")
			return
		}
		days = n
	}
	// The browser needs the whole proposal for search and select-all.
	// MCP requests a page to keep prompt excerpts under the bridge limit.
	var offset, limit int
	if query.Has("limit") {
		n, err := strconv.Atoi(query.Get("limit"))
		if err != nil || n < 1 || n > 100 {
			writeError(w, 400, "limit must be between 1 and 100")
			return
		}
		limit = n
	}
	if query.Has("offset") {
		n, err := strconv.Atoi(query.Get("offset"))
		if err != nil || n < 0 || limit == 0 {
			writeError(w, 400, "offset must be nonnegative and requires limit")
			return
		}
		offset = n
	}
	ctx := r.Context()
	result, err := recent.Scan(ctx, time.Now().Add(-time.Duration(days)*24*time.Hour), nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	proposal := importProposal{Projects: []*proposedProject{}, Warnings: result.Warnings}
	if err := h.detectAgents(ctx, result, &proposal); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	owners, err := sessionOwners(ctx, h.db)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	cache := checkoutCache{}
	projects, err := importProjects(ctx, h.db, cache, nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	eligible := 0
	for _, s := range result.Sessions {
		if _, ok := owners[s.Key]; ok {
			proposal.AlreadyImported++
			continue
		}
		item := cache.session(ctx, s)
		if item.checkout.Root == "" {
			proposal.Skipped++
			continue
		}
		eligible++
		if eligible <= offset {
			continue
		}
		if limit != 0 && eligible-offset > limit {
			proposal.NextOffset = offset + limit
			continue
		}
		p := projects.project(item.checkout)
		if len(p.Sessions) == 0 {
			proposal.Projects = append(proposal.Projects, p)
		}
		p.Sessions = append(p.Sessions, item)
	}
	writeJSON(w, 200, proposal)
}
