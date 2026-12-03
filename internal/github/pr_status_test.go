package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func statusFixture(t *testing.T) statusPRRaw {
	t.Helper()
	var p statusPRRaw
	err := json.Unmarshal([]byte(`{"state":"OPEN","headRefOid":"head","author":{"login":"author","__typename":"User"},"commits":{"nodes":[{"commit":{"oid":"head","statusCheckRollup":{"state":"SUCCESS","contexts":{"nodes":[{"__typename":"CheckRun","name":"Tests","status":"COMPLETED","conclusion":"SUCCESS"}]}}}}]}}`), &p)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func statusReviewFor(login, kind, state, body, head string, at int) statusReview {
	r := statusReview{Author: statusActor{Login: login, Kind: kind}, State: state, Body: body, SubmittedAt: fmt.Sprintf("2026-11-13T10:%02d:00Z", at)}
	r.Commit.OID = head
	return r
}
func statusComplete() map[string]bool {
	return map[string]bool{"Reviews": true, "Requests": true, "Threads": true, "Comments": true, "Checks": true}
}
func TestPRStatusHumanDecisions(t *testing.T) {
	for _, tt := range []struct {
		name      string
		reviews   []statusReview
		requested bool
		want      string
	}{
		{"current approval", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1)}, false, "approved"},
		{"old approval", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "old", 1)}, false, "approved"},
		{"re-request old approval", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "old", 1)}, true, "waiting"},
		{"re-request", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1)}, true, "waiting"},
		{"re-request after changes on older commit", []statusReview{statusReviewFor("alice", "User", "CHANGES_REQUESTED", "", "old", 1)}, true, "waiting"},
		{"re-request after changes on current commit", []statusReview{statusReviewFor("alice", "User", "CHANGES_REQUESTED", "", "head", 1)}, true, "waiting"},
		{"dismissed", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("alice", "User", "DISMISSED", "", "head", 2)}, false, "waiting"},
		{"comment does not erase approval", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("alice", "User", "COMMENTED", "Looks fine", "head", 2)}, false, "approved"},
		{"comment does not erase changes", []statusReview{statusReviewFor("alice", "User", "CHANGES_REQUESTED", "", "old", 1), statusReviewFor("alice", "User", "COMMENTED", "Thanks", "head", 2)}, false, "changes"},
		{"comment only", []statusReview{statusReviewFor("alice", "User", "COMMENTED", "Looks fine", "head", 1)}, false, "none"},
		{"uninvolved commenter is not an outstanding request", []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("bob", "User", "COMMENTED", "Thanks", "head", 2)}, false, "approved"},
		{"bot cannot approve for humans", []statusReview{statusReviewFor("robot", "Bot", "APPROVED", "", "head", 1)}, false, "none"},
		{"author cannot approve their own work", []statusReview{statusReviewFor("author", "User", "APPROVED", "", "head", 1)}, false, "none"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusFixture(t)
			p.Reviews.Nodes = tt.reviews
			if tt.requested {
				p.Requests.Nodes = []statusRequest{{Reviewer: statusActor{Login: "alice", Kind: "User"}}}
			}
			got := reducePRStatus(p, statusComplete())
			if got.Author != p.Author.Login {
				t.Fatalf("PR author missing: got %q want %q", got.Author, p.Author.Login)
			}
			if got.Humans.State != tt.want {
				t.Fatalf("humans=%+v want %s", got.Humans, tt.want)
			}
		})
	}
	p := statusFixture(t)
	p.Requests.Nodes = []statusRequest{{Reviewer: statusActor{Kind: "Team", Slug: "owners"}}}
	got := reducePRStatus(p, statusComplete())
	if got.Humans.State != "waiting" || got.Humans.Reviewers[0].Login != "team:owners" {
		t.Fatal(got.Humans)
	}
}
func TestPRStatusHumanReReviewDoesNotHideOtherChangeRequests(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{
		statusReviewFor("alice", "User", "CHANGES_REQUESTED", "", "old", 1),
		statusReviewFor("bob", "User", "CHANGES_REQUESTED", "", "head", 2),
	}
	p.Requests.Nodes = []statusRequest{{Reviewer: statusActor{Login: "alice", Kind: "User"}}}
	out := reducePRStatus(p, statusComplete())
	if out.Humans.State != "changes" || len(out.Humans.Reviewers) != 2 {
		t.Fatal(out.Humans)
	}
	alice, bob := out.Humans.Reviewers[0], out.Humans.Reviewers[1]
	if alice.Login != "alice" || alice.State != "waiting" || alice.Detail != "Re-review requested · previously requested changes" {
		t.Fatal(alice)
	}
	if bob.Login != "bob" || bob.State != "changes" {
		t.Fatal(bob)
	}
	p.Reviews.Nodes = p.Reviews.Nodes[:1]
	out = reducePRStatus(p, statusComplete())
	if out.Humans.State != "waiting" || out.CI.State != "pass" {
		t.Fatalf("re-requested changes with passing CI must wait for review: %+v", out)
	}
}

