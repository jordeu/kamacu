package recent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Only expose short plain-text excerpts. Never include a tool result, image,
// system message, reasoning block or raw transcript in the proposal.
func excerpt(s string, maxRunes int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	for i := range s {
		if maxRunes == 0 {
			return s[:i] + "…"
		}
		maxRunes--
	}
	return s
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func (m message) text() string {
	if len(m.Content) == 0 {
		return ""
	}
	var text string
	if m.Content[0] == '"' {
		_ = json.Unmarshal(m.Content, &text)
		return text
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(m.Content, &parts) != nil {
		return ""
	}
	var out []string
	for _, part := range parts {
		if part.Type == "text" || part.Type == "input_text" || part.Type == "output_text" {
			out = append(out, part.Text)
		}
	}
	return strings.Join(out, " ")
}

type transcript struct {
	Session
	title, reply string
	header       bool
}

func (t *transcript) prompt(s string) {
	if t.FirstPrompt == "" {
		t.FirstPrompt = excerpt(s, 600)
	}
}

func (t *transcript) consume(line []byte) {
	var r struct {
		Type, SessionID, CWD, GitBranch, ID string
		IsSidechain, IsMeta                 bool
		Message                             message
		AITitle, CustomTitle, Name, Summary string
		Payload                             json.RawMessage
	}
	if json.Unmarshal(line, &r) != nil || r.IsSidechain || r.IsMeta {
		return
	}
	switch t.Engine {
	case "claude":
		if r.SessionID != t.ID {
			return
		}
		switch r.Type {
		case "user", "assistant":
			if filepath.IsAbs(r.CWD) {
				t.header = true
				t.CWD = r.CWD
			}
			if r.GitBranch != "" {
				t.Branch = r.GitBranch
			}
			if r.Type == "user" {
				s := r.Message.text()
				if !strings.HasPrefix(s, "<local-command-") && !strings.HasPrefix(s, "<command-name>") {
					t.prompt(s)
				}
			} else if s := r.Message.text(); s != "" {
				t.reply = excerpt(s, 180)
			}
		case "ai-title":
			t.title = r.AITitle
		case "custom-title":
			t.title = r.CustomTitle
		case "summary":
			t.title = r.Summary
		}
	case "pi":
		switch r.Type {
		case "session":
			t.header = r.ID == t.ID
			t.CWD = r.CWD
		case "message":
			if r.Message.Role == "user" {
				t.prompt(r.Message.text())
			} else if r.Message.Role == "assistant" {
				if s := r.Message.text(); s != "" {
					t.reply = excerpt(s, 180)
				}
			}
		case "session_info":
			t.title = r.Name
		}
	case "codex":
		switch r.Type {
		case "session_meta":
			var meta struct {
				ID, CWD string
				Git     struct{ Branch string }
				Source  json.RawMessage
			}
			if json.Unmarshal(r.Payload, &meta) != nil || meta.ID != t.ID {
				return
			}
			// A subagent has its own rollout file and a structured source.
			var source struct{ Subagent json.RawMessage }
			if json.Unmarshal(meta.Source, &source) == nil && source.Subagent != nil {
				return
			}
			t.header, t.CWD, t.Branch = true, meta.CWD, meta.Git.Branch
		case "event_msg":
			var event struct {
				Type, Message string
				Last          string `json:"last_agent_message"`
			}
			if json.Unmarshal(r.Payload, &event) == nil {
				switch event.Type {
				case "user_message":
					t.prompt(event.Message)
				case "task_complete":
					if event.Last != "" {
						t.reply = excerpt(event.Last, 180)
					}
				}
			}
		case "response_item":
			var item struct {
				message
				Type string
			}
			if json.Unmarshal(r.Payload, &item) != nil || item.Type != "message" {
				return
			}
			s := strings.TrimSpace(item.text())
			if item.Role == "user" {
				// Codex also stores its injected instructions as user messages.
				for _, prefix := range []string{"# AGENTS.md", "<environment_context>", "<user_instructions>", "<INSTRUCTIONS>", "<turn_aborted>"} {
					if strings.HasPrefix(s, prefix) {
						return
					}
				}
				t.prompt(s)
			} else if item.Role == "assistant" && s != "" {
				t.reply = excerpt(s, 180)
			}
		}
	}
}

func readTranscript(key Key, path string, size int64) (*Session, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	t := transcript{Session: Session{Key: key}}
	// Large rollouts contain megabytes of tool output. Bound reads per file:
	// the header and first prompt come from the start, the latest title,
	// response and checkout metadata from the end.
	const head = 2 << 20
	const tail = 128 << 10
	read := func(start, end int64, stopEarly bool) error {
		// Start one byte early and consume up to the first newline. This
		// keeps a complete first record and skips a partial tail record.
		offset := max(0, start-1)
		sc := bufio.NewScanner(io.NewSectionReader(file, offset, end-offset))
		sc.Buffer(nil, head+1)
		if start > 0 {
			sc.Scan()
		}
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) > 0 && bytes.HasPrefix(line, []byte("{")) {
				t.consume(line)
			}
			if stopEarly && t.header && t.FirstPrompt != "" {
				break
			}
		}
		return sc.Err()
	}
	if err := read(0, min(size, head), size > tail); err != nil {
		return nil, err
	}
	if !t.header || !filepath.IsAbs(t.CWD) || t.FirstPrompt == "" {
		return nil, nil
	}
	if size > tail {
		if err := read(size-tail, size, false); err != nil {
			return nil, err
		}
	}
	if !t.header || !filepath.IsAbs(t.CWD) {
		return nil, nil
	}
	if key.Engine == "pi" {
		// Store the physical directory for Pi's strict resume check, even
		// when HOME or the agent directory is a symlink.
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return nil, err
		}
		t.PiFile = filepath.Join(dir, filepath.Base(path))
	}
	for _, s := range []string{t.title, t.reply, t.FirstPrompt} {
		if t.Summary = excerpt(s, 180); t.Summary != "" {
			break
		}
	}
	return &t.Session, nil
}
