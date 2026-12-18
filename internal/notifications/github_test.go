package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func response(body, headers string) []byte {
	return []byte("HTTP/2.0 200 OK\r\nContent-Type: application/json\r\n" + headers + "\r\n" + body)
}

func TestReleaseEnrichmentDoesNotRequestIssueComments(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		if path != "repos/acme/repo/releases/42" {
			t.Fatalf("release used an unsupported discussion endpoint: %s", path)
		}
		return response(`{"html_url":"https://github.com/acme/repo/releases/tag/v1","body":"Release notes","created_at":"2026-11-04T12:00:00Z"}`, ""), nil
	}}
	e := event()
	e.SubjectType = "Release"
	e.SubjectURL = "https://api.github.com/repos/acme/repo/releases/42"
	fresh, err := g.Enrich(context.Background(), Source{}, e)
	if err != nil || !fresh.EvidenceComplete || len(fresh.ContextWarnings) > 0 || len(fresh.Evidence) != 1 {
		t.Fatalf("release was marked incomplete: %+v, %v", fresh, err)
	}
}
func TestGitHubPaginationScopePollingAndAccount(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	calls := []string{}
	item := func(id, repo, updated string) string {
		return fmt.Sprintf(`{"id":%q,"updated_at":%q,"reason":"review_requested","repository":{"full_name":%q},"subject":{"title":"Review","type":"PullRequest","url":"https://api.github.com/repos/%s/pulls/7","latest_comment_url":""}}`, id, updated, repo, repo)
	}
	g := GitHub{Now: func() time.Time { return now }, Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		calls = append(calls, path)
		if args[0] != "api" || args[2] != "github.com" || args[4] != "GET" {
			t.Fatalf("unexpected argv: %v", args)
		}
		switch {
		case path == "user":
			return response(`{"login":"alice"}`, ""), nil
		case strings.Contains(path, "page=2"):
			return response("["+item("new-2", "ACME/REPO", "2026-11-02T11:59:59Z")+"]", ""), nil
		default:
			return response("["+strings.Join([]string{item("new-1", "acme/repo", "2026-11-02T11:59:58Z"), item("old", "acme/repo", "2026-11-01T00:00:00Z"), item("old-foreign", "other/repo", "2026-11-01T00:00:00Z"), item("foreign", "other/repo", "2026-11-02T11:59:58Z")}, ",")+"]", `X-Poll-Interval: 120`+"\r\n"+`Link: <https://api.github.com/notifications?page=2>; rel="next"`+"\r\n"), nil
		}
	}}
	source := Source{Config: json.RawMessage(`{}`), Account: "alice", Checkpoint: "2026-11-02T11:00:00Z", CreatedAt: now.Add(-time.Hour).UnixMilli()}
	batch, err := g.Collect(context.Background(), source, map[string]bool{"acme/repo": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Events) != 3 || batch.PollAfter != 2*time.Minute || batch.Checkpoint != "2026-11-02T12:00:00Z" {
		t.Fatalf("batch: %+v", batch)
	}
	if !strings.Contains(calls[1], "all=true") || batch.Events[0].URL != "https://github.com/acme/repo/pull/7" {
		t.Fatalf("bad request/url: %v %+v", calls, batch)
	}
	if batch.Events[1].Repository != "other/repo" {
		t.Fatalf("unregistered repository was dropped: %+v", batch.Events)
	}
	source.Account = "bob"
	if _, err = g.Collect(context.Background(), source, map[string]bool{}); err == nil {
		t.Fatal("silently switched account")
	}
}
func TestGitHubRejectsUntrustedURLsAndPartialPages(t *testing.T) {
	for _, u := range []string{"https://evil.test/repos/acme/repo/pulls/1", "http://api.github.com/repos/acme/repo/pulls/1", "https://user@api.github.com/repos/acme/repo/pulls/1", "https://api.github.com:443/repos/acme/repo/pulls/1"} {
		if _, err := githubPath("github.com", u); err == nil {
			t.Fatalf("accepted %s", u)
		}
	}
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		switch args[len(args)-1] {
		case "user":
			return response(`{"login":"alice"}`, ""), nil
		case "notifications?page=2":
			return nil, errors.New("offline")
		default:
			return response(`[]`, `Link: <https://api.github.com/notifications?page=2>; rel="next"`+"\r\n"), nil
		}
	}}
	if _, err := g.Collect(context.Background(), Source{Config: json.RawMessage(`{}`), Checkpoint: "2026-11-02T11:00:00Z"}, map[string]bool{}); err == nil {
		t.Fatal("accepted partial scan")
	}
}
func TestGitHubEnrichIncludesInlineComments(t *testing.T) {
	paths := []string{}
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		paths = append(paths, path)
		return response(`{"body":"Please fix the race","user":{"login":"reviewer"},"irrelevant":"omit"}`, ""), nil
	}}
	e := event()
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	e.LatestCommentURL = "https://api.github.com/repos/acme/repo/issues/comments/99"
	got, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 5 || !strings.Contains(paths[3], "/pulls/7/comments?") || !strings.Contains(got.Context, "reviewer") || strings.Contains(got.Context, "irrelevant") {
		t.Fatalf("enrichment: %v %s", paths, got.Context)
	}
}

