package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
)

const defaultBase = "http://127.0.0.1:7333"
const maxBodyBytes = 1 << 20

var errResponseTooLarge = errors.New("kamacu bridge: response exceeds")

// The CLI, never tool arguments, supplies the app URL and launch credentials.
type bridge struct {
	base          string
	token         string
	telegramToken string
	bodyLimit     int64
	client        *http.Client
	taskID        int64
	sessionID     string
	readOnly      bool
	notification  bool
	// A non-nil selection starts with false values. Registration marks the
	// requested tools it actually exposed so invalid names fail at startup.
	selection map[string]bool
	limit     *rate.Limiter
	inFlight  chan struct{}
}

func newBridgeFromEnv() (*bridge, error) {
	base := os.Getenv("KAMACU_HOOK_BASE")
	if base == "" {
		base = defaultBase
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("invalid KAMACU_HOOK_BASE: use an absolute HTTP(S) URL without credentials, query or fragment")
	}
	taskID, sessionID := feedbackIdentityFromEnv()
	return &bridge{
		base: strings.TrimRight(base, "/"), taskID: taskID, sessionID: sessionID,
		token:         os.Getenv("KAMACU_HOOK_TOKEN"),
		telegramToken: os.Getenv("KAMACU_TELEGRAM_BOT_TOKEN"),
		client:        &http.Client{Timeout: 10 * time.Second},
	}, nil
}

// Some routes wait for worktree provisioning, model responses or GitHub.
// Copy the client so a long call never changes concurrent calls' deadlines.
func (b *bridge) withTimeout(timeout time.Duration) *bridge {
	long := *b
	client := *b.client
	client.Timeout = timeout
	long.client = &client
	return &long
}

func (b *bridge) withLimit(limit int64) *bridge {
	bounded := *b
	bounded.bodyLimit = limit
	return &bounded
}

func (b *bridge) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := b.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	return b.send(req)
}

func (b *bridge) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, body)
	if err != nil {
		return nil, fmt.Errorf("kamacu bridge: build %s request: %w", method, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Kamacu-Token", b.token)
	if b.notification {
		req.Header.Set("X-Kamacu-Client", "notification")
	} else {
		req.Header.Set("X-Kamacu-Client", "mcp")
	}
	route, _, _ := strings.Cut(path, "?")
	monitor := route == "/api/inbox/pending/changes" || (strings.HasPrefix(route, "/api/inbox/") && req.URL.Query().Get("pending") == "1")
	policyUpdate := route == "/api/context/policy" && method == http.MethodPut
	if strings.HasPrefix(path, "/api/agent-feedback/") || ((monitor || policyUpdate) && b.sessionID != "") {
		req.Header.Set("X-Kamacu-Task-ID", fmt.Sprint(b.taskID))
		req.Header.Set("X-Kamacu-Session-ID", b.sessionID)
	}
	return req, nil
}

func (b *bridge) send(req *http.Request) (*http.Response, error) {
	// A redirect could send our custom token or a write to another endpoint.
	client := *b.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

func (b *bridge) call(ctx context.Context, method, path string, body io.Reader) (*mcp.CallToolResult, error) {
	resp, err := b.do(ctx, method, path, body)
	if err != nil {
		return nil, fmt.Errorf("kamacu bridge: %w", err)
	}
	defer resp.Body.Close()
	data, err := b.readBody(resp, path)
	if err != nil {
		return nil, err
	}
	return textResult(string(data)), nil
}

func (b *bridge) readBody(resp *http.Response, path string) ([]byte, error) {
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}
	limit := max(b.bodyLimit, int64(maxBodyBytes))
	if path == "/api/agent-feedback/list" {
		limit = 4 << 20
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("kamacu %s %s: read body: %w", resp.Request.Method, path, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w %d bytes. Narrow the request or use smaller pages where available", errResponseTooLarge, limit)
	}
	return data, nil
}

func (b *bridge) checkStatus(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("kamacu HTTP %d: %w", resp.StatusCode, err)
	}
	message := strings.TrimSpace(string(data))
	if len(data) > limit {
		message = string(data[:limit]) + " (truncated)"
	}
	if token, ok := strings.CutPrefix(resp.Request.Header.Get("Authorization"), "Bearer "); ok && token != "" {
		message = strings.ReplaceAll(message, token, "[redacted]")
	}
	if resp.StatusCode == http.StatusUnauthorized && resp.Request.Header.Get("Authorization") == "" {
		message += " Check the MCP launcher's KAMACU_HOOK_TOKEN for this Kamacu instance."
	}
	return fmt.Errorf("kamacu %s %s: HTTP %d: %s", resp.Request.Method, resp.Request.URL.EscapedPath(), resp.StatusCode, message)
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
