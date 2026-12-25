package agent

import (
	"encoding/json"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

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
	if json.Unmarshal(raw, &req) != nil || !protocol.ValidBrowserServerName(req.ServerName) ||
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
	if rawURL, ok := args["url"]; ok {
		var address string
		if json.Unmarshal(rawURL, &address) != nil || !protocol.ValidBrowserHTTPURL(address) {
			return decline
		}
	}
	for name := range args {
		switch strings.ToLower(name) {
		case "password", "token", "secret", "cookie", "authorization", "headers", "code", "script", "function":
			return decline
		}
	}
	call := protocol.BrowserCall{Server: req.ServerName, Tool: req.Meta.Tool, Params: req.Meta.Params, Message: req.Message}
	in := protocol.TaskInteraction{Kind: "browser", Detail: call.Detail()}
	if in.Detail == "" || len(in.Detail) > 2600 {
		return decline
	}
	if call.Automatable() {
		in.BrowserAutomation = &call
		c.browserApprovalMu.Lock()
		defer c.browserApprovalMu.Unlock()
	}
	// The backend rechecks grants for every call. Never persist one in Codex.
	if c.cfg.CodexInteraction(in).Decision != "approve" {
		return decline
	}
	return map[string]any{"action": "accept", "content": map[string]any{}, "_meta": nil}
}
