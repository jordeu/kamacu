package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Credits are Codex credits, not cents. Some plans report availability or
// unlimited access without a numeric balance.
type Credits struct {
	HasCredits bool     `json:"hasCredits"`
	Unlimited  bool     `json:"unlimited"`
	Balance    *float64 `json:"balance"`
}

func newOpenAI(cfg Config) *Service {
	path := homePath(".codex", "auth.json")
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		path = filepath.Join(dir, "auth.json")
	}
	s := newService(cfg, path, "https://chatgpt.com")
	s.read = readCodexCredentials
	s.fetch = func(ctx context.Context, c credentials) (Result, error) {
		headers := map[string]string{}
		if c.scope != "" {
			headers["ChatGPT-Account-Id"] = c.scope
		}
		body, err := s.request(ctx, c.token, http.MethodGet, "/backend-api/wham/usage", nil, headers)
		if err != nil {
			return Result{}, err
		}
		return normalizeOpenAI(body, s.now())
	}
	return s
}

func readCodexCredentials(path string) (credentials, error) {
	var file struct {
		Mode   string `json:"auth_mode"`
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &file) != nil || strings.EqualFold(file.Mode, "apikey") || file.Tokens.AccessToken == "" {
		return credentials{}, errNoCredentials
	}
	return credentials{token: file.Tokens.AccessToken, scope: file.Tokens.AccountID}, nil
}

type codexWindow struct {
	Used       *float64 `json:"used_percent"`
	Seconds    int64    `json:"limit_window_seconds"`
	ResetAt    int64    `json:"reset_at"`
	ResetAfter *int64   `json:"reset_after_seconds"`
}

type codexLimit struct {
	Primary   *codexWindow `json:"primary_window"`
	Secondary *codexWindow `json:"secondary_window"`
}

func normalizeOpenAI(body []byte, now time.Time) (Result, error) {
	var payload struct {
		Plan    string          `json:"plan_type"`
		Limit   codexLimit      `json:"rate_limit"`
		Credits json.RawMessage `json:"credits"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, err
	}
	res := Result{Plan: payload.Plan, Credits: normalizeCredits(payload.Credits)}
	for i, w := range []*codexWindow{payload.Limit.Primary, payload.Limit.Secondary} {
		if w == nil || w.Used == nil || *w.Used < 0 {
			continue
		}
		// Primary can be a weekly window on some plans. Prefer the actual
		// duration to guessing based on the position of the window.
		key, label := "primary", "Primary"
		if i == 1 {
			key, label = "secondary", "Secondary"
		}
		switch {
		case w.Seconds == 5*3600:
			key, label = "five_hour", "5h"
		case w.Seconds == 7*86400:
			key, label = "seven_day", "7d"
		case w.Seconds > 0 && w.Seconds%86400 == 0:
			label = fmt.Sprintf("%dd", w.Seconds/86400)
		case w.Seconds > 0 && w.Seconds%3600 == 0:
			label = fmt.Sprintf("%dh", w.Seconds/3600)
		case w.Seconds > 0 && w.Seconds%60 == 0:
			label = fmt.Sprintf("%dm", w.Seconds/60)
		}
		reset := w.ResetAt
		if reset == 0 && w.ResetAfter != nil && *w.ResetAfter >= 0 {
			reset = now.Unix() + *w.ResetAfter
		}
		window := Window{Key: key, Label: label, Utilization: *w.Used}
		if reset > 0 {
			iso := time.Unix(reset, 0).UTC().Format(time.RFC3339)
			window.ResetsAt = &iso
		}
		res.Windows = append(res.Windows, window)
	}
	if len(res.Windows) == 0 && res.Credits == nil && res.Plan == "" {
		return Result{}, errUnavailable
	}
	return res, nil
}

func normalizeCredits(raw json.RawMessage) *Credits {
	var credits struct {
		HasCredits *bool           `json:"has_credits"`
		Unlimited  bool            `json:"unlimited"`
		Balance    json.RawMessage `json:"balance"`
	}
	if json.Unmarshal(raw, &credits) != nil {
		return nil
	}
	c := &Credits{Unlimited: credits.Unlimited}
	if credits.HasCredits != nil {
		c.HasCredits = *credits.HasCredits
	}
	// The API can encode balances as decimal strings or JSON numbers.
	var amount json.Number
	if json.Unmarshal(credits.Balance, &amount) == nil {
		if n, err := amount.Float64(); err == nil {
			c.Balance = &n
		}
	}
	if credits.HasCredits == nil && !c.Unlimited && c.Balance == nil {
		return nil
	}
	return c
}
