package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const questionTool = "request_user_input_async"

// Question follows Codex's identity, including the zero-based index within a
// call. The TUI can answer the questions in a batch in any order.
type Question struct {
	Title   string   `json:"title"`
	Options []string `json:"options"`
	call    string
	index   int
}

func (q Question) Key() string { return fmt.Sprintf("codex:%s:%d", q.call, q.index) }

// Queue is reduced from one CLI rollout. Keep only the live questions, the
// titles needed to recognize terminal echoes and IDs of answers awaiting sync.
// In particular, do not copy the user's answers or other conversation text.
type Queue struct {
	Pending  []Question
	Answered map[string]bool
	Titles   []string
	Changed  bool
	seen     map[string]bool
	turn     string
	lastSkip time.Time
}

func (q *Queue) Synced() {
	q.Answered = nil
	q.Changed = false
}

func (q *Queue) add(call string, questions []Question) {
	if call == "" || len(call) > 160 || q.seen[call] || len(questions) == 0 {
		return
	}
	for i, question := range questions {
		if strings.TrimSpace(question.Title) == "" || question.Options != nil && len(question.Options) == 0 {
			return
		}
		for _, option := range question.Options {
			if strings.TrimSpace(option) == "" {
				return
			}
		}
		questions[i].call, questions[i].index = call, i
	}
	if q.seen == nil {
		q.seen = make(map[string]bool)
	}
	q.seen[call] = true
	q.Pending = append(q.Pending, questions...)
	for _, question := range questions {
		q.Titles = append(q.Titles, question.Title)
	}
	q.Changed = true
}

func (q *Queue) remove(matches func(Question) bool, answered bool) {
	q.Pending = slices.DeleteFunc(q.Pending, func(question Question) bool {
		if !matches(question) {
			return false
		}
		if answered {
			if q.Answered == nil {
				q.Answered = make(map[string]bool)
			}
			q.Answered[question.Key()] = true
		}
		q.Changed = true
		return true
	})
}

func (q *Queue) clear() {
	q.Changed = q.Changed || len(q.Pending) != 0
	q.Pending = nil
}

func containsAny(line []byte, markers ...string) bool {
	for _, marker := range markers {
		if bytes.Contains(line, []byte(marker)) {
			return true
		}
	}
	return false
}

// Codex 0.179 emits both a function call and a completed async AgentMessage.
// The function_call_output {"accepted":true} only acknowledges enqueueing.
// Replies are separate, committed user messages, also recorded in both forms.
func (q *Queue) consume(line []byte, since time.Time, skips ...Skip) {
	// Most bytes in a rollout are unrelated tools, model inputs and output.
	if !containsAny(line, questionTool, `"questions"`, `"task_started"`) &&
		(len(q.Pending) == 0 || !containsAny(line, `"function_call_output"`, "send_user_message_question_reply",
			`"UserMessage"`, `"turn_aborted"`, `"task_complete"`)) {
		return
	}
	var row struct {
		Timestamp time.Time
		Type      string
		Payload   struct {
			Type, Name, Arguments, Role, Output string
			CallID                              string `json:"call_id"`
			TurnID                              string `json:"turn_id"`
			Content                             []content
			Item                                struct {
				Type, ID, Delivery string
				Content            []content
				Questions          []Question
			}
		}
	}
	if json.Unmarshal(line, &row) != nil || row.Timestamp.Before(since) {
		return
	}
	q.applySkips(skips, row.Timestamp)
	p := row.Payload
	switch row.Type {
	case "response_item":
		switch p.Type {
		case "function_call":
			var args struct{ Questions []Question }
			if p.Name == questionTool && json.Unmarshal([]byte(p.Arguments), &args) == nil {
				q.add(p.CallID, args.Questions)
			}
		case "function_call_output":
			if q.seen[p.CallID] {
				var result struct{ Accepted bool }
				if json.Unmarshal([]byte(p.Output), &result) != nil || !result.Accepted {
					q.remove(func(v Question) bool { return v.call == p.CallID }, false)
				}
			}
		case "message":
			if p.Role == "user" {
				q.reply(p.Content)
			}
		}
	case "event_msg":
		switch p.Type {
		case "task_started":
			q.Changed = q.Changed || len(q.Titles) > 0
			q.clear()
			q.turn, q.seen, q.Titles = p.TurnID, nil, nil
		case "task_complete", "turn_aborted":
			if q.turn == "" || p.TurnID == "" || p.TurnID == q.turn {
				q.clear()
			}
		case "item_completed":
			if q.turn != "" && p.TurnID != "" && p.TurnID != q.turn {
				return
			}
			if p.Item.Type == "AgentMessage" && p.Item.Delivery == "async" {
				q.add(p.Item.ID, p.Item.Questions)
			}
			// A regular accepted follow-up clears the CLI queue. Require
			// UserMessage here: injected context also has role=user above.
			if p.Item.Type == "UserMessage" && !q.reply(p.Item.Content) {
				q.clear()
			}
		}
	}
}

