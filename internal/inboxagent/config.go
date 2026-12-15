// Package inboxagent applies explicit user rules to existing Inbox messages.
package inboxagent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"kamacu/internal/monitor"
	"kamacu/internal/store"
)

var ErrChanged = errors.New("inbox agent settings changed; refresh and try again")
var ErrUnavailable = errors.New("choose an inbox model and enable at least one inbox rule")

type Rule struct {
	store.AutomationScope
	ID      string `json:"id"`
	Text    string `json:"text"`
	Enabled bool   `json:"enabled"`
}
type Config struct {
	RepliesPaused      bool   `json:"replies_paused"`
	SnoozeReviewPaused bool   `json:"snooze_review_paused"`
	ProfileID          *int64 `json:"profile_id"`
	Revision           int64  `json:"revision"`
	ContextBytes       int    `json:"context_bytes"`
	OutputTokens       int    `json:"output_tokens"`
	TimeoutSeconds     int    `json:"timeout_seconds"`
	Rules              []Rule `json:"rules"`
}

func (s *Service) Config(ctx context.Context) (Config, error) {
	var c Config
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT profile_id,revision,context_bytes,output_tokens,timeout_seconds,rules,replies_paused,snooze_review_paused FROM inbox_agent_settings WHERE id=1`).Scan(&c.ProfileID, &c.Revision, &c.ContextBytes, &c.OutputTokens, &c.TimeoutSeconds, &raw, &c.RepliesPaused, &c.SnoozeReviewPaused)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c.Rules)
	}
	return c, err
}
func (s *Service) SaveConfig(ctx context.Context, c Config) (Config, error) {
	if c.ContextBytes < 64000 || c.ContextBytes > 8000000 || c.OutputTokens < 1024 || c.OutputTokens > 64000 || c.TimeoutSeconds < 30 || c.TimeoutSeconds > 900 {
		return c, errors.New("inbox model limits are outside supported ranges")
	}
	saved, err := s.Config(ctx)
	if err != nil {
		return c, err
	}
	if c.Revision != saved.Revision {
		return c, ErrChanged
	}
	if err := prepareRules(ctx, s.DB, c.Rules, saved.Rules); err != nil {
		return c, err
	}
	if c.Rules == nil {
		c.Rules = []Rule{}
	}
	if c.ProfileID != nil {
		if _, err := s.profile(ctx, *c.ProfileID); err != nil {
			return c, errors.New("inbox model profile is unavailable")
		}
	}
	raw, _ := json.Marshal(c.Rules)
	r, err := s.DB.ExecContext(ctx, `UPDATE inbox_agent_settings SET profile_id=?,revision=revision+1,context_bytes=?,output_tokens=?,timeout_seconds=?,rules=?,replies_paused=?,snooze_review_paused=? WHERE id=1 AND revision=?`, c.ProfileID, c.ContextBytes, c.OutputTokens, c.TimeoutSeconds, string(raw), c.RepliesPaused, c.SnoozeReviewPaused, c.Revision)
	if err != nil {
		return c, err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return c, ErrChanged
	}
	return s.Config(ctx)
}
func (s *Service) profile(ctx context.Context, id int64) (monitor.Profile, error) {
	profiles, err := monitor.ListProfiles(ctx, s.DB)
	if err != nil {
		return monitor.Profile{}, err
	}
	for _, p := range profiles {
		if p.ID == id {
			return p, nil
		}
	}
	return monitor.Profile{}, sql.ErrNoRows
}
func enabled(c Config) bool {
	for _, r := range c.Rules {
		if r.Enabled {
			return true
		}
	}
	return false
}

func prepareRules(ctx context.Context, db store.BoardReader, rules, previous []Rule) error {
	if len(rules) > 100 {
		return errors.New("at most 100 inbox rules")
	}
	scopes := make(map[string]store.AutomationScope, len(previous))
	for _, r := range previous {
		scopes[r.ID] = r.AutomationScope
	}
	seen := map[string]bool{}
	for i := range rules {
		r := &rules[i]
		if err := r.Bind(ctx, db, scopes[r.ID]); err != nil {
			return err
		}
		r.Text = strings.TrimSpace(r.Text)
		if r.ID == "" {
			r.ID = "I-" + uuid.NewString()
		}
		if seen[r.ID] || len(r.ID) > 100 || r.Text == "" || len(r.Text) > 8000 || !utf8.ValidString(r.Text) {
			return errors.New("rules require unique IDs and nonempty text up to 8000 bytes")
		}
		seen[r.ID] = true
	}
	return nil
}