func TestPRStatusOlderHumanApprovalRetainsCommitNote(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "old", 1)}
	out := reducePRStatus(p, statusComplete())
	if out.Humans.State != "approved" || out.CI.State != "pass" || len(out.Humans.Reviewers) != 1 {
		t.Fatal(out)
	}
	if reviewer := out.Humans.Reviewers[0]; reviewer.State != "approved" || reviewer.Detail != "Approval is for an older commit" {
		t.Fatal(reviewer)
	}
}

func TestPRStatusBotOutcomes(t *testing.T) {
	for _, tt := range []struct{ name, state, body, head, want string }{
		{"comment-only clean", "COMMENTED", "No new findings", "head", "clean"},
		{"markdown clean", "COMMENTED", "## No new findings\n\nCommit verified", "head", "clean"},
		{"other comments are feedback", "COMMENTED", "Please check this condition", "head", "comments"},
		{"old clean result", "COMMENTED", "No new findings", "old", "stale"},
		{"negation is not clean", "COMMENTED", "Not true: no new findings", "head", "comments"},
		{"formal change request remains explicit", "CHANGES_REQUESTED", "No new findings", "head", "changes"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusFixture(t)
			p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("robot", "Bot", tt.state, tt.body, tt.head, 2)}
			out := reducePRStatus(p, statusComplete())
			if out.Humans.State != "approved" || out.Bots.State != tt.want {
				t.Fatalf("humans=%+v bots=%+v", out.Humans, out.Bots)
			}
		})
	}
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("robot", "Bot", "COMMENTED", "No new findings", "head", 2)}
	var thread statusThread
	if err := json.Unmarshal([]byte(`{"isResolved":false,"isOutdated":true,"comments":{"nodes":[{"author":{"login":"robot","__typename":"Bot"},"commit":{"oid":"old"}}]}}`), &thread); err != nil {
		t.Fatal(err)
	}
	p.Threads.Nodes = []statusThread{thread}
	out := reducePRStatus(p, statusComplete())
	if out.Bots.State != "comments" || out.Bots.Reviewers[0].Findings != 1 {
		t.Fatal("old unresolved finding was hidden by a clean run", out.Bots)
	}
	p.Threads.Nodes[0].IsResolved = true
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "clean" {
		t.Fatal(out.Bots)
	}
	p.Threads.Nodes = nil
	p.Comments.Nodes = []statusComment{{Author: statusActor{Login: "robot", Kind: "Bot"}, Body: "No new findings", CreatedAt: "2026-11-13T11:00:00Z"}}
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "unknown" {
		t.Fatal("untied issue comment cannot imply current clean result", out.Bots)
	}
	p.Comments.Nodes[0].Body = "No new findings\n\nhead"
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "clean" {
		t.Fatal(out.Bots)
	}
	complete := statusComplete()
	complete["Threads"] = false
	out = reducePRStatus(p, complete)
	if out.Bots.State != "unknown" || out.Humans.State != "none" {
		t.Fatal("partial bot history was treated as clean", out)
	}
}
func TestPRStatusChecksAndIncompleteData(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1)}
	for _, tt := range []struct{ raw, want string }{{"SUCCESS", "pass"}, {"PENDING", "pending"}, {"FAILURE", "fail"}, {"ERROR", "fail"}, {"EXPECTED", "pending"}, {"NEW_UNKNOWN_STATE", "unknown"}} {
		p.Commits.Nodes[0].Commit.Rollup.State = tt.raw
		got := reducePRStatus(p, statusComplete())
		if got.CI.State != tt.want {
			t.Fatal(tt, got.CI)
		}
	}
	p.Commits.Nodes[0].Commit.Rollup = nil
	got := reducePRStatus(p, statusComplete())
	if got.CI.State != "none" {
		t.Fatal(got.CI)
	}
	complete := statusComplete()
	complete["Reviews"] = false
	got = reducePRStatus(p, complete)
	if got.Humans.State != "unknown" {
		t.Fatal("incomplete human approval history", got)
	}
	complete = statusComplete()
	complete["Checks"] = false
	got = reducePRStatus(p, complete)
	if got.CI.State != "unknown" {
		t.Fatal(got.CI)
	}
}

