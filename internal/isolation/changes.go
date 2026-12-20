package isolation

import (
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

// The guest reports hints only. Host review reads the bytes again, checks
// their digest and compares them with the original host snapshot.
func guestChanges() error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/opt/tools/bin/git", "-c", "core.fsmonitor=false", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	b := limitedBuffer{limit: 12 << 20}
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		return err
	}
	paths := map[string]bool{}
	for name := range strings.SplitSeq(b.String(), "\x00") {
		if validPath(name) && !sensitive(name) {
			paths[name] = true
		}
	}
	// Always include original names, even after git rm --cached.
	err := filepath.WalkDir("/opt/input/project", func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			paths[strings.TrimPrefix(path, "/opt/input/project/")] = true
		}
		return err
	})
	if err != nil {
		return err
	}
	if len(paths) > maxFiles {
		return errors.New("too many files")
	}
	root, err := os.Open(".")
	if err != nil {
		return err
	}
	defer root.Close()
	files := map[string]File{}
	for name := range paths {
		if !validPath(name) || sensitive(name) {
			continue
		}
		f, err := openSource(root, name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("unsupported file %q", name)
		}
		file, err := digest(f)
		f.Close()
		if err != nil {
			return err
		}
		files[name] = file
	}
	return json.NewEncoder(os.Stdout).Encode(files)
}

func digest(f *os.File) (File, error) {
	info, err := f.Stat()
	if err != nil {
		return File{}, err
	}
	sum := sha256.New()
	size, err := io.Copy(sum, io.LimitReader(f, maxFile+1))
	if size > maxFile || err != nil || size != info.Size() {
		return File{}, errors.New("file too large or changed")
	}
	return File{fmt.Sprintf("%x", sum.Sum(nil)), info.Mode()&0111 != 0}, nil
}
