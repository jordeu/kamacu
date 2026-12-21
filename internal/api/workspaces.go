package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"kamacu/internal/projectcontext"
	"kamacu/internal/quota"
)

// BackfillWorkspaces guarantees the WSDATA-02 invariant at startup, mirroring
// api.BackfillProjectIcons: it runs ONCE right after store.Migrate(db) and is
// IDEMPOTENT -- a cheap no-op on healthy boots.
//
// Unlike the icon backfill (which FILLS blank columns via a SELECT->UPDATE loop),
// migration 00012 already creates the default Personal workspace AND assigns every
// project to it via the projects.workspace_id NOT NULL DEFAULT 1 FK column. So this
// hook's active job is only the safety net: guarantee a default workspace row
// exists (WSMGMT-04: at least one workspace always exists). Under NOT NULL + FK +
// DEFAULT no project can be workspace-less, so there is deliberately NO
// SELECT->UPDATE reassignment loop over projects -- nothing to reassign.
//
// This is the LEAN reinterpretation of D-07's "collect-then-update" mechanism,
// user-confirmed 2026-07-05 via /gsd:plan-phase (see the D-07 note in 25-03-PLAN.md):
// both forms meet D-07's stated job identically with no data risk. All SQL is
// parameterless/literal (only a SELECT and a literal 'Personal' INSERT) -- no
// string-concatenated input (T-25-01).
func BackfillWorkspaces(db *sql.DB) error {
	var id int64
	err := db.QueryRow(`SELECT id FROM workspaces WHERE is_default = 1`).Scan(&id)
	if err == nil {
		return nil // default already exists -> no-op (the healthy-boot path)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err // a real DB error is propagated, never swallowed
	}
	// No default workspace: re-create Personal (defensive; 00012 normally created it).
	_, err = db.Exec(`INSERT INTO workspaces (name, is_default) VALUES ('Personal', 1)`)
	return err
}

// Workspace is the JSON shape of a workspaces row (migration 00012), mirroring
// Project. IsDefault marks the protected default workspace (D-06: identified by
// the flag, rename-proof — never by the name "Personal"). SQLite stores
// is_default as INTEGER 0/1; scanWorkspace maps it to bool.
type Workspace struct {
	ID                 int64    `json:"id"`
	Name               string   `json:"name"`
	IsDefault          bool     `json:"is_default"`
	CreatedAt          string   `json:"created_at"`
	UpdatedAt          string   `json:"updated_at"`
	DefaultAgentID     *int64   `json:"default_agent_id"`
	NotificationsMuted bool     `json:"notifications_muted"`
	UsagePanels        []string `json:"usage_panels"`
}

// workspaceColumns is the canonical SELECT/RETURNING column list; its ORDER must
// match the scanWorkspace Scan order.
const workspaceColumns = `id, name, is_default, created_at, updated_at, default_agent_id, notifications_muted, usage_panels`

// scanWorkspace scans one workspaces row. is_default comes back as INTEGER 0/1;
// scan into an int and map to bool (the managedInt != 0 idiom in scanProject) to
// avoid any modernc bool-scan friction.
func scanWorkspace(row interface{ Scan(...any) error }) (Workspace, error) {
	var ws Workspace
	var isDefaultInt int
	var panels []byte
	err := row.Scan(&ws.ID, &ws.Name, &isDefaultInt, &ws.CreatedAt, &ws.UpdatedAt, &ws.DefaultAgentID, &ws.NotificationsMuted, &panels)
	if err != nil {
		return ws, err
	}
	ws.IsDefault = isDefaultInt != 0
	err = json.Unmarshal(panels, &ws.UsagePanels)
	return ws, err
}

// Empty arrays turn off all panels. Reject null, unknown IDs and duplicates
// so the stored array can be rendered directly, in the requested order.
func usagePanelsJSON(raw json.RawMessage) (string, error) {
	var panels []string
	if err := json.Unmarshal(raw, &panels); err != nil || panels == nil {
		return "", errors.New("usage_panels must be an array of provider IDs")
	}
	providers := quota.ProviderIDs()
	for i, id := range panels {
		if !slices.Contains(providers, id) {
			return "", fmt.Errorf("unknown usage provider %q", id)
		}
		if slices.Contains(panels[:i], id) {
			return "", fmt.Errorf("duplicate usage provider %q", id)
		}
	}
	encoded, err := json.Marshal(panels)
	return string(encoded), err
}

// workspaceHandlers is the /api/workspaces CRUD surface (D-16), mirroring the
// db-only settingsHandlers shape. Every query uses ? placeholders (T-26-01);
// store.go's SetMaxOpenConns(1) serializes the writes.
type workspaceHandlers struct {
	db      *sql.DB
	folders *projectcontext.Folders
}