func TestPRStatusReconcilesSupersededCheckFailure(t *testing.T) {
	for _, tt := range []struct {
		name, currentStatus, currentConclusion, workflow, want string
		complete, reverse                                      bool
		jobs                                                   int
	}{
		{"successful rerun", "COMPLETED", "SUCCESS", "lint", "pass", true, false, 1},
		{"successful rerun listed first", "COMPLETED", "SUCCESS", "lint", "pass", true, true, 1},
		{"queued rerun", "QUEUED", "", "lint", "pending", true, false, 1},
		{"failed rerun", "COMPLETED", "FAILURE", "lint", "fail", true, false, 1},
		{"unknown result", "COMPLETED", "", "lint", "fail", true, false, 1},
		{"different workflow", "COMPLETED", "SUCCESS", "another-lint", "fail", true, false, 2},
		{"incomplete checks", "COMPLETED", "SUCCESS", "lint", "fail", false, false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusRerunFixture(t)
			rollup := p.Commits.Nodes[0].Commit.Rollup
			checks := rollup.Contexts.Nodes
			checks[1].Status = tt.currentStatus
			checks[1].Conclusion = tt.currentConclusion
			checks[1].CheckSuite.WorkflowRun.Workflow.ID = tt.workflow
			if tt.reverse {
				checks[0], checks[1] = checks[1], checks[0]
			}
			complete := statusComplete()
			complete["Checks"] = tt.complete
			got := reducePRStatus(p, complete).CI
			if got.State != tt.want || len(got.Jobs) != tt.jobs {
				t.Fatalf("CI = %+v, want %s with %d jobs", got, tt.want, tt.jobs)
			}
		})
	}
}

func statusRerunFixture(t *testing.T) statusPRRaw {
	t.Helper()
	p := statusFixture(t)
	rollup := p.Commits.Nodes[0].Commit.Rollup
	rollup.State = "FAILURE"
	if err := json.Unmarshal([]byte(`[
		{"__typename":"CheckRun","name":"Validate PR title","databaseId":1,"status":"COMPLETED","conclusion":"CANCELLED","startedAt":"2026-11-26T13:47:17Z","checkSuite":{"app":{"slug":"github-actions"},"workflowRun":{"workflow":{"id":"lint"},"runNumber":1,"runAttempt":1}}},
		{"__typename":"CheckRun","name":"Validate PR title","databaseId":2,"status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-11-26T13:47:22Z","checkSuite":{"app":{"slug":"github-actions"},"workflowRun":{"workflow":{"id":"lint"},"runNumber":2,"runAttempt":1}}}
	]`), &rollup.Contexts.Nodes); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPRStatusKeepsFailuresWithoutVerifiedReplacement(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*statusRollup)
	}{
		{"workflow unavailable", func(rollup *statusRollup) {
			for i := range rollup.Contexts.Nodes {
				rollup.Contexts.Nodes[i].CheckSuite.WorkflowRun.Workflow.ID = ""
			}
		}},
		{"replacement run ID unavailable", func(rollup *statusRollup) {
			rollup.Contexts.Nodes[1].DatabaseID = 0
		}},
		{"same workflow execution", func(rollup *statusRollup) {
			rollup.Contexts.Nodes[1].CheckSuite.WorkflowRun.RunNumber = 1
		}},
		{"rollup error", func(rollup *statusRollup) {
			rollup.State = "ERROR"
		}},
		{"independent legacy failure with tied timestamp", func(rollup *statusRollup) {
			success := statusCheckRaw{checkEntry: checkEntry{
				Typename: "StatusContext", Context: "external CI", State: "SUCCESS", CreatedAt: "2026-11-26T13:48:00Z",
			}}
			failure := success
			failure.State = "FAILURE"
			rollup.Contexts.Nodes = append(rollup.Contexts.Nodes, success, failure)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusRerunFixture(t)
			tt.change(p.Commits.Nodes[0].Commit.Rollup)
			if got := reducePRStatus(p, statusComplete()).CI; got.State != "fail" {
				t.Fatalf("CI = %+v, want fail", got)
			}
		})
	}
}

