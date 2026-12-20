package isolation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Only walk specific installation subtrees of a known layout. In particular
// never walk the parent of the Go/Node binaries, a workspace, site-packages,
// the npm cache or the directory containing the user's Pi profile.
func (t *toolset) copyRuntime(ctx context.Context, src, dst string, skip func(string) bool) error {
	if real, err := filepath.EvalSymlinks(src); err != nil || src != real {
		return errors.New("expected a canonical runtime installation directory")
	}
	var size int64
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == src {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") || name == "__pycache__" || skip != nil && skip(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || !validPath(rel) {
			return errors.New("unexpected file path in runtime package")
		}
		// Runtime modules can live inside lib/credentials. Exclude private
		// files themselves as well as all hidden settings directories above.
		if sensitive(name) || name == "npmrc" || name == "pip.conf" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if size > 512<<20 || !info.Mode().IsRegular() {
			return errors.New("unsupported runtime package contents")
		}
		dest := filepath.Join(dst, rel)
		if strings.HasPrefix(dst, "lib/python") && strings.HasSuffix(name, ".so") {
			return t.binary(path, dest)
		}
		mode := fs.FileMode(0644)
		if info.Mode()&0111 != 0 {
			mode = 0755
		}
		return t.copy(path, dest, mode)
	})
}

func (t *toolset) developerTools(ctx context.Context, a Access, engine string) error {
	if a.Go {
		if err := t.goTools(ctx); err != nil {
			return err
		}
	}
	if a.Node || engine == "pi" {
		node, err := installed("node")
		if err != nil {
			return err
		}
		if err = t.binary(node, "bin/node"); err != nil {
			return err
		}
	}
	if a.Node {
		npm, err := installed("npm")
		if err != nil || !strings.HasSuffix(npm, "/npm/bin/npm-cli.js") {
			return errors.New("expected npm's Linux npm-cli.js distribution")
		}
		if err = t.copyRuntime(ctx, filepath.Dir(filepath.Dir(npm)), "npm", nil); err != nil {
			return err
		}
		for _, cmd := range []string{"npm", "npx"} {
			if err = os.Symlink("../npm/bin/"+cmd+"-cli.js", filepath.Join(t.root, "bin", cmd)); err != nil {
				return err
			}
		}
	}
	if a.Python {
		if err := t.pythonTools(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (t *toolset) goTools(ctx context.Context) error {
	goPath, err := installed("go")
	if err != nil || !strings.HasSuffix(goPath, "/bin/go") {
		return errors.New("expected an installed Linux Go distribution")
	}
	root := filepath.Dir(filepath.Dir(goPath))
	if err = t.copy(filepath.Join(root, "VERSION"), "go/VERSION", 0644); err != nil {
		return err
	}
	for _, cmd := range []string{"go", "gofmt"} {
		if err = t.binary(filepath.Join(root, "bin", cmd), "go/bin/"+cmd); err != nil {
			return err
		}
		if err = os.Symlink("../go/bin/"+cmd, filepath.Join(t.root, "bin", cmd)); err != nil {
			return err
		}
	}
	for _, part := range []string{"src", "pkg/tool/linux_amd64", "pkg/include", "lib"} {
		err = t.copyRuntime(ctx, filepath.Join(root, part), "go/"+part, func(name string) bool { return name == "testdata" || strings.HasSuffix(name, "_test.go") })
		if err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(t.root, "go/go.env"), []byte("GOTOOLCHAIN=local\nGOSUMDB=sum.golang.org\n"), 0644)
}

var systemPython = regexp.MustCompile(`^/usr/bin/python3\.[0-9]{1,2}$`)

func (t *toolset) pythonTools(ctx context.Context) error {
	path, err := filepath.EvalSymlinks("/usr/bin/python3")
	if err != nil || !systemPython.MatchString(path) {
		return errors.New("expected a system Python 3 installation")
	}
	if err = t.binary(path, "bin/python3"); err != nil {
		return err
	}
	if err = os.Symlink("python3", filepath.Join(t.root, "bin/python")); err != nil {
		return err
	}
	lib := filepath.Join("lib", filepath.Base(path))
	err = t.copyRuntime(ctx, "/usr/"+lib, lib, func(name string) bool {
		return name == "site-packages" || name == "dist-packages" || name == "sitecustomize.py" || name == "usercustomize.py" || strings.HasSuffix(name, ".pth")
	})
	if err != nil {
		return err
	}
	if uv, err := installed("uv"); err == nil {
		if err = t.binary(uv, "bin/uv"); err != nil {
			return err
		}
	}
	// No host pip configuration or environment. The pip wheel itself
	// must be among the public artifacts pinned by the project owner.
	const pip = `#!/bin/sh
set -eu
for wheel in /opt/input/packages/wheels/pip-*.whl; do
  if test -f "$wheel"; then
    export PYTHONPATH="$wheel"
    exec /opt/tools/bin/python3 -m pip "$@"
  fi
done
echo 'Pin a pip wheel in the project package list first.' >&2
exit 1
`
	return os.WriteFile(filepath.Join(t.root, "bin/pip"), []byte(pip), 0755)
}
