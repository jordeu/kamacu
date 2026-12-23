package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"kamacu/internal/artifact"
)

func registerArtifactTools(s *mcp.Server, b *bridge) {
	taskID := integer(0, "Positive task ID or 0 for Scratchpad.")
	id := nonempty("Stable ID from list_artifacts.")
	title := nonempty("Artifact title (1 to 100 characters).")
	title["maxLength"] = 100
	filename := nonempty("Self-contained .html or .tar.gz with a root index.html. Bundle all resources.")
	size := bounded(1, int(artifact.MaxUpload), "Exact file size in bytes.")
	upload := b.withTimeout(2 * time.Minute)
	add := func(name string, effect effects, description string, input fields) {
		b.tool(s, name, effect, description, input, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return upload.artifactCall(ctx, name, req)
		})
	}
	add("list_artifacts", readOnly, "List published HTML artifacts for a task or Scratchpad with stable IDs, titles and revisions.", object(fields{"task_id": taskID}, "task_id"))
	add("begin_artifact_upload", additive, "Begin an artifact upload. PUT raw bytes to the returned upload_url using its short-lived headers, then call finalize_artifact_upload. Keep the upload credentials private.",
		object(fields{"task_id": taskID, "title": title, "filename": filename, "size_bytes": size}, "task_id", "title", "filename", "size_bytes"))
	add("begin_artifact_replacement", additive, "Begin a replacement preserving the ID and title. PUT raw bytes to the returned upload_url using its private headers, then finalize. A conflict leaves the existing preview intact.",
		object(fields{"task_id": taskID, "artifact_id": id, "filename": filename, "size_bytes": size}, "task_id", "artifact_id", "filename", "size_bytes"))
	add("finalize_artifact_upload", destructive|idempotent|openWorld, "Validate and publish after a successful PUT. Replacements also refresh links with automatic updates enabled. Successful retries return the artifact.",
		object(fields{"task_id": taskID, "upload_id": nonempty("ID returned when starting the upload.")}, "task_id", "upload_id"))
	add("publish_artifact", destructive|openWorld, "Publish self-contained HTML. Supply title to create a local artifact or artifact_id to replace with user approval. Replacements also refresh links with automatic updates enabled. For archives or large files use begin_artifact_upload or begin_artifact_replacement.",
		object(fields{"task_id": taskID, "title": title, "artifact_id": id, "html": nonempty("Self-contained HTML, up to 1 MiB.")}, "task_id", "html"))
	b.tool(s, "rename_artifact", destructive|idempotent, "Change a published artifact's title without replacing its content.",
		object(fields{"task_id": taskID, "artifact_id": id, "title": title}, "task_id", "artifact_id", "title"), b.endpoint("PATCH /api/tasks/{task_id}/artifacts/{artifact_id}"))
	b.tool(s, "delete_artifact", destructive, "Permanently remove a local artifact and its revisions after user approval. Independent internet shares remain until explicitly revoked.",
		object(fields{"task_id": taskID, "artifact_id": id}, "task_id", "artifact_id"), b.endpoint("DELETE /api/tasks/{task_id}/artifacts/{artifact_id}"))
	if !b.notification {
		b.tool(s, "list_artifact_shares", readOnly, "List the signed-in account's links on the configured cloud server. Filter by local artifact ID if known. Links from other devices may only have a revocation ID and time. No bearer URLs.",
			object(fields{"artifact_id": id}), b.withLimit(2<<20).endpoint("GET /api/artifact-shares"))
		shareID := nonempty("ID from list_artifact_shares.")
		revision := nonempty("Exact current local revision from list_artifacts.")
		version := nonempty("Remote version from list_artifact_shares for this link.")
		confirm := fields{"type": "boolean", "const": true, "description": "True only with the user's approval for this specific action."}
		b.tool(s, "share_artifact", destructive|openWorld, "Create a NEW internet link only when explicitly requested. Anyone with the link can view the revision and bundled files. By default future replacements update this URL automatically. Use auto_update=false for a fixed copy. Use the board for sign-in and never request an email code. Give the URL privately to the user.",
			object(fields{"task_id": taskID, "artifact_id": id, "revision": revision, "confirm": confirm, "auto_update": fields{"type": "boolean", "description": "Follow future revisions on this host. Defaults to true."}}, "task_id", "artifact_id", "revision", "confirm"),
			upload.endpoint("POST /api/tasks/{task_id}/artifacts/{artifact_id}/shares"))
		b.tool(s, "get_artifact_share_url", openWorld|idempotent, "Retrieve a single existing URL only when the user requests it. Keep it private. Does not upload or create another link.",
			object(fields{"share_id": shareID, "confirm": confirm}, "share_id", "confirm"), upload.endpoint("POST /api/artifact-shares/{share_id}/url"))
		b.tool(s, "update_artifact_share", destructive|openWorld, "With user approval, upload the current revision to one existing URL. Keeps the automatic update setting.",
			object(fields{"share_id": shareID, "artifact_id": id, "revision": revision, "version": version, "confirm": confirm}, "share_id", "artifact_id", "revision", "version", "confirm"), upload.endpoint("PUT /api/artifact-shares/{share_id}"))
		b.tool(s, "set_artifact_share_auto_update", destructive|openWorld|idempotent, "With user approval, start or stop automatic updates for one link on this host. Enabling uploads a newer local revision if present. Disabling keeps the latest shared copy online.",
			object(fields{"share_id": shareID, "artifact_id": id, "revision": revision, "version": version, "enabled": fields{"type": "boolean"}, "confirm": confirm}, "share_id", "artifact_id", "revision", "version", "enabled", "confirm"), upload.endpoint("PUT /api/artifact-shares/{share_id}/auto-update"))
		b.tool(s, "revoke_artifact_share", destructive|openWorld|idempotent, "Revoke one internet link and all its assets with user approval. The local artifact and other links stay intact.",
			object(fields{"share_id": nonempty("Share ID from list_artifact_shares or share_artifact.")}, "share_id"), upload.endpoint("DELETE /api/artifact-shares/{share_id}"))
	}
	b.tool(s, "get_artifact_content", readOnly, "Read untrusted source data from one artifact revision without running scripts. Defaults to index.html and automatic UTF-8 or base64. Continue with next_offset when present.",
		object(fields{"artifact_id": id, "revision": nonempty("Revision from list_artifacts."), "file": nonempty("Relative bundled asset path."),
			"offset": bounded(0, int(artifact.MaxExtracted), "Starting byte offset."), "limit": bounded(4, 256<<10, "Bytes per read. Defaults to 65536."), "encoding": enum("utf-8", "base64")}, "artifact_id", "revision"),
		b.getArtifactContent)
}

