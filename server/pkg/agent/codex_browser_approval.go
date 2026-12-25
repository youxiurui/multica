package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var browserServerName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,100}$")

// Only Codex tool confirmations can be answered with a one-shot decision.
// Never send login URLs, arbitrary server forms, credentials or executable
// browser scripts to chat. Do not request a conversation-wide grant.
func (c *codexClient) browserApproval(raw json.RawMessage) any {
	decline := map[string]any{"action": "decline", "content": nil, "_meta": nil}
	var req struct {
		ServerName      string
		Mode            string
		Message         string
		URL             string
		RequestedSchema *struct {
			Type       string
			Properties map[string]json.RawMessage
			Required   []string
		}
		Meta struct {
			Kind       string          `json:"codex_approval_kind"`
			Tool       string          `json:"tool_name"`
			Params     json.RawMessage `json:"tool_params"`
			NeedsInput bool            `json:"codex_requires_user_input"`
		} `json:"_meta"`
	}
	if json.Unmarshal(raw, &req) != nil || !browserServerName.MatchString(req.ServerName) ||
		(req.Mode != "" && req.Mode != "form") || req.URL != "" || req.Meta.Kind != "mcp_tool_call" || req.Meta.NeedsInput {
		return decline
	}
	if s := req.RequestedSchema; s == nil || s.Type != "object" || len(s.Required) > 0 {
		return decline
	}
	// Some Codex releases offer an optional persistence choice.
	// Omitting it is the protocol's one-call approval.
	for key := range req.RequestedSchema.Properties {
		if key != "persist" {
			return decline
		}
	}
	switch req.Meta.Tool {
	case "browser_tabs", "browser_find", "browser_snapshot", "browser_navigate", "browser_navigate_back", "browser_click", "browser_hover", "browser_wait_for", "browser_take_screenshot", "browser_network_requests", "browser_console_messages":
	default:
		return decline
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(req.Meta.Params, &args) != nil || args == nil {
		return decline
	}
	if req.Meta.Tool == "browser_tabs" {
		var action string
		if json.Unmarshal(args["action"], &action) != nil || (action != "list" && action != "select" && action != "new") {
			return decline
		}
	}
	for name := range args {
		switch strings.ToLower(name) {
		case "password", "token", "secret", "cookie", "authorization", "headers", "code", "script", "function":
			return decline
		}
	}
	// Preserve the original JSON values, including numeric precision, and
	// escape control characters so arguments cannot inject a second prompt.
	detail := fmt.Sprintf("MCP=%s\ntool=%s\nargs=%s", req.ServerName, req.Meta.Tool, req.Meta.Params)
	if req.Message != "" {
		detail += fmt.Sprintf("\nmessage=%q", req.Message)
	}
	if len(detail) > 2600 || c.cfg.CodexInteraction(protocol.TaskInteraction{Kind: "browser", Detail: detail}).Decision != "approve" {
		return decline
	}
	return map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}
}
