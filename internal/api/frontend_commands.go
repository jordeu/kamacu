package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"kamacu/internal/session"
)

// No arbitrary URL, script, selector, network request or terminal input.
// For session and artifact requests the server resolves the owning route
// from the live registry/database. The browser confirms the exact selection.
type frontendCommand struct {
	Action      string  `json:"action"`
	View        string  `json:"view,omitempty"`
	WorkspaceID int64   `json:"workspace_id,omitempty"`
	ProjectID   int64   `json:"project_id,omitempty"`
	TaskID      int64   `json:"task_id,omitempty"`
	Tab         string  `json:"tab,omitempty"`
	SessionID   string  `json:"session_id,omitempty"`
	ArtifactID  string  `json:"artifact_id,omitempty"`
	Revision    string  `json:"revision,omitempty"`
	MessageID   string  `json:"message_id,omitempty"`
	Section     string  `json:"section,omitempty"`
	Fullscreen  *bool   `json:"fullscreen,omitempty"`
	SidebarOpen *bool   `json:"sidebar_open,omitempty"`
	Ref         string  `json:"ref,omitempty"`
	Value       *string `json:"value,omitempty"`
	Offset      int     `json:"offset,omitempty"`
}

func (c frontendCommand) interactive() bool {
	switch c.Action {
	case "inspect", "open", "fullscreen", "sidebar", "close":
		return false
	case "scroll":
		// Targeting a control by reference still requires interaction.
		return c.Ref != ""
	}
	return true
}

var errFrontendCommand = errors.New("invalid parameters for this frontend action")

func (h *frontendHub) resolve(ctx context.Context, c *frontendCommand) error {
	if c.Revision != "" || c.Offset != 0 || (c.Action == "sidebar") != (c.SidebarOpen != nil) {
		return errFrontendCommand
	}
	if c.Action != "open" {
		if c.View != "" || c.WorkspaceID != 0 || c.ProjectID != 0 || c.TaskID != 0 || c.Tab != "" ||
			c.SessionID != "" || c.ArtifactID != "" || c.MessageID != "" || c.Section != "" || (c.Action == "fullscreen") != (c.Fullscreen != nil) {
			return errFrontendCommand
		}
		switch c.Action {
		case "close", "fullscreen", "sidebar":
			if c.Ref == "" && c.Value == nil {
				return nil
			}
		case "click", "focus", "fill", "select", "press", "scroll":
			if (c.Ref == "" && c.Action != "scroll") || len(c.Ref) > 80 || strings.ContainsFunc(c.Ref, unicode.IsControl) {
				return errFrontendCommand
			}
			if c.Action == "click" || c.Action == "focus" {
				if c.Value == nil {
					return nil
				}
			} else if c.Value != nil && utf8.RuneCountInString(*c.Value) <= 4096 {
				switch c.Action {
				case "press":
					switch *c.Value {
					case "Enter", "Escape", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End", " ":
						return nil
					}
				case "scroll":
					switch *c.Value {
					case "up", "down", "top", "bottom":
						return nil
					case "left", "right":
						if c.Ref != "" {
							return nil
						}
					}
				default:
					return nil
				}
			}
		}
		return errFrontendCommand
	}
	if c.Ref != "" || c.Value != nil ||
		(c.View == "workspace") != (c.WorkspaceID != 0) || (c.View == "board") != (c.ProjectID != 0) ||
		(c.View == "task") != (c.TaskID != 0) || c.TaskID < 0 || c.ProjectID < 0 || c.WorkspaceID < 0 ||
		(c.View == "session") != (c.SessionID != "") || (c.View == "artifact") != (c.ArtifactID != "") ||
		c.Tab != "" && c.View != "task" || c.Section != "" && c.View != "settings" || c.MessageID != "" && c.View != "inbox" {
		return errFrontendCommand
	}
	if c.Fullscreen != nil && c.View != "session" && c.View != "artifact" && !(c.View == "task" && c.Tab == "diff") {
		return errFrontendCommand
	}
	switch c.View {
	case "home", "scratchpad", "catch_up", "activity", "automations", "notifications", "import", "assistant", "terminal":
		return nil
	case "inbox":
		if c.MessageID == "" {
			return nil
		}
		return h.db.QueryRowContext(ctx, "SELECT id FROM inbox_questions WHERE id=? AND publishing=0", c.MessageID).Scan(&c.MessageID)
	case "settings":
		switch c.Section {
		case "", "workspace", "agents", "assistant", "context", "prompts", "github", "cleanup", "updates":
			return nil
		}
		return errFrontendCommand
	case "workspace":
		return h.db.QueryRowContext(ctx, "SELECT id FROM workspaces WHERE id = ?", c.WorkspaceID).Scan(&c.WorkspaceID)
	case "board":
		return h.db.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = ?", c.ProjectID).Scan(&c.ProjectID)
	case "task":
		switch c.Tab {
		case "":
			c.Tab = "agent"
		case "agent", "description", "diff", "context":
		default:
			return errFrontendCommand
		}
	case "session":
		s, ok := h.mgr.Get(c.SessionID)
		if !ok {
			return sql.ErrNoRows
		}
		info := s.Info()
		if info.Status != session.StatusRunning || info.StopRequested {
			return errors.New("session is no longer running")
		}
		switch {
		case info.Assistant:
			c.View = "assistant"
			return nil
		case info.Global:
			c.View = "scratchpad"
		case info.TaskID > 0:
			c.View, c.TaskID = "task", info.TaskID
		default:
			c.View = "terminal"
			return nil
		}
		c.Tab = c.SessionID
		if info.Kind == session.KindAgent {
			c.Tab = "agent"
		}
	case "artifact":
		err := h.db.QueryRowContext(ctx, "SELECT COALESCE(task_id,0), revision FROM artifacts WHERE id = ?", c.ArtifactID).Scan(&c.TaskID, &c.Revision)
		if err != nil {
			return err
		}
		c.View, c.Tab = "task", "artifact:"+c.ArtifactID
		if c.TaskID == 0 {
			c.View = "scratchpad"
		}
	default:
		return errFrontendCommand
	}
	if c.TaskID != 0 {
		return h.db.QueryRowContext(ctx, "SELECT project_id FROM tasks WHERE id = ?", c.TaskID).Scan(&c.ProjectID)
	}
	return nil
}
