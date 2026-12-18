package github

import (
	"context"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const UpgradeAdvice = "Upgrade GitHub CLI (gh) on the Kamacu host and try again."

// UnsupportedCLI recognizes local argument errors without exposing command output.
func UnsupportedCLI(stderr string) bool {
	msg := strings.ToLower(stderr)
	return strings.Contains(msg, "unknown flag:") || strings.Contains(msg, "unknown shorthand flag:") ||
		strings.Contains(msg, "unknown json field") || strings.Contains(msg, "unknown command \"api\"")
}

type CLIStatus struct {
	Available bool   `json:"gh_available"`
	Version   string `json:"version,omitempty"`
	Warning   string `json:"warning,omitempty"`
}

var versionPattern = regexp.MustCompile(`^gh version ([0-9]+\.[0-9]+\.[0-9]+)\b`)

// CheckCLI probes actual features so distro backports work too. Never return
// raw CLI output, including the authenticated user profile.
func CheckCLI(ctx context.Context) CLIStatus {
	status := CLIStatus{Available: Available()}
	if !status.Available {
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "gh", args...)
		cmd.WaitDelay = time.Second
		return cmd
	}

	var warnings []string
	timedOut := func() CLIStatus {
		status.Warning = strings.Join(append(warnings, "GitHub CLI check timed out. Check connectivity on the Kamacu host and try again."), " ")
		return status
	}
	version, err := command("--version").Output()
	if ctx.Err() != nil {
		return timedOut()
	}
	if match := versionPattern.FindSubmatch(version); err == nil && match != nil {
		status.Version = string(match[1])
	} else {
		warnings = append(warnings, "Could not verify GitHub CLI. Run gh --version on the Kamacu host.")
	}

	help, err := command("api", "--help").CombinedOutput()
	if ctx.Err() != nil {
		return timedOut()
	}
	var missing []string
	switch {
	case UnsupportedCLI(string(help)):
		missing = append(missing, "gh api")
	case err != nil:
		warnings = append(warnings, "Could not run gh api --help. Check the GitHub CLI installation on the Kamacu host.")
	case !strings.Contains(string(help), "--slurp"):
		missing = append(missing, "gh api --slurp for loading open pull requests")
	}

	// Omitting the field argument prints the supported fields and exits
	// nonzero before making a repository request.
	output, _ := command("pr", "list", "--json").CombinedOutput()
	if ctx.Err() != nil {
		return timedOut()
	}
	fields := strings.Fields(string(output))
	switch {
	case UnsupportedCLI(string(output)):
		missing = append(missing, "gh pr list --json for refreshing reviews")
	case !slices.Contains(fields, "number"):
		warnings = append(warnings, "Could not verify pull request fields. Run gh pr list --json on the Kamacu host.")
	default:
		for _, field := range strings.Split(prListFields, ",") {
			if !slices.Contains(fields, field) {
				missing = append(missing, "the "+field+" field for refreshing reviews")
				break
			}
		}
	}
	if len(missing) > 0 {
		warnings = append(warnings, "This GitHub CLI lacks "+strings.Join(missing, " and ")+". "+UpgradeAdvice)
	}

	// Exercise the active account only. An expired inactive login should
	// not make a working integration look broken. Discard all profile data.
	err = command("api", "--hostname", "github.com", "user").Run()
	if ctx.Err() != nil {
		return timedOut()
	}
	if err != nil {
		warnings = append(warnings, "Could not verify GitHub authentication. Check connectivity and run gh auth status on the Kamacu host. Sign in with gh auth login if needed.")
	}
	status.Warning = strings.Join(warnings, " ")
	return status
}