func TestPRStatusReconcilesLaterWorkflowAttempt(t *testing.T) {
	p := statusRerunFixture(t)
	rerun := &p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes[1].CheckSuite.WorkflowRun
	rerun.RunNumber = 1
	rerun.RunAttempt = 2
	if got := reducePRStatus(p, statusComplete()).CI; got.State != "pass" {
		t.Fatalf("CI = %+v, want pass", got)
	}
}

func TestPRStatusUsesWorkflowOrderWhenOlderJobsHaveHigherIDs(t *testing.T) {
	for _, tt := range []struct {
		name, olderConclusion, newerConclusion, want string
	}{
		{"older cancellation", "CANCELLED", "SKIPPED", "pass"},
		{"current cancellation", "SUCCESS", "CANCELLED", "fail"},
		{"current failure", "SUCCESS", "FAILURE", "fail"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusRerunFixture(t)
			checks := p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes
			checks[0].DatabaseID, checks[1].DatabaseID = checks[1].DatabaseID, checks[0].DatabaseID
			checks[0].Conclusion, checks[1].Conclusion = tt.olderConclusion, tt.newerConclusion
			for i := range checks {
				checks[i].CheckSuite.WorkflowRun.Event = "pull_request"
			}
			got := reducePRStatus(p, statusComplete()).CI
			if got.State != tt.want || len(got.Jobs) != 1 || got.Jobs[0].State != tt.want {
				t.Fatalf("CI = %+v, want %s with one %s job", got, tt.want, tt.want)
			}
		})
	}
}

func TestPRStatusReconcilesSupersededChecksWithinWorkflowEvent(t *testing.T) {
	for _, tt := range []struct {
		name, pushConclusion, prConclusion, want string
	}{
		{"superseded cancellation", "SKIPPED", "SKIPPED", "pass"},
		{"latest pull request run cancelled", "SKIPPED", "CANCELLED", "fail"},
		{"latest pull request run failed", "SKIPPED", "FAILURE", "fail"},
		{"push run failed independently", "FAILURE", "SKIPPED", "fail"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := statusFixture(t)
			p.Head = "2dcef267"
			p.Commits.Nodes[0].Commit.OID = p.Head
			rollup := p.Commits.Nodes[0].Commit.Rollup
			rollup.State = "FAILURE"
			rollup.Contexts.Nodes = nil
			// The skipped push jobs were created after the replacement pull request jobs.
			raw := fmt.Sprintf(`[
				{"__typename":"CheckRun","name":"Unit tests","databaseId":144128247187,"status":"COMPLETED","conclusion":"SUCCESS","checkSuite":{"workflowRun":{"event":"push","workflow":{"id":"sched-ci"},"runNumber":10558,"runAttempt":1}}},
				{"__typename":"CheckRun","name":"Build","databaseId":144132217979,"status":"COMPLETED","conclusion":%q,"startedAt":"2026-12-03T08:59:33Z","checkSuite":{"workflowRun":{"event":"push","workflow":{"id":"sched-ci"},"runNumber":10558,"runAttempt":1}}},
				{"__typename":"CheckRun","name":"Build","databaseId":144128228514,"status":"COMPLETED","conclusion":"CANCELLED","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"id":"sched-ci"},"runNumber":10559,"runAttempt":1}}},
				{"__typename":"CheckRun","name":"Detect config-only release","databaseId":144128218391,"status":"COMPLETED","conclusion":"CANCELLED","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"id":"sched-ci"},"runNumber":10559,"runAttempt":1}}},
				{"__typename":"CheckRun","name":"Detect config-only release","databaseId":144128231352,"status":"COMPLETED","conclusion":"SUCCESS","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"id":"sched-ci"},"runNumber":10560,"runAttempt":1}}},
				{"__typename":"CheckRun","name":"Build","databaseId":144128285582,"status":"COMPLETED","conclusion":%q,"checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"id":"sched-ci"},"runNumber":10560,"runAttempt":1}}}
			]`, tt.pushConclusion, tt.prConclusion)
			if err := json.Unmarshal([]byte(raw), &rollup.Contexts.Nodes); err != nil {
				t.Fatal(err)
			}
			got := reducePRStatus(p, statusComplete()).CI
			if got.State != tt.want || len(got.Jobs) != 4 {
				t.Fatalf("CI = %+v, want %s with 4 jobs", got, tt.want)
			}
			hasFailedJob := false
			for _, job := range got.Jobs {
				hasFailedJob = hasFailedJob || job.State == "fail"
			}
			if hasFailedJob != (tt.want == "fail") {
				t.Fatalf("CI jobs = %+v, want to match CI state %q", got.Jobs, tt.want)
			}
			queuePR := prRaw{HeadRefOid: p.Head}
			for _, check := range rollup.Contexts.Nodes {
				queuePR.StatusCheckRollup = append(queuePR.StatusCheckRollup, check.checkEntry)
			}
			if got := queuePR.checks(p.Commits.Nodes[0].Commit); got != tt.want {
				t.Fatalf("review queue CI = %s, want %s", got, tt.want)
			}
		})
	}
}

