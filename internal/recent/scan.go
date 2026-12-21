// Package recent reads local agent history without starting any agent or
// changing the agent's profile, Git checkout or transcript.
package recent

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/pi"
)

type Key struct {
	Engine string `json:"engine"`
	ID     string `json:"session_id"`
}

var openCodeID = regexp.MustCompile(`^ses_[a-zA-Z0-9_-]{1,128}$`)

func (k Key) Valid() bool {
	switch k.Engine {
	case "opencode":
		return openCodeID.MatchString(k.ID)
	case "claude", "codex", "pi", "antigravity":
		u, err := uuid.Parse(k.ID)
		return err == nil && u.String() == k.ID
	}
	return false
}

type Session struct {
	Key
	CWD          string    `json:"cwd"`
	Branch       string    `json:"branch"`
	FirstPrompt  string    `json:"first_prompt"`
	Summary      string    `json:"summary"`
	LastActivity time.Time `json:"last_activity"`
	// Pi's --session-dir needs the original location, even after restart.
	PiFile string `json:"-"`
}

type Usage struct {
	InUse    bool       `json:"in_use"`
	LastUsed *time.Time `json:"last_used"`
	Count    int        `json:"recent_count"`
}

type Result struct {
	Usage    map[string]*Usage
	Sessions []Session
	Warnings []string
}

func (u *Usage) observe(t time.Time) {
	if u.LastUsed == nil || t.After(*u.LastUsed) {
		u.LastUsed = &t
	}
}

func directory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func envPath(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func ClaudeProjects(home string) string {
	return filepath.Join(envPath("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")), "projects")
}

// Scan visits only native session storage. A non-nil selection looks up exact
// IDs (including older ones) for import, never paths provided by a client.
func Scan(ctx context.Context, since time.Time, selection map[Key]bool) (Result, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Result{}, err
	}
	piDir, err := pi.AgentDir(home, os.Getenv("PI_CODING_AGENT_DIR"))
	if err != nil {
		return Result{}, err
	}
	codexDir := envPath("CODEX_HOME", filepath.Join(home, ".codex"))
	claude := ClaudeProjects(home)
	piSessions := filepath.Join(piDir, "sessions")
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	config := envPath("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	data := envPath("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	openCodeDB := filepath.Join(data, "opencode", "opencode.db")
	r := Result{Usage: map[string]*Usage{
		"claude":      {InUse: directory(claude)},
		"codex":       {InUse: directory(codexDir)},
		"pi":          {InUse: directory(piSessions)},
		"opencode":    {InUse: directory(filepath.Join(config, "opencode")) || directory(filepath.Dir(openCodeDB))},
		"antigravity": {InUse: directory(agy)},
	}}
	wanted := map[string]bool{}
	for key := range selection {
		wanted[key.Engine] = true
	}
	for _, source := range []struct{ engine, path string }{
		{"claude", claude}, {"codex", filepath.Join(codexDir, "sessions")},
		{"opencode", openCodeDB}, {"pi", piSessions}, {"antigravity", agy},
	} {
		if selection != nil && !wanted[source.engine] {
			continue
		}
		var err error
		switch source.engine {
		case "opencode":
			err = r.openCode(ctx, source.path, since, selection)
		case "antigravity":
			err = r.antigravity(ctx, source.path, since, selection)
		default:
			err = r.files(ctx, source.engine, source.path, since, selection)
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			r.Warnings = append(r.Warnings, "Some "+source.engine+" history could not be read.")
		}
	}
	slices.SortFunc(r.Sessions, func(a, b Session) int {
		return cmp.Or(b.LastActivity.Compare(a.LastActivity), strings.Compare(a.Engine, b.Engine), strings.Compare(a.ID, b.ID))
	})
	seen := map[Key]bool{}
	r.Sessions = slices.DeleteFunc(r.Sessions, func(s Session) bool {
		if seen[s.Key] {
			return true
		}
		seen[s.Key] = true
		r.Usage[s.Engine].Count++
		return false
	})
	return r, nil
}

// The filename is an index only. The record in the file must agree with
// it. Ignore Claude subagent directories and unrelated JSONL files.
func visitTranscripts(ctx context.Context, engine, root string, selection map[Key]bool, visit func(Key, string, fs.FileInfo) error) error {
	var readErr error
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			readErr = err
			return nil
		}
		if path == root {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		depth := strings.Count(rel, string(filepath.Separator))
		if d.IsDir() {
			if depth >= 3 || (engine != "codex" && depth >= 1) {
				return filepath.SkipDir
			}
			return nil
		}
		base, ok := strings.CutSuffix(d.Name(), ".jsonl")
		if !ok || !d.Type().IsRegular() {
			return nil
		}
		switch engine {
		case "claude":
			if depth != 1 {
				return nil
			}
		case "codex":
			if !strings.HasPrefix(base, "rollout-") || len(base) < 36 {
				return nil
			}
			base = base[len(base)-36:]
		case "pi":
			_, base, ok = strings.Cut(base, "_")
			if !ok {
				return nil
			}
		}
		key := Key{engine, base}
		if !key.Valid() || selection != nil && !selection[key] {
			return nil
		}
		stat, err := d.Info()
		if err == nil {
			err = visit(key, path, stat)
		}
		if err != nil {
			readErr = err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return readErr
}

func (r *Result) files(ctx context.Context, engine, root string, since time.Time, selection map[Key]bool) error {
	return visitTranscripts(ctx, engine, root, selection, func(key Key, path string, stat fs.FileInfo) error {
		last := stat.ModTime().UTC()
		// Avoid parsing months of old transcripts just to display last use.
		if last.Before(since) {
			r.Usage[engine].observe(last)
			return nil
		}
		s, err := readTranscript(key, path, stat.Size())
		if err != nil || s == nil {
			return err
		}
		s.LastActivity = last
		r.Usage[engine].observe(last)
		r.Sessions = append(r.Sessions, *s)
		return nil
	})
}

// CodexInDirectory is a fallback for an interrupted terminal without an
// exit footer or hook. A voice rollout may not have a typed first prompt.
// Only inspect the metadata header, and never pick a different directory
// or choose between ambiguous conversations.
func CodexInDirectory(ctx context.Context, dir string, since time.Time) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(envPath("CODEX_HOME", filepath.Join(home, ".codex")), "sessions")
	var found string
	var ambiguous bool
	err = visitTranscripts(ctx, "codex", root, nil, func(key Key, path string, stat fs.FileInfo) error {
		if stat.ModTime().Before(since) {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(nil, 2<<20)
		if scanner.Scan() {
			t := transcript{Session: Session{Key: key}}
			t.consume(scanner.Bytes())
			if t.header && t.CWD == dir {
				ambiguous = ambiguous || found != "" && found != key.ID
				found = key.ID
			}
		}
		return scanner.Err()
	})
	if ambiguous {
		return "", errors.New("multiple Codex conversations found in the assistant directory")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return found, nil
}
