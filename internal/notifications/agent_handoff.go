package notifications

import (
	"slices"
	"strings"
)

type recurringTaskCandidate struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"project_id"`
	ReadID    string `json:"read_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
}

func recurringTaskIndex(snapshot AgentSnapshot) []recurringTaskCandidate {
	projects := make(map[int64]bool)
	for _, subject := range snapshot.Subjects {
		projects[subject.ProjectID] = true
	}
	var tasks []recurringTaskCandidate
	for _, task := range snapshot.Tasks {
		if task.Recurring && task.Status != "done" && projects[task.ProjectID] {
			tasks = append(tasks, recurringTaskCandidate{
				ID: task.ID, ProjectID: task.ProjectID, ReadID: task.ReadID, Title: task.Title, Status: task.Status,
			})
		}
	}
	return tasks
}

// Proposals with validated source coverage can publish a clarification for an
// incomplete handoff without another model call. The resulting cards still go
// through action validation and the usual freshness checks before publication.
func deferIncompleteHandoffs(snapshot AgentSnapshot, turn *AgentTurn) {
	var deferredEvents map[int64]bool
	for i := range turn.Messages {
		m := &turn.Messages[i]
		if !hasIncompleteHandoff(*m) {
			continue
		}
		if deferredEvents == nil {
			deferredEvents = make(map[int64]bool)
		}
		for _, id := range m.EventIDs {
			deferredEvents[id] = true
		}
		m.Plan = AgentPlan{Workflow: "clarify", WorkKind: m.Plan.WorkKind}
		m.Options = []AgentOption{}
		m.Explanation = "The proposed task handoff is incomplete. You can use the source links in the details to choose the task and describe what it should do."
		m.Question = "Which task should handle this update, and what should it do?"
	}
	protectDeferredSources(snapshot, turn, deferredEvents)
}

func protectDeferredSources(snapshot AgentSnapshot, turn *AgentTurn, deferredEvents map[int64]bool) {
	if len(deferredEvents) == 0 || len(turn.SupersedeIDs) == 0 {
		return
	}
	deferredSources := make(map[string]bool)
	for _, subject := range snapshot.Subjects {
		if slices.ContainsFunc(subject.EventIDs, func(id int64) bool { return deferredEvents[id] }) {
			deferredSources[subject.Event.URL] = true
		}
	}
	// A clarification cannot replace an outstanding request on the same source.
	turn.SupersedeIDs = slices.DeleteFunc(turn.SupersedeIDs, func(id string) bool {
		return slices.ContainsFunc(snapshot.HistorySources[id], func(url string) bool { return deferredSources[url] })
	})
}

func hasIncompleteHandoff(m AgentMessage) bool {
	if (m.Plan.Workflow == "route_recurring" || m.Plan.Workflow == "route_implementation") && m.Plan.TaskID == 0 {
		return true
	}
	for _, option := range m.Options {
		for _, action := range option.Actions {
			missingTask := action.TaskID == 0 && action.TaskRef == ""
			missingInstructions := strings.TrimSpace(action.Instructions) == ""
			switch action.Kind {
			case "continue_task", "run_recurring_task":
				if action.ProjectID == 0 || missingTask || missingInstructions {
					return true
				}
			case "send_to_session":
				if action.ProjectID == 0 || missingTask || action.SessionID == "" || missingInstructions {
					return true
				}
			case "create_investigation":
				if action.ProjectID == 0 || strings.TrimSpace(action.TaskName) == "" || missingInstructions {
					return true
				}
			}
		}
	}
	return false
}
