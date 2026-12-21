package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"kamacu/internal/session"
)

// 1.6 introduced --no-server. An existing shared server could use another
// task's MCP environment and outlive the terminal Kamacu stopped.
func checkAntigravityVersion(ctx context.Context, bin string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := runCatalogCommand(ctx, []string{bin, "--version"}, "", 5*time.Second)
	if err != nil {
		return fmt.Errorf("could not check Antigravity CLI version: %w", err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
	if semver.Compare("v"+version, "v1.6.0") < 0 {
		return errors.New("Kamacu requires Google Antigravity CLI 1.6.0 or later")
	}
	return nil
}

func antigravityCommand(ctx context.Context, args []string, resumeID string) ([]string, *sessionCreateError) {
	if len(args) == 0 {
		return nil, &sessionCreateError{http.StatusBadRequest, "Antigravity agent command is empty"}
	}
	for _, arg := range args[1:] {
		flag, _, _ := strings.Cut(arg, "=")
		if !strings.HasPrefix(flag, "-") {
			continue
		}
		switch strings.TrimLeft(flag, "-") {
		case "r", "resume", "conversation", "c", "continue", "settings", "server", "no-server", "remote-agent",
			"p", "print", "prompt", "i", "prompt-interactive", "input-format", "hub", "new-project", "project", "help", "h", "version", "":
			return nil, &sessionCreateError{http.StatusBadRequest, "Kamacu manages the interactive Antigravity session. Remove " + flag + " from the agent command"}
		}
	}
	bin, err := exec.LookPath(args[0])
	if err != nil {
		return nil, &sessionCreateError{http.StatusConflict, "Antigravity CLI (agy) was not found on the Kamacu host. Install it or update the agent command"}
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return nil, &sessionCreateError{http.StatusConflict, "could not resolve the Antigravity executable"}
	}
	if err := checkAntigravityVersion(ctx, bin); err != nil {
		return nil, &sessionCreateError{http.StatusConflict, err.Error()}
	}
	argv := []string{bin, "--no-server"}
	if resumeID != "" {
		argv = append(argv, "--conversation", resumeID)
	} else {
		argv = append(argv, "--settings", session.AntigravitySettings())
	}
	return append(argv, args[1:]...), nil
}

// A final PTY read can race a reset, a changed Scratchpad folder or a new
// task using the same numeric ID. Never retarget the replacement session.
func saveAntigravityID(db *sql.DB, mgr *session.Manager, info session.Info, cwd, taskCreatedAt, id string) error {
	if info.Assistant {
		return assistantCapture(info.AssistantID, info.Engine)(db, id)
	}
	unlock := mgr.LockAgentLaunch()
	defer unlock()
	for _, other := range mgr.ListByTask(info.TaskID) {
		if other.Kind == session.KindAgent && other.Global == info.Global && other.TaskID == info.TaskID &&
			other.Engine == info.Engine && other.CreatedAt.After(info.CreatedAt) {
			return nil
		}
	}
	if info.Global {
		_, err := db.Exec(`UPDATE global_task SET antigravity_session_id=? WHERE id=1 AND root_path=?
			AND NOT EXISTS (SELECT 1 FROM tasks WHERE antigravity_session_id=?)`, id, cwd, id)
		return err
	}
	_, err := db.Exec(`UPDATE tasks SET antigravity_session_id=? WHERE id=? AND working_dir=? AND created_at=?
		AND NOT EXISTS (SELECT 1 FROM tasks WHERE id<>? AND antigravity_session_id=?)
		AND NOT EXISTS (SELECT 1 FROM global_task WHERE antigravity_session_id=?)`,
		id, info.TaskID, cwd, taskCreatedAt, info.TaskID, id, id)
	return err
}
