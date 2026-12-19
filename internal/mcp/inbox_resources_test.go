package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kamacu/internal/inbox"
)

func TestInboxResources(t *testing.T) {
	for _, protocol := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(protocol, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			box, server := inboxServer(t, &bridge{sessionID: "director", readOnly: true})
			own := observeQuestion(t, box, "director", "Private question")
			st, ct := mcp.NewInMemoryTransports()
			ss, err := server.Connect(ctx, st, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			updates, lists, acks := make(chan string, 16), make(chan string, 16), make(chan string, 16)
			c := mcp.NewClient(&mcp.Implementation{Name: "inbox", Version: "test"}, &mcp.ClientOptions{
				ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
					updates <- req.Params.URI
				},
				ResourceListChangedHandler: func(_ context.Context, _ *mcp.ResourceListChangedRequest) {
					lists <- "list"
				},
			})
			// Subscribe is asynchronous for subscriptions/listen. Only publish
			// after the SDK confirms that the relevant stream is listening.
			c.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if p, ok := req.GetParams().(*mcp.SubscriptionsAcknowledgedParams); ok {
						if p.Notifications.ResourcesListChanged {
							acks <- "list"
						}
						for _, uri := range p.Notifications.ResourceSubscriptions {
							acks <- uri
						}
					}
					return next(ctx, method, req)
				}
			})
			cs, err := c.Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()
			if caps := cs.InitializeResult().Capabilities.Resources; caps == nil || !caps.ListChanged || !caps.Subscribe {
				t.Fatal(caps)
			}
			expect := func(ch <-chan string, want string) {
				t.Helper()
				select {
				case got := <-ch:
					if got != want {
						t.Fatalf("got %q, want %q", got, want)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("no %q notification on %s", want, protocol)
				}
			}
			subscribe := func(uri string) {
				t.Helper()
				if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: uri}); err != nil {
					t.Fatal(err)
				}
				if protocol == "2026-07-28" {
					expect(acks, uri)
				}
			}
			checkList := func(uris ...string) {
				t.Helper()
				got := map[string]bool{}
				for resource, err := range cs.Resources(ctx, nil) {
					if err != nil || resource.MIMEType != "application/json" {
						t.Fatal(resource, err)
					}
					got[resource.URI] = true
				}
				if len(got) != len(uris) {
					t.Fatal(got)
				}
				for _, uri := range uris {
					if !got[uri] {
						t.Fatalf("missing %q in %v", uri, got)
					}
				}
			}
			read := func(uri string, dst any) {
				t.Helper()
				out, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
				if err != nil || len(out.Contents) != 1 || out.Contents[0].URI != uri || out.Contents[0].MIMEType != "application/json" {
					t.Fatal(out, err)
				}
				if err := json.Unmarshal([]byte(out.Contents[0].Text), dst); err != nil {
					t.Fatal(err)
				}
			}
			if protocol == "2026-07-28" {
				expect(acks, "list")
				// List-only listens must work before any URI subscription
				// and even before the first resources/list call.
				q := observeQuestion(t, box, "worker", "List change only")
				expect(lists, "list")
				if err := box.HideObserved(ctx, q.SessionID, true); err != nil {
					t.Fatal(err)
				}
				expect(lists, "list")
			}
			checkList(pendingURI)
			templates, err := cs.ListResourceTemplates(ctx, nil)
			if err != nil || len(templates.ResourceTemplates) != 1 || templates.ResourceTemplates[0].URITemplate != inboxURI+"{question_id}" {
				t.Fatal(templates, err)
			}
			for _, uri := range []string{inboxURI + own.ID, inboxURI + "changes", inboxURI + "%2e%2e%2fsettings"} {
				if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri}); err == nil {
					t.Fatalf("read invalid or self-authored resource %q", uri)
				}
			}
			subscribe(pendingURI)
			question := observeQuestion(t, box, "worker", "First")
			if err := box.HideObserved(ctx, question.SessionID, false); err != nil {
				t.Fatal(err)
			}
			uri := inboxURI + question.ID
			expect(updates, pendingURI)
			expect(lists, "list")
			checkList(pendingURI, uri)
			var pending inbox.Changes
			read(pendingURI, &pending)
			if pending.NextCursor == 0 || len(pending.Items) != 1 || pending.Items[0].ID != question.ID {
				t.Fatal(pending)
			}
			var saved inbox.Question
			read(uri, &saved)
			if saved.ID != question.ID || saved.Context != "Decision context" {
				t.Fatal(saved)
			}
			subscribe(uri)
			updated := observeQuestion(t, box, "worker", "Second")
			expect(updates, uri)
			expect(updates, pendingURI)
			expect(lists, "list")
			read(uri, &saved)
			if saved.Summary != "Second" || saved.Revision != updated.Revision {
				t.Fatal(saved)
			}
			if _, err := box.Dismiss(ctx, question.ID, updated.Revision); err != nil {
				t.Fatal(err)
			}
			expect(updates, uri)
			expect(updates, pendingURI)
			expect(lists, "list")
			checkList(pendingURI)
			if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri}); err == nil {
				t.Fatal("archived message still in pending resources")
			}
		})
	}
}

func TestInboxResourceWaitStopsWithLastListen(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	var waits atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("duration_seconds") == "0" {
			fmt.Fprint(w, `{"changed":false,"items":[],"next_cursor":0}`)
			return
		}
		if waits.Add(1) != 1 {
			t.Error("opened a second HTTP wait")
			return
		}
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(api.Close)
	t.Cleanup(api.CloseClientConnections)
	cs := connectTools(t, newServer("test", &bridge{base: api.URL, client: api.Client()}), nil)
	if err := cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: pendingURI}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("subscription did not start an HTTP wait")
	}
	if err := cs.Unsubscribe(t.Context(), &mcp.UnsubscribeParams{URI: pendingURI}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("unsubscribing did not cancel the HTTP wait")
	}
}

func TestInboxResourcesRespectToolSelection(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected API request %s", r.URL)
	}))
	defer api.Close()
	for _, tool := range []string{"list_projects", "get_inbox_message", "list_inbox", "wait_for_inbox_change"} {
		cs := connectTools(t, newServer("test", &bridge{base: api.URL, selection: map[string]bool{tool: false}}), nil)
		if cs.InitializeResult().Capabilities.Resources != nil {
			t.Errorf("selection %s exposed resources", tool)
		}
		if _, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: pendingURI}); err == nil {
			t.Errorf("selection %s could read the Inbox", tool)
		}
	}
}

func TestInboxResourceRedaction(t *testing.T) {
	box, srv := inboxServer(t, &bridge{selection: map[string]bool{"list_inbox": false, "get_inbox_message": false}})
	cs := connectTools(t, srv, nil)
	q := observeQuestion(t, box, "worker", "test-secret")
	for _, uri := range []string{pendingURI, inboxURI + q.ID} {
		result, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if err != nil || len(result.Contents) != 1 || strings.Contains(result.Contents[0].Text, "test-secret") || !strings.Contains(result.Contents[0].Text, "[redacted]") {
			t.Fatal(result, err)
		}
	}
}
