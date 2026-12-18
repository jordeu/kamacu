package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/subcommands"
)

func TestServeSupervisor(t *testing.T) {
	for _, tc := range []struct {
		name, replacement, want string
	}{
		{"ready", `echo '"1.10.0"' >&3`, "old\nnew\n"},
		{"crash on startup", "exit 1", "old\nnew\nold\n"},
		{"wrong version", `echo '"1.9.9"' >&3`, "old\nnew\nold\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			path := filepath.Join(dir, "kamacu")
			// Exercise the real child process, control socket and atomic swap.
			// A restored server exits normally instead of requesting a second update.
			const common = `#!/bin/sh
set -eu
[ "$1" = __serve ]
[ "$2" = --db ]
[ "$3" = 'my db' ]
[ "$4" = --no-integration-sync ]
`
			old := common + `echo old >> starts
echo '"1.9.9"' >&3
[ -e next ] || exit 0
mkdir staging
ln "$0" staging/previous
mv next "$0"
echo '{"Version":"1.10.0","Backup":"staging/previous"}' >&3
`
			next := common + "echo new >> starts\n" + tc.replacement + "\n"
			if err := os.WriteFile(path, []byte(old), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("next", []byte(next), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if status := serveChildren(ctx, path, "127.0.0.1:0", []string{"--db", "my db", "--no-integration-sync"}); status != subcommands.ExitSuccess || ctx.Err() != nil {
				t.Fatalf("exit %d, context %v", status, ctx.Err())
			}
			if starts, err := os.ReadFile("starts"); err != nil || string(starts) != tc.want {
				t.Fatalf("starts %q, want %q (%v)", starts, tc.want, err)
			}
			if _, err := os.Stat("staging"); !os.IsNotExist(err) {
				t.Fatalf("staging folder left after restart: %v", err)
			}
		})
	}
}

func TestServeSupervisorDoesNotRestartOnCrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kamacu")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '\"1.9.9\"' >&3\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if status := serveChildren(ctx, path, "127.0.0.1:0", nil); status != subcommands.ExitFailure {
		t.Fatalf("exit %d", status)
	}
}