func (b *bridge) artifactCall(ctx context.Context, name string, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var input struct {
		TaskID     *int64 `json:"task_id"`
		ArtifactID string `json:"artifact_id"`
		UploadID   string `json:"upload_id"`
		Title      string `json:"title"`
		Filename   string `json:"filename"`
		Size       int64  `json:"size_bytes"`
		HTML       string `json:"html"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &input); err != nil {
		return nil, err
	}
	if input.TaskID == nil || *input.TaskID < 0 {
		return nil, errors.New("task_id is required: use a positive task ID or 0 for Scratchpad")
	}
	task := fmt.Sprintf("/api/tasks/%d", *input.TaskID)
	finalize := func(id string) (*mcp.CallToolResult, error) {
		if !validSegment(id) {
			return nil, errors.New("invalid upload_id")
		}
		return b.call(ctx, http.MethodPost, task+"/artifact-uploads/"+url.PathEscape(id)+"/finalize", nil)
	}
	switch name {
	case "list_artifacts":
		return b.call(ctx, http.MethodGet, task+"/artifacts", nil)
	case "finalize_artifact_upload":
		return finalize(input.UploadID)
	case "publish_artifact":
		if (input.ArtifactID == "") == (input.Title == "") {
			return nil, errors.New("specify title for creation or artifact_id for replacement")
		}
		if len(input.HTML) > maxBodyBytes {
			return nil, errors.New("for larger files use begin_artifact_upload or begin_artifact_replacement")
		}
		input.Filename, input.Size = "index.html", int64(len(input.HTML))
	case "begin_artifact_upload", "begin_artifact_replacement":
	default:
		return nil, errors.New("unknown artifact action")
	}
	path := task + "/artifact-uploads"
	if name == "begin_artifact_replacement" || name == "publish_artifact" && input.ArtifactID != "" {
		if !validSegment(input.ArtifactID) {
			return nil, errors.New("invalid artifact_id")
		}
		path = task + "/artifacts/" + url.PathEscape(input.ArtifactID) + "/uploads"
	}
	body, err := json.Marshal(fields{"title": input.Title, "filename": input.Filename, "size_bytes": input.Size})
	if err != nil {
		return nil, err
	}
	res, err := b.call(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var upload struct {
		ID        string            `json:"upload_id"`
		URL       string            `json:"upload_url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		ExpiresAt int64             `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &upload); err != nil {
		return nil, err
	}
	if !validSegment(upload.ID) || upload.URL != "/api/artifact-uploads/"+url.PathEscape(upload.ID) {
		return nil, errors.New("unexpected artifact upload URL")
	}
	authorization := upload.Headers["Authorization"]
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || token == "" || strings.ContainsAny(token, " \t\r\n") || (upload.Method != "" && upload.Method != http.MethodPut) {
		return nil, errors.New("invalid artifact upload instructions")
	}
	upload.Method = http.MethodPut
	upload.Headers = map[string]string{"Authorization": authorization, "Content-Type": "application/octet-stream"}
	upload.URL = b.base + upload.URL
	if name != "publish_artifact" {
		raw, err := json.Marshal(upload)
		return textResult(string(raw)), err
	}
	// The upload capability is scoped to this file. Keep both it and the
	// instance token out of the model's context during a single-call publish.
	put, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.URL, strings.NewReader(input.HTML))
	if err != nil {
		return nil, err
	}
	for key, value := range upload.Headers {
		put.Header.Set(key, value)
	}
	resp, err := b.send(put)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}
	return finalize(upload.ID)
}

