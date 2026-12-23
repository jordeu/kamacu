package codex

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Captured from codex-cli 0.179.0 with a temporary home and a local mock
// Responses provider. Unrelated records, instructions and private metadata
// removed. Shift+Left, Down, Enter answered just the first question. Escape
// then interrupted the turn. No user conversations are included.
//
//go:embed testdata/queued-0.179.0.jsonl
var queuedFixture []byte

func TestQueuedQuestions(t *testing.T) {
	lines := bytes.Split(bytes.TrimSpace(queuedFixture), []byte("\n"))
	for _, test := range []struct {
		name    string
		records []int
	}{
		{"both", []int{1, 2, 3, 4, 5, 6, 7}},
		{"response_items", []int{1, 2, 4, 5, 7}},
		{"completed_items", []int{1, 3, 6, 7}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var queue Queue
			for _, i := range test.records {
				queue.consume(lines[i], time.Time{})
				switch i {
				case 2, 3, 4:
					if len(queue.Pending) != 2 || queue.Pending[0].Title != "Which format should I use?" ||
						!slices.Equal(queue.Pending[0].Options, []string{"Plain text", "CSV"}) ||
						queue.Pending[1].Title != "Where should I save the report?" || len(queue.Pending[1].Options) != 0 {
						t.Fatalf("record %d: %+v", i, queue)
					}
					if i == 4 && queue.Changed {
						t.Fatal("accepted is not an answer")
					}
				case 5, 6:
					if len(queue.Pending) != 1 || queue.Pending[0].Key() != "codex:call_ask:1" {
						t.Fatal(queue)
					}
					if i == 5 && !queue.Answered["codex:call_ask:0"] {
						t.Fatal("missing answer", queue)
					}
					queue.consume(lines[3], time.Time{})
					if len(queue.Pending) != 1 {
						t.Fatal("late echo reopened a question", queue)
					}
				case 7:
					if len(queue.Pending) != 0 || !queue.Changed || len(queue.Answered) != 0 {
						t.Fatal("interrupt", queue)
					}
				}
				queue.Synced()
			}
		})
	}
}

func TestQueueReplyIdentities(t *testing.T) {
	lines := bytes.Split(queuedFixture, []byte("\n"))
	var queue Queue
	queue.consume(lines[2], time.Time{})
	queue.consume(bytes.ReplaceAll(lines[2], []byte("call_ask"), []byte("call_second")), time.Time{})
	queue.Synced()
	send := func(text string) {
		b, _ := json.Marshal(text)
		queue.consume([]byte(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":`+string(b)+`}]}}`), time.Time{})
	}
	const reply = `<send_user_message_question_reply>{"answer":"done","question":"truncated","questionItemId":"[\"request_user_input_async\",\"call_second\",1]"}</send_user_message_question_reply>`
	for _, text := range []string{"<environment_context>", "example " + reply, reply + " quoted", strings.Replace(reply, "call_second", "unknown", 1), strings.Replace(reply, "request_user_input_async", "other_tool", 1), strings.Replace(reply, ",1]", ",9]", 1), strings.Replace(reply, ",1]", "]", 1)} {
		send(text)
	}
	queue.consume(bytes.ReplaceAll(lines[5], []byte(`"role":"user"`), []byte(`"role":"assistant"`)), time.Time{})
	if queue.Changed || len(queue.Pending) != 4 {
		t.Fatalf("unrelated input removed questions: %+v", queue)
	}
	send("# Context from my IDE setup:\nfiles\n## My request for Codex:\n" + reply)
	if len(queue.Pending) != 3 || !queue.Answered["codex:call_second:1"] {
		t.Fatal(queue)
	}
	send(`<send_user_message_question_reply>[{"answer":"ok","question":"one","questionItemId":"call_ask"},{"answer":"other","question":"two","questionItemId":"[\"request_user_input_async\",\"call_second\",0]"}]</send_user_message_question_reply>`)
	if len(queue.Pending) != 0 || len(queue.Answered) != 4 {
		t.Fatal(queue)
	}
}

func TestQueueCancellationAndInvalidEvents(t *testing.T) {
	lines := bytes.Split(queuedFixture, []byte("\n"))
	for _, raw := range []string{
		`{"type":"event_msg","payload":{"type":"task_complete"}}`,
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"next"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"Use another approach."}]}}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_ask","output":"{\"accepted\":false}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_ask","output":"tool execution aborted"}}`,
	} {
		var queue Queue
		queue.consume(lines[1], time.Time{})
		queue.consume(lines[2], time.Time{})
		queue.Synced()
		queue.consume([]byte(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"other"}}`), time.Time{})
		if queue.Changed {
			t.Fatal("different turn cleared the queue")
		}
		queue.consume([]byte(raw), time.Time{})
		if !queue.Changed || len(queue.Pending) != 0 || len(queue.Answered) != 0 {
			t.Fatal(raw, queue)
		}
	}
	var q Queue
	for _, bad := range []string{
		"garbage",
		strings.Replace(string(lines[2]), questionTool, "request_user_input", 1),
		strings.Replace(string(lines[2]), "Plain text", " ", 1),
		strings.Replace(string(lines[2]), "Which format should I use?", "", 1),
		strings.Replace(string(lines[2]), "call_ask", "", 1),
		strings.Replace(string(lines[2]), "questions", "invalid", 1),
		strings.Replace(string(lines[3]), "async", "other", 1),
	} {
		q.consume([]byte(bad), time.Time{})
	}
	if q.Changed || len(q.Pending) > 0 {
		t.Fatal("accepted malformed or unrelated input", q)
	}
}

func TestQuestionSkip(t *testing.T) {
	const expanded = "• Queued follow-up inputs\n   2 of 2  \n Where should I save the report?\n Type your answer\n enter submit   ^] skip   shift+→ prev question"
	var q Queue
	q.consume(bytes.Split(queuedFixture, []byte("\n"))[2], time.Time{})
	s, ok := QuestionSkip(expanded, time.Now())
	if !ok || s.Index != 1 || s.Count != 2 {
		t.Fatal(s, ok)
	}
	q.applySkips([]Skip{s, s}, time.Time{})
	if len(q.Pending) != 1 || q.Pending[0].index != 0 || len(q.Answered) != 0 {
		t.Fatal(q)
	}
	if _, ok := QuestionSkip("• Queued follow-up inputs\n? 1 question\nshift+← to answer", time.Now()); ok {
		t.Fatal("collapsed editor")
	}
	if _, ok := QuestionSkip("Type your answer\n enter submit   ^] skip", time.Now()); ok {
		t.Fatal("unrelated text")
	}
}
