package pi

import (
	"regexp"
	"strings"
)

var contextUsage = regexp.MustCompile(`(?:^|[\t ])(?:[0-9]+(?:\.[0-9]+)?%|\?)/[1-9][0-9]*(?:\.[0-9]+)?[kKmM]?(?:[\t ]|$)`)
var workingRule = regexp.MustCompile(`^─{2,} [\x{2800}-\x{28ff}] Working ─{2,}$`)
var elapsedTimer = regexp.MustCompile(`^Elapsed (?:[0-9]+h )?(?:[0-9]+m )?[0-9]+s$`)

// editorLine locates the top rule of the default editor, above a blank row,
// the bottom rule, and Pi's directory and context usage footer.
func editorLine(lines []string) int {
	i := len(lines) - 5
	if i < 0 || strings.TrimSpace(lines[i+1]) != "" {
		return -1
	}
	bottom := strings.TrimSpace(lines[i+2])
	dir := strings.TrimSpace(lines[i+3])
	if bottom == "" || strings.Trim(bottom, "─") != "" ||
		(dir != "~" && !strings.HasPrefix(dir, "~/") && !strings.HasPrefix(dir, "/")) ||
		!contextUsage.MatchString(lines[i+4]) {
		return -1
	}
	return i
}

func EmptyEditor(screen string) bool {
	lines := strings.Split(strings.TrimRight(screen, " \t\r\n"), "\n")
	i := editorLine(lines)
	return i >= 0 && strings.TrimSpace(lines[i]) == strings.TrimSpace(lines[i+2])
}

func WorkingLine(lines []string) int {
	i := editorLine(lines)
	if i >= 0 && workingRule.MatchString(strings.TrimSpace(lines[i])) {
		return i
	}
	return -1
}

// ElapsedLine locates the Pi timer above the working rule. Timings elsewhere
// on the screen can be part of the task output.
func ElapsedLine(lines []string, working int) int {
	i := working - 3
	if i >= 0 && elapsedTimer.MatchString(strings.TrimSpace(lines[i])) &&
		strings.TrimSpace(lines[i+1]) == "" && strings.TrimSpace(lines[i+2]) == "" {
		return i
	}
	return -1
}