func TestGitHubCheckIdentityUsesCurrentCredentials(t *testing.T) {
	login := "alice"
	calls := 0
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		calls++
		if args[len(args)-1] != "user" {
			t.Fatal("expected identity request", args)
		}
		return response(fmt.Sprintf(`{"login":%q}`, login), ""), nil
	}}
	source := Source{Account: "alice", Config: json.RawMessage(`{}`)}
	if err := g.CheckIdentity(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	login = "bob"
	if err := g.CheckIdentity(context.Background(), source); err == nil {
		t.Fatal("accepted changed GitHub account")
	}
	if calls != 2 {
		t.Fatalf("cached identity instead of rechecking: %d", calls)
	}
	source.Account = ""
	if err := g.CheckIdentity(context.Background(), source); err == nil {
		t.Fatal("accepted unbound source")
	}
}

func TestGitHubEnrichmentRetainsResolvedStateOutsideLargeExcerpts(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		if strings.Contains(path, "?") {
			return response(`[]`, ""), nil
		}
		body, _ := json.Marshal(map[string]any{"state": "closed", "merged": true, "body": strings.Repeat("Long description. ", 1000)})
		return response(string(body), ""), nil
	}}
	e := event()
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	enriched, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e)
	if err != nil {
		t.Fatal(err)
	}
	if enriched.SubjectState != "merged" {
		t.Fatalf("lost resolved subject state: %+v", enriched)
	}
}

func errorResponse(status int) []byte {
	return []byte(fmt.Sprintf("HTTP/2.0 %d %s\r\nContent-Type: application/json\r\n\r\n{\"message\":\"resource request failed\"}", status, http.StatusText(status)))
}
func TestGitHubHTTPFailuresKeepStatusDespiteCLIExit(t *testing.T) {
	for _, status := range []int{401, 403, 404, 410, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
				return errorResponse(status), errors.New("exit status 1")
			}}
			_, _, err := g.api(context.Background(), "github.com", "repos/acme/repo/pulls/7")
			var httpErr *GitHubHTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
				t.Fatalf("lost HTTP status: %v", err)
			}
			missing := status == 404 || status == 410
			if errors.Is(err, ErrContextUnavailable) != missing {
				t.Fatalf("wrong missing-context classification: %v", err)
			}
		})
	}
}
func TestGitHubDeletedOptionalCommentPreservesOtherEvidence(t *testing.T) {
	paths := []string{}
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		paths = append(paths, path)
		switch {
		case strings.Contains(path, "/issues/comments/"):
			return errorResponse(404), errors.New("exit status 1")
		case strings.Contains(path, "?"):
			return response(`[]`, ""), nil
		default:
			return response(`{"state":"closed","merged":true,"body":"Verified current subject"}`, ""), nil
		}
	}}
	e := event()
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	e.LatestCommentURL = "https://api.github.com/repos/acme/repo/issues/comments/99"
	fresh, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e)
	if err != nil || fresh.SubjectState != "merged" || !strings.Contains(fresh.Context, "Verified current subject") || len(fresh.ContextWarnings) != 1 {
		t.Fatalf("lost partial evidence: %+v %v", fresh, err)
	}
	if len(paths) != 5 {
		t.Fatalf("stopped fetching other evidence after missing comment: %v", paths)
	}
}
func TestGitHubUnavailableSubjectDoesNotReuseStaleEvidence(t *testing.T) {
	for _, status := range []int{404, 410} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
				calls++
				return errorResponse(status), errors.New("exit status 1")
			}}
			e := event()
			e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
			e.Context = "Stale body"
			e.SubjectState = "merged"
			fresh, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e)
			if err != nil || fresh.Context != "" || fresh.SubjectState != "" || len(fresh.ContextWarnings) != 1 || calls != 1 {
				t.Fatalf("missing subject was treated as resolved: %+v %v", fresh, err)
			}
		})
	}
}
func TestGitHubOptionalAuthorizationFailuresAreNotHidden(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
				if strings.Contains(args[len(args)-1], "/issues/comments/") {
					return errorResponse(status), errors.New("exit status 1")
				}
				return response(`{"state":"open"}`, ""), nil
			}}
			e := event()
			e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
			e.LatestCommentURL = "https://api.github.com/repos/acme/repo/issues/comments/99"
			if _, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e); err == nil || errors.Is(err, ErrContextUnavailable) {
				t.Fatalf("masked authorization/rate failure: %v", err)
			}
		})
	}
}
func TestGitHubMissingIdentityIsStillFatal(t *testing.T) {
	g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
		return errorResponse(404), errors.New("exit status 1")
	}}
	if err := g.CheckIdentity(context.Background(), Source{Account: "alice", Config: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("missing identity was accepted")
	}
}

