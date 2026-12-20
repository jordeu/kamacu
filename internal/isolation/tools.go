package isolation

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Never expose the user's installation directories, node_modules tree,
// dynamic linker cache or profile. Copy only the selected runtime artifacts.
type toolset struct {
	root string
	libs map[string]bool
}

func installed(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s is unavailable on the server PATH", name)
	}
	return filepath.EvalSymlinks(path)
}

func (t *toolset) copy(src, dst string, mode fs.FileMode) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > 768<<20 {
		return errors.New("unsupported tool file")
	}
	_, err = copyFile(f, filepath.Join(t.root, dst), mode, st.Size())
	return err
}

// Inspect DT_NEEDED without executing a host shim or invoking ldd on it.
// Restrict library lookup to the known x86-64 system directories.
func (t *toolset) binary(src, dst string) error {
	bin, err := elf.Open(src)
	if err != nil {
		return fmt.Errorf("%s needs a Linux ELF executable, shell launchers are unsupported", dst)
	}
	defer bin.Close()
	if bin.Machine != elf.EM_X86_64 || bin.Class != elf.ELFCLASS64 {
		return fmt.Errorf("unsupported architecture for %s", dst)
	}
	needed, err := bin.ImportedLibraries()
	if err != nil {
		return err
	}
	if err = t.copy(src, dst, 0755); err != nil {
		return err
	}
	for _, name := range needed {
		if t.libs[name] {
			continue
		}
		if !validPath(name) || filepath.Base(name) != name {
			return errors.New("invalid library name")
		}
		t.libs[name] = true
		found := false
		for _, dir := range []string{"/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu", "/lib64", "/usr/lib64"} {
			path := filepath.Join(dir, name)
			if _, err := os.Stat(path); err != nil {
				continue
			}
			if err = t.binary(path, "lib/"+name); err != nil {
				return err
			}
			found = true
			break
		}
		if !found {
			return fmt.Errorf("missing runtime library %s", name)
		}
	}
	return nil
}

func (t *toolset) codex(path string) error {
	// Native npm distributions carry their own bwrap and ripgrep beside
	// the executable. Do not copy the host's /usr/bin/bwrap or ~/.codex.
	if filepath.Base(path) == "codex.js" {
		path = filepath.Join(filepath.Dir(filepath.Dir(path)), "node_modules/@openai/codex-linux-x64/vendor/x86_64-unknown-linux-musl/bin/codex")
	}
	if err := t.binary(path, "bin/codex"); err != nil {
		return err
	}
	root := filepath.Dir(filepath.Dir(path))
	for _, f := range []string{"codex-resources/bwrap", "codex-path/rg", "bin/codex-code-mode-host", "codex-package.json"} {
		src := filepath.Join(root, f)
		if _, err := os.Stat(src); err == nil {
			mode := fs.FileMode(0755)
			if strings.HasSuffix(f, "json") {
				mode = 0644
			}
			if err := t.copy(src, f, mode); err != nil {
				return err
			}
		} else if f == "codex-resources/bwrap" {
			return errors.New("Codex needs its packaged Linux sandbox helper in this VM")
		}
	}
	return os.Symlink("../codex-resources/bwrap", filepath.Join(t.root, "bin/bwrap"))
}

var releaseName = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")

func (t *toolset) pi(ctx context.Context, path string) error {
	// Pi's managed installer puts the private profile directly above its
	// bin directory. Never use that parent as a package root.
	base := filepath.Join(filepath.Dir(filepath.Dir(path)), "install")
	v, err := os.ReadFile(filepath.Join(base, "current-version"))
	if err != nil || !releaseName.MatchString(strings.TrimSpace(string(v))) {
		return errors.New("this pilot needs a managed Linux Pi installation")
	}
	modules := filepath.Join(base, "releases", strings.TrimSpace(string(v)), "node_modules")
	if real, err := filepath.EvalSymlinks(modules); err != nil || real != modules {
		return errors.New("invalid managed Pi release")
	}
	entry, err := filepath.EvalSymlinks(filepath.Join(modules, ".bin/pi"))
	if err != nil || !strings.HasPrefix(entry, modules+"/") {
		return errors.New("Pi release is missing its entry point")
	}
	if err = t.copyRuntime(ctx, modules, "pi/node_modules", nil); err != nil {
		return err
	}
	return os.Symlink("../pi/node_modules/"+strings.TrimPrefix(entry, modules+"/"), filepath.Join(t.root, "bin/pi"))
}

