package store

import (
	"context"
	"database/sql"
)

// TaskTmuxNames includes detached terminals that have outlived their PTY.
// Close the cursor before calling tmux or updating the single-connection DB.
func TaskTmuxNames(ctx context.Context, db *sql.DB, taskID int64) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM tmux_sessions WHERE task_id = ?`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
