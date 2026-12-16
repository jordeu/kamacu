package inboxagent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/monitor"
)

func (s *Service) assessmentInput(ctx context.Context, c Config, q inbox.Question) (json.RawMessage, string, string, error) {
	source := json.RawMessage(`[]`)
	if s.Evidence != nil {
		var err error
		source, err = s.Evidence(ctx, q)
		if err != nil {
			return nil, "", "", err
		}
	} else if q.Origin == "notification" {
		return nil, "", "", errors.New("notification evidence is unavailable")
	}
	history, err := s.Inbox.History(ctx, q.ID, 0)
	if err != nil {
		return nil, "", "", err
	}
	snapshot := jsonText(map[string]any{"message": q, "history": history.Items, "history_has_more": history.HasMore, "source": source})
	prompt := instructions + "\nEnabled rules:\n" + jsonText(c.Rules) + "\nCaptured input:\n" + snapshot
	if len(prompt) > c.ContextBytes {
		return nil, "", "", errors.New("inbox message and evidence exceed the context budget")
	}
	return source, snapshot, prompt, nil
}

func (s *Service) assess(ctx context.Context, p monitor.Profile, c Config, q inbox.Question, snapshot, prompt string) (Decision, error) {
	var decision Decision
	_, err := s.Model.GenerateValidatedJSON(ctx, p, prompt, decisionSchema(), func(raw []byte) error {
		var d Decision
		if err := decode(raw, &d); err != nil {
			return err
		}
		// Some models echo the selected button label into the text field.
		// Collapse only an exact match, before validation and any quote repair.
		if d.Outcome == "reply" && d.OptionID != "" && d.Answer != "" {
			for _, option := range q.Options {
				if option.ID == d.OptionID && option.Label == d.Answer {
					d.Answer = ""
					break
				}
			}
		}
		decision = d
		return validate(d, c, q, snapshot)
	})
	return decision, err
}

type Preview struct {
	Revision int64    `json:"revision"`
	Message  string   `json:"message"`
	Decision Decision `json:"decision"`
}

func (s *Service) Preview(ctx context.Context, id string, rules []Rule, board int64) (Preview, error) {
	var result Preview
	if len(rules) > 100 {
		return result, errors.New("at most 100 inbox rules")
	}
	if id == "" {
		err := s.DB.QueryRowContext(ctx, `SELECT q.id FROM inbox_questions q
    WHERE q.status='pending' AND q.publishing=0 AND q.hidden=0 AND q.snoozed_until IS NULL AND q.reason!='operational_failure'
    AND (q.origin IN ('agent','notification') OR (q.origin='observer' AND (q.delivery_mode IN ('text','claude_question') OR q.kind='completion')))
    AND q.automation='{}'
    AND (?=0 OR EXISTS(SELECT 1 FROM automation_message_scope WHERE question_id=q.id AND project_id=?))
    ORDER BY q.created_at DESC,q.id DESC LIMIT 1`, board, board).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return result, errors.New("no pending example in this scope")
		}
		if err != nil {
			return result, err
		}
	}
	q, err := s.Inbox.Get(ctx, id)
	if err != nil {
		return result, err
	}
	if !eligible(q) || (q.Automation != nil && !canRecheck(q)) || board != 0 && q.AutomationProjectID != board {
		result.Message = q.Question
		result.Decision = Decision{Outcome: "skip", Reason: "This example is outside the rule’s scope or is ineligible for automatic replies."}
		return result, nil
	}
	c, err := s.Config(ctx)
	if err != nil {
		return result, err
	}
	if err := prepareRules(ctx, s.DB, rules, c.Rules); err != nil {
		return result, err
	}
	c.Rules = rules
	return s.previewRules(ctx, q, c)
}

var ErrMessageChanged = errors.New("This message changed. Review the latest version before checking again.")

func canRecheck(q inbox.Question) bool {
	return q.Automation != nil && q.Automation.Status == "failed" &&
		q.AnswerSource != "inbox_agent" && q.DeliveryStatus != "uncertain" && q.SnoozedUntil == nil
}

// Recheck previews the saved rules without claiming a decision or sending a reply.
func (s *Service) Recheck(ctx context.Context, id string, revision int64) (Preview, error) {
	q, err := s.Inbox.Get(ctx, id)
	if err != nil {
		return Preview{}, err
	}
	if q.Revision != revision || !eligible(q) || !canRecheck(q) {
		return Preview{}, ErrMessageChanged
	}
	c, err := s.Config(ctx)
	if err != nil {
		return Preview{}, err
	}
	return s.previewRules(ctx, q, c)
}

func (s *Service) previewRules(ctx context.Context, q inbox.Question, c Config) (Preview, error) {
	result := Preview{Message: q.Question, Revision: q.Revision}
	c.Rules = applicableRules(c.Rules, q.AutomationProjectID, q.AutomationBoardKey)
	if len(c.Rules) == 0 {
		result.Decision = Decision{Outcome: "skip", Reason: "No enabled reply rule applies to this message."}
		return result, nil
	}
	if c.ProfileID == nil || s.Model == nil {
		return result, ErrUnavailable
	}
	p, err := s.profile(ctx, *c.ProfileID)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	// Exclude rejected proposals from the evidence for the fresh assessment.
	q.Automation = nil
	_, snapshot, prompt, err := s.assessmentInput(ctx, c, q)
	if err != nil {
		return result, err
	}
	ctx = monitor.WithGenerationOptions(ctx, monitor.GenerationOptions{OutputTokens: c.OutputTokens, Timeout: time.Duration(c.TimeoutSeconds) * time.Second})
	result.Decision, err = s.assess(ctx, p, c, q, snapshot, prompt)
	if errors.Is(err, ErrEvidenceQuote) {
		result.Decision, err = s.correctEvidence(ctx, p, c, q, snapshot, prompt, result.Decision)
	}
	if err != nil {
		return result, err
	}
	if err := s.current(ctx, c, p); err != nil {
		return result, err
	}
	latest, err := s.Inbox.Get(ctx, q.ID)
	if err != nil {
		return result, err
	}
	if latest.Revision != q.Revision || !eligible(latest) || latest.AutomationBoardKey != q.AutomationBoardKey {
		return result, ErrMessageChanged
	}
	if result.Decision.OptionID != "" {
		for _, o := range q.Options {
			if o.ID == result.Decision.OptionID {
				result.Decision.Answer = o.Label
			}
		}
	}
	return result, nil
}
