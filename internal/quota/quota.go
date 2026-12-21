// Package quota reads local CLI usage on demand and returns
// normalized usage. Tokens, account IDs and upstream bodies stay out of the
// cache, database, logs and API. The CLIs own login and token refresh.
package quota

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Claude = "claude"
	OpenAI = "openai"
	Gemini = "gemini"
)

var providers = map[string]func(Config) *Service{
	Claude: newClaude,
	OpenAI: newOpenAI,
	Gemini: newGemini,
}

func ProviderIDs() []string { return slices.Sorted(maps.Keys(providers)) }

// New creates one independent poller per provider. No credentials are read
// until Get. Only Claude needs a background sampler for daily spending.
func New(configs map[string]Config) map[string]*Service {
	services := make(map[string]*Service, len(providers))
	for id, build := range providers {
		services[id] = build(configs[id])
	}
	return services
}

// Window reports the percentage used, whether the source describes a
// rolling time window or the quota for a particular model.
type Window struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Utilization float64 `json:"utilization"`
	ResetsAt    *string `json:"resetsAt"`
	Remaining   *int64  `json:"remaining,omitempty"`
}

// Result is the /api/usage payload for one provider. Plan credits are a
// balance in provider units, separate from Claude's monetary ExtraUsage.
type Result struct {
	State      string      `json:"state"` // "ok" | "no_credentials" | "no_access" | "auth_expired" | "error"
	Stale      bool        `json:"stale"`
	FetchedAt  *time.Time  `json:"fetchedAt"`
	ExtraUsage *ExtraUsage `json:"extraUsage"`
	Windows    []Window    `json:"windows"`
	Plan       string      `json:"plan,omitempty"`
	Credits    *Credits    `json:"credits,omitempty"`
}

// Config overrides a provider's local credential file, upstream and clock
// for testing. The remaining fields configure Claude's client and history.
type Config struct {
	CredentialsPath string
	BaseURL         string
	Now             func() time.Time
	UserAgent       string
	ClaudeBin       string
	DB              *sql.DB
	AccountPath     string
}

type credentials struct {
	token     string
	expiresAt time.Time // zero when the CLI does not provide an expiry
	scope     string    // Codex account or Google Cloud project, if supplied
	command   string    // optional CLI that manages its own login
}

func (c credentials) expired(now time.Time) bool {
	return !c.expiresAt.IsZero() && !c.expiresAt.After(now)
}

var (
	errNoCredentials = errors.New("no OAuth credentials")
	errNoAccess      = errors.New("no quota access")
	errAuthExpired   = errors.New("expired OAuth credentials")
	errUnavailable   = errors.New("usage unavailable")
)

type rateLimited struct{ retryAfter time.Duration }

func (rateLimited) Error() string { return "usage rate limited" }

type Service struct {
	read        func(path string) (credentials, error)
	fetch       func(context.Context, credentials) (Result, error)
	credsPath   string
	baseURL     string
	client      *http.Client
	now         func() time.Time
	db          *sql.DB
	accountPath string

	mu           sync.Mutex
	cached       Result
	tokenFP      string
	lastAttempt  time.Time
	backoffUntil time.Time
	failures     int
	inflight     chan struct{}
}

func homePath(parts ...string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, filepath.Join(parts...))
}