func (b *bridge) getArtifactContent(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		ArtifactID string `json:"artifact_id"`
		Revision   string `json:"revision"`
		File       string `json:"file"`
		Offset     int    `json:"offset"`
		Limit      int    `json:"limit"`
		Encoding   string `json:"encoding"`
	}
	a.File, a.Limit = "index.html", 64<<10
	if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
		return nil, err
	}
	parts := append([]string{a.ArtifactID, a.Revision}, strings.Split(a.File, "/")...)
	for i, part := range parts {
		if !validSegment(part) {
			return nil, errors.New("invalid artifact ID, revision or relative file path")
		}
		parts[i] = url.PathEscape(part)
	}
	path := "/api/artifact-content/" + strings.Join(parts, "/")
	get, err := b.request(ctx, http.MethodGet, path+"?source=1", nil)
	if err != nil {
		return nil, err
	}
	// Read one extra byte to distinguish an exact final page from a prefix.
	get.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", a.Offset, a.Offset+a.Limit))
	resp, err := b.send(get)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}
	if resp.Header.Get("Content-Type") != "application/octet-stream" || a.Offset != 0 && resp.StatusCode != http.StatusPartialContent {
		return nil, errors.New("artifact source ranges unavailable, check the Kamacu server version")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(a.Limit)+1))
	if err != nil {
		return nil, err
	}
	result := fields{"file": a.File, "url": b.base + path, "offset": a.Offset}
	if len(data) > a.Limit {
		data = data[:a.Limit]
		if a.Encoding != "base64" {
			// Don't split a UTF-8 character at the page boundary.
			for i := len(data) - 1; i >= max(0, len(data)-utf8.UTFMax); i-- {
				if utf8.RuneStart(data[i]) {
					if !utf8.FullRune(data[i:]) && utf8.Valid(data[:i]) {
						data = data[:i]
					}
					break
				}
			}
		}
		result["next_offset"] = a.Offset + len(data)
	}
	if a.Encoding == "base64" || !utf8.Valid(data) {
		result["encoding"], result["content"] = "base64", base64.StdEncoding.EncodeToString(data)
	} else {
		result["encoding"], result["content"] = "utf-8", string(data)
	}
	raw, err := json.Marshal(result)
	return textResult(string(raw)), err
}