type content struct{ Type, Text string }

func (q *Queue) reply(parts []content) bool {
	parts = slices.DeleteFunc(parts, func(p content) bool { return p.Type == "skill" || p.Type == "mention" })
	if len(parts) != 1 || parts[0].Type != "input_text" && parts[0].Type != "text" {
		return false
	}
	text := strings.TrimSpace(parts[0].Text)
	if strings.HasPrefix(text, "# Context from my IDE setup:\n") {
		if i := strings.LastIndex(text, "\n## My request for Codex:\n"); i >= 0 {
			text = strings.TrimSpace(text[i+len("\n## My request for Codex:\n"):])
		}
	}
	body, ok := strings.CutPrefix(text, "<send_user_message_question_reply>")
	if !ok {
		return false
	}
	body, ok = strings.CutSuffix(body, "</send_user_message_question_reply>")
	if !ok {
		return true // incomplete reply is not evidence that the whole queue was cleared
	}
	type reply struct {
		ID       string `json:"questionItemId"`
		Answer   *string
		Question *string
	}
	var replies []reply
	if json.Unmarshal([]byte(body), &replies) != nil {
		var one reply
		if json.Unmarshal([]byte(body), &one) != nil {
			return true
		}
		replies = []reply{one}
	}
	for _, r := range replies {
		if r.ID == "" || r.Answer == nil || r.Question == nil {
			continue
		}
		q.remove(func(v Question) bool {
			// Match the TUI's JSON.stringify([tool, call, index]). Older
			// desktop clients identify a whole message by call ID.
			id, _ := json.Marshal([]any{questionTool, v.call, v.index})
			return r.ID == v.call || r.ID == string(id)
		}, true)
	}
	return true
}

// Ctrl+] is a local skip in Codex 0.179. No answer or cancellation is
// written to the rollout. Record only the position in a recognized editor.
type Skip struct {
	At           time.Time
	Index, Count int
}

var questionPosition = regexp.MustCompile(`(?m)^\s*([1-9][0-9]*) of ([1-9][0-9]*)\s*$`)

func QuestionSkip(screen string, at time.Time) (Skip, bool) {
	i := strings.LastIndex(screen, "Queued follow-up inputs")
	if i < 0 {
		return Skip{}, false
	}
	editor := screen[i:]
	if !strings.Contains(editor, "^] skip") || !strings.Contains(editor, " submit") {
		return Skip{}, false
	}
	skip := Skip{At: at, Count: 1}
	if m := questionPosition.FindStringSubmatch(editor); m != nil {
		n, _ := strconv.Atoi(m[1])
		skip.Index = n - 1
		skip.Count, _ = strconv.Atoi(m[2])
	}
	return skip, true
}

// Interleave the worker's local skips with durable events on replay. A
// position from an earlier turn cannot identify a later question.
func (q *Queue) applySkips(skips []Skip, through time.Time) {
	for _, s := range skips {
		if !through.IsZero() && s.At.After(through) {
			break
		}
		if !s.At.After(q.lastSkip) {
			continue
		}
		q.lastSkip = s.At
		if s.Count == len(q.Pending) && s.Index >= 0 && s.Index < len(q.Pending) {
			q.Pending = slices.Delete(q.Pending, s.Index, s.Index+1)
			q.Changed = true
		}
	}
}
