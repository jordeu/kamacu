package isolation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A deny list is defense in depth. Tracked, ordinary source files may
// contain secrets too. Only stage a project the user has chosen to trust.
func sensitive(path string) bool {
	for _, part := range strings.Split(strings.ToLower(path), "/") {
		switch part {
		case ".git", ".hg", ".svn", ".kamacu", ".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", ".config", ".claude", ".codex", ".pi", ".opencode", ".agents", ".mcp.json", ".npmrc", ".yarnrc.yml", ".pypirc", ".netrc", ".pgpass", ".my.cnf", ".gitconfig", ".git-credentials", ".terraform", "credentials", "credentials.json", "secrets", "secrets.json", "auth.json", "id_rsa", "id_dsa", "id_ed25519", "id_ecdsa", "node_modules", "__pycache__", ".venv":
			return true
		}
		if strings.HasPrefix(part, ".env") || strings.HasPrefix(part, ".kamacu-export-") {
			return true
		}
		for _, ext := range []string{".isolation", ".pem", ".key", ".p12", ".pfx", ".tfstate", ".tfstate.backup", ".tfvars", ".tfvars.json", ".kubeconfig"} {
			if strings.HasSuffix(part, ext) {
				return true
			}
		}
	}
	return false
}

const (
	maxFiles  = 30000
	maxBytes  = 512 << 20
	maxFile   = 32 << 20
	maxReview = 1 << 20
)

type File struct {
	Digest     string `json:"digest"`
	Executable bool   `json:"executable,omitempty"`
}
type Manifest struct {
	Head   string          `json:"head"`
	Files  map[string]File `json:"files"`
	Hidden int             `json:"hidden"`
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errors.New("output exceeds the isolation limit")
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.untrackedCache=false"}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1"}
	cmd.Dir = dir
	out := limitedBuffer{limit: 16 << 20}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func checkout(ctx context.Context, dir, repo string) (string, error) {
	// Reject attachment to a different worktree or a directory whose
	// nearest repository (for example a Git-managed home) is an ancestor.
	for _, root := range []string{dir, repo} {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil || !filepath.IsAbs(root) || resolved != filepath.Clean(root) {
			return "", errors.New("isolation needs a canonical local Git checkout")
		}
		top, err := git(ctx, root, "rev-parse", "--show-toplevel")
		if err != nil || strings.TrimSuffix(top, "\n") != resolved {
			return "", errors.New("isolation needs a Git checkout at the selected directory")
		}
	}
	a, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", errors.New("cannot identify the task worktree")
	}
	b, err := git(ctx, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || a != b {
		return "", errors.New("the task checkout does not belong to this project")
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", errors.New("isolation needs an initial commit")
	}
	return strings.TrimSpace(head), nil
}

func stage(ctx context.Context, src, dst, repo string, access Access) (Manifest, error) {
	m := Manifest{Files: make(map[string]File)}
	head, err := checkout(ctx, src, repo)
	if err != nil {
		return m, err
	}
	m.Head = head
	listing, err := git(ctx, src, "ls-files", "--stage", "-z")
	if err != nil {
		return m, errors.New("cannot list tracked project files")
	}
	if err = os.MkdirAll(dst, 0755); err != nil {
		return m, err
	}
	root, err := os.Open(src)
	if err != nil {
		return m, err
	}
	defer root.Close()
	var total int64
	for entry := range strings.SplitSeq(listing, "\x00") {
		if entry == "" {
			continue
		}
		if err = ctx.Err(); err != nil {
			return m, err
		}
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasSuffix(meta, " 0") {
			return m, errors.New("resolve the Git index conflicts before starting a VM")
		}
		if access.permission(path) == "none" || !strings.HasPrefix(meta, "100") {
			m.Hidden++
			continue
		}
		f, err := openSource(root, path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return m, fmt.Errorf("cannot safely stage %q (ordinary files without links only)", path)
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return m, err
		}
		total += info.Size()
		if info.Size() > maxFile || total > maxBytes || len(m.Files) >= maxFiles {
			f.Close()
			return m, errors.New("snapshot too large (32 MiB/file, 512 MiB or 30,000 files). Exclude large folders in Isolation settings")
		}
		dest := filepath.Join(dst, path)
		mode := fs.FileMode(0644)
		if info.Mode()&0111 != 0 {
			mode = 0755
		}
		sum, err := copyFile(f, dest, mode, info.Size())
		f.Close()
		if err != nil {
			return m, fmt.Errorf("staging %q: %w", path, err)
		}
		m.Files[path] = File{sum, mode == 0755}
	}
	return m, nil
}

func copyFile(src io.Reader, dst string, mode fs.FileMode, size int64) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, size+1))
	if err == nil {
		err = f.Chmod(mode)
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if written != size {
		return "", errors.New("file changed while copying")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func loadManifest(dir string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, "baseline.json"))
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(data, &m)
	if err == nil && (m.Files == nil || m.Head == "") {
		err = errors.New("incomplete snapshot manifest")
	}
	return m, err
}