func TestGitHubEnrichRefreshesSubjectTitle(t *testing.T) {
	for _, missing := range []bool{false, true} {
		g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
			if missing {
				return errorResponse(404), errors.New("exit status 1")
			}
			return response(`{"title":"Renamed PR","state":"open"}`, ""), nil
		}}
		e := event()
		e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
		e.SubjectTitle = "Old title"
		got, err := g.Enrich(context.Background(), Source{Config: json.RawMessage(`{}`)}, e)
		if err != nil {
			t.Fatal(err)
		}
		want := "Renamed PR"
		if missing {
			want = ""
		}
		if got.SubjectTitle != want {
			t.Fatalf("title = %q, want %q", got.SubjectTitle, want)
		}
	}
}

func TestGitHubMentionEvidenceIncludesLaterCommentPages(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		switch path {
		case "repos/acme/repo/pulls/7":
			return response(`{"state":"open","body":"Background","html_url":"https://github.com/acme/repo/pull/7"}`, ""), nil
		case "repos/acme/repo/issues/7/comments?per_page=100":
			return response(`[{"body":"Routine update","html_url":"https://github.com/acme/repo/issues/7#issuecomment-1"}]`, `Link: <https://api.github.com/repos/acme/repo/issues/7/comments?per_page=100&page=2>; rel="next"`+"\r\n"), nil
		case "repos/acme/repo/issues/7/comments?per_page=100&page=2":
			return response(`[{"body":"@alice can you investigate?","html_url":"https://github.com/acme/repo/issues/7#issuecomment-2","user":{"login":"reviewer"},"updated_at":"2026-11-04T12:00:00Z"}]`, ""), nil
		default:
			return response(`[]`, ""), nil
		}
	}}
	e := event()
	e.Version = "2026-11-04T12:00:00Z"
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	fresh, err := g.Enrich(context.Background(), Source{}, e)
	if err != nil || !fresh.EvidenceComplete {
		t.Fatalf("%+v %v", fresh, err)
	}
	mention := mentionStatus([]RawNotification{{Event: e}}, fresh, "alice")
	if mention == nil || !*mention {
		t.Fatal("missed mention on later page")
	}
}

func TestGitHubPreservesLongBodyMentionsForTheAgent(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "?") {
			return response(`[]`, ""), nil
		}
		body, _ := json.Marshal(map[string]any{"body": strings.Repeat("x", 13000) + " @alice", "html_url": "https://github.com/acme/repo/pull/7"})
		return response(string(body), ""), nil
	}}
	e := event()
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	fresh, err := g.Enrich(context.Background(), Source{}, e)
	if err != nil || !fresh.EvidenceComplete || !strings.Contains(fresh.Evidence[0].Text, "@alice") {
		t.Fatalf("clipped evidence treated as complete: %+v %v", fresh, err)
	}
}

