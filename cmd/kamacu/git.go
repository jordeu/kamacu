package main

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"time"
)

// Git 2.36 added the NUL-delimited output used by worktree list --porcelain -z.
const (
	minGitMajor = 2
	minGitMinor = 36
)

func checkGitVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return fmt.Sprintf("Could not run git --version. Kamacu requires Git %d.%d or later.", minGitMajor, minGitMinor)
	}
	return gitVersionWarning(string(out))
}

// Accept vendor suffixes such as "(Apple Git-146)" and ".windows.1".
var gitVersionPattern = regexp.MustCompile(`^git version ([0-9]+\.[0-9]+(?:\.[0-9]+(?:\.[a-zA-Z0-9]+)*)?)(?:[\s+-]|$)`)

func gitVersionWarning(output string) string {
	match := gitVersionPattern.FindStringSubmatch(output)
	var major, minor, n int
	if match != nil {
		n, _ = fmt.Sscanf(match[1], "%d.%d", &major, &minor)
	}
	if n != 2 {
		return fmt.Sprintf("Could not parse git --version. Kamacu requires Git %d.%d or later.", minGitMajor, minGitMinor)
	}
	if major < minGitMajor || major == minGitMajor && minor < minGitMinor {
		return fmt.Sprintf("git %s is older than the required %d.%d. Worktree scans will fail.", match[1], minGitMajor, minGitMinor)
	}
	return ""
}
