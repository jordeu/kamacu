package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"kamacu/internal/recent"
	"kamacu/internal/session"
)

// A saved blank prompt means manual input. Missing rows use engine defaults.
type assistantConfig struct {
	Agent                globalAgent      `json:"agent"`
	Prompts              map[int64]string `json:"prompts"`
	CommandAvailable     *bool            `json:"command_available,omitempty"`
	command, extraParams string
}

func (h *sessionHandlers) loadAssistant(ctx context.Context) (assistantConfig, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT a.id, a.name, a.engine, a.command, a.extra_params, s.prompt, COALESCE(s.selected, 0) OR c.id IS NOT NULL
		FROM agents a LEFT JOIN assistant_settings s ON a.id = s.agent_id
		LEFT JOIN assistant_conversations c ON a.id = c.agent_id AND a.engine = c.engine
		ORDER BY COALESCE(s.selected, 0) DESC, c.id IS NOT NULL DESC, a.engine IN ('claude','codex') DESC,
			a.is_default DESC, a.engine = 'claude' DESC, a.is_system DESC, a.id`)
	if err != nil {
		return assistantConfig{}, err
	}
	defer rows.Close()
	cfg := assistantConfig{Prompts: make(map[int64]string)}
	probe := agentCRUDHandlers{mgr: h.mgr}
	var chosen bool
	for rows.Next() {
		var agent globalAgent
		var command, extra string
		var prompt sql.NullString
		var selected bool
		if err := rows.Scan(&agent.ID, &agent.Name, &agent.Engine, &command, &extra, &prompt, &selected); err != nil {
			return assistantConfig{}, err
		}
		// Prefer an installed voice agent on first use. Never silently
		// substitute a different provider once chosen or used.
		if !chosen && (cfg.Agent.ID == 0 || agent.Engine == "claude" || agent.Engine == "codex") {
			available := probe.commandAvailable(Agent{Engine: agent.Engine, Command: command})
			if cfg.Agent.ID == 0 || available != nil && *available {
				cfg.Agent, cfg.command, cfg.extraParams, cfg.CommandAvailable = agent, command, extra, available
				chosen = selected || available != nil && *available
			}
		}
		if !prompt.Valid {
			switch agent.Engine {
			case "claude":
				prompt.String = "/voice call"
			case "codex":
				prompt.String = "/voice"
			}
		}
		cfg.Prompts[agent.ID] = prompt.String
	}
	if err := rows.Err(); err != nil {
		return assistantConfig{}, err
	}
	if cfg.Agent.ID == 0 {
		return assistantConfig{}, errors.New("no assistant agent is configured")
	}
	return cfg, nil
}

func (h *sessionHandlers) getAssistant(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.loadAssistant(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func validAssistantPrompt(prompt string) bool {
	return utf8.RuneCountInString(prompt) <= 4096 && !strings.ContainsFunc(prompt, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n'
	})
}

func (h *sessionHandlers) saveAssistant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentID int64   `json:"agent_id"`
		Prompt  *string `json:"prompt"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF ||
		req.AgentID <= 0 || req.Prompt == nil || !validAssistantPrompt(*req.Prompt) {
		writeError(w, http.StatusBadRequest, "choose an agent and a prompt of up to 4096 characters without terminal control codes")
		return
	}
	ctx := r.Context()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE assistant_settings SET selected = 0 WHERE selected = 1"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO assistant_settings(agent_id, prompt, selected)
		SELECT id, ?, 1 FROM agents WHERE id = ?
		ON CONFLICT(agent_id) DO UPDATE SET prompt = excluded.prompt, selected = 1`,
		strings.TrimSpace(*req.Prompt), req.AgentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		writeError(w, http.StatusBadRequest, "agent not found")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.getAssistant(w, r)
}

// Keep the assistant out of user repositories and the Scratchpad. As with Pi
// transcripts, separate database instances have separate directories.
func assistantDirectory(db *sql.DB, id string) (string, error) {
	if uuid.Validate(id) != nil {
		return "", errors.New("invalid assistant identity")
	}
	var seq int
	var name, path string
	if err := db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		return "", err
	}
	if name != "main" || !filepath.IsAbs(path) {
		return "", errors.New("the assistant needs a file-backed Kamacu database")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	root := path + ".assistant"
	dir := filepath.Join(root, id)
	for _, path := range []string{root, dir} {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
			return "", errors.New("the assistant working directory must be a private folder")
		}
	}
	return dir, nil
}

type assistantConversation struct {
	id, cwd, nativeID string
}

// Keep the first discovered ID, including across provider changes, process
// restarts and late callbacks from a previous terminal.
func assistantCapture(id, engine string) func(*sql.DB, string) error {
	return func(db *sql.DB, nativeID string) error {
		if !(recent.Key{Engine: engine, ID: nativeID}).Valid() {
			return errors.New("invalid assistant conversation ID")
		}
		_, err := db.Exec("UPDATE assistant_conversations SET conversation_id=? WHERE id=? AND engine=? AND conversation_id=''", nativeID, id, engine)
		return err
	}
}

func (h *sessionHandlers) assistantConversation(ctx context.Context, agent globalAgent) (assistantConversation, error) {
	var c assistantConversation
	// Claude and Pi take a caller-supplied UUID. Custom templates receive
	// the same {{session_id}} each time. Other CLIs assign their own.
	id := uuid.NewString()
	native := id
	if agent.Engine == "codex" || agent.Engine == "opencode" || agent.Engine == "antigravity" {
		native = ""
	}
	result, err := h.db.ExecContext(ctx, `INSERT INTO assistant_conversations(id,agent_id,engine,conversation_id,created_at)
		VALUES(?,?,?,?,?) ON CONFLICT(agent_id,engine) DO NOTHING`, id, agent.ID, agent.Engine, native, time.Now().UnixMilli())
	if err != nil {
		return c, err
	}
	var created int64
	if err := h.db.QueryRowContext(ctx, `SELECT id, conversation_id, created_at FROM assistant_conversations
		WHERE agent_id=? AND engine=?`, agent.ID, agent.Engine).Scan(&c.id, &c.nativeID, &created); err != nil {
		return c, err
	}
	c.cwd, err = assistantDirectory(h.db, c.id)
	inserted, _ := result.RowsAffected()
	if err != nil || inserted == 1 || c.nativeID != "" {
		return c, err
	}
	// Stop can finish before the background ID poller. Check the original
	// terminal and private directory before considering an empty conversation.
	var found string
	switch agent.Engine {
	case "antigravity":
		for _, info := range h.mgr.ListAssistant() {
			if s, ok := h.mgr.Get(info.ID); ok && info.AssistantID == c.id {
				found = s.AntigravitySessionID()
				break
			}
		}
	case "codex":
		for _, info := range h.mgr.ListAssistant() {
			if s, ok := h.mgr.Get(info.ID); ok && info.AssistantID == c.id {
				found = s.CodexSessionID()
				if found == "" {
					found = session.CodexSessionIDFromFooter(s.Snapshot())
				}
				break
			}
		}
		if found == "" {
			found, err = recent.CodexInDirectory(ctx, c.cwd, time.UnixMilli(created))
		}
	case "opencode":
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		found, err = discoverOpenCodeSession(check, c.cwd, created)
	}
	if err != nil {
		return c, err
	}
	if found != "" {
		if err := assistantCapture(c.id, agent.Engine)(h.db, found); err != nil {
			return c, err
		}
	}
	err = h.db.QueryRowContext(ctx, "SELECT conversation_id FROM assistant_conversations WHERE id=?", c.id).Scan(&c.nativeID)
	return c, err
}
