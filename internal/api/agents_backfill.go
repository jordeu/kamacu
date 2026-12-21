package api

import (
	"database/sql"
	"errors"
	"fmt"
)

// BackfillAgents guarantees the AGENTDATA invariant at startup, mirroring
// api.BackfillWorkspaces: it runs ONCE right after store.Migrate(db) and is
// IDEMPOTENT -- a cheap no-op on healthy boots.
//
// Like workspaces, migration 00013 already creates the default Claude Code
// agent AND assigns every project to it via the projects.agent_id NOT NULL
// DEFAULT 1 FK column. So this hook's active job is only the safety net:
// guarantee a default agent row exists (at least one agent always exists, and
// at least one is_default). Under NOT NULL + FK + DEFAULT no project can be
// agent-less, so there is deliberately NO SELECT->UPDATE reassignment loop
// over projects -- nothing to reassign.
//
// All SQL is parameterless/literal (a SELECT and a literal claude-seed INSERT)
// -- no string-concatenated input, mirroring T-25-01.
func BackfillAgents(db *sql.DB) error {
	var id int64
	err := db.QueryRow(`SELECT id FROM agents WHERE is_default = 1`).Scan(&id)
	if err == nil {
		return nil // default already exists -> no-op (the healthy-boot path)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err // a real DB error is propagated, never swallowed
	}
	// No default agent: re-create the Claude seed (defensive; 00013 normally
	// created it). engine='claude' is the full capability tier (hooks/resume/
	// quota); is_system=1 makes it non-deletable; is_default=1 satisfies the
	// exactly-one-default invariant.
	_, err = db.Exec(`INSERT INTO agents (name, command, engine, is_default, is_system, model_argument) VALUES ('Claude Code', 'claude', 'claude', 1, 1, '--model {{model}}')`)
	return err
}

// BackfillOpenCodeAgent guarantees the opencode system seed (M002 D013) exists
// at startup, mirroring BackfillAgents: it runs ONCE right after store.Migrate(db)
// and is IDEMPOTENT -- a cheap no-op on healthy boots. The seed is created by
// migration 00015 (guarded by a NOT EXISTS predicate), so this hook's job is the
// same safety net posture as BackfillAgents: re-create the row if it was somehow
// dropped from a migrated DB (e.g. a partial-apply recovery, or a user who
// manually deleted it past the is_system guard).
//
// The seed is engine='opencode' (its own capability tier: PTY spawn + on-disk
// plugin status hooks, see internal/opencode/), command='opencode' (the host CLI),
// is_default=0 (claude REMAINS the sole default -- R019 invariant intact), and
// is_system=1 (non-deletable, R018). Mirrors the BackfillAgents literal-INSERT
// posture: all SQL is parameterless/literal -- no string-concatenated input.
// Also normalizes any existing system opencode row's name to 'OpenCode' for
// display consistency (the seed was originally 'opencode' lowercase).
func BackfillOpenCodeAgent(db *sql.DB) error {
	var id int64
	err := db.QueryRow(`SELECT id FROM agents WHERE engine = 'opencode' AND is_system = 1`).Scan(&id)
	if err == nil {
		// Normalize the display name: early M002 seeds used 'opencode' (lowercase).
		_, _ = db.Exec(`UPDATE agents SET name = 'OpenCode' WHERE engine = 'opencode' AND is_system = 1 AND name = 'opencode'`)
		return nil // opencode seed already exists -> no-op (the healthy-boot path)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err // a real DB error is propagated, never swallowed
	}
	// No opencode seed: re-create it (defensive; 00015 normally created it).
	// is_default=0 preserves the exactly-one-default invariant (claude stays it).
	_, err = db.Exec(`INSERT INTO agents (name, command, engine, is_default, is_system, model_argument) VALUES ('OpenCode', 'opencode', 'opencode', 0, 1, '--model {{model}}')`)
	return err
}

// BackfillCodexAgent guarantees the codex system seed exists at startup,
// mirroring BackfillOpenCodeAgent: it runs ONCE right after store.Migrate(db)
// and is IDEMPOTENT — a cheap no-op on healthy boots. The seed is created by
// migration 00019 (guarded by a NOT EXISTS predicate), so this hook's job is
// the same safety-net posture: re-create the row if it was somehow dropped
// from a migrated DB.
//
// The seed is engine='codex' (its own capability tier: PTY spawn + env-gated
// status hooks via the exclusive ~/.codex/kamacu.config.toml profile layer,
// see internal/codex/), command='codex' (the host codex CLI), is_default=0
// (claude REMAINS the sole default — R019 invariant intact), and is_system=1
// (non-deletable, R018). All SQL is parameterless/literal.
func BackfillCodexAgent(db *sql.DB) error {
	var id int64
	err := db.QueryRow(`SELECT id FROM agents WHERE engine = 'codex' AND is_system = 1`).Scan(&id)
	if err == nil {
		return nil // codex seed already exists -> no-op (the healthy-boot path)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err // a real DB error is propagated, never swallowed
	}
	// No codex seed: re-create it (defensive; 00019 normally created it).
	// is_default=0 preserves the exactly-one-default invariant (claude stays it).
	_, err = db.Exec(`INSERT INTO agents (name, command, engine, is_default, is_system, model_argument) VALUES ('Codex', 'codex', 'codex', 0, 1, '--model {{model}}')`)
	return err
}

// BackfillPiAgent restores the built-in agent if its seed was removed.
func BackfillPiAgent(db *sql.DB) error {
	return backfillSystemAgent(db, "Pi", "pi", "pi")
}

func BackfillAntigravityAgent(db *sql.DB) error {
	return backfillSystemAgent(db, "Google Antigravity", "agy", "antigravity")
}

func backfillSystemAgent(db *sql.DB, displayName, command, engine string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE engine = ? AND is_system = 1)`, engine).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	for n := 0; ; n++ {
		name := displayName
		if n == 1 {
			name += " (built-in)"
		} else if n > 1 {
			name = fmt.Sprintf("%s (built-in %d)", displayName, n-1)
		}
		result, err := tx.Exec(`INSERT INTO agents (name, command, engine, is_system, model_argument)
			VALUES (?, ?, ?, 1, '--model {{model}}') ON CONFLICT DO NOTHING`, name, command, engine)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count > 0 {
			return tx.Commit()
		}
	}
}
