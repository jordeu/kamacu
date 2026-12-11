package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"kamacu/internal/diagnostics"
	"time"
)

type RulePreview struct {
	ID        string          `json:"id"`
	RuleSetID string          `json:"rule_set_id"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result"`
	Error     string          `json:"error"`
}

func (s *Service) QueueRulePreview(ctx context.Context, setID string, ids []int64) (RulePreview, error) {
	return s.QueueDraftPreview(ctx, setID, ids, nil, 0)
}
func (s *Service) QueueDraftPreview(ctx context.Context, setID string, ids []int64, rules []NotificationRule, projectID int64) (RulePreview, error) {
	set, err := s.RuleSet(ctx, setID)
	if err != nil {
		return RulePreview{}, err
	}
	if err := prepareRules(ctx, s.DB, rules, set.Rules, set.Revision); err != nil {
		return RulePreview{}, err
	}
	if _, err := s.notificationProfile(ctx); err != nil {
		return RulePreview{}, err
	}
	if len(ids) > 100 {
		return RulePreview{}, errors.New("select at most 100 notification IDs")
	}
	// Use the same unique repository-to-board mapping as live triage. Check
	// contextual examples as well as examples chosen by the manual editor.
	const inScope = `(?=0 OR ?=(SELECT min(p.id) FROM projects p
		WHERE lower(p.github_repo)=lower(json_extract(e.payload,'$.repository')) HAVING count(*)=1))`
	if len(ids) > 0 {
		var count int
		err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM notification_events e WHERE `+inScope+`
			AND e.id IN (SELECT value FROM json_each(?))`, projectID, projectID, mustJSON(ids)).Scan(&count)
		if err != nil {
			return RulePreview{}, err
		}
		if count != len(ids) {
			return RulePreview{}, errors.New("select distinct notifications within the rule’s scope")
		}
	} else {
		rows, err := s.DB.QueryContext(ctx, `SELECT e.id FROM notification_events e WHERE `+inScope+` ORDER BY e.id DESC LIMIT 20`, projectID, projectID)
		if err != nil {
			return RulePreview{}, err
		}
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return RulePreview{}, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return RulePreview{}, err
		}
		if len(ids) == 0 {
			return RulePreview{}, errors.New("no recent notifications in this scope")
		}
	}
	p := RulePreview{ID: uuid.NewString(), RuleSetID: setID, Status: "queued", Result: json.RawMessage(`{}`)}
	now := time.Now().UnixMilli()
	var draft any
	if rules != nil {
		draft = mustJSON(rules)
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO notification_rule_previews(id,rule_set_id,event_ids,status,created_at,updated_at,draft_rules) VALUES(?,?,?,'queued',?,?,?)`, p.ID, setID, mustJSON(ids), now, now, draft)
	return p, err
}
func (s *Service) RulePreview(ctx context.Context, id string) (RulePreview, error) {
	var p RulePreview
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT id,rule_set_id,status,result,error FROM notification_rule_previews WHERE id=?`, id).Scan(&p.ID, &p.RuleSetID, &p.Status, &raw, &p.Error)
	p.Result = json.RawMessage(raw)
	return p, err
}
func (s *Service) processRulePreview(ctx context.Context) error {
	var id, setID, idsJSON string
	var draft sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT id,rule_set_id,event_ids,draft_rules FROM notification_rule_previews WHERE status='queued' ORDER BY created_at LIMIT 1`).Scan(&id, &setID, &idsJSON, &draft)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = s.DB.ExecContext(ctx, `UPDATE notification_rule_previews SET status='running',updated_at=? WHERE id=?`, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	ctx = diagnostics.WithGroup(ctx, diagnostics.Group{Kind: "preview", ID: id, StartedAt: time.Now()})
	ctx = withNotificationRun(ctx, "preview:"+id)
	result, runErr := func() (AgentTurn, error) {
		run, cancel, config, err := s.decisionContext(ctx)
		if err != nil {
			return AgentTurn{}, err
		}
		defer cancel()
		rules, err := s.RuleSet(run, setID)
		if err != nil {
			return AgentTurn{}, err
		}
		if draft.Valid {
			if err = json.Unmarshal([]byte(draft.String), &rules.Rules); err != nil {
				return AgentTurn{}, err
			}
		}
		var ids []int64
		if err = json.Unmarshal([]byte(idsJSON), &ids); err != nil {
			return AgentTurn{}, err
		}
		events := []RawNotification{}
		for _, id := range ids {
			var e RawNotification
			var payload string
			if err = s.DB.QueryRowContext(run, `SELECT e.id,e.source_id,s.name,e.payload FROM notification_events e JOIN notification_sources s ON s.id=e.source_id WHERE e.id=?`, id).Scan(&e.ID, &e.SourceID, &e.SourceName, &payload); err != nil {
				return AgentTurn{}, err
			}
			if err = json.Unmarshal([]byte(payload), &e.Event); err != nil {
				return AgentTurn{}, err
			}
			events = append(events, e)
		}
		snapshot, err := s.agentSnapshot(context.WithValue(run, activityReplayKey{}, true), events, rules)
		if err != nil {
			return AgentTurn{}, err
		}
		groups, err := s.ruleGroups(run, snapshot)
		if err != nil {
			return AgentTurn{}, err
		}
		var result AgentTurn
		for _, group := range groups {
			part := snapshot
			part.Rules, part.Subjects = group.rules, group.subjects
			if len(groups) > 1 {
				part.Tasks = notificationChunkTasks(part.Subjects, snapshot.Tasks)
				if err := s.loadNotificationHistory(run, &part); err != nil {
					return result, err
				}
			}
			turn, _, err := s.runNotificationAgent(run, part, config)
			if err != nil {
				return result, err
			}
			if _, _, _, err = s.agentActions(run, part, turn); err != nil {
				return result, err
			}
			result.Messages = append(result.Messages, turn.Messages...)
			result.Decisions = append(result.Decisions, turn.Decisions...)
		}
		return result, nil
	}()
	status, message := "completed", ""
	if runErr != nil {
		status = "failed"
		message = runErr.Error()
	}
	record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = s.DB.ExecContext(record, `UPDATE notification_rule_previews SET status=?,result=?,error=?,updated_at=? WHERE id=?`, status, mustJSON(result), message, time.Now().UnixMilli(), id)
	return err
}
