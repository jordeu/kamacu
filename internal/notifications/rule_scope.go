package notifications

import (
	"context"
	"slices"
)

func (set RuleSet) forBoard(projectID int64, boardKey string) RuleSet {
	rules := []NotificationRule{}
	for _, r := range set.Rules {
		if r.Enabled && r.Matches(projectID, boardKey) {
			rules = append(rules, r)
		}
	}
	set.Rules = rules
	return set
}

type ruleGroup struct {
	rules    RuleSet
	subjects []AgentSubject
}

// Subjects can share a model call only if the exact same instructions apply.
func (s *Service) ruleGroups(ctx context.Context, snapshot AgentSnapshot) ([]ruleGroup, error) {
	sets := map[string]RuleSet{"": snapshot.Rules, snapshot.Rules.ID: snapshot.Rules}
	type groupKey struct {
		setID     string
		projectID int64
	}
	indexes := map[groupKey]int{}
	var groups []ruleGroup
	for _, subject := range snapshot.Subjects {
		id := ""
		// Multiple versions of the same thread share one current evidence receipt.
		// A newly collected update wakes that thread under its captured policy.
		var newest int64
		for _, raw := range subject.Notifications {
			if raw.ID > newest {
				newest = raw.ID
				id = raw.CapturedRules
			}
		}
		set, ok := sets[id]
		if !ok {
			var err error
			if set, err = s.RuleSet(ctx, id); err != nil {
				return nil, err
			}
			sets[id] = set
		}
		set = set.forBoard(subject.ProjectID, subject.BoardKey)
		key := groupKey{setID: set.ID}
		if slices.ContainsFunc(set.Rules, func(r NotificationRule) bool { return r.BoardID() != 0 }) {
			key.projectID = subject.ProjectID
		}
		i, ok := indexes[key]
		if !ok {
			i = len(groups)
			indexes[key] = i
			groups = append(groups, ruleGroup{rules: set})
		}
		groups[i].subjects = append(groups[i].subjects, subject)
	}
	return groups, nil
}
