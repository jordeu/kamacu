package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Difference struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Allowed bool   `json:"allowed"`
}

type Review struct {
	Path             string  `json:"path"`
	Before           *string `json:"before"`
	After            *string `json:"after"`
	BeforeExecutable bool    `json:"beforeExecutable"`
	AfterExecutable  bool    `json:"afterExecutable"`
	Approval         string  `json:"approval"`
}
type reviewed struct {
	Review
	until              time.Time
	original, proposed File
}

func (m *Manager) forReview(ctx context.Context, id int64, key string) (*machine, error) {
	if key == "" {
		return nil, errors.New("missing private VM identity")
	}
	if err := m.Verify(ctx, id, key); err != nil {
		return nil, err
	}
	val, _ := m.active.Load(id)
	return val.(*machine), nil
}

func (v *machine) manifest(ctx context.Context) (Manifest, map[string]File, error) {
	original, err := loadManifest(v.dir)
	if err != nil {
		return original, nil, err
	}
	out, err := v.guest(ctx, "changes")
	if err != nil {
		return original, nil, errors.New("cannot list VM changes. Check for symlinks, special files, or oversized files")
	}
	var files map[string]File
	if json.Unmarshal(out, &files) != nil || files == nil || len(files) > maxFiles {
		return original, nil, errors.New("invalid VM manifest")
	}
	for name, f := range files {
		if !validPath(name) || sensitive(name) || len(f.Digest) != 64 {
			return original, nil, errors.New("unsupported VM manifest entry")
		}
	}
	return original, files, nil
}

func (m *Manager) Changes(ctx context.Context, id int64, key string) ([]Difference, error) {
	v, err := m.forReview(ctx, id, key)
	if err != nil {
		return nil, err
	}
	base, files, err := v.manifest(ctx)
	if err != nil {
		return nil, err
	}
	changes := []Difference{}
	add := func(path, kind string) {
		perm := v.plan.Access.permission(path)
		if perm != "none" {
			changes = append(changes, Difference{path, kind, perm == "edit"})
		}
	}
	for path, prior := range base.Files {
		if f, ok := files[path]; !ok {
			add(path, "deleted")
		} else if f != prior {
			add(path, "modified")
		}
	}
	for path := range files {
		if _, ok := base.Files[path]; !ok {
			add(path, "added")
		}
	}
	slices.SortFunc(changes, func(a, b Difference) int { return strings.Compare(a.Path, b.Path) })
	return changes, nil
}

var errConflict = errors.New("the worktree or VM changed. Review again without overwriting newer edits")
var errBinary = errors.New("only UTF-8 text files up to 1 MiB without unsafe control characters can be applied")

func textContent(data []byte) (*string, error) {
	if len(data) > maxReview || !utf8.Valid(data) || strings.IndexFunc(string(data), func(c rune) bool {
		return c != '\n' && c != '\r' && c != '\t' && unsafeCharacter(c)
	}) >= 0 {
		return nil, errBinary
	}
	str := string(data)
	return &str, nil
}

func validateBase(ctx context.Context, p Plan, m Manifest, path string) (*string, error) {
	if p.Access.permission(path) != "edit" {
		return nil, errors.New("this path is outside the editable selection")
	}
	head, err := checkout(ctx, p.Dir, p.Repo)
	if err != nil || head != m.Head {
		return nil, errConflict
	}
	root, err := os.Open(p.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openSource(root, path)
	if f != nil {
		defer f.Close()
	}
	before, present := m.Files[path]
	if !present {
		// Never disclose a host-only file, even if its name was guessed.
		if !os.IsNotExist(err) {
			return nil, errConflict
		}
		_, err = git(ctx, p.Dir, "check-ignore", "--no-index", "-q", "--", path)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, errors.New("cannot export an ignored or unknown host path")
		}
		return nil, nil
	}
	if err != nil {
		return nil, errConflict
	}
	actual, err := digest(f)
	if err != nil || before != actual {
		return nil, errConflict
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReview+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReview {
		return nil, errBinary
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != before.Digest {
		return nil, errConflict
	}
	return textContent(data)
}

func (m *Manager) Review(ctx context.Context, id int64, key, path string) (Review, error) {
	v, err := m.forReview(ctx, id, key)
	if err != nil {
		return Review{}, err
	}
	v.review = nil
	if v.plan.Access.permission(path) != "edit" {
		return Review{}, errors.New("file is read-only or excluded")
	}
	base, files, err := v.manifest(ctx)
	if err != nil {
		return Review{}, err
	}
	old, next := base.Files[path], files[path]
	if old == next {
		return Review{}, errors.New("no file change to apply")
	}
	before, err := validateBase(ctx, v.plan, base, path)
	if err != nil {
		return Review{}, err
	}
	var after *string
	if next.Digest != "" {
		buf, err := v.guest(ctx, "read", path)
		if err != nil {
			return Review{}, errBinary
		}
		var data []byte
		if json.Unmarshal(buf, &data) != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != next.Digest {
			return Review{}, errConflict
		}
		if after, err = textContent(data); err != nil {
			return Review{}, err
		}
	}
	r := Review{path, before, after, old.Executable, next.Executable, uuid.NewString()}
	v.review = &reviewed{r, time.Now().Add(5 * time.Minute), old, next}
	return r, nil
}

// Apply one immutable file at a time. Never trust a patch, source filename,
// approval flag, replacement bytes or file mode supplied by a caller.
func (m *Manager) Apply(ctx context.Context, id int64, key, path, approval string) error {
	v, err := m.forReview(ctx, id, key)
	if err != nil {
		return err
	}
	r := v.review
	v.review = nil
	if r == nil || r.Approval != approval || r.Path != path || time.Now().After(r.until) {
		return errors.New("review the exact file again before applying")
	}
	base, files, err := v.manifest(ctx)
	if err != nil {
		return err
	}
	if base.Files[path] != r.original || files[path] != r.proposed {
		return errConflict
	}
	if _, err := validateBase(ctx, v.plan, base, path); err != nil {
		return err
	}
	if err = m.Verify(ctx, id, key); err != nil {
		return err
	}
	if err = applyFile(v.plan.Dir, r); err != nil {
		return err
	}
	if r.After == nil {
		delete(base.Files, path)
	} else {
		base.Files[path] = r.proposed
	}
	if err = writeJSON(filepath.Join(v.dir, "baseline.json"), base); err != nil {
		return errors.New("file applied but the VM baseline could not be saved. Check the host file before continuing")
	}
	return nil
}
