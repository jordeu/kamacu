package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

func newClaude(cfg Config) *Service {
	if cfg.AccountPath == "" && cfg.CredentialsPath == "" {
		cfg.AccountPath = homePath(".claude.json")
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "claude-code/" + DetectVersion(cfg.ClaudeBin)
	}
	s := newService(cfg, homePath(".claude", ".credentials.json"), "https://api.anthropic.com")
	s.read = func(path string) (credentials, error) {
		token, expiry, err := readCredentials(path)
		return credentials{token: token, expiresAt: expiry}, err
	}
	s.fetch = func(ctx context.Context, c credentials) (Result, error) {
		body, err := s.request(ctx, c.token, http.MethodGet, "/api/oauth/usage", nil, map[string]string{
			"anthropic-beta": "oauth-2025-04-20",
			"User-Agent":     cfg.UserAgent,
		})
		if err != nil {
			return Result{}, err
		}
		windows, err := normalizeWindows(body)
		return Result{Windows: windows, ExtraUsage: normalizeExtraUsage(body)}, err
	}
	return s
}

// credsFile decodes ONLY the two fields Kamacu needs. The file also carries
// unrelated mcpOAuth third-party secrets — never decode, hold, or log the rest.
type credsFile struct {
	ClaudeAiOauth struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   int64  `json:"expiresAt"` // epoch MILLISECONDS (verified: 1781238586291)
	} `json:"claudeAiOauth"`
}

// readCredentials extracts the access token and its expiry from the claude
// credentials file at path. Called fresh on every poll — claude rewrites the
// file constantly and rotates the token (~8h), so caching it would go stale.
func readCredentials(path string) (token string, expiresAt time.Time, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", time.Time{}, errNoCredentials
	}
	var c credsFile
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", time.Time{}, errNoCredentials
	}
	if c.ClaudeAiOauth.AccessToken == "" {
		return "", time.Time{}, errNoCredentials
	}
	return c.ClaudeAiOauth.AccessToken, time.UnixMilli(c.ClaudeAiOauth.ExpiresAt), nil
}

// usageWindow is the lenient per-window upstream shape. Pointer fields:
// resets_at CAN be null and whole windows CAN be null (both observed live).
type usageWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
}

// windowOrder is the fixed preference order (D-75 — rows must not jump
// between polls); windowLabels carries the full short names (D-74).
var windowOrder = [...]string{"five_hour", "seven_day", "seven_day_opus", "seven_day_sonnet"}

var windowLabels = map[string]string{
	"five_hour":        "5h",
	"seven_day":        "7d",
	"seven_day_opus":   "Opus",
	"seven_day_sonnet": "Sonnet",
}

// normalizeWindows decodes the upstream usage body into ordered windows:
// known keys first in preference order, then remaining keys alphabetically
// with raw-key labels (D-74 passthrough). Whole-null windows, keys whose
// shape lacks utilization, and the separately decoded extra_usage block are skipped.
func normalizeWindows(body []byte) ([]Window, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	delete(m, "extra_usage")

	var out []Window
	emit := func(key string) {
		raw, ok := m[key]
		if !ok {
			return
		}
		delete(m, key)
		var uw usageWindow
		if err := json.Unmarshal(raw, &uw); err != nil || uw.Utilization == nil {
			return // null window, noise key, or non-window shape
		}
		label, ok := windowLabels[key]
		if !ok {
			label = key // raw-key passthrough for future windows
		}
		out = append(out, Window{
			Key:         key,
			Label:       label,
			Utilization: *uw.Utilization,
			ResetsAt:    uw.ResetsAt,
		})
	}

	for _, k := range windowOrder {
		emit(k)
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		rest = append(rest, k)
	}
	sort.Strings(rest)
	for _, k := range rest {
		emit(k)
	}
	return out, nil
}

// fallbackClaudeVersion pins a known-good claude version for the User-Agent
// when probing fails. claude --version output 2026-06-12; bump
// opportunistically — the UA bucket is load-bearing for rate limits.
const fallbackClaudeVersion = "2.1.174"

var versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// DetectVersion probes `claude --version` (the -claude-bin flag value, or
// "claude" on PATH) with a 5s timeout and returns the leading semver token
// of its stdout. Any failure — missing binary, timeout, parse miss — yields
// the pinned fallback. Called once per process from New.
func DetectVersion(claudeBin string) string {
	bin := claudeBin
	if bin == "" {
		p, err := exec.LookPath("claude")
		if err != nil {
			return fallbackClaudeVersion
		}
		bin = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return fallbackClaudeVersion
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 || !versionRe.MatchString(fields[0]) {
		return fallbackClaudeVersion
	}
	return fields[0]
}
