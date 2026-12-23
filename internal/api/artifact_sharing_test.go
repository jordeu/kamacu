package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"kamacu/internal/artifact"
	account "kamacu/internal/kamacuaccount"
)

const (
	settingsPath = "/api/artifact-sharing"
	overviewPath = settingsPath + "/overview"
	codePath     = settingsPath + "/code"
	sessionPath  = settingsPath + "/session"
	linksPath    = "/api/artifact-shares"
	testEmail    = "creator@example.org"
	testServer   = "https://share.example:8443"
)

var (
	sampleID        = strings.Repeat("a", 64)
	sampleSession   = strings.Repeat("S", 64)
	sampleChallenge = strings.Repeat("C", 43)
	sampleFragment  = strings.Repeat("L", 43)
)

type sharingTransport func(*http.Request) (*http.Response, error)

func (f sharingTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Canned v1 replies only. Tests have no dependency on a server checkout,
// a cloud account or an external network connection.
type sharingFixture struct {
	mu           sync.Mutex
	calls        []string
	zip          []byte
	active       bool
	status       int
	version      int
	uploads      int
	updateStatus int
}

func (f *sharingFixture) requests() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func (f *sharingFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.String())
	if r.Body != nil {
		defer r.Body.Close()
	}
	if r.URL.Scheme != "https" || r.URL.RawQuery != "" || r.Header.Get("X-Kamacu-Token") != "" || r.Header.Get("Cookie") != "" {
		return nil, errors.New("unexpected credentials or destination")
	}
	auth := r.Header.Get("Authorization")
	if r.URL.Path == "/v1/codes" || r.URL.Path == "/v1/sessions" {
		if auth != "" {
			return nil, errors.New("unnecessary session")
		}
	} else if auth != "Bearer "+sampleSession {
		return nil, errors.New("missing bearer")
	}
	w := httptest.NewRecorder()
	link := account.Link{ID: sampleID, CreatedAt: time.Now().UTC(), Confirmed: true, Bytes: 1234, Version: strconv.Itoa(f.version)}
	if f.status != 0 {
		w.WriteHeader(f.status)
		io.WriteString(w, "untrusted upstream response")
		return w.Result(), nil
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/codes":
		var input map[string]string
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || input["email"] == "" {
			return nil, errors.New("unexpected email request")
		}
		_ = json.NewEncoder(w).Encode(account.Challenge{Challenge: sampleChallenge})
	case "POST /v1/sessions":
		var input map[string]string
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 3 || input["challenge"] != sampleChallenge || input["code"] != "12345678" {
			w.WriteHeader(401)
			break
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(account.Session{Token: sampleSession, ExpiresAt: time.Now().Add(time.Hour).In(time.FixedZone("test", 19800))})
	case "GET /v1/account":
		info := account.Account{Plan: "free", Shares: []account.Link{}, Sharing: account.Sharing{
			Limits: account.Limits{Links: 1, Daily: 3, Bytes: 10_000_000}, ResetAt: time.Now().Add(time.Hour),
		}}
		if f.active {
			info.Shares = append(info.Shares, link)
			info.Sharing.Used = account.Limits{Links: 1, Daily: f.uploads, Bytes: link.Bytes}
		}
		_ = json.NewEncoder(w).Encode(info)
	case "POST /v1/shares":
		if r.Header.Get("Content-Type") != "application/zip" {
			return nil, errors.New("missing ZIP")
		}
		f.zip, _ = io.ReadAll(r.Body)
		f.active = true
		f.uploads++
		f.version++
		link.Version = strconv.Itoa(f.version)
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(account.Created{Link: link, Token: sampleFragment})
	case "GET /v1/shares/" + sampleID + "/url":
		if !f.active {
			w.WriteHeader(404)
			break
		}
		_ = json.NewEncoder(w).Encode(account.Created{Link: link, Token: sampleFragment})
	case "PUT /v1/shares/" + sampleID:
		if !f.active {
			w.WriteHeader(404)
			break
		}
		if r.Header.Get("If-Match") != strconv.Quote(link.Version) || r.Header.Get("Content-Type") != "application/zip" {
			w.WriteHeader(412)
			break
		}
		if f.updateStatus != 0 {
			w.WriteHeader(f.updateStatus)
			break
		}
		f.zip, _ = io.ReadAll(r.Body)
		f.uploads++
		f.version++
		link.Version = strconv.Itoa(f.version)
		_ = json.NewEncoder(w).Encode(link)
	case "DELETE /v1/shares/" + sampleID:
		f.active = false
		w.WriteHeader(204)
	case "DELETE /v1/session":
		w.WriteHeader(204)
	default:
		return nil, errors.New("unexpected route")
	}
	return w.Result(), nil
}

func shareRequest(t *testing.T, srv *httptest.Server, client, method, path, body string, status int) string {
	t.Helper()
	r, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Kamacu-Client", client)
	switch client {
	case "board", "opaque":
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Origin", srv.URL)
		if client == "opaque" {
			r.Header.Set("X-Kamacu-Client", "board")
			r.Header.Set("Origin", "null")
		}
	case "mcp", "notification":
		r.Header.Set("X-Kamacu-Token", "test-token")
	}
	resp, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status || bytes.Contains(data, []byte("untrusted upstream")) {
		t.Fatalf("%s %s: got %d, want %d, err=%v", method, path, resp.StatusCode, status, err)
	}
	if status < 300 && resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("management response was cacheable")
	}
	return string(data)
}