func statusEnvelope(t *testing.T, p statusPRRaw) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": p}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestPRStatusPagination(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Page = statusPage{HasNext: true, Cursor: "page-2"}
	p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1)}
	// Struct fields without custom tags still decode case-insensitively, while
	// wire query field names use GitHub's exact spellings.
	first := statusEnvelope(t, p)
	second := statusFixture(t)
	second.Reviews.Nodes = []statusReview{statusReviewFor("bob", "User", "CHANGES_REQUESTED", "", "head", 2)}
	calls := 0
	fetch := StatusFetcher{Query: func(_ context.Context, v map[string]any) ([]byte, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		if v["reviewsCursor"] != "page-2" || v["readThreads"] != false {
			t.Fatalf("bad pagination variables: %v", v)
		}
		return statusEnvelope(t, second), nil
	}}
	out, err := fetch.Fetch(t.Context(), "Acme/Repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || out.Humans.State != "changes" || len(out.Humans.Reviewers) != 2 || out.Repository != "acme/repo" {
		t.Fatal(calls, out)
	}
	calls = 0
	second.Head = "changed"
	_, err = fetch.Fetch(t.Context(), "acme/repo", 7)
	if err == nil {
		t.Fatal("head changes must not combine unrelated snapshots")
	}
	fetch.Query = func(context.Context, map[string]any) ([]byte, error) {
		return []byte(`{"errors":[{"message":"denied"}]}`), nil
	}
	if _, err = fetch.Fetch(t.Context(), "acme/repo", 7); err == nil {
		t.Fatal("GraphQL errors treated as no data")
	}
}
func TestPRStatusCacheDedupAndStale(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	fail := false
	svc := NewPRStatusService(func(context.Context, string, int64) (PRStatus, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		if fail {
			return PRStatus{}, errors.New("offline")
		}
		v := UnknownPRStatus("acme/repo", 7, "")
		v.CI.State = "pass"
		v.Humans.State = "approved"
		stamp := now
		v.FetchedAt = &stamp
		return v, nil
	}, func() time.Time { return now })
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); svc.Get(t.Context(), "acme/repo", 7) }()
	}
	<-started
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate concurrent requests", calls.Load())
	}
	now = now.Add(61 * time.Second)
	fail = true
	out := svc.Get(t.Context(), "acme/repo", 7)
	if !out.Stale || out.Error != "offline" || out.Humans.State != "approved" {
		t.Fatal(out)
	}
	svc.Get(t.Context(), "acme/repo", 7)
	if calls.Load() != 2 {
		t.Fatal("failed attempts were not throttled")
	}
}

