package recent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The summary index can retain deleted conversations. agy needs its own
// database to resume, even if a readable transcript is still present.
func AntigravityAvailable(id string) bool {
	home, err := os.UserHomeDir()
	return err == nil && antigravityFile(filepath.Join(home, ".gemini", "antigravity-cli"), id)
}

func antigravityFile(root, id string) bool {
	if !(Key{"antigravity", id}).Valid() {
		return false
	}
	fi, err := os.Lstat(filepath.Join(root, "conversations", id+".db"))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// agy 1.6 stores the primary working directory first, followed by --add-dir
// folders. Ignore subagents and conversations from other Antigravity clients.
func (r *Result) antigravity(ctx context.Context, root string, since time.Time, selection map[Key]bool) error {
	db, err := openHistoryDB(filepath.Join(root, "conversation_summaries.db"))
	if db == nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT conversation_id, substr(title,1,181), workspace_uris, last_modified_time
		FROM conversation_summaries WHERE parent_conversation_id='' AND nesting_depth=0
		AND app_data_dir IN ('', 'antigravity-cli') AND step_count > 0 ORDER BY last_modified_time DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s Session
		s.Engine = "antigravity"
		var workspaces string
		if err := rows.Scan(&s.ID, &s.Summary, &workspaces, &s.LastActivity); err != nil {
			return err
		}
		if selection != nil && !selection[s.Key] || !antigravityFile(root, s.ID) {
			continue
		}
		s.LastActivity = s.LastActivity.UTC()
		r.Usage[s.Engine].observe(s.LastActivity)
		if s.LastActivity.Before(since) {
			continue
		}
		var uris []string
		if json.Unmarshal([]byte(workspaces), &uris) != nil || len(uris) == 0 {
			continue
		}
		u, err := url.Parse(uris[0])
		if err != nil || u.Scheme != "file" || u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			!filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
			continue
		}
		s.CWD = filepath.Clean(u.Path)
		s.FirstPrompt = antigravityPrompt(root, s.ID)
		s.Summary = excerpt(s.Summary, 180)
		if s.Summary == "" {
			s.Summary = excerpt(s.FirstPrompt, 180)
		}
		if s.Summary != "" {
			r.Sessions = append(r.Sessions, s)
		}
	}
	return rows.Err()
}

// Transcript logs are optional. Expose only the explicit request, without
// embedded settings, environment metadata, reasoning or tool output.
func antigravityPrompt(root, id string) string {
	path := filepath.Join("brain", id, ".system_generated", "logs", "transcript.jsonl")
	info, err := os.Lstat(filepath.Join(root, path))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.OpenInRoot(root, path)
	if err != nil {
		return ""
	}
	defer f.Close()
	scan := bufio.NewScanner(io.LimitReader(f, 2<<20))
	scan.Buffer(nil, 2<<20)
	for scan.Scan() {
		var step struct{ Source, Type, Content string }
		if json.Unmarshal(scan.Bytes(), &step) != nil || step.Source != "USER_EXPLICIT" || step.Type != "USER_INPUT" {
			continue
		}
		_, request, ok := strings.Cut(step.Content, "<USER_REQUEST>")
		if ok {
			if text, _, closed := strings.Cut(request, "</USER_REQUEST>"); closed {
				return excerpt(text, 600)
			}
		}
		return ""
	}
	return ""
}
