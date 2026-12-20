package isolation

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const resolve = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV

func openSource(root *os.File, path string) (*os.File, error) {
	fd, err := unix.Openat2(int(root.Fd()), path, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		unix.Close(fd)
		return nil, errors.New("not an ordinary single-link file")
	}
	return os.NewFile(uintptr(fd), path), nil
}

func checkKVM() error {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return errors.New("SmolVM needs read/write access to /dev/kvm")
	}
	defer f.Close()
	version, err := unix.IoctlRetInt(int(f.Fd()), 0xae00) // KVM_GET_API_VERSION
	if err != nil || version != 12 {
		return errors.New("the KVM API is unavailable")
	}
	return nil
}

// Use inode identity and change time to invalidate recovered leases
// after a credentials file is edited or replaced. No key material or
// credential hash goes into the database.
func connectionStamp(st os.FileInfo) string {
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%d", stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec)
}

func privateDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return checkPrivateDir(path)
}
func checkPrivateDir(path string) error {
	var s unix.Stat_t
	if err := unix.Lstat(path, &s); err != nil {
		return err
	}
	if int(s.Uid) != os.Getuid() || s.Mode&unix.S_IFMT != unix.S_IFDIR || s.Mode&0077 != 0 {
		return errors.New("SmolVM storage must be a private, user-owned directory")
	}
	return nil
}

func verifyMonitor(pid int, binary, dir string) error {
	if pid <= 1 {
		return errors.New("invalid VM monitor PID")
	}
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if (err != nil && !os.IsPermission(err)) || (err == nil && exe != filepath.Join(filepath.Dir(binary), "smolvm-bin")) {
		return errors.New("unexpected SmolVM monitor executable")
	}
	// A nondumpable monitor hides /proc/<pid>/exe from even its owner.
	// Bind the live pidfd and SmolVM's inventory to this private boot
	// directory. Never log the full command line (it contains a nonce).
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	fields := strings.SplitN(string(raw), "\x00", 4)
	base := filepath.Join(dir, "state/.cache/smolvm/vms")
	if err != nil || len(fields) < 3 || fields[1] != "_boot-vm-owned" ||
		filepath.Base(fields[2]) != "boot-config.json" || filepath.Dir(filepath.Dir(fields[2])) != base {
		return errors.New("monitor does not belong to this task")
	}
	buf, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return err
	}
	status := string(buf)
	if !strings.Contains(status, "NoNewPrivs:\t1\n") || !strings.Contains(status, "Seccomp:\t2\n") {
		return errors.New("SmolVM monitor did not enable seccomp and no_new_privs")
	}
	return nil
}

func peerPID(c *net.UnixConn) (int, error) {
	var cred *unix.Ucred
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var sockErr error
	err = rc.Control(func(fd uintptr) { cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	if err != nil || sockErr != nil || cred == nil || int(cred.Uid) != os.Getuid() {
		return 0, errors.New("invalid socket peer")
	}
	return int(cred.Pid), nil
}

func pinMonitor(pid int, binary, dir string) (*os.File, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, errors.New("cannot pin the VM process")
	}
	f := os.NewFile(uintptr(fd), "smolvm-monitor")
	if err = verifyMonitor(pid, binary, dir); err != nil {
		f.Close()
		return nil, err
	}
	if !monitorAlive(f) {
		f.Close()
		return nil, errors.New("VM monitor exited before start")
	}
	return f, nil
}
func monitorAlive(f *os.File) bool {
	if f == nil {
		return false
	}
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	alive := false
	err = raw.Control(func(fd uintptr) {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0)
		alive = err == nil && n == 0
	})
	return err == nil && alive
}

// Resolve every parent through a pinned directory FD. RENAME_NOREPLACE
// protects additions. On replacement, inspect the exchanged file before
// retiring it so a concurrent edit is never silently discarded.
func applyFile(dir string, r *reviewed) error {
	if !validPath(r.Path) || sensitive(r.Path) {
		return errConflict
	}
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { unix.Close(fd) }()
	parts := strings.Split(r.Path, "/")
	for _, part := range parts[:len(parts)-1] {
		open := func() (int, error) {
			return unix.Openat2(fd, part, &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC, Resolve: resolve})
		}
		next, err := open()
		if errors.Is(err, unix.ENOENT) && r.Before == nil {
			if err = unix.Mkdirat(fd, part, 0755); err != nil {
				return err
			}
			next, err = open()
		}
		if err != nil {
			return errConflict
		}
		unix.Close(fd)
		fd = next
	}
	name := parts[len(parts)-1]
	tmp := ".kamacu-export-" + r.Approval
	mode := uint32(0644)
	if r.Before != nil {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || int(st.Uid) != os.Getuid() {
			return errConflict
		}
		mode = st.Mode & 0666
	}
	if r.After != nil {
		if r.AfterExecutable {
			mode |= (mode & 0444) >> 2
		}
		out, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(out), tmp)
		_, err = f.WriteString(*r.After)
		if err == nil {
			err = unix.Fchmod(out, mode)
		}
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			_ = unix.Unlinkat(fd, tmp, 0)
			return errors.New("could not write reviewed file")
		}
	}
	if r.Before == nil {
		if err := unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE); err != nil {
			_ = unix.Unlinkat(fd, tmp, 0)
			return errConflict
		}
		return unix.Fsync(fd)
	}
	flags := uint(unix.RENAME_EXCHANGE)
	if r.After == nil {
		flags = unix.RENAME_NOREPLACE
	}
	if err = unix.Renameat2(fd, name, fd, tmp, flags); err != nil {
		if r.After != nil {
			_ = unix.Unlinkat(fd, tmp, 0)
		}
		return errConflict
	}
	old, err := unix.Openat2(fd, tmp, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC, Resolve: resolve})
	valid := false
	if err == nil {
		f := os.NewFile(uintptr(old), tmp)
		var stat unix.Stat_t
		if unix.Fstat(old, &stat) == nil && stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Nlink == 1 {
			d, e := digest(f)
			valid = e == nil && d == r.original
		}
		f.Close()
	}
	if !valid {
		if err = unix.Renameat2(fd, tmp, fd, name, flags); err != nil {
			return fmt.Errorf("concurrent edit retained as %s, inspect the worktree", tmp)
		}
		if r.After != nil {
			_ = unix.Unlinkat(fd, tmp, 0)
		}
		return errConflict
	}
	if err = unix.Unlinkat(fd, tmp, 0); err != nil {
		return err
	}
	return unix.Fsync(fd)
}
