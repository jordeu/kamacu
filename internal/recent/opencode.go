package recent

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Query the live DB read-only so uncheckpointed WAL entries are visible.
func openHistoryDB(path string) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(500)")
}

// OpenCode 1.19.6 stores project directories and millisecond timestamps in
// session, roles in message.data and individual text blocks in part.data.
func (r *Result) openCode(ctx context.Context, path string, since time.Time, selection map[Key]bool) error {
	db, err := openHistoryDB(path)
	if db == nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, directory, title, time_updated
		FROM session WHERE parent_id IS NULL AND time_archived IS NULL ORDER BY time_updated DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var found []Session
	for rows.Next() {
		var s Session
		s.Engine = "opencode"
		var updated int64
		if err := rows.Scan(&s.ID, &s.CWD, &s.Summary, &updated); err != nil {
			return err
		}
		s.LastActivity = time.UnixMilli(updated).UTC()
		r.Usage[s.Engine].observe(s.LastActivity)
		if s.LastActivity.Before(since) {
			break
		}
		if s.Key.Valid() && filepath.IsAbs(s.CWD) && (selection == nil || selection[s.Key]) {
			found = append(found, s)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, s := range found {
		var text string
		err := db.QueryRowContext(ctx, `SELECT substr(json_extract(p.data,'$.text'),1,601)
			FROM message m JOIN part p ON p.message_id=m.id
			WHERE m.session_id=? AND json_extract(m.data,'$.role')='user'
			  AND json_extract(p.data,'$.type')='text' AND NOT COALESCE(json_extract(p.data,'$.synthetic'),0)
			ORDER BY m.time_created,m.id,p.time_created,p.id LIMIT 1`, s.ID).Scan(&text)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		s.FirstPrompt = excerpt(text, 600)
		s.Summary = excerpt(s.Summary, 180)
		if s.Summary == "" {
			s.Summary = excerpt(text, 180)
		}
		if s.Summary != "" {
			r.Sessions = append(r.Sessions, s)
		}
	}
	return nil
}