func TestPRStatusRefreshBypassesCacheAndRetainsFailedSnapshot(t *testing.T) {
	var calls int
	now := time.Now()
	svc := NewPRStatusService(func(context.Context, string, int64) (PRStatus, error) {
		calls++
		if calls == 3 {
			return PRStatus{}, errors.New("offline")
		}
		out := UnknownPRStatus("acme/repo", 7, "")
		out.Lifecycle = "merged" // Even the longer terminal-state TTL is bypassed.
		out.Head = fmt.Sprintf("head-%d", calls)
		out.FetchedAt = &now
		return out, nil
	}, nil)
	svc.Get(t.Context(), "acme/repo", 7)
	svc.Get(t.Context(), "acme/repo", 7)
	if calls != 1 {
		t.Fatal("ordinary reads should be cached", calls)
	}
	result := svc.Refresh(t.Context(), "ACME/REPO", 7)
	if calls != 2 || result.Head != "head-2" || result.Stale {
		t.Fatal("forced refresh used cache", calls, result)
	}
	if cached := svc.Get(t.Context(), "acme/repo", 7); calls != 2 || cached.Head != "head-2" {
		t.Fatal("refresh did not update shared cache", calls, cached)
	}
	result = svc.Refresh(t.Context(), "acme/repo", 7)
	if calls != 3 || !result.Stale || result.Head != "head-2" || result.Error != "offline" {
		t.Fatal("failed refresh lost prior snapshot", calls, result)
	}
	result = svc.Refresh(t.Context(), "acme/repo", 7)
	if calls != 4 || result.Stale || result.Head != "head-4" {
		t.Fatal("retry must bypass failure cache", calls, result)
	}
}

func TestPRStatusBotChecksUseLatestRunAndStickyComment(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("robot", "Bot", "COMMENTED", "No new findings", "old", 1)}
	var checks []statusCheckRaw
	if err := json.Unmarshal([]byte(`[{"__typename":"CheckRun","name":"Review","databaseId":1,"status":"IN_PROGRESS","startedAt":"2026-11-13T10:00:00Z","checkSuite":{"app":{"slug":"robot"}}},{"__typename":"CheckRun","name":"Review","databaseId":2,"status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-11-13T11:00:00Z","checkSuite":{"app":{"slug":"robot"}}}]`), &checks); err != nil {
		t.Fatal(err)
	}
	p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes = checks
	out := reducePRStatus(p, statusComplete())
	if out.Bots.State == "running" || len(out.CI.Jobs) != 1 {
		t.Fatal("superseded pending run affected current bot outcome", out)
	}
	checks[1].Status = "QUEUED"
	checks[1].StartedAt = ""
	checks[1].Conclusion = ""
	p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes = checks
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "running" {
		t.Fatal("new queued bot run not detected", out.Bots)
	}
	p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes = nil
	p.Comments.Nodes = []statusComment{{Author: statusActor{Login: "robot", Kind: "Bot"}, Body: "No new findings\n\nhead", CreatedAt: "2025-01-01T00:00:00Z", UpdatedAt: "2026-11-13T11:00:00Z"}}
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "clean" {
		t.Fatal("updated sticky bot outcome was ignored", out.Bots)
	}
	var thread statusThread
	if err := json.Unmarshal([]byte(`{"comments":{"nodes":[{"author":null}]}}`), &thread); err != nil {
		t.Fatal(err)
	}
	p.Threads.Nodes = []statusThread{thread}
	out = reducePRStatus(p, statusComplete())
	if out.Bots.State != "unknown" {
		t.Fatal("unknown unresolved thread author treated as clear", out.Bots)
	}
}

func TestPRStatusFormalBotApprovalIsNotInventedNoFindings(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("robot", "Bot", "APPROVED", "Approved with non-blocking notes", "head", 1)}
	out := reducePRStatus(p, statusComplete())
	if out.Bots.State != "complete" || out.Bots.Reviewers[0].State != "approved" || out.Humans.State != "none" {
		t.Fatal(out)
	}
	complete := statusComplete()
	complete["Checks"] = false
	p.Commits.Nodes[0].Commit.Rollup.State = "FAILURE"
	out = reducePRStatus(p, complete)
	if out.CI.State != "fail" {
		t.Fatal("known native failure hidden by incomplete details", out.CI)
	}
}

func TestPRStatusPartialBotErrorsDoNotEraseHumanAndCI(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("robot", "Bot", "COMMENTED", "No new findings", "head", 2)}
	var payload map[string]any
	if err := json.Unmarshal(statusEnvelope(t, p), &payload); err != nil {
		t.Fatal(err)
	}
	payload["errors"] = []any{map[string]any{"path": []any{"repository", "pullRequest", "reviewThreads"}, "message": "Unavailable"}}
	raw, _ := json.Marshal(payload)
	fetch := StatusFetcher{Query: func(context.Context, map[string]any) ([]byte, error) { return raw, nil }}
	out, err := fetch.Fetch(t.Context(), "acme/repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	if out.Humans.State != "approved" || out.CI.State != "pass" || out.Bots.State != "unknown" {
		t.Fatal(out)
	}
}