func stageTools(ctx context.Context, dir, engine, helper string, access Access) error {
	t := toolset{root: dir, libs: map[string]bool{}}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0755); err != nil {
		return err
	}
	for _, pair := range [][2]string{{"/usr/bin/bash", "bin/bash"}, {"/usr/bin/git", "bin/git"}, {helper, "bin/kamacu-guest"}} {
		if err := t.binary(pair[0], pair[1]); err != nil {
			return err
		}
	}
	for _, name := range []string{"gh", "aws"} {
		if err := os.Symlink("kamacu-guest", filepath.Join(dir, "bin", name)); err != nil {
			return err
		}
	}
	if path, err := installed("rg"); err == nil {
		if err := t.binary(path, "bin/rg"); err != nil {
			return err
		}
	}
	if err := t.developerTools(ctx, access, engine); err != nil {
		return err
	}
	// No external agent is required to run an offline Bash-only task.
	if engine != "" {
		path, err := installed(engine)
		if err != nil {
			return err
		}
		switch engine {
		case "codex":
			err = t.codex(path)
		case "opencode":
			// The npm command is a JavaScript launcher. Copy only its
			// Linux native dependency when using that distribution.
			if strings.HasSuffix(path, "/opencode-ai/bin/opencode") {
				base := filepath.Dir(filepath.Dir(path))
				for _, folder := range []string{filepath.Join(base, "node_modules"), filepath.Dir(base)} {
					bin := filepath.Join(folder, "opencode-linux-x64/bin/opencode")
					if real, e := filepath.EvalSymlinks(bin); e == nil && real == bin {
						path = real
						break
					}
				}
			}
			err = t.binary(path, "bin/opencode")
		case "claude":
			err = t.binary(path, "bin/claude")
		case "pi":
			err = t.pi(ctx, path)
		default:
			return errors.New("custom agents are unavailable with SmolVM")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// The default bare machine exec user is root, even for exec -u. No
// repository code runs until the guest has switched to the task UID.
const bootstrap = `set -eu
mkdir -p /lib64 /usr/lib /usr/share
test -e /lib64/ld-linux-x86-64.so.2 || ln -s /opt/tools/lib/ld-linux-x86-64.so.2 /lib64/ld-linux-x86-64.so.2
test -e /usr/lib/x86_64-linux-gnu || ln -s /opt/tools/lib /usr/lib/x86_64-linux-gnu
test -e /bin/bash || ln -s /opt/tools/bin/bash /bin/bash
if ! id -u worker >/dev/null 2>&1; then adduser -D -u 1002 worker; fi
test "$(id -u worker)" = 1002
test -d /workspace
chown worker /workspace
`

const userCommand = `exec /usr/bin/env -i HOME=/home/worker USER=worker LOGNAME=worker TERM=xterm-256color COLORTERM=truecolor SHELL=/bin/bash LANG=C.UTF-8 PATH=/opt/tools/bin:/usr/bin:/bin /opt/tools/bin/kamacu-guest __vm_guest "$@"`

func asWorker(args ...string) []string {
	// Pass every varying value as a separate positional parameter. su passes
	// the first extra parameter to sh as $0.
	return append([]string{"/bin/su", "-s", "/bin/sh", "-c", userCommand, "worker", "kamacu-guest"}, args...)
}
