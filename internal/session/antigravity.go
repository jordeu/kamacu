package session

import (
	"encoding/json"
	"regexp"
)

// agy supplies the native conversation_id to its title command when the first
// turn starts. Use a session-only override on fresh launches. The workspace's
// last_conversations.json can belong to a different task in the same folder.
// Only UUID characters pass through to the title, never prompt or tool text.
func AntigravitySettings() string {
	const title = `sed -nE 's/^.*"conversation_id"[[:space:]]*:[[:space:]]*"([0-9a-f-]{36})".*$/Antigravity \1/p'`
	settings, _ := json.Marshal(map[string]any{
		"title": map[string]string{"type": "command", "command": title},
	})
	return string(settings)
}

const agyUUID = `([a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12})`

var agyTitle = regexp.MustCompile(`\x1b\]2;Antigravity ` + agyUUID + `(?:\x07|\x1b\\)`)
var agyFooter = regexp.MustCompile(`(?:^|\n)Resume with -c \(or command below\):\r?\nagy --conversation=` + agyUUID + `\r?\n?\z`)

// A title may straddle PTY reads. Keep only a partial frame and pin the
// first ID, even if the user later opens another conversation in the TUI.
func (s *Session) captureAntigravityTitle(chunk []byte) {
	data := append(s.agyTail, chunk...)
	if match := agyTitle.FindSubmatch(data); match != nil {
		s.agyID = string(match[1])
		s.agyTail = nil
		return
	}
	s.agyTail = append(s.agyTail[:0], data[max(0, len(data)-64):]...)
}

func (s *Session) AntigravitySessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agyID == "" && s.engine == "antigravity" && s.status == StatusExited {
		// If the title command was unavailable, accept only the complete
		// CLI exit footer, never a command printed earlier in the transcript.
		if match := agyFooter.FindSubmatch(s.ring.Bytes()); match != nil {
			s.agyID = string(match[1])
		}
	}
	return s.agyID
}
