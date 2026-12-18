package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/subcommands"
)

func TestGitVersionWarning(t *testing.T) {
	for _, tc := range []struct {
		output, want string
	}{
		{"git version 2.34.1\n", "git 2.34.1 is older than the required 2.36"},
		{"git version 2.9.5", "git 2.9.5 is older"},
		{"git version 1.99.0", "git 1.99.0 is older"},
		{"git version 2.35.9 (Apple Git-139)", "git 2.35.9 is older"},
		{"git version 2.36", ""},
		{"git version 2.36.0\n", ""},
		{"git version 2.36.1.windows.1", ""},
		{"git version 2.39.3 (Apple Git-146)", ""},
		{"git version 2.100.0", ""},
		{"git version 3.0.0", ""},
		{"git version 2.34.bad", "Could not parse"},
		{"git version 2.x", "Could not parse"},
		{"gh version 2.34.1", "Could not parse"},
		{"", "Could not parse"},
	} {
		t.Run(tc.output, func(t *testing.T) {
			got := gitVersionWarning(tc.output)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("warning = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOldGitStartupWarning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	git := filepath.Join(home, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\n[ \"$*\" = --version ] || exit 1\necho 'git version 2.34.1'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Stop at database setup, after the nonfatal version check.
	c := serveCmd{addr: "127.0.0.1:7333", db: filepath.Join(git, "db"), noIntegrationSync: true}
	if status := c.Execute(t.Context(), nil); status != subcommands.ExitFailure {
		t.Fatalf("exit %v", status)
	}
	data, err := os.ReadFile(filepath.Join(home, ".kamacu", "kamacu.log"))
	if err != nil {
		t.Fatal(err)
	}
	logs := string(data)
	const warning = `level=WARN msg="git 2.34.1 is older than the required 2.36. Worktree scans will fail."`
	if strings.Count(logs, warning) != 1 || !strings.Contains(logs, "creating db directory") {
		t.Fatalf("expected one warning followed by database setup, got %s", logs)
	}
}
