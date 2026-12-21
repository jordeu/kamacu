package ide

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (app Installation) arguments(target string, line int) []string {
	if line == 0 {
		return []string{target}
	}
	n := strconv.Itoa(line)
	switch app.ID {
	case "vscode", "cursor", "windsurf":
		return []string{"--goto", target + ":" + n}
	case "zed":
		return []string{target + ":" + n}
	default: // JetBrains launchers
		return []string{"--line", n, target}
	}
}

// Launch only a discovered executable. The worktree and file are absolute
// arguments, with no shell, user-defined flags, or command interpolation.
func (app Installation) Launch(target string, line int) error {
	cmd := exec.Command(app.Launcher, app.arguments(target, line)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "KAMACU_") })
	if err := cmd.Start(); err != nil {
		return err
	}
	// Some launchers hand off immediately, others live as long as the IDE.
	// Report prompt failures and always reap the child without tying its
	// lifetime to the HTTP request.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}
