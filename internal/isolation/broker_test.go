package isolation

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelBoundary(t *testing.T) {
	for _, tc := range []struct{ engine, path, host, payload string }{
		{"claude", "/v1/messages?beta=true", "api.anthropic.com", `"max_tokens":50000,"messages":[{"role":"user","content":"ping"}]`},
		{"codex", "/v1/responses", "api.openai.com", `"input":"ping","store":true,"tools":[{"type":"namespace","tools":[{"type":"function","parameters":{"properties":{"file_id":{}}}}]}]`},
		{"pi", "/v1/chat/completions", "api.openai.com", `"messages":[],"store":true`},
		{"opencode", "/v1/chat/completions", "api.openai.com", `"messages":[],"max_completion_tokens":70000`},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			c := connections{Engine: tc.engine, Key: "server-side", Model: "demo"}
			r := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"demo",`+tc.payload+`}`))
			r.Host = "other.invalid"
			for _, name := range []string{"Authorization", "X-Api-Key", "Cookie", "OpenAI-Organization", "OpenAI-Project", "X-Forwarded-For"} {
				r.Header.Set(name, "guest-value")
			}
			req, err := modelRequest(c, r)
			if err != nil {
				t.Fatal(err)
			}
			if req.URL.Scheme != "https" || req.URL.Host != tc.host || req.URL.RawQuery != "" || req.Host == "other.invalid" {
				t.Fatal("destination controlled by guest")
			}
			if strings.Contains(fmt.Sprint(req.Header), "guest-value") {
				t.Fatal("forwarded guest headers")
			}
			var data map[string]any
			if err = json.NewDecoder(req.Body).Decode(&data); err != nil {
				t.Fatal(err)
			}
			if tc.engine == "claude" {
				if req.Header.Get("x-api-key") != c.Key || data["max_tokens"] != float64(16384) {
					t.Fatalf("invalid Anthropic request")
				}
			} else if req.Header.Get("Authorization") != "Bearer "+c.Key || data["store"] != false {
				t.Fatal("missing host authentication or no-store policy")
			}
		})
	}
	c := connections{Engine: "codex", Model: "demo", Key: "private"}
	for _, extra := range []string{
		`"model":"wrong"`, `"previous_response_id":"resp_shared"`, `"conversation":"shared"`, `"background":true`,
		`"input":[{"type":"item_reference","id":"previous"}]`, `"input":[{"type":"input_file","file_id":"f"}]`,
		`"input":[{"content":[{"image_url":"https://other.invalid/file"}]}]`, `"input":[{"file_url":"file:any"}]`,
		`"tools":[{"type":"namespace","tools":[{"type":"web_search"}]}]`,
		`"tools":[{"type":"mcp","server_url":"https://other.invalid/"}]`,
		`"tools":[{"type":"web_search"}]`, `"tools":[{"type":"file_search"}]`,
	} {
		r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"demo",`+extra+`}`))
		if _, err := modelRequest(c, r); err == nil {
			t.Error("allowed", extra)
		}
	}
	for _, path := range []string{"/v1/files", "/v1/responses?id=1", "/v1/responses/", "https://other.invalid/v1/responses", "/v1/%72esponses", "/v1/chat/completions"} {
		if _, err := modelRequest(c, httptest.NewRequest("POST", path, strings.NewReader(`{"model":"demo"}`))); err == nil {
			t.Error("allowed", path)
		}
	}
}

func TestLinkedCommands(t *testing.T) {
	for _, line := range []string{"gh pr checks 4 --json name,state", "gh pr view 4 --json number,state,headRefOid", "aws sts get-caller-identity --profile staging", "aws s3api list-objects-v2 --profile staging --bucket demo --prefix folder/"} {
		words := strings.Fields(line)
		op, ok := parseArgs(words[0], words[1:])
		if !ok {
			t.Fatal(line)
		}
		var buf bytes.Buffer
		if err := writeFrame(&buf, op, 4096); err != nil {
			t.Fatal(err)
		}
		if got, err := readOperation(&buf); err != nil || got != op {
			t.Errorf("%s: %+v %v", line, got, err)
		}
	}
	for _, line := range []string{"gh auth token", "gh api /user", "gh pr checks 4 --json name,state --repo other/project", "gh pr view 4 --json body", "git fetch", "docker ps", "aws configure export-credentials", "aws sts get-caller-identity --profile production", "aws sts get-caller-identity --profile staging --endpoint-url https://other.invalid/"} {
		words := strings.Fields(line)
		if _, ok := parseArgs(words[0], words[1:]); ok {
			t.Error("unsupported command allowed", line)
		}
	}
	for _, data := range []string{
		`{"v":1,"op":"aws.identity","profile":"staging","extra":""}`,
		`{"v":1,"op":"aws.identity","Profile":"staging"}`,
		`{"v":1,"op":"aws.identity","profile":"staging","profile":"staging"}`,
		`{"v":1,"op":"aws.identity","profile":"staging"} {}`,
		`{"v":1,"op":"aws.identity","profile":"other"}`,
		`{"v":1,"op":"github.pullRequest.view","pr":0}`,
		`{"v":1,"op":"exec","argv":["git"]}`, strings.Repeat("x", 4097), ""} {
		frame := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
		if _, err := readOperation(bytes.NewReader(append(frame, data...))); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
}

func TestPackageDownload(t *testing.T) {
	var c connections
	data := []byte("pinned content")
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := json.Unmarshal([]byte(`{"packages":[{"name":"npm/demo.tgz","url":"https://registry.npmjs.org/demo/-/demo.tgz","sha256":"`+sum+`"}]}`), &c); err != nil {
		t.Fatal(err)
	}
	n := 0
	m := New(t.Context(), nil, "")
	m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.URL.Host != "registry.npmjs.org" {
			t.Fatal("unexpected package request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	dir := t.TempDir()
	if err := m.packages(t.Context(), dir, c); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, c.Packages[0].Name)); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	c.Packages[0].Sum = strings.Repeat("0", 64)
	if err := m.packages(t.Context(), t.TempDir(), c); err == nil {
		t.Error("accepted a digest mismatch")
	}
	for _, target := range []string{"http://registry.npmjs.org/demo", "https://registry.npmjs.org.other.invalid/x", "https://user@registry.npmjs.org/x", "https://registry.npmjs.org/x?token=value", "https://localhost/a"} {
		c.Packages[0].URL = target
		if err := m.packages(t.Context(), t.TempDir(), c); err == nil {
			t.Error("allowed", target)
		}
	}
	if n != 2 {
		t.Fatalf("unexpected fetch count %d", n)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
