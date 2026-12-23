package kamacuaccount

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFixedOriginNoRedirectsOrRemoteErrorLeaks(t *testing.T) {
	token := strings.Repeat("S", 64)
	secret := "private upstream detail"
	for _, status := range []int{0, 301, 302, 307, 308, 400, 401, 403, 429, 503} {
		requests := 0
		client := Client{Server: "https://custom.example:9443", Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			requests++
			if req.URL.String() != "https://custom.example:9443"+SharesPath || req.Header.Get("Authorization") != "Bearer "+token || req.Header.Get("Content-Type") != "application/zip" {
				t.Fatal("account session sent to an unexpected endpoint")
			}
			req.Body.Close()
			if status == 0 {
				return nil, errors.New(secret)
			}
			w := httptest.NewRecorder()
			w.Header().Set("Location", "https://other.invalid/")
			w.WriteHeader(status)
			io.WriteString(w, secret)
			return w.Result(), nil
		})}
		result, err := client.Create(t.Context(), token, []byte("snapshot"))
		if requests != 1 || err == nil || result.Token != "" || strings.Contains(err.Error(), secret) {
			t.Fatal("redirect or leaked remote response", status)
		}
	}
}

func TestRejectInvalidResponsesAndPaths(t *testing.T) {
	token := strings.Repeat("S", 64)
	issued := strings.Repeat("T", 43)
	body := []byte{}
	requests := 0
	client := Client{Server: "https://custom.example:9443", Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.Body != nil {
			req.Body.Close()
		}
		w := httptest.NewRecorder()
		w.Write(body)
		return w.Result(), nil
	})}
	for _, id := range []string{"", "..", "/other", strings.Repeat("x", 64), strings.Repeat("a", 64) + "?path=other"} {
		if !errors.Is(client.Revoke(t.Context(), token, id), ErrMissing) {
			t.Fatal("invalid path accepted")
		}
	}
	if requests != 0 {
		t.Fatal("invalid ID reached API")
	}
	for _, bad := range [][]byte{[]byte("null"), []byte("{}"), []byte(`{"token":"untrusted"}`), bytes.Repeat([]byte("X"), 1<<20)} {
		body = bad
		if _, err := client.RequestCode(t.Context(), "test@example.org"); err == nil {
			t.Fatal("invalid code response")
		}
		if _, err := client.SignIn(t.Context(), Login{}); err == nil {
			t.Fatal("invalid token response")
		}
		if _, err := client.Account(t.Context(), token); err == nil {
			t.Fatal("invalid inventory response")
		}
		if _, err := client.Create(t.Context(), token, []byte("x")); !errors.Is(err, ErrUnknown) {
			t.Fatal("invalid creation response")
		}
	}
	body, _ = json.Marshal(Created{Link: Link{Confirmed: true, CreatedAt: time.Now(), Bytes: 5, ID: "../other"}, Token: issued})
	if out, err := client.Create(t.Context(), token, []byte("x")); !errors.Is(err, ErrUnknown) || out.Token != "" {
		t.Fatal("unsafe link ID")
	}
	body, _ = json.Marshal(Session{Token: token, ExpiresAt: time.Now().Add(-1 * time.Minute)})
	if _, err := client.SignIn(t.Context(), Login{}); err == nil {
		t.Fatal("accepted expired session")
	}
}

func TestNormalizeEmail(t *testing.T) {
	const address = "Example+Test@Example.ORG"
	if got, err := NormalizeEmail(" " + address + " "); err != nil || got != "example+test@example.org" {
		t.Fatal("invalid normalization", err)
	}
	for _, bad := range []string{"test", "me@example", "a+@a.b@c.d", "name <" + address + ">", "someone@example.org\r\nBcc: other@example.org", "hello@-a.net", "hello@b-.com", "a b@x.org", "a@127.0.0.1", strings.Repeat("a", 65) + "@example.org"} {
		if _, err := NormalizeEmail(bad); err == nil {
			t.Error("accepted invalid email", bad)
		}
	}
}

func TestServerURL(t *testing.T) {
	for input, want := range map[string]string{
		"https://kamacu.dev":              DefaultServer,
		" HTTPS://Kamacu.DEV:443/ ":       DefaultServer,
		"https://cloud.example.org:8443/": "https://cloud.example.org:8443",
		"https://localhost:9000":          "https://localhost:9000",
		"https://127.0.0.1:1234":          "https://127.0.0.1:1234",
	} {
		if got, err := NormalizeServer(input); err != nil || got != want {
			t.Errorf("%q => %q, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "http://example.org", "//example.org", "file:///tmp/test", "example.org", "https:example.org", "https://user:pass@example.org", "https://other.invalid@example.org", "https://example.org#", "https://example.org?", "https://example.org:", "https://example.org:0", "https://example.org:99999", "https://example.org:abc", "https://example.org:12:34", "https://example.org./", "https://a..org", "https://.example.org", "https://example.org/other", "https://example.org//", "https://example.org/%2f", "https://[example.org]", "https://127.1", "https://example.org\\@other.org", "https://example.org\nsecret", "https://example.org?token=value", "https://example.org/#password"} {
		if got, err := NormalizeServer(input); err == nil {
			t.Errorf("accepted %q as %q", input, got)
		}
	}
}
