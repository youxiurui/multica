package agent

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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
	if root := c.cfg.CodexProjectRoot; root != "" {
		// Legacy sandbox settings take precedence over named profiles.
		delete(params, "sandbox")
		cfg["default_permissions"] = "multica-project"
		fs := map[string]string{":minimal": "read", root: "write"}
		if s := c.projectSession; s != nil && s.mount != nil && s.toolProfile == "go-node-v1" {
			// Only the child shell uses the ephemeral cache. Keep the app-server
			// home, credentials and history outside the command sandbox.
			fs[projectToolCache] = "write"
			cfg["shell_environment_policy"] = map[string]any{
				"exclude": []string{"MULTICA_MODEL_SESSION", "CODEX_HOME"},
				"set":     map[string]string{"HOME": projectToolCache, "TMPDIR": projectToolCache, "XDG_CONFIG_HOME": projectToolCache + "/config", "XDG_CACHE_HOME": projectToolCache + "/cache"},
			}
		}
		cfg["permissions"] = map[string]any{"multica-project": map[string]any{
			"workspace_roots": map[string]bool{root: true},
			"filesystem":      fs,
			"network":         map[string]bool{"enabled": false},
		}}
		cfg["mcp_servers"] = map[string]any{}
		cfg["web_search"] = "disabled"
	}
	cfg["approvals_reviewer"] = "user"
	features := map[string]any{"default_mode_request_user_input": true}
	if c.cfg.CodexProjectRoot != "" {
		features["request_permissions_tool"] = true
	}
	cfg["features"] = features
}

func (c *codexClient) handleInteraction(method string, id int, params json.RawMessage) bool {
	switch method {
	case "item/tool/call":
		if c.projectSession == nil || c.cfg.ProjectFile == nil {
			return false
		}
		go func() { c.respond(id, c.projectFileResult(params)) }()
		return true
	case "mcpServer/elicitation/request", "item/tool/requestUserInput", "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "execCommandApproval", "applyPatchApproval":
		// The reader must keep servicing interruption and terminal events.
		var target struct{ ItemID string }
		_ = json.Unmarshal(params, &target)
		files := c.interactionFiles[target.ItemID]
		go func() {
			result := c.interactionResult(method, params, files)
			c.respond(id, result)
		}()
		return true
	}
	return false
}

