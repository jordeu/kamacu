package isolation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

func modelRequest(c connections, r *http.Request) (*http.Request, error) {
	denied := errors.New("model request is outside the task grant")
	if r.Method != "POST" || r.URL.RawPath != "" || r.URL.IsAbs() || r.URL.ForceQuery || r.Header.Get("Content-Encoding") != "" {
		return nil, denied
	}
	host := "https://api.openai.com"
	fields := "model stream temperature top_p tools tool_choice "
	switch c.Engine {
	case "claude":
		if r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/messages/count_tokens" {
			return nil, denied
		}
		if r.URL.RawQuery != "" && r.URL.RawQuery != "beta=true" {
			return nil, denied
		}
		host = "https://api.anthropic.com"
		fields += "messages system max_tokens metadata stop_sequences thinking top_k output_config cache_control context_management"
	case "codex":
		if r.URL.Path != "/v1/responses" || r.URL.RawQuery != "" {
			return nil, denied
		}
		fields += "instructions input parallel_tool_calls reasoning store include text prompt_cache_key max_output_tokens stream_options client_metadata"
	case "pi", "opencode":
		if r.URL.Path != "/v1/chat/completions" || r.URL.RawQuery != "" {
			return nil, denied
		}
		fields += "messages store stop stream_options max_tokens max_completion_tokens frequency_penalty presence_penalty parallel_tool_calls reasoning_effort"
	default:
		return nil, denied
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, (8<<20)+1))
	if err != nil || len(b) > 8<<20 {
		return nil, denied
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil || v["model"] != c.Model {
		return nil, denied
	}
	for key := range v {
		if key == "" || strings.ContainsAny(key, " \t\r\n") || !strings.Contains(" "+fields+" ", " "+key+" ") {
			return nil, denied
		}
	}
	// Tool parameter schemas describe arguments to local code. They can
	// define fields such as "file_id" without referring to a provider
	// resource. Validate the tool kinds separately below.
	for key, value := range v {
		if key != "tools" && !localContent(value, 0) {
			return nil, denied
		}
	}
	if tools, ok := v["tools"]; ok {
		list, ok := tools.([]any)
		if !ok || len(list) > 256 {
			return nil, denied
		}
		for _, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, denied
			}
			switch obj["type"] {
			case nil:
				if c.Engine != "claude" {
					return nil, denied
				}
			case "namespace":
				// Codex groups its local function definitions. A namespace
				// cannot introduce a hosted tool or another namespace.
				members, ok := obj["tools"].([]any)
				if c.Engine != "codex" || !ok || len(members) > 128 {
					return nil, denied
				}
				for _, member := range members {
					fn, ok := member.(map[string]any)
					if !ok || fn["type"] != "function" && fn["type"] != "custom" {
						return nil, denied
					}
				}
			case "function", "custom":
				if c.Engine == "claude" {
					return nil, denied
				}
			default:
				return nil, denied
			}
		}
	}
	if c.Engine != "claude" {
		v["store"] = false
	}
	// Bound token use as well as request count. Never forward a guest's API
	// key, account selection, org, tracing headers, proxy or cookies.
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if n, ok := v[k].(float64); ok && n > 16384 {
			v[k] = 16384
		}
	}
	if c.Engine == "codex" && v["max_output_tokens"] == nil {
		v["max_output_tokens"] = 16384
	}
	if (c.Engine == "opencode" || c.Engine == "pi") && v["max_tokens"] == nil && v["max_completion_tokens"] == nil {
		v["max_completion_tokens"] = 16384
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return nil, denied
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", host+r.URL.Path, bytes.NewReader(payload))
	if err != nil {
		return nil, denied
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Engine == "claude" {
		req.Header.Set("x-api-key", c.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	return req, nil
}

// Reject provider-side references to files, conversations, remote image
// URLs and hosted tools. Model input itself is a permitted disclosure.
func localContent(v any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if !localContent(item, depth+1) {
				return false
			}
		}
	case map[string]any:
		if x["type"] == "item_reference" || x["type"] == "input_file" || x["type"] == "file" || x["type"] == "url" {
			return false
		}
		for key, val := range x {
			switch key {
			case "file_id", "file_url", "connector_id", "server_url":
				return false
			case "image_url":
				if s, ok := val.(string); ok && !strings.HasPrefix(s, "data:") {
					return false
				}
				if obj, ok := val.(map[string]any); ok {
					u, _ := obj["url"].(string)
					if !strings.HasPrefix(u, "data:") {
						return false
					}
				}
			}
			if !localContent(val, depth+1) {
				return false
			}
		}
	}
	return true
}

func (b *broker) serveModel(w http.ResponseWriter, r *http.Request) {
	if !b.plan.Access.Model || !b.authorized() {
		http.Error(w, "model grant unavailable", http.StatusForbidden)
		return
	}
	req, err := modelRequest(b.auth, r)
	if err != nil {
		http.Error(w, "unsupported model, request fields or provider tool", http.StatusForbidden)
		return
	}
	if !b.authorized() {
		http.Error(w, "grant expired", 403)
		return
	}
	resp, err := b.owner.client.Do(req)
	if err != nil {
		http.Error(w, "provider unavailable", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		// Never send raw provider errors to the VM.
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = 502
		}
		http.Error(w, "model request rejected by provider", status)
		return
	}
	media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if media != "text/event-stream" && media != "application/json" {
		http.Error(w, "unsupported response type", 502)
		return
	}
	w.Header().Set("Content-Type", media)
	in := io.LimitReader(resp.Body, 32<<20)
	buf := make([]byte, 32<<10)
	for {
		n, err := in.Read(buf)
		if n > 0 {
			if !b.live() {
				return
			}
			if _, e := w.Write(buf[:n]); e != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		if err != nil {
			return
		}
	}
}
