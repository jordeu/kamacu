package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func newGemini(cfg Config) *Service {
	path := homePath(".gemini", "oauth_creds.json")
	if dir := os.Getenv("GEMINI_CLI_HOME"); dir != "" {
		path = filepath.Join(dir, ".gemini", "oauth_creds.json")
	}
	s := newService(cfg, path, "https://cloudcode-pa.googleapis.com")
	s.read = func(path string) (credentials, error) {
		return readGeminiCredentials(path, cfg.BaseURL == "" && cfg.CredentialsPath == "")
	}
	s.fetch = s.fetchGemini
	return s
}

func readGeminiCredentials(path string, allowCLI bool) (credentials, error) {
	project := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
	if project == "" {
		project = strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT_ID"))
	}
	// Match Gemini CLI's explicit Code Assist access-token override. Never
	// run gcloud, refresh a token or read an unrelated Google account.
	useGCA, _ := strconv.ParseBool(os.Getenv("GOOGLE_GENAI_USE_GCA"))
	if token := os.Getenv("GOOGLE_CLOUD_ACCESS_TOKEN"); useGCA && token != "" {
		return credentials{token: token, scope: project}, nil
	}
	var file struct {
		AccessToken string `json:"access_token"`
		ExpiryDate  *int64 `json:"expiry_date"`
	}
	c := credentials{scope: project}
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &file) == nil {
		c.token = file.AccessToken
		if file.ExpiryDate != nil {
			c.expiresAt = time.UnixMilli(*file.ExpiryDate)
		}
	}
	// An explicit Code Assist project with a login takes precedence.
	// Only discover a CLI on the server when using production defaults.
	if allowCLI && (c.token == "" || project == "") {
		if bin, err := exec.LookPath("agy"); err == nil && filepath.IsAbs(bin) {
			c.command = bin
		}
	}
	if c.token == "" && c.command == "" {
		return credentials{}, errNoCredentials
	}
	return c, nil
}

func (s *Service) fetchGemini(ctx context.Context, c credentials) (Result, error) {
	if c.command != "" {
		res, err := fetchAntigravity(ctx, c.command)
		if !errors.Is(err, errNoCredentials) || c.token == "" {
			return res, err
		}
		if c.expired(s.now()) {
			return Result{}, errAuthExpired
		}
	}
	project := c.scope
	if project == "" {
		// Discover an existing assignment. Never onboard the user or
		// create a project.
		metadata := strings.NewReader(`{"metadata":{"ideType":"IDE_UNSPECIFIED","platform":"PLATFORM_UNSPECIFIED","pluginType":"GEMINI"}}`)
		body, err := s.request(ctx, c.token, http.MethodPost, "/v1internal:loadCodeAssist", metadata, nil)
		if err != nil {
			return Result{}, err
		}
		var info struct {
			Project    string            `json:"cloudaicompanionProject"`
			Ineligible []json.RawMessage `json:"ineligibleTiers"`
		}
		if err := json.Unmarshal(body, &info); err != nil {
			return Result{}, err
		}
		project = strings.TrimSpace(info.Project)
		if project == "" {
			if len(info.Ineligible) > 0 {
				return Result{}, errNoAccess
			}
			return Result{}, errNoCredentials
		}
	}
	req, err := json.Marshal(map[string]string{"project": project})
	if err != nil {
		return Result{}, err
	}
	body, err := s.request(ctx, c.token, http.MethodPost, "/v1internal:retrieveUserQuota", bytes.NewReader(req), nil)
	if err != nil {
		return Result{}, err
	}
	return normalizeGemini(body)
}

func normalizeGemini(body []byte) (Result, error) {
	var payload struct {
		Buckets []json.RawMessage `json:"buckets"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, err
	}
	var res Result
	for _, raw := range payload.Buckets {
		var bucket struct {
			Model     string          `json:"modelId"`
			TokenType string          `json:"tokenType"`
			Fraction  *float64        `json:"remainingFraction"`
			Amount    json.RawMessage `json:"remainingAmount"`
			ResetTime string          `json:"resetTime"`
		}
		if json.Unmarshal(raw, &bucket) != nil || bucket.Model == "" || bucket.Fraction == nil ||
			*bucket.Fraction < 0 || *bucket.Fraction > 1 {
			continue
		}
		w := Window{
			Key:         bucket.Model,
			Label:       bucket.Model,
			Utilization: 100 - *bucket.Fraction*100,
		}
		if bucket.TokenType != "" {
			w.Key += ":" + bucket.TokenType
			if bucket.TokenType != "REQUESTS" {
				w.Label += " · " + strings.ToLower(bucket.TokenType)
			}
		}
		var amount json.Number
		if json.Unmarshal(bucket.Amount, &amount) == nil {
			if n, err := amount.Int64(); err == nil && n >= 0 {
				w.Remaining = &n
			}
		}
		w.ResetsAt = geminiReset(bucket.ResetTime)
		res.Windows = append(res.Windows, w)
	}
	if len(res.Windows) == 0 {
		return Result{}, errUnavailable
	}
	sort.Slice(res.Windows, func(i, j int) bool { return res.Windows[i].Key < res.Windows[j].Key })
	return res, nil
}

func geminiReset(raw string) *string {
	reset, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil
	}
	iso := reset.UTC().Format(time.RFC3339)
	return &iso
}