func (c *codexClient) interactionResult(method string, params json.RawMessage, files string) any {
	if root := c.cfg.CodexProjectRoot; root != "" {
		// Project escalations may only grant a subset of explicit filesystem requests.
		switch method {
		case "mcpServer/elicitation/request":
			return map[string]any{"action": "decline", "content": nil}
		case "execCommandApproval", "applyPatchApproval":
			return map[string]string{"decision": "denied"}
		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
			return map[string]string{"decision": "decline"}
		case "item/permissions/requestApproval", "item/tool/requestUserInput":
			var target struct {
				ThreadID, TurnID, ItemID, Cwd string
				EnvironmentID                 *string
				Permissions                   json.RawMessage
				Reason                        string
			}
			valid := func() bool {
				return c.cfg.CodexInteraction != nil && target.ThreadID != "" && target.ThreadID == c.getThreadID() && target.TurnID != "" && target.TurnID == c.activeTurnID() && target.ItemID != "" && (target.EnvironmentID == nil || *target.EnvironmentID == "local")
			}
			err := json.Unmarshal(params, &target)
			if method == "item/tool/requestUserInput" {
				if err != nil || !valid() {
					return map[string]any{"answers": map[string]any{}}
				}
				return c.questionResult(params)
			}
			if err == nil && valid() && target.Cwd == root {
				result := c.approvePermissionBatches(target.Permissions, target.Reason, valid)
				if valid() {
					return result
				}
			}
			return map[string]any{"permissions": map[string]any{}, "scope": "turn"}
		}
	}
	if method == "mcpServer/elicitation/request" {
		return c.browserApproval(params)
	}
	if method == "item/tool/requestUserInput" {
		return c.questionResult(params)
	}
	legacy := method == "execCommandApproval" || method == "applyPatchApproval"

	var p struct {
		ThreadID, TurnID       string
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
			// A command decision cannot grant additional filesystem or network access.
			if len(p.AdditionalPermissions) > 0 && string(p.AdditionalPermissions) != "null" {
				break
			}
			var command string
			var args []string
			if json.Unmarshal(p.Command, &command) != nil && json.Unmarshal(p.Command, &args) == nil && len(args) > 0 {
				command = string(p.Command)
			}
			if strings.TrimSpace(command) != "" {
				req.Kind = "command"
				req.Detail = fmt.Sprintf("cwd=%q\ncommand=%q", p.Cwd, command)
				if raw := p.NetworkApprovalContext; len(raw) > 0 && string(raw) != "null" {
					req.Detail += "\nnetworkApprovalContext=" + string(raw)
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
			if c.grants != nil && !c.grants.current(p.ThreadID, p.TurnID) {
				return map[string]any{"permissions": map[string]any{}, "scope": "turn"}
			}
			return c.approvePermissionBatches(p.Permissions, p.Reason, nil)
		}
		if p.Reason != "" {
			req.Detail += fmt.Sprintf("\nreason=%q", p.Reason)
		}
	}
	approved := req.Kind != "" && c.cfg.CodexInteraction(req).Decision == "approve"
	if method == "item/permissions/requestApproval" {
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

// Separate capabilities before displaying any prompt. Construct the response
// solely from the batches explicitly accepted in this turn.
func (c *codexClient) approvePermissionBatches(raw json.RawMessage, reason string, current func() bool) any {
	granted := map[string]any{}
	response := map[string]any{"permissions": granted, "scope": "turn"}
	var profile struct {
		FileSystem struct {
			Read, Write []string
			Entries     []struct {
				Path   struct{ Type, Path string }
				Access string
			}
		} `json:"fileSystem"`
		Network *struct {
			Enabled bool `json:"enabled"`
		} `json:"network"`
	}
	if json.Unmarshal(raw, &profile) != nil || c.cfg.CodexInteraction == nil {
		return response
	}
	ask := func(batch any) bool {
		if current != nil && !current() {
			return false
		}
		data, err := json.Marshal(batch)
		if err != nil {
			return false
		}
		detail := string(data)
		if reason != "" {
			detail += fmt.Sprintf("\nreason=%q", reason)
		}
		request := protocol.TaskInteraction{Kind: "permissions", Detail: detail}
		if c.grants != nil && strings.HasPrefix(detail, `{"fileSystem":`) {
			request.ThreadID, request.TurnID = c.getThreadID(), c.activeTurnID()
			if !c.grants.current(request.ThreadID, request.TurnID) {
				return false
			}
		}
		decision := c.cfg.CodexInteraction(request)
		if decision.Decision != "approve" {
			return false
		}
		if request.TurnID == "" {
			return true
		}
		return c.grants.track(protocol.TaskInteraction{Token: decision.Token, ThreadID: request.ThreadID, TurnID: request.TurnID})
	}
	fs := profile.FileSystem
	batches := map[string][]string{"read": fs.Read, "write": fs.Write}
	if len(fs.Entries) > 0 {
		// Codex 0.180 emits both representations for concrete paths.
		batches = map[string][]string{}
		for _, entry := range fs.Entries {
			if entry.Path.Type != "path" || (entry.Access != "read" && entry.Access != "write") {
				return response
			}
			batches[entry.Access] = append(batches[entry.Access], entry.Path.Path)
		}
		if (fs.Read != nil || fs.Write != nil) && (!slices.Equal(fs.Read, batches["read"]) || !slices.Equal(fs.Write, batches["write"])) {
			return response
		}
	}
	files := map[string][]string{}
	for _, op := range []string{"read", "write"} {
		paths := batches[op]
		if len(paths) == 0 {
			continue
		}
		valid := true
		for _, path := range paths {
			if (c.cfg.CodexProjectRoot != "" && filepath.Dir(path) == path) || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.IndexByte(path, 0) >= 0 {
				valid = false
				break
			}
		}
		if valid && ask(map[string]any{"fileSystem": map[string][]string{op: paths}}) {
			files[op] = paths
		}
	}
	if len(files) > 0 {
		granted["fileSystem"] = files
	}
	if c.cfg.CodexProjectRoot == "" && profile.Network != nil && profile.Network.Enabled && ask(map[string]any{"network": profile.Network}) {
		granted["network"] = profile.Network
	}
	return response
}