func TestPRStatusBotPaginationFailuresKeepCompletedPrimary(t *testing.T) {
	for _, connection := range []string{"comments", "threads"} {
		for _, failure := range []string{"transport", "deadline", "malformed"} {
			t.Run(connection+"/"+failure, func(t *testing.T) {
				p := statusFixture(t)
				p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1), statusReviewFor("robot", "Bot", "COMMENTED", "No new findings", "head", 2)}
				if connection == "comments" {
					p.Comments.Page = statusPage{HasNext: true, Cursor: "more"}
				} else {
					p.Threads.Page = statusPage{HasNext: true, Cursor: "more"}
				}
				first := statusEnvelope(t, p)
				observed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
				now := observed
				calls := 0
				fetch := StatusFetcher{Now: func() time.Time { return now }, Query: func(_ context.Context, v map[string]any) ([]byte, error) {
					calls++
					if calls == 1 {
						return first, nil
					}
					if v["readReviews"] != false || v["readRequests"] != false || v["readChecks"] != false {
						t.Fatal("primary sections are not complete", v)
					}
					now = observed.Add(time.Second)
					switch failure {
					case "deadline":
						return nil, context.DeadlineExceeded
					case "malformed":
						return []byte("not JSON"), nil
					default:
						return nil, errors.New("offline")
					}
				}}
				out, err := fetch.Fetch(t.Context(), "acme/repo", 7)
				if err != nil {
					t.Fatal(err)
				}
				if calls != 2 || out.Humans.State != "approved" || out.CI.State != "pass" || out.Bots.State != "unknown" || out.Error == "" || out.Stale {
					t.Fatal(calls, out)
				}
				if out.FetchedAt == nil || !out.FetchedAt.Equal(observed) {
					t.Fatal("partial snapshot must retain observation time", out.FetchedAt)
				}
			})
		}
	}
}

func TestPRStatusPaginationFailureDoesNotInventCompleteHumanHistory(t *testing.T) {
	p := statusFixture(t)
	p.Reviews.Nodes = []statusReview{statusReviewFor("alice", "User", "APPROVED", "", "head", 1)}
	p.Reviews.Page = statusPage{HasNext: true, Cursor: "more"}
	first := statusEnvelope(t, p)
	calls := 0
	fetch := StatusFetcher{Query: func(context.Context, map[string]any) ([]byte, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		return nil, errors.New("offline")
	}}
	if _, err := fetch.Fetch(t.Context(), "acme/repo", 7); err == nil {
		t.Fatal("incomplete human decisions cannot be treated as verified approval")
	}
}

func TestPRStatusEmptyBotReviewUsesActualCommit(t *testing.T) {
	for _, tt := range []struct{ head, state, body, want string }{{"head", "COMMENTED", "", "complete"}, {"old", "COMMENTED", "", "stale"}, {"head", "DISMISSED", "No new findings", "unknown"}} {
		p := statusFixture(t)
		p.Reviews.Nodes = []statusReview{statusReviewFor("robot", "Bot", tt.state, tt.body, tt.head, 1)}
		out := reducePRStatus(p, statusComplete())
		if out.Bots.State != tt.want {
			t.Fatal(tt, out.Bots)
		}
		if tt.head == "head" && out.Bots.Reviewers[0].State == "stale" {
			t.Fatal("current-head review labeled outdated", out.Bots)
		}
	}
}

func TestPRStatusStartupFailureIsFailedJob(t *testing.T) {
	p := statusFixture(t)
	p.Commits.Nodes[0].Commit.Rollup.State = "FAILURE"
	job := &p.Commits.Nodes[0].Commit.Rollup.Contexts.Nodes[0]
	job.Conclusion = "STARTUP_FAILURE"
	out := reducePRStatus(p, statusComplete())
	if out.CI.State != "fail" || len(out.CI.Jobs) != 1 || out.CI.Jobs[0].State != "fail" || out.CI.Jobs[0].Detail != "startup_failure" {
		t.Fatal(out.CI)
	}
}

func TestPRStatusCanceledQueuedReadDoesNotStartFetch(t *testing.T) {
	calls := 0
	svc := NewPRStatusService(func(context.Context, string, int64) (PRStatus, error) {
		calls++
		return PRStatus{}, errors.New("should not run")
	}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := svc.Get(ctx, "acme/repo", 7)
	if calls != 0 || out.Error == "" {
		t.Fatal(calls, out)
	}
}
