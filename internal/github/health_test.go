package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if CheckCLI(context.Background()).Available {
		t.Fatal("missing gh reported available")
	}
	const script = `#!/bin/sh
case "$*" in
 "--version") echo "gh version 2.45.0 (build)" ;;
 "api --help") echo "$HELP" ;;
 "pr list --json") echo "$FIELDS" >&2; exit 1 ;;
 "api --hostname github.com user") echo "private details" >&2; exit "$AUTH" ;;
 *) exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Run("expired check", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
		defer cancel()
		got := CheckCLI(ctx)
		if !strings.Contains(got.Warning, "timed out") || strings.Contains(got.Warning, "Could not") {
			t.Fatalf("unexpected timeout warning: %+v", got)
		}
	})
	fields := strings.ReplaceAll(prListFields, ",", "\n")
	for _, tc := range []struct{ name, help, fields, auth, want string }{
		{"healthy", "--slurp", fields, "0", ""},
		{"old api", "--paginate", fields, "0", "Upgrade GitHub CLI"},
		{"old fields", "--slurp", "number title", "0", "Upgrade GitHub CLI"},
		{"old and signed out", "--paginate", "number title", "1", "gh auth login"},
		{"signed out", "--slurp", fields, "1", "gh auth login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HELP", tc.help)
			t.Setenv("FIELDS", tc.fields)
			t.Setenv("AUTH", tc.auth)
			got := CheckCLI(context.Background())
			if !got.Available || got.Version != "2.45.0" || strings.Contains(got.Warning, "private") {
				t.Fatalf("unexpected status %+v", got)
			}
			if tc.help == "--paginate" && !strings.Contains(got.Warning, "--slurp") {
				t.Fatalf("missing upgrade warning: %+v", got)
			}
			if !strings.Contains(got.Warning, tc.want) || (tc.want == "" && got.Warning != "") {
				t.Fatalf("unexpected status %+v", got)
			}
		})
	}
}

func TestPRStatusUnsupportedCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho 'unknown flag: --input private' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	_, err := queryStatus(context.Background(), nil)
	if err == nil || err.Error() != UpgradeAdvice {
		t.Fatalf("expected safe upgrade advice, got %v", err)
	}
}