// list handles GET /api/workspaces — every workspace, name-sorted
// (COLLATE NOCASE), returned as a JSON array (never nil, WSNAV-01).
func (h *workspaceHandlers) list(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(`SELECT ` + workspaceColumns + ` FROM workspaces ORDER BY name COLLATE NOCASE`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	workspaces := []Workspace{}
	for rows.Next() {
		ws, err := scanWorkspace(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		workspaces = append(workspaces, ws)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, workspaces)
}

// create handles POST /api/workspaces (WSMGMT-01). Creates a workspace by name;
// a case-insensitive duplicate is rejected 409. The COLLATE NOCASE unique index
// (00012) is the ultimate backstop; the pre-check gives a clean message (T-26-03).
func (h *workspaceHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string          `json:"name"`
		UsagePanels json.RawMessage `json:"usage_panels"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	query := `INSERT INTO workspaces (name) VALUES (?) RETURNING ` + workspaceColumns
	args := []any{name}
	if req.UsagePanels != nil {
		panels, err := usagePanelsJSON(req.UsagePanels)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		query = `INSERT INTO workspaces (name, usage_panels) VALUES (?, ?) RETURNING ` + workspaceColumns
		args = append(args, panels)
	}
	// Case-insensitive duplicate pre-check (mirrors the folder-create dedup).
	var exists int
	if err := h.db.QueryRow(`SELECT 1 FROM workspaces WHERE name = ? COLLATE NOCASE`, name).Scan(&exists); err == nil {
		writeError(w, http.StatusConflict, "a workspace with that name already exists")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.folders != nil {
		unlock, err := h.folders.LockArchive()
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		defer unlock()
	}
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	defer tx.Rollback()
	ws, err := scanWorkspace(tx.QueryRowContext(r.Context(), query, args...))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.folders != nil {
		if err := h.folders.EnsureWorkspace(ws.ID); err != nil {
			writeError(w, 500, err.Error())
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ws)
}

// update handles partial changes to workspace settings.
func (h *workspaceHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Name               *string         `json:"name"`
		DefaultAgentID     json.RawMessage `json:"default_agent_id"`
		NotificationsMuted *bool           `json:"notifications_muted"`
		UsagePanels        json.RawMessage `json:"usage_panels"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Name == nil && req.DefaultAgentID == nil && req.NotificationsMuted == nil && req.UsagePanels == nil {
		writeError(w, http.StatusBadRequest, "nothing to update")
		return
	}
	sets := []string{"updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')"}
	var args []any
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		var exists int
		if err := h.db.QueryRow(`SELECT 1 FROM workspaces WHERE name = ? COLLATE NOCASE AND id != ?`, name, id).Scan(&exists); err == nil {
			writeError(w, http.StatusConflict, "a workspace with that name already exists")
			return
		} else if !errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		sets = append(sets, "name = ?")
		args = append(args, name)
	}
	if req.DefaultAgentID != nil {
		agentID, ok := readAgentID(w, h.db, req.DefaultAgentID)
		if !ok {
			return
		}
		sets = append(sets, "default_agent_id = ?")
		args = append(args, agentID)
	}
	if req.NotificationsMuted != nil {
		sets = append(sets, "notifications_muted = ?")
		args = append(args, *req.NotificationsMuted)
	}
	if req.UsagePanels != nil {
		panels, err := usagePanelsJSON(req.UsagePanels)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		sets = append(sets, "usage_panels = ?")
		args = append(args, panels)
	}
	args = append(args, id)
	ws, err := scanWorkspace(h.db.QueryRow(
		`UPDATE workspaces SET `+strings.Join(sets, ", ")+` WHERE id = ? RETURNING `+workspaceColumns, args...))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

// delete handles DELETE /api/workspaces/{id} (WSMGMT-03/04). Two server-side
// guards, checked before any mutation (T-26-02):
//
//   - Default guard (D-06): the is_default workspace can never be deleted. Keyed
//     off the flag, NEVER the name "Personal" (rename-proof).
//   - Non-empty guard (D-05): a workspace still owning projects is refused with a
//     count-carrying message. The explicit COUNT precedes the delete so the 409
//     carries a clean message rather than a raw ON DELETE RESTRICT FK error (the
//     FK at 00012:31 is the ultimate backstop, not the message source).
//
// An empty, non-default workspace is removed → 204. All SQL uses ? placeholders.
func (h *workspaceHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	// Load the marker (is_default) and branch — mirrors the project delete idiom.
	var isDefault int
	err := h.db.QueryRow(`SELECT is_default FROM workspaces WHERE id = ?`, id).Scan(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Default guard (WSMGMT-04, D-06): key off the flag, never the name.
	if isDefault == 1 {
		writeError(w, http.StatusConflict, "the default workspace can't be deleted")
		return
	}
	// Non-empty guard (WSMGMT-03, D-05): explicit count → clean message.
	var n int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM projects WHERE workspace_id = ?`, id).Scan(&n); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("move or remove its %d project(s) first", n))
		return
	}
	var res sql.Result
	if h.folders != nil {
		res, err = h.folders.DeleteWorkspace(r.Context(), h.db, id)
	} else {
		res, err = h.db.Exec(`DELETE FROM workspaces WHERE id = ?`, id)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
