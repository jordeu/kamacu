package session

import (
	"regexp"
	"strings"

	"kamacu/internal/antigravity"
	"kamacu/internal/pi"
)

// Only the complete, recognized Codex progress footer is normalized. Numbers,
// clocks and spinner-like characters in arbitrary agent output are evidence.
var generationFooter = regexp.MustCompile(`(?m)^([ \t]*[•◦] Working \()[0-9]+(?:m [0-9]+s|s)( • esc to interrupt\)[ \t]*)$`)

// Claude's present-tense status has an ellipsis; its completed "Worked for"
// footer deliberately does not match. Keep the verb and effort text meaningful.
var claudeGeneration = regexp.MustCompile(`^([✻✽✶✳✢·]) ([\p{L}]+)… \(([0-9]+m )?[0-9]+s(?: · [↓↑↕] [0-9]+(?:\.[0-9]+)?[km]? tokens)?( · thinking with [a-z]+ effort)?\)$`)

// GenerationLine returns the index of the active progress indicator or -1.
// Only the last matching status for this engine is UI. Earlier status-shaped
// lines may be quoted examples or command output and must remain meaningful.
func GenerationLine(screen, engine string) int {
	lines := strings.Split(screen, "\n")
	if engine == "antigravity" {
		return antigravity.WorkingLine(lines)
	}
	if engine == "pi" {
		return pi.WorkingLine(lines)
	}
	last := -1
	fenced := false
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || i < max(0, len(lines)-8) {
			continue
		}
		if (engine == "codex" && generationFooter.MatchString(line)) || (engine == "claude" && claudeGeneration.MatchString(line)) {
			last = i
		}
	}
	return last
}

// NormalizedScreen removes cosmetic progress updates for the terminal monitor.
func NormalizedScreen(screen, engine string) string {
	index := GenerationLine(screen, engine)
	if index < 0 {
		return screen
	}
	lines := strings.Split(screen, "\n")
	line := lines[index]
	switch engine {
	case "antigravity":
		lines[index] = "<spinner> Working"
	case "pi":
		lines[index] = "── <spinner> Working ──"
		if timer := pi.ElapsedLine(lines, index); timer >= 0 {
			lines[timer] = "Elapsed <elapsed>"
		}
	case "codex":
		lines[index] = generationFooter.ReplaceAllString(line, "${1}<elapsed>${2}")
	case "claude":
		if m := claudeGeneration.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			lines[index] = "<spinner> " + m[2] + "… (<progress>" + m[4] + ")"
		}
	}
	return strings.Join(lines, "\n")
}
