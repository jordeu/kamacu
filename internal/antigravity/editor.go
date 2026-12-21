// Package antigravity recognizes the Antigravity CLI terminal layout.
package antigravity

import (
	"regexp"
	"strings"
)

// A standalone ">" also occurs in transcripts, the slash-command palette
// and permission menus. Match the editor's two rules and bottom hint together.
func editorLine(lines []string, hint string) int {
	i := len(lines) - 4
	if i < 0 || strings.TrimSpace(lines[i+1]) != ">" {
		return -1
	}
	top := strings.TrimSpace(lines[i])
	footer := strings.TrimSpace(lines[i+3])
	if len(top) < 8*len("─") || strings.Trim(top, "─") != "" || top != strings.TrimSpace(lines[i+2]) ||
		(footer != hint && !strings.HasPrefix(footer, hint+" ")) {
		return -1
	}
	return i
}

func EmptyEditor(screen string) bool {
	return editorLine(strings.Split(strings.TrimSpace(screen), "\n"), "? for shortcuts") >= 0
}

var spinner = regexp.MustCompile(`^[\x{2800}-\x{28ff}]\s+(Generating|Working|Loading|Reading file|Calling MCP tool)\.{0,3}$`)

// WorkingLine checks both the transient spinner and the cancel hint. The
// empty editor stays visible while agy is working and queuing more input.
func WorkingLine(lines []string) int {
	i := editorLine(lines, "esc to cancel") - 1
	if i >= 0 && strings.HasPrefix(strings.TrimSpace(lines[i]), "└ Tip: ") {
		i--
	}
	if i >= 0 && !strings.Contains(lines[len(lines)-1], "needs you") && spinner.MatchString(strings.TrimSpace(lines[i])) {
		return i
	}
	return -1
}

// TrustDialog is a scheduling hint. Only the user can trust the folder.
func TrustDialog(screen string) bool {
	return strings.Contains(screen, "Do you trust the contents of this project?") &&
		strings.Contains(screen, "Yes, I trust this folder") && strings.Contains(screen, "No, exit") &&
		strings.Contains(screen, "↑/↓ Navigate · enter Confirm") && !EmptyEditor(screen)
}
