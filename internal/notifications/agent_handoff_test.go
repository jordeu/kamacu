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

func TestNotificationBatchPreservesApprovalsWithUnverifiedActionTargets(t *testing.T) {
	for _, mode := range []string{"separate", "grouped", "wrong task role", "repository and URL disagree"} {
		t.Run(mode, func(t *testing.T) {
			s, model, tools, source := fixture(t)
			ctx := context.Background()
			grouped := mode == "grouped"
			stack := event()
			priorID := seed(t, s, source, stack)
			prior := publish(t, s, priorID)
			if _, err := s.DB.Exec(`UPDATE notification_events SET raw_status='archived' WHERE id=?`, priorID); err != nil {
				t.Fatal(err)
			}
			stack.Version = "v2"
			stack = chunkTestActivity(t, s, source, stack, 1, 200)
			stack.Evidence[0].Kind, stack.Evidence[0].Actor, stack.Evidence[0].ReviewState = "review", "Carlos", "APPROVED"
			stackID := seed(t, s, source, stack)
			pipeline := event()
			pipeline.ExternalID, pipeline.Repository, pipeline.URL = "pipeline", "acme/pipeline", "https://github.com/acme/pipeline/pull/933"
			switch mode {
			case "wrong task role":
				pipeline.Repository = "acme/repo"
				pipeline.URL = "https://github.com/acme/repo/pull/933"
				if _, err := s.DB.Exec(`INSERT INTO tasks(id,project_id,title,source,pr_number,status,position)
					VALUES(3,1,'Review','github_pr',933,'todo',0)`); err != nil {
					t.Fatal(err)
				}
			case "repository and URL disagree":
				pipeline.Repository = "acme/repo"
			}
			pipeline = chunkTestActivity(t, s, source, pipeline, 2, 200)
			pipeline.Evidence[0].Kind, pipeline.Evidence[0].Actor, pipeline.Evidence[0].ReviewState = "review", "Carlos", "APPROVED"
			pipelineID := seed(t, s, source, pipeline)
			other := event()
			other.ExternalID, other.URL = "unrelated", "https://github.com/acme/repo/pull/9"
			otherID := seed(t, s, source, other)

			model.respond = func(prompt string) (any, error) {
				snap := inputSnapshot(t, prompt)
				out := finalResponse(snap, false)
				messages := map[int64]AgentMessage{}
				for i, sub := range snap.Subjects {
					out.Decisions[i].Outcome = "message"
					if sub.Event.ActivityDelta != nil {
						out.Decisions[i].ActivityRefs = []string{sub.Event.ActivityDelta.Activities[0].Ref}
					}
					messages[sub.EventIDs[0]] = finalResponse(AgentSnapshot{Subjects: []AgentSubject{sub}}, true).Messages[0]
				}
				approval := func(m AgentMessage, title string, prs []int64) AgentMessage {
					m.Summary = title
					m.Explanation = "Carlos approved the metadata fix."
					m.Plan = AgentPlan{Workflow: "route_implementation", ProjectID: 1, TaskID: 1, WorkKind: "implementation", PRNumbers: prs}
					m.Options = []AgentOption{{ID: "merge", Label: "Check merge prerequisites", Mode: "action", Actions: []inboxaction.Action{
						{ID: "continue", Kind: "continue_task", ProjectID: 1, TaskID: 1, PRNumbers: prs, Instructions: "Check whether the approved changes can merge."},
					}}}
					return m
				}
				stackApproval := approval(messages[stackID], "Carlos approved the stack PR", []int64{7})
				if grouped {
					stackApproval = approval(stackApproval, "Carlos approved both metadata PRs", []int64{7, 933})
					stackApproval.EventIDs = append(stackApproval.EventIDs, pipelineID)
					stackApproval.EvidenceRefs = append(stackApproval.EvidenceRefs, messages[pipelineID].EvidenceRefs...)
					out.SupersedeIDs = []string{prior.ID}
				} else {
					pipelineApproval := approval(messages[pipelineID], "Carlos approved the pipeline PR", []int64{933})
					if mode == "wrong task role" {
						pipelineApproval.Plan.TaskID = 3
						pipelineApproval.Options[0].Actions[0].TaskID = 3
					}
					out.Messages = append(out.Messages, pipelineApproval)
				}
				out.Messages = append(out.Messages, stackApproval, messages[otherID])
				return out, nil
			}

			p := processAgent(t, s)
			wantCards := 3
			if grouped {
				wantCards = 2
			}
			if p.Status != "completed" || p.ActionCount != wantCards || len(model.prompts) != 1 || len(tools.calls) != 0 {
				t.Fatalf("expected unaffected cards and the approval in a single pass: %+v", p)
			}
			cards, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
			if err != nil || len(cards.Items) != wantCards+1 {
				t.Fatalf("incorrect Inbox list: %+v, %v", cards, err)
			}
			for _, card := range cards.Items {
				var wantAction string
				switch {
				case card.ID == prior.ID:
					if card.Status != "pending" {
						t.Fatalf("fallback invalidated the previous request: %+v", card)
					}
					continue
				case card.SourceURL == other.URL:
					wantAction = "create_investigation"
				case card.SourceURL == stack.URL && !grouped:
					wantAction = "continue_task"
				default:
					wantAction = "ignore"
					if !strings.Contains(card.Question, "could not verify") || !strings.Contains(card.Explanation, "Carlos approved") ||
						!strings.Contains(card.Context, pipeline.URL) || len(card.Options) != 1 {
						t.Fatalf("fallback lost the approval or exposed the rejected action: %+v", card)
					}
					if grouped {
						ids, err := s.Inbox.RelatedNotificationIDs(ctx, card.ID)
						if err != nil || len(ids) != 2 || ids[0] != stackID || ids[1] != pipelineID {
							t.Fatalf("fallback lost a source notification: %v, %v", ids, err)
						}
					}
				}
				if len(card.Options) == 0 || card.Options[0].Action == nil || card.Options[0].Action.Actions[0].Kind != wantAction {
					t.Fatalf("expected action %s on card: %+v", wantAction, card)
				}
			}
			var processed int
			if err := s.DB.QueryRow(`SELECT count(*) FROM notification_activity_versions WHERE processed_batch_id=?`, p.ID).Scan(&processed); err != nil || processed != 2 {
				t.Fatalf("approval activity was not committed with its Inbox cards: %d, %v", processed, err)
			}
		})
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
