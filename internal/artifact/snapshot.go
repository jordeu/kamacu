package artifact

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"unicode/utf8"
)

// ZIP compression and per-entry headers can differ from the original tar.gz.
const maxSnapshot = 25_000_000

type snapshotBuffer struct{ bytes.Buffer }

func (b *snapshotBuffer) Write(p []byte) (int, error) {
	if len(p) > maxSnapshot-b.Len() {
		return 0, errors.New("shared snapshot exceeds 25 MB compressed")
	}
	return b.Buffer.Write(p)
}

// packSnapshot reads only regular files in a single published revision. Never send
// archive metadata, worktree paths, titles, or the long-lived link secret.
func packSnapshot(ctx context.Context, dir string) ([]byte, error) {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("artifact revision is unavailable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var out snapshotBuffer
	zw := zip.NewWriter(&out)
	var total int64
	var count int
	index := false
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		count++
		if count > MaxFiles || !validPath(name) || !utf8.ValidString(name) || !entry.Type().IsRegular() {
			return errors.New("artifact contains too many files or an unsafe path")
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxExtracted-total {
			return errors.New("artifact contains a non-file or exceeds 100 MB extracted")
		}
		dst, err := zw.Create(name)
		if err != nil {
			return err
		}
		n, err := io.Copy(dst, io.LimitReader(f, info.Size()+1))
		if err != nil {
			return err
		}
		if n != info.Size() {
			return errors.New("artifact file changed while preparing the snapshot")
		}
		total += n
		index = index || name == "index.html"
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !index {
		return nil, errors.New("artifact is missing index.html")
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
