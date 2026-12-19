package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Keep the advertised schema and the actual validation together. The typed
// SDK helper validates before dispatch and maps ordinary handler errors to
// isError results. RawMessage preserves null, explicit false and integer IDs.
type fields = map[string]any

func object(properties fields, required ...string) fields {
	if properties == nil {
		properties = fields{}
	}
	s := fields{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(description string) fields {
	return fields{"type": "string", "description": description}
}

func nonempty(description string) fields {
	return fields{"type": "string", "minLength": 1, "description": description}
}

func integer(minimum int, description string) fields {
	return fields{"type": "integer", "minimum": minimum, "description": description}
}

func bounded(minimum, maximum int, description string) fields {
	return fields{"type": "integer", "minimum": minimum, "maximum": maximum, "description": description}
}

func optionalID(description string) fields {
	return fields{"type": []string{"integer", "null"}, "minimum": 1, "description": description}
}

func boolean(description string) fields {
	return fields{"type": "boolean", "description": description}
}

func enum(values ...string) fields {
	return fields{"type": "string", "enum": values}
}

func array(items fields, minimum int) fields {
	return fields{"type": "array", "items": items, "minItems": minimum}
}

type effects uint8

const (
	readOnly effects = 1 << iota
	additive
	destructive
	idempotent
	openWorld
)

func (e effects) annotations() *mcp.ToolAnnotations {
	destructiveHint, open := e&destructive != 0, e&openWorld != 0
	return &mcp.ToolAnnotations{
		ReadOnlyHint: e&readOnly != 0, DestructiveHint: &destructiveHint,
		IdempotentHint: e&idempotent != 0, OpenWorldHint: &open,
	}
}

func (b *bridge) tool(s *mcp.Server, name string, effect effects, description string, input fields, handle mcp.ToolHandler) {
	if b.readOnly && effect&readOnly == 0 {
		return
	}
	if b.selection != nil {
		if _, selected := b.selection[name]; !selected {
			return
		}
		b.selection[name] = true
	}
	tool := &mcp.Tool{Name: name, Description: description, InputSchema: input, OutputSchema: outputSchema(name), Annotations: effect.annotations()}
	handle = withRecover(name, handle)
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, args json.RawMessage) (*mcp.CallToolResult, any, error) {
		release, err := b.acquire()
		if err != nil {
			return nil, nil, err
		}
		defer release()
		// Dispatch exactly the validated arguments, including the SDK's {}
		// when a client omits the optional arguments property.
		req.Params.Arguments = args
		res, err := handle(ctx, req)
		if err != nil {
			if _, protocol := err.(*jsonrpc.Error); !protocol {
				err = errors.New(b.redact(err.Error()))
			}
			return nil, nil, err
		}
		if res == nil || len(res.Content) != 1 {
			return nil, nil, errors.New("missing Kamacu result")
		}
		content, ok := res.Content[0].(*mcp.TextContent)
		if !ok || content == nil {
			return nil, nil, errors.New("unexpected Kamacu result")
		}
		if res.IsError {
			content.Text = b.redact(content.Text)
			return res, nil, nil
		}
		content.Text = b.redactResult(content.Text)
		// Preserve the original HTTP JSON in text for existing consumers.
		// Object-shaped structuredContent also works with pre-2026 clients.
		raw := json.RawMessage(strings.TrimSpace(content.Text))
		if len(raw) == 0 {
			return nil, fields{"ok": true}, nil
		}
		if !json.Valid(raw) {
			return nil, nil, errors.New("invalid JSON response from Kamacu")
		}
		switch raw[0] {
		case '{':
			return res, raw, nil
		case '[':
			return res, fields{"items": raw}, nil
		default:
			return res, fields{"value": raw}, nil
		}
	})
}

// Tools and resources share the same request and concurrency limits.
func (b *bridge) acquire() (func(), error) {
	if b.limit != nil && !b.limit.Allow() {
		return nil, errors.New("Kamacu tool rate limit reached. Wait briefly before trying again.")
	}
	if b.inFlight == nil {
		return func() {}, nil
	}
	select {
	case b.inFlight <- struct{}{}:
		return func() { <-b.inFlight }, nil
	default:
		return nil, errors.New("too many active Kamacu calls. Wait for one to finish")
	}
}

// Do not echo instance credentials, even when an upstream error includes
// request data. Artifact uploads use a separate, deliberately scoped token.
func (b *bridge) redact(text string) string {
	for _, secret := range []string{b.token, b.telegramToken} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

// Kamacu generates 64-character hexadecimal instance tokens. A very short
// placeholder in a client configuration can also match JSON syntax (e.g. the
// t in true). For such values only redact an exact JSON string.
func (b *bridge) redactResult(text string) string {
	for _, secret := range []string{b.token, b.telegramToken} {
		if secret == "" {
			continue
		}
		if len(secret) < 8 {
			quoted, _ := json.Marshal(secret)
			text = strings.ReplaceAll(text, string(quoted), `"[redacted]"`)
		} else {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

// A panic is an internal protocol error. Do not send stack traces, inputs
// or other potentially sensitive panic values to clients.
func withRecover(name string, h mcp.ToolHandler) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (result *mcp.CallToolResult, err error) {
		defer func() {
			if recover() != nil {
				result = nil
				err = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal handler error in " + name}
			}
		}()
		return h(ctx, req)
	}
}

// endpoint is for fixed Kamacu routes. No caller-supplied method, URL, headers
// or free-form request body. Consume path arguments first, then encode the
// remaining schema-checked fields as a query (GET) or JSON (all other verbs).
// Optional adapters handle the few UI wire names that differ from MCP names.
type arguments map[string]any

func (b *bridge) endpoint(route string, adapt ...func(arguments) error) mcp.ToolHandler {
	method, path, _ := strings.Cut(route, " ")
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := arguments{}
		if len(req.Params.Arguments) != 0 {
			dec := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
			dec.UseNumber()
			if err := dec.Decode(&args); err != nil {
				return nil, err
			}
		}
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if !strings.HasPrefix(part, "{") {
				continue
			}
			key := strings.Trim(part, "{}")
			value, ok := args[key]
			id := fmt.Sprint(value)
			if !ok || value == nil || !validSegment(id) {
				return nil, fmt.Errorf("invalid %s", key)
			}
			parts[i] = url.PathEscape(id)
			delete(args, key)
		}
		target := strings.Join(parts, "/")
		for _, fn := range adapt {
			if err := fn(args); err != nil {
				return nil, err
			}
		}
		if len(args) == 0 && method != http.MethodPatch && method != http.MethodPut {
			return b.call(ctx, method, target, nil)
		}
		if method == http.MethodGet {
			q := url.Values{}
			for key, value := range args {
				// Issue search uses true/false. Other UI toggles use 1.
				if flag, ok := value.(bool); ok && key != "include_closed" && key != "assigned_to_me" {
					if flag {
						q.Set(key, "1")
					}
					continue
				}
				q.Set(key, fmt.Sprint(value))
			}
			if len(q) > 0 {
				target += "?" + q.Encode()
			}
			return b.call(ctx, method, target, nil)
		}
		body, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		return b.call(ctx, method, target, bytes.NewReader(body))
	}
}

func validSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\") && !strings.ContainsFunc(s, unicode.IsControl)
}
