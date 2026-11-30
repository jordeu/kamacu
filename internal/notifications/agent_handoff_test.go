package notifications

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kamacu/internal/inboxaction"
)

func TestNotificationBatchPublishesPastIncompleteHandoffs(t *testing.T) {
	s, model, tools, source := fixture(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(`UPDATE tasks SET recurrent=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	first := event()
	oldID := seed(t, s, source, first)
	prior := publish(t, s, oldID)
	if _, err := s.DB.Exec(`UPDATE notification_events SET raw_status='archived' WHERE id=?`, oldID); err != nil {
		t.Fatal(err)
	}
	first.Version = "v2"
	seed(t, s, source, first)
	missingTask := event()
	missingTask.ExternalID = "another-review"
	missingTask.URL = "https://github.com/acme/repo/pull/8"
	seed(t, s, source, missingTask)
	valid := event()
	valid.ExternalID = "valid-review"
	valid.URL = "https://github.com/acme/repo/pull/9"
	seed(t, s, source, valid)

	model.respond = func(prompt string) (any, error) {
		snap := inputSnapshot(t, prompt)
		out := finalResponse(snap, false)
		for i, sub := range snap.Subjects {
			out.Decisions[i].Outcome = "message"
			message := finalResponse(AgentSnapshot{Subjects: []AgentSubject{sub}}, true).Messages[0]
			if sub.Event.URL != valid.URL {
				taskID := int64(1)
				instructions := "Review the linked dependency update"
				if sub.Event.URL == first.URL {
					instructions = " "
				} else {
					taskID = 0
				}
				message.Plan = AgentPlan{Workflow: "route_recurring", ProjectID: 1, TaskID: taskID, WorkKind: "review"}
				message.Options = []AgentOption{{ID: "run", Label: "Run recurring task", Mode: "action", Actions: []inboxaction.Action{
					{ID: "run", Kind: "run_recurring_task", ProjectID: 1, TaskID: taskID, Instructions: instructions},
				}}}
			}
			out.Messages = append(out.Messages, message)
		}
		out.SupersedeIDs = []string{prior.ID}
		return out, nil
	}

	p := processAgent(t, s)
	if p.Status != "completed" || p.ActionCount != 3 || len(model.prompts) != 1 || len(tools.calls) != 0 {
		t.Fatalf("expected three cards from one model response: %+v, calls=%d", p, len(model.prompts))
	}
	status, err := s.Status(ctx)
	if err != nil || status.PendingCount != 0 {
		t.Fatalf("batch did not archive its inputs: %+v, %v", status, err)
	}
	prior, err = s.Inbox.Get(ctx, prior.ID)
	if err != nil || prior.Status != "pending" {
		t.Fatalf("clarification superseded existing request: %+v, %v", prior, err)
	}
	cards, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
	if err != nil || len(cards.Items) != 4 {
		t.Fatalf("expected both clarifications, valid card, and prior request: %+v, %v", cards, err)
	}
	for _, card := range cards.Items {
		switch {
		case card.ID == prior.ID:
			continue
		case card.SourceURL == valid.URL:
			if len(card.Options) == 0 || card.Options[0].Action == nil || card.Options[0].Action.Actions[0].Kind != "create_investigation" {
				t.Fatalf("valid action was lost: %+v", card)
			}
		default:
			if !strings.Contains(card.Question, "Which task") || len(card.Options) != 1 ||
				card.Options[0].Action == nil || card.Options[0].Action.Actions[0].Kind != "ignore" {
				t.Fatalf("incomplete handoff was not reduced to a clarification: %+v", card)
			}
		}
	}
}

func TestCompactSnapshotLimitsRecurringCandidatesToBudget(t *testing.T) {
	snapshot := AgentSnapshot{
		Subjects: []AgentSubject{{ProjectID: 1, ID: "S1", Event: Event{Evidence: []SubjectEvidence{{ID: "S1/E1"}}}}},
		Tasks:    make([]AgentTask, 500),
	}
	for i := range snapshot.Tasks {
		snapshot.Tasks[i] = AgentTask{ID: int64(i + 1), ProjectID: 1, Title: strings.Repeat("description ", 16), Status: "todo", Recurring: true}
	}
	const budget = 64000
	raw, err := snapshotView(snapshot, budget)
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		Recurring []recurringTaskCandidate `json:"recurring_tasks"`
		TaskCount int                      `json:"task_count"`
	}
	if err := json.Unmarshal([]byte(raw), &index); err != nil {
		t.Fatal(err)
	}
	if len(raw) > budget/2 || !strings.Contains(raw, "S1/E1") ||
		len(index.Recurring) == 0 || len(index.Recurring) >= len(snapshot.Tasks) || index.TaskCount != len(snapshot.Tasks) {
		t.Fatalf("expected required evidence and a bounded recurring-task index: bytes=%d, recurring=%d, tasks=%d", len(raw), len(index.Recurring), index.TaskCount)
	}
}

func TestCompactSnapshotKeepsRecurringTasksOutsideFirstPage(t *testing.T) {
	snapshot := AgentSnapshot{
		Subjects: []AgentSubject{{ProjectID: 1}},
		Tasks:    make([]AgentTask, 500),
	}
	for i := range snapshot.Tasks {
		snapshot.Tasks[i] = AgentTask{ID: int64(i + 1), ProjectID: 1, Title: "A task with a longer name", Status: "todo"}
	}
	snapshot.Tasks[498] = AgentTask{ID: 499, ProjectID: 1, Title: "Renovate", Status: "todo", Recurring: true, ReadID: "T499"}
	snapshot.Tasks[499] = AgentTask{ID: 500, ProjectID: 2, Title: "Other recurring task", Status: "todo", Recurring: true}
	raw, err := snapshotView(snapshot, 64000)
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		Tasks     []AgentTask              `json:"tasks"`
		Offset    int                      `json:"tasks_next_offset"`
		Recurring []recurringTaskCandidate `json:"recurring_tasks"`
	}
	if err := json.Unmarshal([]byte(raw), &index); err != nil {
		t.Fatal(err)
	}
	if index.Offset != len(index.Tasks) || index.Offset == 0 || index.Offset >= 499 ||
		len(index.Recurring) != 1 || index.Recurring[0].ID != 499 || index.Recurring[0].ReadID != "T499" {
		t.Fatalf("expected source project's recurring task alongside the paged index: offset=%d, recurring=%+v", index.Offset, index.Recurring)
	}
}
