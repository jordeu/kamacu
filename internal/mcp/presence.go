package mcp

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerPresenceTools(s *mcp.Server, b *bridge) {
	b.tool(s, "get_user_activity", readOnly, "Read viewing, typing and away metadata to avoid interrupting active sessions. Requires the instance token. No keystroke content is captured.", object(nil), b.getUserActivity)
}

func (b *bridge) getUserActivity(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.call(ctx, http.MethodGet, "/api/presence", nil)
}