func TestGitHubLatestCommentPointerDoesNotClaimHistoricalTextIsCurrent(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		switch path {
		case "repos/acme/repo/pulls/7":
			return response(`{"body":"Background","html_url":"https://github.com/acme/repo/pull/7","created_at":"2025-01-01T00:00:00Z","updated_at":"2026-11-04T12:00:00Z"}`, ""), nil
		case "repos/acme/repo/issues/comments/99":
			return response(`{"body":"@alice an old question","html_url":"https://github.com/acme/repo/pull/7#issuecomment-99","updated_at":"2025-01-01T00:00:00Z"}`, ""), nil
		default:
			return response(`[]`, ""), nil
		}
	}}
	e := event()
	e.Version = "2026-11-04T12:00:00Z"
	e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
	e.LatestCommentURL = "https://api.github.com/repos/acme/repo/issues/comments/99"
	fresh, err := g.Enrich(context.Background(), Source{}, e)
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh.Evidence) != 2 {
		t.Fatal("missing enrichment evidence", fresh)
	}
	for _, item := range fresh.Evidence {
		if item.Current {
			t.Fatal("thread timestamp or pointer revived old text", item)
		}
	}
	mention := mentionStatus([]RawNotification{{Event: e}}, fresh, "alice")
	if mention == nil || *mention {
		t.Fatal("old comment counted as a current mention")
	}
}

func TestLongReleaseMentionScanPrecedesClipping(t *testing.T) {
	for _, tc := range []struct{ name, suffix, updated, want string }{
		{"no mention", "routine changes", "2026-11-04T12:00:00Z", "rule_suppressed"},
		{"mention beyond excerpt", "@ALICE please investigate", "2026-11-04T12:00:00Z", ""},
		{"different username", "@alice-other", "2026-11-04T12:00:00Z", "rule_suppressed"},
		{"uncertain mention date", "@alice please investigate", "", "rule_clarification"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
				body, _ := json.Marshal(map[string]any{"body": strings.Repeat("x", 13000) + " " + tc.suffix, "html_url": "https://github.com/acme/repo/releases/tag/v1", "created_at": tc.updated, "updated_at": tc.updated})
				return response(string(body), ""), nil
			}}
			e := event()
			e.Version = "2026-11-04T12:00:00Z"
			e.SubjectType = "Release"
			e.SubjectURL = "https://api.github.com/repos/acme/repo/releases/42"
			e.LatestCommentURL = ""
			fresh, err := g.Enrich(context.Background(), Source{Account: "alice"}, e)
			if err != nil {
				t.Fatal(err)
			}
			if !fresh.EvidenceComplete || !fresh.MentionScanComplete || len(fresh.Evidence[0].Text) < 13000 {
				t.Fatal("expected full source prose and complete mention scan")
			}
			mention := mentionStatus([]RawNotification{{Event: e}}, fresh, "alice")
			if tc.want == "" && (mention == nil || !*mention) {
				t.Fatal("mention was not preserved", mention)
			}

			if other := mentionStatus([]RawNotification{{Event: e}}, fresh, "bob"); other == nil || *other {
				t.Fatal("complete full-text source could not establish absence for another viewer")
			}
		})
	}
}

func TestFullBodyMentionScanDoesNotHideMissingComments(t *testing.T) {
	g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "comments") {
			return errorResponse(404), errors.New("exit status 1")
		}
		body, _ := json.Marshal(map[string]any{"body": strings.Repeat("x", 13000), "html_url": "https://github.com/acme/repo/issues/7"})
		return response(string(body), ""), nil
	}}
	e := event()
	e.SubjectType = "Issue"
	e.SubjectURL = "https://api.github.com/repos/acme/repo/issues/7"
	e.LatestCommentURL = ""
	fresh, err := g.Enrich(context.Background(), Source{Account: "alice"}, e)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.MentionScanComplete || mentionStatus([]RawNotification{{Event: e}}, fresh, "alice") != nil {
		t.Fatal("missing comments were treated as proof of no mention")
	}
}

