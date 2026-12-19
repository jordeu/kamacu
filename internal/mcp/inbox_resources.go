package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kamacu/internal/inbox"
)

const (
	inboxURI   = "kamacu://inbox/"
	pendingURI = inboxURI + "pending"
)

type inboxResources struct {
	server *mcp.Server
	bridge *bridge

	mu        sync.Mutex
	current   inbox.Changes
	listeners int
	cancel    context.CancelFunc
	legacy    sync.Once
}

func registerInboxResources(s *mcp.Server, b *bridge) {
	r := &inboxResources{server: s, bridge: b.withLimit(4 << 20)}
	s.AddResource(&mcp.Resource{
		URI: pendingURI, Name: "Pending Inbox", MIMEType: "application/json",
		Description: "Pending message summaries from other sessions and a cursor for wait_for_inbox_change.",
	}, r.read)
	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: inboxURI + "{question_id}", Name: "Pending Inbox message", MIMEType: "application/json",
	}, r.read)
	s.AddReceivingMiddleware(r.monitor)
}

func inboxMessageID(uri string) (string, bool) {
	id, ok := strings.CutPrefix(uri, inboxURI)
	// Kamacu mints canonical UUIDs. Never let a URI select another API route.
	return id, ok && len(id) == 36 && uuid.Validate(id) == nil
}

func subscribeInbox(_ context.Context, req *mcp.SubscribeRequest) error {
	if _, ok := inboxMessageID(req.Params.URI); !ok && req.Params.URI != pendingURI {
		return mcp.ResourceNotFoundError(req.Params.URI)
	}
	return nil
}

func (r *inboxResources) read(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	release, err := r.bridge.acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	uri := req.Params.URI
	var data []byte
	if uri == pendingURI {
		page, err := r.snapshot(ctx, 0, 0)
		if err != nil {
			return nil, err
		}
		data, err = json.Marshal(fields{"items": page.Items, "next_cursor": page.NextCursor})
		if err != nil {
			return nil, err
		}
	} else {
		id, ok := inboxMessageID(uri)
		if !ok {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		path := "/api/inbox/" + id + "?pending=1"
		resp, err := r.bridge.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, errors.New(r.bridge.redact(err.Error()))
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		data, err = r.bridge.readBody(resp, path)
		if err != nil {
			return nil, errors.New(r.bridge.redact(err.Error()))
		}
		if !json.Valid(data) {
			return nil, errors.New("invalid Inbox message from Kamacu")
		}
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
		{URI: uri, MIMEType: "application/json", Text: r.bridge.redactResult(string(data))},
	}}, nil
}

func (r *inboxResources) snapshot(ctx context.Context, since int64, seconds int) (inbox.Changes, error) {
	data, err := r.bridge.inboxChanges(ctx, since, seconds, true)
	if err != nil {
		return inbox.Changes{}, errors.New(r.bridge.redact(err.Error()))
	}
	var page inbox.Changes
	if err := json.Unmarshal(data, &page); err != nil || page.Items == nil || page.NextCursor < since {
		return inbox.Changes{}, errors.New("invalid Inbox snapshot from Kamacu")
	}
	for _, item := range page.Items {
		if _, ok := inboxMessageID(inboxURI + item.ID); !ok {
			return inbox.Changes{}, errors.New("invalid Inbox message ID from Kamacu")
		}
	}
	return page, nil
}

// The SDK routes notifications and tracks per-URI subscriptions. Observe
// subscriptions/listen too, since a client can opt in to list changes alone.
// Tool-only clients make no background HTTP requests.
func (r *inboxResources) monitor(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		var legacy *mcp.ServerSession
		switch v := req.(type) {
		case *mcp.ListResourcesRequest:
			if v.ProtocolVersion() < "2026-07-28" {
				legacy = v.Session
			}
		case *mcp.SubscribeRequest:
			if err := subscribeInbox(ctx, v); err != nil {
				return nil, err
			}
			legacy = v.Session
		case *mcp.SubscriptionsListenRequest:
			n := v.Params.Notifications
			if n == nil || (!n.ResourcesListChanged && len(n.ResourceSubscriptions) == 0) {
				return next(ctx, method, req)
			}
		default:
			return next(ctx, method, req)
		}
		release, err := r.bridge.acquire()
		if err != nil {
			return nil, err
		}
		page, err := r.snapshot(ctx, 0, 0)
		release()
		if err != nil {
			return nil, err
		}
		r.update(ctx, page)
		if legacy != nil {
			// Earlier versions receive list changes on the stdio session.
			r.legacy.Do(func() {
				r.listen()
				go func() { _ = legacy.Wait(); r.unlisten() }()
			})
		} else if method == "subscriptions/listen" {
			r.listen()
			defer r.unlisten()
		}
		return next(ctx, method, req)
	}
}

// Share one long poll across all listens on the stdio server.
func (r *inboxResources) listen() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners++
	if r.listeners == 1 {
		ctx, cancel := context.WithCancel(context.Background())
		r.cancel = cancel
		go r.watch(ctx)
	}
}

func (r *inboxResources) unlisten() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners--
	if r.listeners == 0 {
		r.cancel()
	}
}

func (r *inboxResources) watch(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		r.mu.Lock()
		cursor := r.current.NextCursor
		r.mu.Unlock()
		page, err := r.snapshot(ctx, cursor, maxSubscribeSeconds)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				backoff = min(backoff*2, 30*time.Second)
				continue
			}
		}
		backoff = time.Second
		if page.Changed {
			r.update(ctx, page)
		}
	}
}

func (r *inboxResources) update(ctx context.Context, page inbox.Changes) {
	r.mu.Lock()
	old := r.current
	if page.NextCursor < old.NextCursor {
		r.mu.Unlock()
		return
	}
	r.current = page
	if slices.Equal(old.Items, page.Items) {
		r.mu.Unlock()
		return
	}
	previous := make(map[string]inbox.PendingItem, len(old.Items))
	for _, item := range old.Items {
		previous[item.ID] = item
	}
	var updated []string
	for _, item := range page.Items {
		before := previous[item.ID]
		delete(previous, item.ID)
		if item != before {
			uri := inboxURI + item.ID
			r.server.AddResource(&mcp.Resource{
				URI: uri, Name: "Inbox message " + item.ID, MIMEType: "application/json",
				Description: fmt.Sprintf("Pending Inbox message at revision %d.", item.Revision),
			}, r.read)
			updated = append(updated, uri)
		}
	}
	for id := range previous {
		r.server.RemoveResources(inboxURI + id)
		updated = append(updated, inboxURI+id)
	}
	r.mu.Unlock()
	for _, uri := range append(updated, pendingURI) {
		_ = r.server.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: uri})
	}
}
