package projectcontext

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A source ID names an authored item, not an entry in a task's saved selection.
// Owner generations protect against numeric ID reuse after deletion.
func (s Source) ID() string {
	prefix := s.Scope
	if prefix != "global" {
		prefix += fmt.Sprintf("/%d/%s", s.Owner, s.Generation)
	}
	if s.Kind == "memory" {
		return prefix + "/memory"
	}
	return prefix + "/skill/" + s.Name
}

type CatalogSource struct {
	Entry
	Available       bool   `json:"available"`
	PreviewBlocked  bool   `json:"preview_blocked,omitempty"`
	ContentRevision string `json:"content_revision,omitempty"`
	Problem         string `json:"problem,omitempty"`
	Customized      bool   `json:"customized,omitempty"`
}

// scanSources is shared by the legacy selector, the policy resolver and the
// inventory. Reviews retain unavailable entries and don't repair owner links.
func (f *Folders) scanSources(scope Source, review bool) ([]CatalogSource, error) {
	root := f.scopeDir(scope.Scope, scope.Owner)
	var out []CatalogSource
	add := func(kind, name string) error {
		s := scope
		s.Kind, s.Name = kind, name
		path := filepath.Join(root, s.relative())
		display := s.Name
		if kind == "skill" {
			if target, _ := os.Readlink(path); s.Scope == "project" && target == filepath.Join(f.sharedSkills, s.Name) {
				return nil // legacy global mirror
			}
			path = filepath.Join(path, "SKILL.md")
		} else {
			display = s.Scope + " memory"
		}
		v := CatalogSource{Entry: Entry{Source: s, ID: s.ID(), DisplayName: display}}
		var meta fileMetadata
		var err error
		if !review {
			meta, v.Available, err = metadata(path, kind == "skill")
			if err != nil || !v.Available {
				return err
			}
		} else {
			if _, err := os.Lstat(path); kind == "memory" && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			file, openErr := openPreview(path)
			if openErr != nil {
				v.Available, _ = regularSourceFile(path)
				v.PreviewBlocked = v.Available
				if v.Available {
					v.Problem = "File preview blocked"
				} else {
					v.Problem = "Source unavailable"
				}
			} else {
				if kind == "skill" && (name == "new-task" || name == "find-project") {
					// Compare only up to the embedded length plus one byte. Never
					// include the text of a custom workflow in project discovery.
					if bundled, ok := bundledSkill(name); ok {
						local, readErr := io.ReadAll(io.NewSectionReader(file, 0, int64(len(bundled))+1))
						v.Customized = readErr != nil || !bytes.Equal(local, bundled)
					}
				}
				meta, v.Available, err = readMetadata(file, kind == "skill")
				file.Close()
				if err != nil {
					v.Available = false
					v.Problem = "Cannot read metadata"
				}
			}
		}
		if meta.Name != "" && kind == "skill" {
			v.DisplayName = meta.Name
		}
		v.Description = meta.Description
		if review {
			v.DisplayName = shortMetadata(v.DisplayName, 160)
			v.Description = shortMetadata(v.Description, 512)
		}
		out = append(out, v)
		return nil
	}
	if err := add("memory", "memory.md"); err != nil {
		return nil, err
	}
	dirs, err := os.ReadDir(filepath.Join(root, "skills"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, dir := range dirs {
		if !dir.IsDir() && dir.Type()&os.ModeSymlink == 0 {
			continue
		}
		if err := add("skill", dir.Name()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func bundledSkill(name string) ([]byte, bool) {
	data, err := defaultSkills.ReadFile("defaults/" + name + "/SKILL.md")
	return data, err == nil
}

func shortMetadata(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return value
}

func fingerprint(v any) string {
	h := sha256.New()
	// Inputs are closed structs, slices and maps of JSON primitives.
	if err := json.NewEncoder(h).Encode(v); err != nil {
		panic(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

var ErrStale = errors.New("context changed, refresh before continuing")
var ErrBlocked = errors.New("skill file preview is blocked")
var ErrPolicy = errors.New("invalid context policy")

// Every page is bound to the same set of entries and filter arguments.
func pageOffset(cursor, revision string, total int) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	prefix, offset, ok := strings.Cut(cursor, ":")
	if !ok || prefix != revision {
		return 0, ErrStale
	}
	n, err := strconv.Atoi(offset)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: invalid cursor", ErrSelection)
	}
	if n >= total {
		// A file may have shrunk between pages. Never return an empty
		// successful page under the previous content revision.
		return 0, ErrStale
	}
	return n, nil
}

type SourceFilter struct {
	Scope   string `json:"scope"`
	OwnerID int64  `json:"owner_id"`
	Kind    string `json:"kind"`
}
type InventoryItem struct {
	CatalogSource
	OwnerName          string  `json:"owner_name"`
	BundledRevision    string  `json:"bundled_revision,omitempty"`
	Inclusion          string  `json:"inclusion"`
	MissingIn          []Scope `json:"missing_in,omitempty"`
	EligibleProjects   int     `json:"eligible_project_count"`
	OverriddenProjects int     `json:"overridden_project_count"`
	PolicyRevision     string  `json:"policy_revision"`
}
type PolicyIssue struct {
	Scope
	Problem string `json:"problem"`
}

type Inventory struct {
	Problems   []PolicyIssue   `json:"policy_problems,omitempty"`
	Items      []InventoryItem `json:"items"`
	Revision   string          `json:"revision"`
	Total      int             `json:"total"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

const skillPageBytes = 64 << 10

type SkillPage struct {
	Variant         string `json:"variant"`
	SourceID        string `json:"source_id"`
	ContentRevision string `json:"content_revision"`
	Text            string `json:"text"`
	Truncated       bool   `json:"truncated"`
	NextCursor      string `json:"next_cursor,omitempty"`
}

// Read only SKILL.md from a server-discovered source. A directory can be a
// linked skill, but a file link may not escape that directory.
func (f *Folders) openSkill(s Source) (*os.File, error) {
	return openPreview(filepath.Join(f.scopeDir(s.Scope, s.Owner), s.relative(), "SKILL.md"))
}

// Bound the amount read to the size when opened, even if a writer appends
// continuously. Check cancellation while hashing long files.
type skillReader struct {
	ctx context.Context
	io.Reader
}

func (r skillReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}

func contentRevision(ctx context.Context, file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(h, skillReader{ctx, io.LimitReader(file, info.Size()+1)})
	if err != nil {
		return "", err
	}
	if n != info.Size() {
		return "", ErrStale
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Hash the very bytes being returned, so a concurrent edit cannot slip
// between revision validation and a second read of the requested page.
func skillText(ctx context.Context, reader io.Reader, size int64, id, variant, revision, cursor string) (SkillPage, error) {
	var page SkillPage
	key := fingerprint([]string{id, variant, revision})
	start, err := pageOffset(cursor, key, int(size))
	if err != nil {
		return page, err
	}
	h := sha256.New()
	data := io.TeeReader(skillReader{ctx, io.LimitReader(reader, size+1)}, h)
	if _, err := io.CopyN(io.Discard, data, int64(start)); err != nil {
		return page, ErrStale
	}
	b, err := io.ReadAll(io.LimitReader(data, skillPageBytes+1))
	if err != nil {
		return page, err
	}
	rest, err := io.Copy(io.Discard, data)
	if err != nil {
		return page, err
	}
	if int64(start+len(b))+rest != size || hex.EncodeToString(h.Sum(nil)) != revision {
		return page, ErrStale
	}
	page.SourceID = id
	page.Variant = variant
	page.ContentRevision = revision
	if len(b) > skillPageBytes {
		n := skillPageBytes
		for n > 0 && !utf8.RuneStart(b[n]) {
			n--
		}
		if n == 0 {
			return SkillPage{}, fmt.Errorf("%w: invalid skill encoding", ErrSelection)
		}
		b = b[:n]
		page.Truncated = true
		page.NextCursor = key + ":" + strconv.Itoa(start+n)
	}
	if !utf8.Valid(b) {
		return SkillPage{}, fmt.Errorf("%w: invalid UTF-8 skill content or offset", ErrSelection)
	}
	page.Text = string(b)
	return page, nil
}

func (f *Folders) SkillSource(ctx context.Context, tx *sql.Tx, id, revision, cursor, variant string) (SkillPage, error) {
	var page SkillPage
	if revision == "" || id == "" {
		return page, fmt.Errorf("%w: source_id and content_revision are required", ErrSelection)
	}
	if variant == "" {
		variant = "current"
	}
	if variant != "current" && variant != "bundled" {
		return page, fmt.Errorf("%w: choose current or bundled", ErrSelection)
	}
	// Resolve the scope from validated database owners, never from a path
	// supplied by a caller. The full catalog ID must match, generation included.
	scope, err := sourceScope(id)
	if err != nil {
		return page, err
	}
	owner, err := lookupOwner(ctx, tx, scope)
	if err != nil {
		return page, err
	}
	entries, err := f.scanSources(owner.Source, true)
	if err != nil {
		return page, err
	}
	for _, v := range entries {
		if v.ID != id || v.Kind != "skill" {
			continue
		}
		if variant == "bundled" {
			if v.Scope != "global" {
				return page, os.ErrNotExist
			}
			b, ok := bundledSkill(v.Name)
			if !ok {
				return page, os.ErrNotExist
			}
			return skillText(ctx, bytes.NewReader(b), int64(len(b)), id, variant, revision, cursor)
		}
		if !v.Available {
			return page, os.ErrNotExist
		}
		if v.PreviewBlocked {
			return page, ErrBlocked
		}
		file, err := f.openSkill(v.Source)
		if err != nil {
			return page, os.ErrNotExist
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return page, err
		}
		return skillText(ctx, file, info.Size(), id, variant, revision, cursor)
	}
	return page, os.ErrNotExist
}

// Inventory reads each authored source once per review, retaining overridden
// versions and scopes without projects. A cursor cannot silently skip a change.
func (f *Folders) Inventory(ctx context.Context, tx *sql.Tx, filter SourceFilter, cursor string, limit int) (Inventory, error) {
	var out Inventory
	if filter.Scope == "" {
		filter.Scope = "all"
	}
	if !slices.Contains([]string{"all", "global", "workspace", "project"}, filter.Scope) ||
		filter.OwnerID < 0 || (filter.OwnerID != 0 && (filter.Scope == "all" || filter.Scope == "global")) ||
		!slices.Contains([]string{"", "skill", "memory"}, filter.Kind) || limit < 1 || limit > 100 {
		return out, fmt.Errorf("%w: invalid source filter or limit (1–100)", ErrSelection)
	}
	l := f.library(ctx, tx)
	l.inventory = true
	keys, err := l.keys()
	if err != nil {
		return out, err
	}
	items := map[string]*InventoryItem{}
	revisions := map[string][]string{}
	order := []string{}
	var missing []MissingRule
	for _, key := range keys {
		p, err := l.policy(key)
		if err != nil {
			return out, err
		}
		if problem := l.nodes[key].Problem; problem != "" {
			out.Problems = append(out.Problems, PolicyIssue{key, problem})
		}
		ancestry, err := l.scopes(key)
		if err != nil {
			return out, err
		}
		unknown := slices.ContainsFunc(ancestry, func(node *policyNode) bool { return node.Problem != "" })
		for _, e := range p.Entries {
			if e.Source.scope() == key {
				if unknown {
					e.Inclusion = "unknown"
				}
				item := &InventoryItem{CatalogSource: e.CatalogSource, OwnerName: p.Name, Inclusion: e.Inclusion}
				items[e.ID] = item
				order = append(order, e.ID)
			}
			revisions[e.ID] = append(revisions[e.ID], p.Revision)
			if key.Scope == "project" && e.Available {
				if e.Default {
					items[e.ID].EligibleProjects++
				} else {
					items[e.ID].OverriddenProjects++
				}
			}
		}
		for _, m := range p.Missing {
			if m.Scope == key {
				missing = append(missing, m)
			}
		}
	}
	// A referenced item can be missing from disk or no longer reachable after
	// a project move. Report it once, alongside the scope(s) needing repair.
	for _, m := range missing {
		v := items[m.SourceID]
		if v == nil {
			s, err := parseSource(m.SourceID)
			if err != nil {
				return out, err
			}
			v = &InventoryItem{CatalogSource: CatalogSource{Entry: Entry{ID: m.SourceID, Source: s, DisplayName: s.Name}, Problem: "Required source unavailable"}, Inclusion: Always}
			items[m.SourceID] = v
			order = append(order, m.SourceID)
		}
		v.MissingIn = append(v.MissingIn, m.Scope)
	}
	all := []InventoryItem{}
	for _, id := range order {
		v := items[id]
		if filter.Scope != "all" && filter.Scope != v.Scope || filter.OwnerID != 0 && filter.OwnerID != v.Owner || filter.Kind != "" && filter.Kind != v.Kind {
			continue
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if v.Kind == "skill" && v.Scope == "global" {
			if data, ok := bundledSkill(v.Name); ok {
				v.BundledRevision = fmt.Sprintf("%x", sha256.Sum256(data))
			}
		}
		if v.Available && !v.PreviewBlocked {
			var file *os.File
			if v.Kind == "skill" {
				file, err = f.openSkill(v.Source)
			} else {
				// Return only the revision and heading for memory files.
				file, err = openPreview(filepath.Join(f.scopeDir(v.Scope, v.Owner), v.relative()))
			}
			if err != nil {
				return out, ErrStale
			}
			v.ContentRevision, err = contentRevision(ctx, file)
			file.Close()
			if err != nil {
				return out, err
			}
		}
		v.PolicyRevision = fingerprint([]any{revisions[id], v.MissingIn, v.Inclusion})
		all = append(all, *v)
	}
	out.Total = len(all)
	out.Revision = fingerprint([]any{filter, all, out.Problems})
	start, err := pageOffset(cursor, out.Revision, out.Total)
	if err != nil {
		return Inventory{}, err
	}
	end := min(start+limit, out.Total)
	out.Items = all[start:end]
	if end < out.Total {
		out.NextCursor = out.Revision + ":" + strconv.Itoa(end)
	}
	return out, nil
}

// SourceCoverage lets a reviewer follow an inventory ID into all relevant
// projects without reading the full policy for every project.
type SourceCoverage struct {
	ProjectID    int64   `json:"project_id"`
	Name         string  `json:"name"`
	Mode         string  `json:"mode"`
	Inclusion    string  `json:"inclusion"`
	RequiredBy   []Scope `json:"required_by,omitempty"`
	OverriddenBy string  `json:"overridden_by,omitempty"`
	Available    bool    `json:"available"`
	Revision     string  `json:"revision"`
}

func (f *Folders) PolicyForSource(ctx context.Context, tx *sql.Tx, key Scope, id string) (Policy, error) {
	l := f.library(ctx, tx)
	p, err := l.policy(key)
	if err != nil || id == "" {
		return p, err
	}
	p.Entries = slices.DeleteFunc(p.Entries, func(e RuleEntry) bool { return e.ID != id })
	p.Missing = slices.DeleteFunc(p.Missing, func(m MissingRule) bool { return m.SourceID != id })
	if len(p.Entries) == 0 && len(p.Missing) == 0 {
		return Policy{}, os.ErrNotExist
	}
	keys, err := l.projects(key)
	if err != nil {
		return Policy{}, err
	}
	for _, project := range keys {
		child, err := l.policy(project)
		if err != nil {
			return Policy{}, err
		}
		for _, e := range child.Entries {
			if e.ID == id {
				p.Coverage = append(p.Coverage, SourceCoverage{project.OwnerID, child.Name, child.Mode, e.Inclusion, e.RequiredBy, e.OverriddenBy, e.Available, child.Revision})
			}
		}
	}
	return p, nil
}
