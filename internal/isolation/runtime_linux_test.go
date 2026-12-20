package isolation

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"kamacu/internal/store"
)

var testBinary = flag.String("smolvm-test-binary", "", "opt in to disposable KVM tests with a Kamacu binary")

func fixture(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dir, "project")
	if err = os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"source.txt": "base\n", "readonly": "protected\n", ".env": "private-canary", "forbidden": "hidden"} {
		if err = os.WriteFile(filepath.Join(repo, f), []byte(v), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "--template="}, {"add", "-f", "."}, {"-c", "user.name=Task", "-c", "user.email=test@localhost", "commit", "-qm", "seed"}} {
		if _, err = git(t.Context(), repo, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	if _, err = db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'fixture',?)", repo); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO tasks(id,project_id,title,position,worktree_path) VALUES(1,1,'fixture',0,?)", repo); err != nil {
		t.Fatal(err)
	}
	return New(t.Context(), db, path), repo
}

func TestSmolVM(t *testing.T) {
	if *testBinary == "" {
		t.Skip("requires explicit Linux SmolVM opt-in")
	}
	m, repo := fixture(t)
	m.helper = *testBinary

	on := true
	ctx := t.Context()
	if err := Save(ctx, m.db, Change{Revision: 1, Scope: "project", ID: 1, Enabled: &on, Access: Access{Rules: []Rule{{"forbidden", "none"}, {"readonly", "read"}}}}); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(ctx, m.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("UNSAFE_TEST_CANARY", "host-value")
	t.Cleanup(func() {
		r, _ := m.record(context.Background(), 1)
		if r.ID != "" {
			if val, ok := m.active.Load(int64(1)); ok {
				v := val.(*machine)
				v.broker.close()
				if _, err := v.run(context.Background(), "stop"); err != nil {
					t.Error(err)
				}
			}
			os.Remove(filepath.Join("/tmp", fmt.Sprintf("kamacu-vm-%d-%s", os.Getuid(), r.ID)))
		}
	})
	a := openShell(t, m, p)
	b := openShell(t, m, p)

	send(t, a, "", "bash-")
	send(t, b, "", "bash-")
	send(t, a, `test ! -e .env && test ! -e forbidden && test -z "$UNSAFE_TEST_CANARY" && test -f source.txt && echo changed >source.txt && echo ready-$(id -u)`, "ready-1002")
	send(t, b, `echo visible-$(cat source.txt)-$(git rev-list --count HEAD)`, "visible-changed-1")
	data, err := os.ReadFile(filepath.Join(repo, "source.txt"))
	if err != nil || string(data) != "base\n" {
		t.Fatal("host worktree changed")
	}

	r, err := m.record(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	send(t, b, `echo extra > new.txt; echo test >readonly; echo changes-$(id -u)`, "changes-1002")
	files, err := m.Changes(ctx, 1, r.ID)
	if err != nil || len(files) != 3 {
		t.Fatalf("changes %v, %v", files, err)
	}
	if _, err = m.Review(ctx, 1, r.ID, "readonly"); err == nil {
		t.Fatal("read-only export allowed")
	}
	preview, err := m.Review(ctx, 1, r.ID, "source.txt")
	if err != nil || preview.After == nil || *preview.After != "changed\n" {
		t.Fatalf("review: %v %v", preview, err)
	}
	if err = os.WriteFile(filepath.Join(repo, "source.txt"), []byte("newer host edit"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = m.Apply(ctx, 1, r.ID, "source.txt", preview.Approval); err == nil {
		t.Fatal("overwrote a conflicting edit")
	}
	if err = os.WriteFile(filepath.Join(repo, "source.txt"), []byte("base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"source.txt", "new.txt"} {
		review, err := m.Review(ctx, 1, r.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		if err = m.Apply(ctx, 1, r.ID, name, review.Approval); err != nil {
			t.Fatal(err)
		}
		if err = m.Apply(ctx, 1, r.ID, name, review.Approval); err == nil {
			t.Fatal("approval replayed")
		}
	}
	send(t, a, `rm new.txt; echo removed-$(id -u)`, "removed-1002")
	deletion, err := m.Review(ctx, 1, r.ID, "new.txt")
	if err != nil || deletion.After != nil {
		t.Fatalf("deletion %v %v", deletion, err)
	}
	if err = m.Apply(ctx, 1, r.ID, "new.txt", deletion.Approval); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(repo, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("deletion not applied")
	}
	send(t, a, `echo draft >unsaved; echo saved-$(id -u)`, "saved-1002")
	if err = m.Stop(ctx, 1); err != nil {
		t.Fatal(err)
	}
	c := openShell(t, m, p)
	send(t, c, "", "bash-")
	send(t, c, `echo retained-$(cat unsaved)`, "retained-draft")
	if err = m.Discard(ctx, 1, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(m.root, r.ID)); !os.IsNotExist(err) {
		t.Fatal("disk not discarded")
	}
}

func openShell(t *testing.T, m *Manager, p Plan) *os.File {
	t.Helper()
	launch, err := m.Launch(t.Context(), p, false, false)
	if err != nil {
		t.Fatal(err)
	}
	term, err := pty.Start(launch.Cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); launch.Cmd.Process.Kill(); launch.Cmd.Wait() })
	return term
}

func send(t *testing.T, term *os.File, script string, want string) {
	t.Helper()
	if script != "" {
		if _, err := io.WriteString(term, script+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan string, 1)
	go func() {
		var buf strings.Builder
		block := make([]byte, 4096)
		for buf.Len() < 32768 {
			n, err := term.Read(block)
			buf.Write(block[:n])
			if err != nil || strings.Contains(buf.String(), want) {
				break
			}
		}
		done <- buf.String()
	}()
	select {
	case out := <-done:
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	case <-time.After(65 * time.Second):
		t.Fatalf("VM Bash timeout waiting for %s", want)
	}
}

func TestSmolVMDeveloperTools(t *testing.T) {
	if *testBinary == "" {
		t.Skip("requires explicit Linux SmolVM opt-in")
	}
	for _, name := range []string{"go", "node", "npm", "python3"} {
		if _, err := installed(name); err != nil {
			t.Skip(err)
		}
	}
	m, _ := fixture(t)
	_, reference := fixture(t)
	m.helper = *testBinary
	ctx := t.Context()
	if _, err := m.db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(2,'reference',?)", reference); err != nil {
		t.Fatal(err)
	}
	if err := Save(ctx, m.db, Change{Revision: 1, Scope: "project", ID: 2, Access: Access{Share: true, Rules: []Rule{{"forbidden", "none"}}}}); err != nil {
		t.Fatal(err)
	}
	on := true
	a := Access{Go: true, Node: true, Python: true, Reference: 2}
	if err := Save(ctx, m.db, Change{Revision: 2, Scope: "project", ID: 1, Enabled: &on, Access: a}); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(ctx, m.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if r, err := m.record(context.Background(), 1); err == nil && r.ID != "" {
			if err := m.Discard(context.Background(), 1, r.ID); err != nil {
				t.Error(err)
			}
		}
	})
	term := openShell(t, m, p)
	send(t, term, "", "bash-")
	send(t, term, `test -f /opt/input/reference/source.txt && test ! -f /opt/input/reference/forbidden && test ! -e /opt/input/reference/.env && ! touch /opt/input/reference/forbidden && echo reference-$(id -u) || exit 1`, "reference-1002")
	send(t, term, `node -e 'console.log("node-"+process.getuid())' || exit 2`, "node-1002")
	send(t, term, `mkdir sample && echo '{"name":"example","version":"1.0.0","main":"index.js"}' >sample/package.json && echo 'module.exports = 42' >sample/index.js && npm install --offline --ignore-scripts ./sample && node -e 'console.log("npm-"+require("example"))' || exit 3`, "npm-42")
	send(t, term, `python3 -c 'import json,ssl,os;print("python-"+str(os.getuid()))' || exit 4`, "python-1002")
	if _, err := installed("uv"); err == nil {
		send(t, term, `uv --version && echo uv-$(id -u) || exit 5`, "uv-1002")
	}
	send(t, term, `go mod init example.local/task && echo 'package task; import "testing"; func TestLocal(t *testing.T){}' >demo_test.go && go test . && echo go-$(id -u) || exit 6`, "go-1002")
}
