package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Keep paths and change kinds only. Never send the diff or file contents.
func fileTargets(raw any) string {
	var out strings.Builder
	changes, _ := raw.([]any)
	for _, v := range changes {
		entry, _ := v.(map[string]any)
		path, _ := entry["path"].(string)
		kind, _ := entry["kind"].(map[string]any)
		op, _ := kind["type"].(string)
		if path == "" || op == "" {
			return ""
		}
		fmt.Fprintf(&out, "\n%s %q", op, path)
		for _, key := range []string{"move_path", "movePath"} {
			if to, _ := kind[key].(string); to != "" {
				fmt.Fprintf(&out, " -> %q", to)
			}
		}
	}
	return out.String()
}

// Preserve the task's sandbox. Ask the user for escalations and enable
// structured questions in Default mode on clients that support the feature.
func (c *codexClient) configureInteraction(params map[string]any) {
	if c.cfg.CodexInteraction == nil {
		return
	}
	params["approvalPolicy"] = "on-request"
	cfg := params["config"].(map[string]any)
	cfg["approvals_reviewer"] = "user"
	cfg["features"] = map[string]any{"default_mode_request_user_input": true}
}

func (c *codexClient) handleInteraction(method string, id int, params json.RawMessage) bool {
	switch method {
	case "item/tool/requestUserInput", "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "execCommandApproval", "applyPatchApproval":
		// The reader must keep servicing interruption and terminal events.
		var target struct{ ItemID string }
		_ = json.Unmarshal(params, &target)
		files := c.interactionFiles[target.ItemID]
		go func() {
			result := c.interactionResult(method, params, files)
			c.respond(id, result)
		}()
		return true
	case "mcpServer/elicitation/request":
		c.respond(id, map[string]any{"action": "decline", "content": nil, "_meta": nil})
		return true
	}
	return false
}

func (c *codexClient) interactionResult(method string, params json.RawMessage, files string) any {
	if method == "item/tool/requestUserInput" {
		return c.questionResult(params)
	}
	legacy := method == "execCommandApproval" || method == "applyPatchApproval"
	permissions := method == "item/permissions/requestApproval"
	var p struct {
		Command                json.RawMessage
		Cwd                    string
		Reason                 string
		GrantRoot              string
		FileChanges            map[string]json.RawMessage
		Permissions            json.RawMessage
		AdditionalPermissions  json.RawMessage
		NetworkApprovalContext json.RawMessage
	}
	var req protocol.TaskInteraction
	if json.Unmarshal(params, &p) == nil {
		switch method {
		case "item/commandExecution/requestApproval", "execCommandApproval":
			var command string
			var args []string
			if json.Unmarshal(p.Command, &command) != nil && json.Unmarshal(p.Command, &args) == nil && len(args) > 0 {
				command = string(p.Command)
			}
			if strings.TrimSpace(command) != "" {
				req.Kind = "command"
				req.Detail = fmt.Sprintf("cwd=%q\ncommand=%q", p.Cwd, command)
				for name, raw := range map[string]json.RawMessage{"additionalPermissions": p.AdditionalPermissions, "networkApprovalContext": p.NetworkApprovalContext} {
					if len(raw) > 0 && string(raw) != "null" {
						req.Detail += "\n" + name + "=" + string(raw)
					}
				}
			}
		case "item/fileChange/requestApproval", "applyPatchApproval":
			req.Kind = "files"
			if p.GrantRoot != "" {
				req.Detail = fmt.Sprintf("grantRoot=%q", p.GrantRoot)
			}
			for path := range p.FileChanges {
				req.Detail += fmt.Sprintf("\nfile=%q", path)
			}
			req.Detail += files
			if req.Detail == "" {
				req.Kind = ""
			}
		case "item/permissions/requestApproval":
			var profile map[string]any
			if json.Unmarshal(p.Permissions, &profile) == nil && len(profile) > 0 {
				req.Kind = "permissions"
				req.Detail = string(p.Permissions)
			}
		}
		if p.Reason != "" {
			req.Detail += fmt.Sprintf("\nreason=%q", p.Reason)
		}
	}
	approved := req.Kind != "" && c.cfg.CodexInteraction(req).Decision == "approve"
	if permissions {
		if approved {
			return codexPermissionsApprovalResponse(params, c.cfg.Logger)
		}
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}
	}
	decision := "decline"
	if approved {
		decision = "accept"
	}
	if legacy {
		decision = "denied"
		if approved {
			decision = "approved"
		}
	}
	return map[string]any{"decision": decision}
}

func (c *codexClient) questionResult(params json.RawMessage) any {
	var payload struct {
		Questions []struct {
			ID, Header, Question string
			IsSecret             bool
			Options              []struct{ Label, Description string }
		}
	}
	answers := map[string]any{}
	empty := map[string]any{"answers": map[string]any{}}
	if json.Unmarshal(params, &payload) != nil || len(payload.Questions) > 8 {
		return empty
	}
	for _, q := range payload.Questions {
		if q.IsSecret || q.ID == "" || q.Question == "" || answers[q.ID] != nil {
			return empty
		}
		req := protocol.TaskInteraction{Kind: "question", Detail: strings.TrimSpace(q.Header + "\n" + q.Question)}
		for _, opt := range q.Options {
			req.Options = append(req.Options, strings.TrimSpace(opt.Label+" "+opt.Description))
		}
		res := c.cfg.CodexInteraction(req)
		if res.Decision != "answer" || strings.TrimSpace(res.Answer) == "" {
			return empty
		}
		answer := res.Answer
		if n, err := strconv.Atoi(answer); err == nil && len(q.Options) > 0 {
			if n < 1 || n > len(q.Options) {
				return empty
			}
			answer = q.Options[n-1].Label
		}
		answers[q.ID] = map[string]any{"answers": []string{answer}}
	}
	return map[string]any{"answers": answers}
}