func newService(cfg Config, path, baseURL string) *Service {
	if cfg.CredentialsPath != "" {
		path = cfg.CredentialsPath
	}
	if cfg.BaseURL != "" {
		baseURL = cfg.BaseURL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{
		db:          cfg.DB,
		accountPath: cfg.AccountPath,
		credsPath:   path,
		baseURL:     baseURL,
		client: &http.Client{
			// Don't forward account headers or credentials on redirects.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: cfg.Now,
	}
}

const (
	cacheTTL      = 60 * time.Second
	attemptFloor  = 10 * time.Second
	minBackoff429 = 30 * time.Second
	maxFailures   = 3
)

// Get shares the same cache and polling budget between all workspaces and
// the Claude history sampler. Force bypasses the TTL, never the rate limits.
func (s *Service) Get(ctx context.Context, force bool) Result {
	s.mu.Lock()
	c, err := s.read(s.credsPath)
	if err != nil || (c.token == "" && c.command == "") {
		s.tokenFP = ""
		s.cached = Result{State: "no_credentials"}
		s.mu.Unlock()
		return Result{State: "no_credentials"}
	}
	now := s.now()
	fp := sha256Hex(c.token + "\x00" + c.scope + "\x00" + c.command)
	if fp != s.tokenFP {
		// During a backoff we may have to wait for the first successful
		// fetch on the new account. Never carry over the previous result.
		s.cached = Result{State: "error"}
		s.failures = 0
		s.tokenFP = fp
	}
	if c.command == "" && c.expired(now) {
		s.recordFailureLocked("auth_expired")
		res := s.cached
		s.mu.Unlock()
		return res
	}
	// If another tab or the sampler is fetching the first result, let this
	// request share it instead of displaying an empty panel for a minute.
	if done := s.inflight; done != nil && s.cached.FetchedAt == nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return Result{State: "error"}
		case <-done:
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.tokenFP != fp {
				return Result{State: "error"}
			}
			return s.cached
		}
	}
	if (!force && s.cached.FetchedAt != nil && now.Sub(*s.cached.FetchedAt) < cacheTTL) ||
		now.Before(s.backoffUntil) || now.Sub(s.lastAttempt) < attemptFloor || s.inflight != nil {
		res := s.cached
		s.mu.Unlock()
		return res
	}
	s.inflight = make(chan struct{})
	s.lastAttempt = now
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	account := s.accountID()
	result, err := s.fetch(ctx, c)

	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.inflight)
	s.inflight = nil
	if s.tokenFP != fp {
		return Result{State: "error"}
	}

	var limited rateLimited
	// A CLI can change accounts without exposing the current identity.
	// Never carry its old numbers forward after a failed poll.
	if err != nil && c.command != "" {
		s.cached = Result{}
	}
	switch {
	case errors.Is(err, errNoCredentials):
		s.cached = Result{State: "no_credentials"}
	case errors.Is(err, errNoAccess):
		s.cached = Result{State: "no_access"}
	case errors.Is(err, errAuthExpired):
		s.recordFailureLocked("auth_expired")
	case errors.As(err, &limited):
		s.backoffUntil = s.now().Add(limited.retryAfter)
		s.recordFailureLocked("error")
	case err != nil:
		s.recordFailureLocked("error")
	default:
		if extra := result.ExtraUsage; extra != nil && s.db != nil && account != "" && account == s.accountID() {
			history, err := s.recordExtraUsage(ctx, account, extra, s.now())
			extra.HistoryAvailable = err == nil
			extra.Daily = history
			if err != nil {
				slog.Warn("saving extra usage history failed")
			}
		}
		fetchedAt := s.now()
		result.State = "ok"
		result.FetchedAt = &fetchedAt
		s.cached = result
		s.failures = 0
	}
	return s.cached
}

// request is shared by every provider. Never surface request details,
// network errors or upstream error bodies, which may contain secrets.
func (s *Service) request(ctx context.Context, token, method, path string, body io.Reader, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, body)
	if err != nil {
		return nil, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errUnavailable
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		const maxBody = 1 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		if err != nil || len(data) > maxBody {
			return nil, errUnavailable
		}
		return data, nil
	case http.StatusUnauthorized:
		return nil, errAuthExpired
	case http.StatusForbidden:
		return nil, errNoAccess
	case http.StatusTooManyRequests:
		return nil, rateLimited{parseRetryAfter(resp.Header.Get("Retry-After"))}
	default:
		return nil, errUnavailable
	}
}

func parseRetryAfter(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || time.Duration(secs)*time.Second < minBackoff429 {
		return minBackoff429
	}
	return time.Duration(secs) * time.Second
}

func (s *Service) recordFailureLocked(state string) {
	s.failures++
	if s.failures >= maxFailures {
		s.cached = Result{}
	}
	s.cached.State = state
	s.cached.Stale = s.cached.FetchedAt != nil
}

func sha256Hex(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