func TestGitHubReviewStateSurvivesEnrichmentAndProjectPrompt(t *testing.T) {
	for _, state := range []string{"APPROVED", "CHANGES_REQUESTED", "COMMENTED", "DISMISSED"} {
		for _, body := range []string{"Thanks, everything is addressed. LGTM. Merge the dependency before releasing.", ""} {
			t.Run(state+"/"+body, func(t *testing.T) {
				_, _, _, source := fixture(t)
				g := GitHub{Run: func(_ context.Context, args ...string) ([]byte, error) {
					path := args[len(args)-1]
					if strings.HasSuffix(path, "/reviews?per_page=100") {
						reviews, _ := json.Marshal([]map[string]any{{"html_url": "https://github.com/acme/repo/pull/7#pullrequestreview-99", "state": state, "body": body, "submitted_at": "2026-11-04T12:00:00Z", "user": map[string]string{"login": "reviewer"}}})
						return response(string(reviews), ""), nil
					}
					if strings.HasSuffix(path, "/pulls/7") {
						return response(`{"html_url":"https://github.com/acme/repo/pull/7","state":"open","body":"Implementation","created_at":"2026-11-01T12:00:00Z"}`, ""), nil
					}
					return response(`[]`, ""), nil
				}}
				e := event()
				e.Version = "2026-11-04T12:00:00Z"
				e.SubjectURL = "https://api.github.com/repos/acme/repo/pulls/7"
				fresh, err := g.Enrich(context.Background(), source, e)
				if err != nil {
					t.Fatal(err)
				}
				if len(fresh.Evidence) != 2 || fresh.Evidence[0].ReviewState != "" {
					t.Fatal("PR state confused with review state", fresh.Evidence)
				}
				review := fresh.Evidence[1]
				if review.ReviewState != state || review.Actor != "reviewer" || review.UpdatedAt != e.Version || review.Text == "" {
					t.Fatalf("lost review facts: %+v", review)
				}
				if review.ReviewBodyEmpty != (body == "") {
					t.Fatal("lost distinction between reviewer text and synthetic state citation")
				}
				if body != "" && review.Text != body {
					t.Fatal("review body changed")
				}
				payload := mustJSON(fresh)
				if !strings.Contains(payload, `"review_state":"`+state+`"`) {
					t.Fatal("review facts lost from source snapshot")
				}
				if body == "" && !strings.Contains(payload, `"review_body_empty":true`) {
					t.Fatal("synthetic state citation lost its marker")
				}

			})
		}
	}
}

func TestGitHubTransientReadRetryIsBoundedAndHonorsCancellation(t *testing.T) {
	for _, status := range []int{401, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
				calls++
				return errorResponse(status), errors.New("exit status 1")
			}}
			_, _, err := g.api(context.Background(), "github.com", "repos/acme/repo/pulls/7")
			want := 1
			if status == 503 {
				want = 2
			}
			if calls != want || err == nil {
				t.Fatal(calls, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
		calls++
		cancel()
		return errorResponse(503), errors.New("exit status 1")
	}}
	_, _, err := g.api(ctx, "github.com", "repos/acme/repo/pulls/7")
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("retry ignored cancellation", calls, err)
	}
}

func TestGitHubCLIErrorRecovery(t *testing.T) {
	for _, tc := range []struct {
		stderr, want string
		calls        int
	}{
		{"net/http: TLS handshake timeout", "TLS handshake timed out", 2},
		{"dial tcp: lookup api.github.com: no such host", "DNS", 2},
		{"connection reset by peer", "network", 2},
		{"please run gh auth login", "authentication", 1},
		{"x509: certificate expired", "certificate", 1},
		{"unknown flag: --include", "Upgrade GitHub CLI", 1},
		{"unknown failure", "GitHub CLI", 1},
	} {
		t.Run(tc.stderr, func(t *testing.T) {
			calls := 0
			g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
				calls++
				return nil, errors.New(tc.stderr + " private-value")
			}}
			_, _, err := g.api(context.Background(), "github.com", "user")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-value") || calls != tc.calls {
				t.Fatalf("got %v after %d calls", err, calls)
			}
		})
	}
}

func TestGitHubTimeoutRetrySucceeds(t *testing.T) {
	calls := 0
	g := GitHub{Run: func(context.Context, ...string) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("net/http: TLS handshake timeout")
		}
		return response(`{"login":"alice"}`, ""), nil
	}}
	if err := g.CheckIdentity(context.Background(), Source{Account: "alice"}); err != nil || calls != 2 {
		t.Fatalf("got %v after %d calls", err, calls)
	}
}

func TestGitHubCLIStderrIsBoundedAndRedacted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	g := GitHub{}
	ctx := context.Background()
	_, _, err := g.apiRequest(ctx, "github.com", "user")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing CLI: %v", err)
	}
	script := "#!/bin/sh\necho 'private-value: net/http: TLS handshake timeout' >&2\nprintf '%8192s' x >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	_, _, err = g.apiRequest(ctx, "github.com", "user")
	if err != errGitHubTLS || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("unexpected CLI diagnostic: %v", err)
	}
}
