package projectcontext

import (
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

//go:embed defaults/*/SKILL.md
var defaultSkills embed.FS

// seedDefaultSkills runs before project backfill, including on an empty database.
// Existing files and custom library links belong to the user.
func (f *Folders) seedDefaultSkills() error {
	// Custom database instances have distinct archive locks but share this library.
	unlock, err := lockDirectory(f.sharedSkills)
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := defaultSkills.ReadDir("defaults")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		dir := filepath.Join(f.sharedSkills, entry.Name())
		if err := unlinkDirectorSkill(dir, entry.Name()); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		dest := filepath.Join(dir, "SKILL.md")
		if info, err := os.Lstat(dest); err == nil {
			if entry.Name() == "new-task" && info.Mode().IsRegular() {
				if err := upgradeNewTask(dest, info.Mode().Perm()); err != nil {
					return err
				}
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		content, err := defaultSkills.ReadFile("defaults/" + entry.Name() + "/SKILL.md")
		if err != nil {
			return err
		}
		if err := installDefault(dest, content); err != nil {
			return err
		}
	}
	return nil
}

// Earlier installations linked the two bundled names to the director checkout.
// Match the previous layout without following the link: the checkout may have
// moved or disappeared. Other symlinks are intentional user overrides.
func unlinkDirectorSkill(dir, name string) error {
	target, err := os.Readlink(dir)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.EINVAL) {
		return nil
	}
	if err != nil {
		return err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dir), target)
	}
	suffix := string(filepath.Separator) + filepath.Join("kamacu-director", ".claude", "skills", name)
	if !strings.HasSuffix(filepath.Clean(target), suffix) {
		return nil
	}
	return unix.Unlink(dir)
}

// Publish a complete file without overwriting an edit or a concurrent boot
// using the same library with another database.
func installDefault(dest string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".kamacu-skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(content)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), dest); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func upgradeNewTask(dest string, mode os.FileMode) error {
	old, err := os.ReadFile(dest)
	if err != nil {
		return err
	}
	// Only replace unmodified bundled revisions.
	switch fmt.Sprintf("%x", sha256.Sum256(old)) {
	case "e2e6ea2f6ceeab66cbd79e7c040cfabdf0ad66c4ce0a50367dc08c2d2dffb7d4", // v1
		"0ba4785d74f1536b60b76706ac672b018b76550312df2626b2df3becbec632bb", // v2
		"1a8b2e91c1e44f7ed0a43332f98d383a5ce9ef957db4ef95bb96ad972a8d685f", // v3
		"810714d9461e15c2263907583b8f1013db589485f98ea1f0d066609fa91cad4b", // v4
		"46788c8451bc9c839c96edf33ccee57ff9da0c9476cc504f7747693b95e4a050", // v5
		"7fa919013a07a7a71d02b52f56a107629de539541360f14403cebd519e8091ec": // v6
	default:
		return nil
	}
	next, err := defaultSkills.ReadFile("defaults/new-task/SKILL.md")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".kamacu-upgrade-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(next)
	if err := errors.Join(err, tmp.Chmod(mode), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}
