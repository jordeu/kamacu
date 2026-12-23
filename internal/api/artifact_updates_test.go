package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"kamacu/internal/artifact"
	account "kamacu/internal/kamacuaccount"
)

func startSharingWorker(t *testing.T, s *artifact.Sharing) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitForShare(t *testing.T, s *artifact.Sharing, matches func(artifact.Share) bool) artifact.Share {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := s.List(t.Context(), "")
		if err == nil && len(list) == 1 && matches(list[0]) {
			return list[0]
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("expected share state never appeared")
	return artifact.Share{}
}

func (f *sharingFixture) lastPage(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	z, err := zip.NewReader(bytes.NewReader(f.zip), int64(len(f.zip)))
	if err != nil {
		t.Fatal(err)
	}
	page, err := z.Open("index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	b, err := io.ReadAll(page)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestArtifactShareManualUpdateAndCopy(t *testing.T) {
	f := new(sharingFixture)
	srv, s := sharingServer(t, f)
	target := signInForTest(t, srv, account.DefaultServer, testEmail)
	a := publishShareFixture(t, s.Artifacts, "", "first")
	path := "/api/tasks/1/artifacts/" + a.ID + "/shares"
	created := shareRequest(t, srv, "board", "POST", path, fmt.Sprintf(`{"target":%s,"confirm":true,"revision":%q,"auto_update":false}`, target, a.Revision), 201)
	var share artifact.Share
	if json.Unmarshal([]byte(created), &share) != nil || share.AutoUpdate || share.Version != "1" || share.URL == "" {
		t.Fatal("manual share not persisted")
	}
	urlPath := linksPath + "/" + share.ID + "/url"
	body := fmt.Sprintf(`{"target":%s,"confirm":true}`, target)
	shareRequest(t, srv, "board", "POST", urlPath, `{"confirm":true}`, 400)
	shareRequest(t, srv, "board", "POST", urlPath, strings.Replace(body, testEmail, "other@example.org", 1), 409)
	shareRequest(t, srv, "mcp", "POST", urlPath, `{"confirm":false}`, 400)
	shareRequest(t, srv, "notification", "POST", urlPath, body, 403)
	copyLink := func() {
		t.Helper()
		for _, c := range []string{"board", "mcp"} {
			input := body
			if c == "mcp" {
				input = `{"confirm":true}`
			}
			out := shareRequest(t, srv, c, "POST", urlPath, input, 200)
			if !strings.Contains(out, share.URL) || strings.Contains(out, sampleSession) {
				t.Fatal("wrong URL or credentials")
			}
		}
	}
	copyLink()
	next := publishShareFixture(t, s.Artifacts, a.ID, "second")
	other := publishShareFixture(t, s.Artifacts, "", "other")
	if f.lastPage(t) != "first" {
		t.Fatal("manual link was updated")
	}
	update := fmt.Sprintf(`{"target":%s,"artifact_id":%q,"revision":%q,"version":"1","confirm":true}`, target, a.ID, next.Revision)
	route := linksPath + "/" + share.ID
	shareRequest(t, srv, "board", "PUT", route, strings.Replace(update, a.ID, other.ID, 1), 404)
	shareRequest(t, srv, "board", "PUT", route, strings.Replace(update, next.Revision, a.Revision, 1), 409)
	shareRequest(t, srv, "board", "PUT", route, strings.Replace(update, testEmail, "other@example.org", 1), 409)
	shareRequest(t, srv, "board", "PUT", route, strings.Replace(update, `"1"`, `"8"`, 1), 409)
	shareRequest(t, srv, "board", "PUT", route, strings.Replace(update, "true", "false", 1), 400)
	shareRequest(t, srv, "notification", "PUT", route, update, 403)
	if strings.Contains(f.requests(), "PUT ") {
		t.Fatal("stale confirmation sent bytes")
	}
	var refreshed artifact.Share
	raw := shareRequest(t, srv, "board", "PUT", route, update, 200)
	if json.Unmarshal([]byte(raw), &refreshed) != nil || refreshed.Revision != next.Revision || refreshed.ID != share.ID || refreshed.Version != "2" || refreshed.AutoUpdate || refreshed.URL != "" || f.lastPage(t) != "second" {
		t.Fatal("manual update failed")
	}
	copyLink()
	shareRequest(t, srv, "board", "PUT", route, update, 409)
	if strings.Count(f.requests(), "POST https://kamacu.dev/v1/shares") != 1 || strings.Count(f.requests(), "PUT https://kamacu.dev/v1/shares") != 1 {
		t.Fatal("duplicate upload")
	}
	shareRequest(t, srv, "board", "DELETE", route, target, 204)
	shareRequest(t, srv, "board", "POST", urlPath, body, 404)
}

func TestArtifactAutomaticUpdatesResumeOnSameAccount(t *testing.T) {
	f := new(sharingFixture)
	srv, s := sharingServer(t, f)
	target := signInForTest(t, srv, account.DefaultServer, testEmail)
	a := publishShareFixture(t, s.Artifacts, "", "one")
	path := "/api/tasks/1/artifacts/" + a.ID + "/shares"
	created := shareRequest(t, srv, "mcp", "POST", path, fmt.Sprintf(`{"confirm":true,"revision":%q}`, a.Revision), 201)
	var share artifact.Share
	if json.Unmarshal([]byte(created), &share) != nil || !share.AutoUpdate {
		t.Fatal("automatic updates must default on")
	}
	shareRequest(t, srv, "board", "DELETE", sessionPath, target, 204)
	publishShareFixture(t, s.Artifacts, a.ID, "intermediate")
	next := publishShareFixture(t, s.Artifacts, a.ID, "two")
	// Reopen the host and sign in to a different account. Even an identical
	// cloud ID from that account must never receive this local revision.
	other := signInForTest(t, srv, account.DefaultServer, "second@example.org")
	reopened, err := artifact.New(s.Artifacts.DB, s.Artifacts.Root)
	if err != nil {
		t.Fatal(err)
	}
	worker := artifact.NewSharing(reopened)
	worker.Transport = f
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	worker.Run(ctx)
	cancel()
	if f.lastPage(t) != "one" || strings.Contains(f.requests(), "PUT ") {
		t.Fatal("sent bytes to another user")
	}
	shareRequest(t, srv, "board", "DELETE", sessionPath, other, 204)
	signInForTest(t, srv, account.DefaultServer, testEmail)
	startSharingWorker(t, s)
	waitForShare(t, s, func(got artifact.Share) bool {
		return got.Revision == next.Revision && got.AutoUpdate && got.ID == share.ID
	})
	if f.lastPage(t) != "two" || strings.Count(f.requests(), "PUT ") != 1 {
		t.Fatal("did not coalesce outstanding edits")
	}
	route := linksPath + "/" + share.ID + "/auto-update"
	toggle := func(current artifact.Artifact, enabled bool) {
		t.Helper()
		input := fmt.Sprintf(`{"artifact_id":%q,"revision":%q,"version":"2","enabled":%t,"confirm":true}`, a.ID, current.Revision, enabled)
		shareRequest(t, srv, "mcp", "PUT", route, input, 204)
	}
	toggle(next, false)
	last := publishShareFixture(t, s.Artifacts, a.ID, "three")
	manual := waitForShare(t, s, func(got artifact.Share) bool { return !got.AutoUpdate && got.SourceRevision == last.Revision })
	if manual.Revision != next.Revision || f.lastPage(t) != "two" {
		t.Fatal("disabled link changed")
	}
	toggle(last, true)
	waitForShare(t, s, func(got artifact.Share) bool { return got.AutoUpdate && got.Revision == last.Revision })
	if f.lastPage(t) != "three" || strings.Count(f.requests(), "PUT ") != 2 {
		t.Fatal("re-enabled link did not catch up")
	}
	publishShareFixture(t, s.Artifacts, a.ID, "four")
	waitForShare(t, s, func(got artifact.Share) bool { return strings.Contains(got.SyncError, "Daily uploads") })
	if f.lastPage(t) != "three" || strings.Count(f.requests(), "PUT ") != 2 {
		t.Fatal("daily quota exceeded")
	}
}

func TestArtifactAutomaticUpdateFailureAndRevocation(t *testing.T) {
	f := &sharingFixture{updateStatus: 503}
	srv, s := sharingServer(t, f)
	target := signInForTest(t, srv, account.DefaultServer, testEmail)
	a := publishShareFixture(t, s.Artifacts, "", "one")
	share, err := s.Create(t.Context(), 1, a.ID, a.Revision, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	startSharingWorker(t, s)
	publishShareFixture(t, s.Artifacts, a.ID, "two")
	old := waitForShare(t, s, func(got artifact.Share) bool { return got.SyncError != "" })
	if old.Revision != a.Revision || f.lastPage(t) != "one" {
		t.Fatal("lost prior revision")
	}
	f.mu.Lock()
	f.updateStatus = 0
	f.mu.Unlock()
	next := publishShareFixture(t, s.Artifacts, a.ID, "three")
	waitForShare(t, s, func(got artifact.Share) bool { return got.Revision == next.Revision && got.SyncError == "" })
	if f.lastPage(t) != "three" {
		t.Fatal("later revision did not retry")
	}
	shareRequest(t, srv, "board", "DELETE", linksPath+"/"+share.ID, target, 204)
	publishShareFixture(t, s.Artifacts, a.ID, "four")
	var n int
	if err := s.Artifacts.DB.QueryRow("SELECT COUNT(*) FROM cloud_artifact_sources").Scan(&n); err != nil || n != 0 {
		t.Fatal("revocation left an automatic mapping")
	}
}
