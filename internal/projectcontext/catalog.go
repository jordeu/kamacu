package projectcontext

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// Source identifies an authored file independently of the current project's workspace.
type Source struct {
	Scope      string `json:"scope"`
	Owner      int64  `json:"owner"`
	Generation string `json:"generation,omitempty"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

// Entry is one selectable catalog version. Name identifies its directory;
// DisplayName preserves the label from the skill front matter.
type Entry struct {
	Source
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

func (f *Folders) scopeDir(scope string, id int64) string {
	if scope == "global" {
		return filepath.Dir(f.sharedSkills)
	}
	return filepath.Join(f.root, scope+"s", fmt.Sprint(id), "context")
}

func (s Source) relative() string {
	if s.Kind == "memory" {
		return "memory.md"
	}
	return filepath.Join("skills", s.Name)
}

// The owner-specific link is never reassigned. Workspace deletion redirects it
// to the archive, including for processes already following task links.
func (f *Folders) ownerLink(s Source) string {
	return filepath.Join(filepath.Dir(f.scopeDir(s.Scope, s.Owner)), s.Generation)
}
func (f *Folders) target(s Source) string {
	root := f.scopeDir(s.Scope, s.Owner)
	if s.Scope != "global" {
		root = f.ownerLink(s)
	}
	return filepath.Join(root, s.relative())
}

func (f *Folders) owner(ctx context.Context, tx *sql.Tx, scope string, id int64) (Source, error) {
	s := Source{Scope: scope, Owner: id}
	generation, err := sourceGeneration(ctx, tx, s)
	if err != nil {
		return s, err
	}
	s.Generation = generation
	return s, f.linkLiveOwner(s)
}

func sourceGeneration(ctx context.Context, tx *sql.Tx, s Source) (string, error) {
	var generation string
	if err := tx.QueryRowContext(ctx, "SELECT generation FROM "+s.Scope+"_context_owners WHERE owner_id=?", s.Owner).Scan(&generation); err != nil {
		return "", err
	}
	return generation, validateOwnerGeneration(s.Scope, generation)
}

func validateOwnerGeneration(scope, generation string) error {
	if err := uuid.Validate(generation); err != nil {
		return fmt.Errorf("invalid %s context generation: %w", scope, err)
	}
	return nil
}

func (f *Folders) linkLiveOwner(s Source) error {
	root := f.scopeDir(s.Scope, s.Owner)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	marker := ".kamacu-" + s.Generation
	if err := repairManagedLink(".", filepath.Join(root, marker)); err != nil {
		return err
	}
	return repairManagedLink(filepath.Join("context", marker), f.ownerLink(s))
}

// Rebuild even an existing alias if it points at a different owner. The database
// generation chooses between live and archived sources on every launch.
func (f *Folders) repairOwner(ctx context.Context, tx *sql.Tx, s Source) error {
	if err := validateOwnerGeneration(s.Scope, s.Generation); err != nil {
		return err
	}
	generation, err := sourceGeneration(ctx, tx, s)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if generation == s.Generation {
		return f.linkLiveOwner(s)
	}
	if s.Scope != "workspace" {
		return fmt.Errorf("unavailable %s owner %d (%s)", s.Scope, s.Owner, s.Generation)
	}
	link := f.ownerLink(s)
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		return err
	}
	return repairManagedLink(f.workspaceArchive(s), link)
}

func repairManagedLink(target, path string) error {
	got, err := os.Readlink(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.Symlink(target, path)
	}
	if err != nil {
		return err
	}
	if got == target {
		return nil
	}
	return replaceLink(target, path)
}

func ensureLink(target, path string) error {
	err := os.Symlink(target, path)
	if errors.Is(err, os.ErrExist) {
		if got, e := os.Readlink(path); e == nil && got == target {
			return nil
		}
	}
	return err
}

func (f *Folders) Catalog(ctx context.Context, tx *sql.Tx, pid int64) ([]Entry, error) {
	var wid int64
	if err := tx.QueryRowContext(ctx, "SELECT workspace_id FROM projects WHERE id=?", pid).Scan(&wid); err != nil {
		return nil, err
	}
	workspace, err := f.owner(ctx, tx, "workspace", wid)
	if err != nil {
		return nil, err
	}
	project, err := f.owner(ctx, tx, "project", pid)
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	seen := map[string]bool{}
	for _, s := range []Source{project, workspace, {Scope: "global"}} {
		root := f.scopeDir(s.Scope, s.Owner)
		prefix := s.Scope
		if s.Scope != "global" {
			prefix += fmt.Sprintf("/%d/%s", s.Owner, s.Generation)
		}
		s.Kind = "memory"
		s.Name = "memory.md"
		meta, ok, err := metadata(filepath.Join(root, s.Name), false)
		if err != nil {
			return nil, err
		}
		if ok {
			entries = append(entries, Entry{Source: s, ID: prefix + "/memory", DisplayName: s.Scope + " memory", Description: meta.Description, Default: true})
		}
		skills, err := os.ReadDir(filepath.Join(root, "skills"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, skill := range skills {
			s.Name = skill.Name()
			s.Kind = "skill"
			path := filepath.Join(root, s.relative())
			if target, _ := os.Readlink(path); s.Scope == "project" && target == filepath.Join(f.sharedSkills, s.Name) {
				continue
			}
			meta, ok, err := metadata(filepath.Join(path, "SKILL.md"), true)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			if meta.Name == "" {
				meta.Name = s.Name
			}
			entries = append(entries, Entry{Source: s, ID: prefix + "/skill/" + s.Name, DisplayName: meta.Name, Description: meta.Description, Default: !seen[s.Name]})
			seen[s.Name] = true
		}
	}
	return entries, nil
}

type fileMetadata struct {
	validHeader bool
	Name        string
	Description string
}

func regularSourceFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

func metadata(path string, skill bool) (fileMetadata, bool, error) {
	var meta fileMetadata
	available, err := regularSourceFile(path)
	if err != nil || !available {
		return meta, false, err
	}
	file, err := os.Open(path)
	if err != nil {
		return meta, false, err
	}
	defer file.Close()
	return readMetadata(file, skill)
}

func readMetadata(file *os.File, skill bool) (fileMetadata, bool, error) {
	var meta fileMetadata
	scan := bufio.NewScanner(io.LimitReader(file, 64<<10))
	scan.Buffer(make([]byte, 4096), (64<<10)+1)
	if skill {
		if scan.Scan() && strings.TrimSpace(scan.Text()) == "---" {
			exactStart := scan.Text() == "---"
			var header strings.Builder
			for scan.Scan() {
				if strings.TrimSpace(scan.Text()) == "---" {
					meta.validHeader = exactStart && scan.Text() == "---"
					break
				}
				header.WriteString(scan.Text())
				header.WriteByte('\n')
			}

			if err := yaml.Unmarshal([]byte(header.String()), &meta); err != nil {
				meta.validHeader = false
				slog.Warn("invalid skill front matter", "file", file.Name(), "error", err)
			}
			return meta, true, scan.Err()
		}
	} else {
		for scan.Scan() {
			line := strings.TrimSpace(scan.Text())
			if strings.HasPrefix(line, "#") {
				meta.Description = strings.TrimSpace(strings.TrimLeft(line, "#"))
				return meta, true, nil
			}
		}
	}
	return meta, true, scan.Err()
}

var ErrSelection = errors.New("invalid task context")

func Resolve(entries []Entry, ids []string) ([]Source, error) {
	selected := []Source{}
	if ids == nil {
		for _, e := range entries {
			if e.Default {
				selected = append(selected, e.Source)
			}
		}
		return selected, nil
	}
	byID := map[string]Entry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	seen := map[string]string{}
	for _, id := range ids {
		e, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w: unknown or stale entry %q", ErrSelection, id)
		}
		key := id
		if e.Kind == "skill" {
			key = "skill/" + e.Name
		}
		if prev, ok := seen[key]; ok {
			return nil, fmt.Errorf("%w: conflicting entries %q and %q", ErrSelection, prev, id)
		}
		seen[key] = id
		selected = append(selected, e.Source)
	}
	return selected, nil
}
