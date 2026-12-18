package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Replacement is passed to the serve supervisor. Keep the old inode until
// the replacement has completed startup, including session recovery.
type Replacement struct {
	Version string
	Backup  string
}

func (r Replacement) Commit() error {
	if err := os.Remove(r.Backup); err != nil {
		return err
	}
	return os.Remove(filepath.Dir(r.Backup))
}

func (r Replacement) Rollback(executable string) error {
	if err := os.Rename(r.Backup, executable); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(r.Backup))
	return nil
}

func (s *Service) install(ctx context.Context, r *Release) error {
	if s.original == nil || !s.original.Mode().IsRegular() || s.restart == nil {
		return errors.New("Could not locate the running Kamacu binary.")
	}
	dir, err := os.MkdirTemp(filepath.Dir(s.path), ".kamacu-update-")
	if err != nil {
		return errors.New("Kamacu cannot write to its installation folder. Install it in a folder you own.")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()

	next := filepath.Join(dir, "kamacu")
	if err := s.download(ctx, r, next); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	probe := exec.CommandContext(checkCtx, next, "--version")
	probe.WaitDelay = time.Second
	out, err := probe.Output()
	if err != nil || strings.TrimSpace(string(out)) != r.Version {
		return fmt.Errorf("The downloaded binary did not identify itself as Kamacu %s.", r.Version)
	}

	s.progress("installing", r.Size)
	// Different databases can share one executable. Serialize swaps and
	// refuse to overwrite a manual installation made since this server booted.
	// Refuse a changed path before opening it (it could now be a FIFO).
	info, err := os.Lstat(s.path)
	if err != nil || !os.SameFile(info, s.original) {
		return errors.New("The Kamacu binary has changed since startup. The existing file was left alone.")
	}
	current, err := os.Open(s.path)
	if err != nil {
		return errors.New("Could not open the installed Kamacu binary.")
	}
	defer current.Close()
	if err := unix.Flock(int(current.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("Another process is updating Kamacu. Try again later.")
	}
	// Stage on the same filesystem and rename over the old file atomically.
	// The executable path stays usable by new terminal workers throughout.
	replacement := Replacement{Version: r.Version, Backup: filepath.Join(dir, "previous")}
	if err := os.Link(s.path, replacement.Backup); err != nil {
		return errors.New("Could not keep a backup of Kamacu. Nothing was replaced.")
	}
	backup, err := os.Lstat(replacement.Backup)
	if err != nil || !os.SameFile(backup, s.original) || ctx.Err() != nil {
		return errors.New("The installation changed or timed out. Nothing was replaced.")
	}
	if err := os.Rename(next, s.path); err != nil {
		return errors.New("Could not replace the Kamacu binary. The original is still installed.")
	}
	keep = true
	s.progress("restarting", r.Size)
	if err := s.restart(replacement); err != nil {
		if err := replacement.Rollback(s.path); err != nil {
			return fmt.Errorf("The restart failed. Could not restore the previous binary from %s.", replacement.Backup)
		}
		return errors.New("Could not restart Kamacu. The previous binary was restored.")
	}
	return nil
}

func (s *Service) download(ctx context.Context, r *Release, next string) error {
	name := archiveName(r.Version)
	base := downloads + r.Version + "/"
	manifest, err := s.read(ctx, base+"checksums.txt", 64<<10)
	if err != nil {
		return err
	}
	expected, err := checksum(manifest, name)
	if err != nil {
		return err
	}
	body, err := s.get(ctx, base+name)
	if err != nil {
		return err
	}
	defer body.Close()
	archive, err := os.CreateTemp(filepath.Dir(next), "archive-")
	if err != nil {
		return errors.New("Could not create a temporary file for the download.")
	}
	defer archive.Close()
	defer os.Remove(archive.Name())

	hash := sha256.New()
	reader := io.LimitReader(body, r.Size+1)
	writer := io.MultiWriter(archive, hash)
	buf := make([]byte, 64<<10)
	var received int64
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			if _, err := writer.Write(buf[:n]); err != nil {
				return errors.New("Could not save the download. Check the available disk space.")
			}
			received += int64(n)
			s.progress("downloading", received)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return errors.New("The download was interrupted. Try again.")
		}
	}
	s.progress("verifying", received)
	actual := hex.EncodeToString(hash.Sum(nil))
	if received != r.Size || actual != expected || (r.digest != "" && r.digest != "sha256:"+actual) {
		return errors.New("The download failed SHA-256 verification. Nothing was installed.")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return extract(archive, next, s.original.Mode().Perm())
}

// Extract only the expected regular file, never paths or links from the archive.
func extract(archive io.Reader, next string, mode os.FileMode) error {
	const maxUnpacked = 256 << 20
	invalid := errors.New("The release does not contain a valid Kamacu binary.")
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return invalid
	}
	defer gz.Close()
	unpacked := &io.LimitedReader{R: gz, N: maxUnpacked + 1}
	tr := tar.NewReader(unpacked)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF && found {
			// Read through the gzip trailer, even when tar ends earlier.
			if _, err := io.Copy(io.Discard, unpacked); err != nil || unpacked.N == 0 {
				return invalid
			}
			return nil
		}
		if err != nil {
			return invalid
		}
		if h.Name != "kamacu" {
			continue
		}
		if found || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > maxUnpacked {
			return invalid
		}
		found = true
		f, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		if err == nil {
			err = f.Chmod(mode)
		}
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return errors.New("Could not unpack the Kamacu binary. Check the available disk space.")
		}
	}
}