func publishShareFixture(t *testing.T, svc *artifact.Service, id, body string) artifact.Artifact {
	t.Helper()
	ctx := t.Context()
	u, err := svc.Begin(ctx, 1, id, "Test page", "index.html", int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Receive(ctx, u.ID, u.Token, strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	a, err := svc.Finalize(ctx, 1, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func signInForTest(t *testing.T, srv *httptest.Server, server, email string) string {
	t.Helper()
	payload := fmt.Sprintf(`{"service_url":%q,"email":%q}`, server, email)
	reply := shareRequest(t, srv, "board", "POST", codePath, payload, 200)
	if !strings.Contains(reply, sampleChallenge) || strings.Contains(reply, sampleSession) {
		t.Fatal("unexpected code response")
	}
	login := fmt.Sprintf(`{"service_url":%q,"email":%q,"challenge":%q,"code":"12345678"}`, server, email, sampleChallenge)
	shareRequest(t, srv, "board", "POST", sessionPath, login, 204)
	return fmt.Sprintf(`{"service_url":%q,"account":%q}`, server, email)
}

func TestArtifactSharingLifecycle(t *testing.T) {
	f := new(sharingFixture)
	srv, sharing := sharingServer(t, f)
	a := publishShareFixture(t, sharing.Artifacts, "", "private page")
	path := "/api/tasks/1/artifacts/" + a.ID + "/shares"
	body := fmt.Sprintf(`{"revision":%q,"confirm":true}`, a.Revision)
	call := func(client, method, path, body string, status int) string {
		t.Helper()
		return shareRequest(t, srv, client, method, path, body, status)
	}
	if got := strings.TrimSpace(call("board", "GET", settingsPath, "", 200)); got != `{"service_url":"https://kamacu.dev"}` {
		t.Fatal(got)
	}
	if got := strings.TrimSpace(call("mcp", "GET", linksPath, "", 200)); got != "[]" {
		t.Fatal(got)
	}
	for _, client := range []string{"opaque", "mcp", "notification", "anonymous"} {
		for _, p := range []struct{ path, method string }{{settingsPath, "GET"}, {settingsPath, "PUT"}, {overviewPath, "GET"}, {codePath, "POST"}, {sessionPath, "POST"}, {sessionPath, "DELETE"}} {
			call(client, p.method, p.path, `{}`, 403)
		}
	}
	call("anonymous", "GET", linksPath, "", 401)
	call("anonymous", "POST", path, body, 401)
	call("opaque", "POST", path, body, 403)
	call("notification", "POST", path, body, 403)
	call("mcp", "POST", path, body, 409)
	call("board", "POST", path, body, 400)
	call("board", "POST", path, body+"{}", 400)
	call("board", "POST", codePath, `{"service_url":"https://kamacu.dev","email":"bad"}`, 400)
	call("board", "POST", sessionPath, `{"service_url":"https://kamacu.dev","email":"a@example.org","code":"1234"}`, 400)
	if f.requests() != "" {
		t.Fatal("contacted server implicitly", f.requests())
	}

	target := signInForTest(t, srv, account.DefaultServer, testEmail)
	sessionFile := filepath.Join(sharing.Artifacts.Root, ".kamacu-session.json")
	st, err := os.Stat(sessionFile)
	if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatal("unprotected login credential")
	}
	reopened := artifact.NewSharing(sharing.Artifacts)
	reopened.Transport = f
	if got, err := reopened.Overview(t.Context(), ""); err != nil || got.Target.Account != testEmail || got.Plan != "free" || got.Usage == nil {
		t.Fatal("host restart lost login", err)
	}
	selected := fmt.Sprintf(`{"revision":%q,"confirm":true,"target":%s}`, a.Revision, target)
	call("board", "POST", path, strings.Replace(selected, testEmail, "other@example.org", 1), 409)
	call("board", "POST", path, strings.Replace(selected, account.DefaultServer, testServer, 1), 409)
	call("board", "POST", path, strings.Replace(selected, a.Revision, "different", 1), 409)
	call("board", "POST", path, strings.Replace(selected, "true", "false", 1), 400)
	call("mcp", "POST", strings.Replace(path, "tasks/1", "tasks/0", 1), body, 404)
	if strings.Contains(f.requests(), "/v1/shares") {
		t.Fatal("stale confirmation uploaded artifact")
	}
	var share artifact.Share
	if err := json.Unmarshal([]byte(call("board", "POST", path, selected, 201)), &share); err != nil || share.URL != "https://kamacu.dev/s/#"+sampleFragment || share.ID != sampleID {
		t.Fatal("wrong link", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(f.zip), int64(len(f.zip)))
	if err != nil || archive.Comment != "" || len(archive.File) != 1 || archive.File[0].Name != "index.html" {
		t.Fatal("unexpected ZIP metadata", err)
	}
	file, err := archive.Open("index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if data, err := io.ReadAll(file); err != nil || string(data) != "private page" {
		t.Fatal("unexpected snapshot")
	}
	for _, p := range []string{overviewPath, settingsPath, linksPath} {
		out := call("board", "GET", p, "", 200)
		if strings.Contains(out, sampleSession) || strings.Contains(out, sampleFragment) || strings.Contains(out, sampleChallenge) {
			t.Fatal("secret in board response")
		}
	}
	list := call("mcp", "GET", linksPath+"?artifact_id="+a.ID, "", 200)
	if !strings.Contains(list, share.ID) || !strings.Contains(list, a.Title) || strings.Contains(list, testEmail) || strings.Contains(list, sampleSession) || strings.Contains(list, sampleFragment) {
		t.Fatal("wrong MCP inventory")
	}
	if strings.TrimSpace(call("mcp", "GET", linksPath+"?artifact_id=other", "", 200)) != "[]" {
		t.Fatal("artifact filter ignored")
	}
	call("mcp", "POST", path, body, 429)
	if strings.Count(f.requests(), "POST https://kamacu.dev/v1/shares") != 1 {
		t.Fatal("quota exceeded")
	}
	if err := sharing.Artifacts.Delete(t.Context(), 1, a.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("board", "GET", overviewPath, "", 200), a.Title) {
		t.Fatal("lost local label")
	}
	call("board", "DELETE", linksPath+"/"+share.ID, strings.Replace(target, account.DefaultServer, testServer, 1), 409)
	call("board", "DELETE", linksPath+"/"+share.ID, target, 204)
	if strings.TrimSpace(call("mcp", "GET", linksPath, "", 200)) != "[]" {
		t.Fatal("revocation not reflected")
	}
	call("board", "DELETE", sessionPath, strings.Replace(target, testEmail, "other@example.org", 1), 409)
	call("board", "DELETE", sessionPath, target, 204)
	if _, err := os.Stat(sessionFile); !errors.Is(err, os.ErrNotExist) || !strings.HasSuffix(f.requests(), "DELETE https://kamacu.dev/v1/session") {
		t.Fatal("sign-out incomplete")
	}
}

func TestArtifactSharingCustomServer(t *testing.T) {
	f := new(sharingFixture)
	srv, sharing := sharingServer(t, f)
	ctx := t.Context()
	board := func(method, path, body string, status int) string {
		t.Helper()
		return shareRequest(t, srv, "board", method, path, body, status)
	}
	for _, input := range []string{`{}`, `{"service_url":"http://share.example"}`, `{"service_url":"https://share.example","account":"admin"}`, `{"service_url":"https://other.invalid/?token=test"}`} {
		board("PUT", settingsPath, input, 400)
	}
	got := board("PUT", settingsPath, `{"service_url":"https://SHARE.Example:8443/"}`, 200)
	if strings.TrimSpace(got) != `{"service_url":"https://share.example:8443"}` {
		t.Fatal(got)
	}
	if target, err := artifact.NewSharing(sharing.Artifacts).Target(ctx); err != nil || target.ServiceURL != testServer {
		t.Fatal("custom server lost", err)
	}
	board("POST", codePath, `{"service_url":"https://kamacu.dev","email":"a@example.org"}`, 409)
	board("POST", sessionPath, fmt.Sprintf(`{"service_url":"https://kamacu.dev","email":"a@example.org","challenge":%q,"code":"12345678"}`, sampleChallenge), 409)
	if f.requests() != "" {
		t.Fatal("network request on save or stale sign-in")
	}
	target := signInForTest(t, srv, testServer, testEmail)
	const reset = `{"service_url":"https://kamacu.dev"}`
	board("PUT", settingsPath, reset, 400)
	a := publishShareFixture(t, sharing.Artifacts, "", "content")
	result := shareRequest(t, srv, "mcp", "POST", "/api/tasks/1/artifacts/"+a.ID+"/shares", fmt.Sprintf(`{"revision":%q,"confirm":true}`, a.Revision), 201)
	if !strings.Contains(result, testServer+"/s/#"+sampleFragment) {
		t.Fatal("custom server ignored")
	}
	if !strings.Contains(board("GET", overviewPath, "", 200), a.Title) {
		t.Fatal("missing source hints")
	}
	// A stale or edited configuration cannot forward the saved session.
	if _, err := sharing.Artifacts.DB.Exec("UPDATE cloud_settings SET server_url=?", account.DefaultServer); err != nil {
		t.Fatal(err)
	}
	before := f.requests()
	if _, err := sharing.List(ctx, ""); !errors.Is(err, artifact.ErrShareChanged) || f.requests() != before {
		t.Fatal("cross-origin credential request", err)
	}
	if _, err := sharing.Artifacts.DB.Exec("UPDATE cloud_settings SET server_url=?", testServer); err != nil {
		t.Fatal(err)
	}
	board("DELETE", sessionPath, target, 204)
	for _, req := range strings.Split(f.requests(), "\n") {
		if !strings.Contains(req, " "+testServer+"/v1/") {
			t.Fatal("wrong request origin", req)
		}
	}
	// Present the same ID on a different account and then on a different
	// server. Neither may recover the original device's source labels.
	other := signInForTest(t, srv, testServer, "other@example.org")
	checkUnlabelled := func() {
		t.Helper()
		list, err := sharing.List(ctx, "")
		if err != nil || len(list) != 1 || list[0].ID != sampleID || list[0].ArtifactID != "" || list[0].Title == a.Title || list[0].URL != "" {
			t.Fatal("leaked local labels", err)
		}
	}
	checkUnlabelled()
	board("DELETE", sessionPath, other, 204)
	board("PUT", settingsPath, reset, 200)
	signInForTest(t, srv, account.DefaultServer, testEmail)
	checkUnlabelled()
	board("DELETE", linksPath+"/"+sampleID, target, 409)
	shareRequest(t, srv, "mcp", "DELETE", linksPath+"/"+sampleID, "", 204)
	if !strings.HasSuffix(f.requests(), "DELETE https://kamacu.dev/v1/shares/"+sampleID) {
		t.Fatal("wrong revoke target")
	}
}

func TestArtifactSharingPreflightAndAccountErrors(t *testing.T) {
	f := new(sharingFixture)
	srv, sharing := sharingServer(t, f)
	signInForTest(t, srv, account.DefaultServer, testEmail)
	ctx := t.Context()
	a := publishShareFixture(t, sharing.Artifacts, "", "content")
	sharing.Transport = sharingTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/account" {
			if err := sharing.Configure(ctx, testServer); !errors.Is(err, artifact.ErrSharingBusy) {
				t.Fatal("concurrent switch allowed")
			}
			publishShareFixture(t, sharing.Artifacts, a.ID, "changed")
		}
		return f.RoundTrip(r)
	})
	if _, err := sharing.Create(ctx, 1, a.ID, a.Revision, true, nil); !errors.Is(err, artifact.ErrShareChanged) || strings.Contains(f.requests(), "/v1/shares") {
		t.Fatal("published stale revision", err)
	}

	sharing.Transport = sharingTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("sensitive upstream message") })
	got, err := sharing.Overview(ctx, "")
	if err != nil || got.AccountError == "" || strings.Contains(got.AccountError, "sensitive") || got.Target.Account != testEmail {
		t.Fatal("incorrect outage state", err)
	}
	if err = sharing.SignOut(ctx, got.Target); err == nil {
		t.Fatal("offline logout did not warn")
	}
	session := filepath.Join(sharing.Artifacts.Root, ".kamacu-session.json")
	if _, err = os.Stat(session); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline logout left access on disk")
	}
	sharing.Transport = f
	signInForTest(t, srv, account.DefaultServer, testEmail)
	f.mu.Lock()
	f.status = 401
	f.mu.Unlock()
	got, err = sharing.Overview(ctx, "")
	if err != nil || got.AccountError == "" || got.Target.Account != "" {
		t.Fatal("expired session still visible", err)
	}
	if _, err = os.Stat(session); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid session persisted")
	}
}
