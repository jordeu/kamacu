package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Target is the original local launch, including a known resume ID when
// available. A previous task's saved conversation is not a fresh launch ID.
type Target struct {
	CWD, ID    string
	Started    time.Time
	PID        int
	ResumeLast bool
}

// Rollout tails one validated conversation. The reader belongs to the
// monitor tick, not to the classifier or the terminal's output pump.
type Rollout struct {
	Queue
	path   string
	file   fs.FileInfo
	offset int64
}

const maxRecord = 2 << 20

func matches(file *os.File, target Target, owned bool) bool {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	sc := bufio.NewScanner(file)
	sc.Buffer(nil, maxRecord)
	var row struct {
		Type    string
		Payload struct {
			ID, CWD, Source string
			Timestamp       time.Time
		}
	}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &row) != nil || row.Type != "session_meta" {
		return false
	}
	m := row.Payload
	// Subagents have structured sources, and exec/model probes are not CLI
	// terminals. Never associate one just because it ran in the same folder.
	id, err := uuid.Parse(m.ID)
	if err != nil || id.String() != m.ID || !strings.HasSuffix(file.Name(), "-"+m.ID+".jsonl") ||
		m.Source != "cli" || target.ID != "" && target.ID != m.ID {
		return false
	}
	if m.CWD != target.CWD {
		a, aErr := os.Stat(m.CWD)
		b, bErr := os.Stat(target.CWD)
		if aErr != nil || bErr != nil || !os.SameFile(a, b) {
			return false
		}
	}
	return owned || target.ID != "" || target.ResumeLast || !m.Timestamp.Before(target.Started)
}

// Embedded Codex keeps the active rollout open on the PTY leader. Prefer
// writers, as the same process may also read history from other threads.
func openRollouts(root *os.Root, pid int) []string {
	if pid <= 0 {
		return nil
	}
	dir := fmt.Sprintf("/proc/%d", pid)
	fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
	var paths []string
	for _, fd := range fds {
		link, err := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
		if err != nil || !strings.HasSuffix(link, ".jsonl") || !strings.HasPrefix(filepath.Base(link), "rollout-") {
			continue
		}
		rel, err := filepath.Rel(root.Name(), link)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		info, _ := os.ReadFile(filepath.Join(dir, "fdinfo", fd.Name()))
		for line := range strings.Lines(string(info)) {
			if raw, ok := strings.CutPrefix(line, "flags:"); ok {
				flags, err := strconv.ParseUint(strings.TrimSpace(raw), 8, 64)
				if err == nil && flags&uint64(os.O_WRONLY|os.O_RDWR) != 0 {
					paths = append(paths, rel)
				}
				break
			}
		}
	}
	return paths
}

func findRollout(ctx context.Context, root *os.Root, target Target, shared bool) (string, error) {
	find := func(paths []string, owned bool) (string, bool, error) {
		var found string
		for _, path := range paths {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			st, err := root.Lstat(path)
			if err != nil || !st.Mode().IsRegular() || !owned && target.ID == "" && st.ModTime().Before(target.Started) {
				continue
			}
			file, err := root.Open(path)
			if err != nil {
				continue
			}
			match := matches(file, target, owned)
			file.Close()
			if match {
				if found != "" && found != path {
					return "", true, nil
				}
				found = path
			}
		}
		return found, false, nil
	}
	if path, ambiguous, err := find(openRollouts(root, target.PID), true); path != "" || ambiguous || err != nil {
		return path, err
	}
	// The shared daemon and macOS have no /proc link. Require an exact
	// resume ID or one unambiguous new CLI rollout in this launch directory.
	if shared && target.ID == "" {
		return "", nil
	}
	pattern := "*/*/*/rollout-*.jsonl"
	if target.ID != "" {
		if id, err := uuid.Parse(target.ID); err != nil || id.String() != target.ID {
			return "", nil
		}
		pattern = "*/*/*/rollout-*-" + target.ID + ".jsonl"
	} else if !target.ResumeLast {
		pattern = target.Started.Local().Format("2006/01/02") + "/rollout-*.jsonl"
	}
	paths, err := fs.Glob(root.FS(), pattern)
	if err != nil {
		return "", err
	}
	// Codex can create the rollout on first use, after local midnight.
	if today := time.Now().Format("2006/01/02") + "/rollout-*.jsonl"; target.ID == "" && !target.ResumeLast && pattern != today {
		more, err := fs.Glob(root.FS(), today)
		if err != nil {
			return "", err
		}
		paths = append(paths, more...)
	}
	path, _, err := find(paths, false)
	return path, err
}

func (r *Rollout) Poll(ctx context.Context, target Target, shared bool, skips []Skip) error {
	home, err := defaultCodexHome()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(home) {
		home = filepath.Join(target.CWD, home)
	}
	root, err := os.OpenRoot(filepath.Join(home, "sessions"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	target.Started = target.Started.Truncate(time.Millisecond)
	if r.path == "" {
		r.path, err = findRollout(ctx, root, target, shared)
		if err != nil || r.path == "" {
			return err
		}
	}
	// Refuse a link or named pipe substituted after discovery.
	info, err := root.Lstat(r.path)
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	if r.file != nil && os.SameFile(info, r.file) && info.Size() == r.offset {
		r.applySkips(skips, time.Time{})
		return nil
	}
	file, err := root.Open(r.path)
	if err != nil {
		return err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return err
	}
	if r.file == nil || !os.SameFile(st, r.file) || st.Size() < r.offset {
		if !matches(file, target, true) {
			return nil // possibly still writing a replacement header
		}
		*r = Rollout{path: r.path, file: st, Queue: Queue{Changed: true}}
	}
	if n := st.Size() - r.offset; n > 0 {
		// Read to a fixed high-water mark. Skip huge tool results without
		// dropping later records. Retry a partial last line on the next tick.
		reader := bufio.NewReaderSize(io.NewSectionReader(file, r.offset, n), int(min(n+1, maxRecord)))
		var discarded int64
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			line, err := reader.ReadSlice('\n')
			if err == bufio.ErrBufferFull {
				discarded += int64(len(line))
				continue
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if discarded == 0 {
				r.consume(line, target.Started, skips...)
			}
			r.offset += discarded + int64(len(line))
			discarded = 0
		}
	}
	r.applySkips(skips, time.Time{})
	return nil
}
