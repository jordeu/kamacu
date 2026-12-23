package artifact

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPackSnapshot(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	if _, err := packSnapshot(canceled, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "<h1>Test</h1>", "assets/a b.txt": "hi"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := packSnapshot(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(s.File) != 2 || s.Comment != "" {
		t.Fatalf("snapshot: %v", err)
	}
	f, err := s.Open("assets/a b.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, err := io.ReadAll(f); err != nil || string(b) != "hi" {
		t.Fatalf("asset: %q, %v", b, err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "outside"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := packSnapshot(t.Context(), dir); err == nil {
		t.Fatal("followed a local symlink")
	}
}

func TestSnapshotValidation(t *testing.T) {
	dir := t.TempDir()
	if _, err := packSnapshot(t.Context(), dir); err == nil {
		t.Fatal("missing index accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "index.html"), MaxExtracted+1); err != nil {
		t.Fatal(err)
	}
	if _, err := packSnapshot(t.Context(), dir); err == nil {
		t.Fatal("oversize file accepted")
	}
}
