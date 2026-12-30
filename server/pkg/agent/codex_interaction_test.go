package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCodexInteraction(t *testing.T) {
	c := &codexClient{}
	params := map[string]any{"config": codexThreadConfig()}
	c.configureInteraction(params)
	if params["approvalPolicy"] != nil {
		t.Fatal("changed non-interactive session")
	}
	var got protocol.TaskInteraction
	decision := protocol.TaskDecision{}
	c.cfg.CodexInteraction = func(in protocol.TaskInteraction) protocol.TaskDecision { got = in; return decision }
	c.configureInteraction(params)
	if params["approvalPolicy"] != "on-request" {
		t.Fatal("approval disabled")
	}
	run := func(method, raw, files string) string {
		v, _ := json.Marshal(c.interactionResult(method, json.RawMessage(raw), files))
		return string(v)
	}
	const cmd = "item/commandExecution/requestApproval"
	const raw = `{"command":"git status","cwd":"project"}`
	if run(cmd, raw, "") != `{"decision":"decline"}` || !strings.Contains(got.Detail, "git status") {
		t.Fatal("must fail closed")
	}
	decision.Decision = "approve"
	if run(cmd, raw, "") != `{"decision":"accept"}` || run(cmd, "{}", "") != `{"decision":"decline"}` {
		t.Fatal("invalid grant")
	}
	if run(cmd, `{"command":"example","additionalPermissions":{"fileSystem":{"write":["/outside"]}}}`, "") != `{"decision":"decline"}` {
		t.Fatal("command approval must not grant bundled permissions")
	}
	files := fileTargets([]any{map[string]any{"path": "data.txt", "kind": map[string]any{"type": "delete"}, "diff": "private"}})
	if run("item/fileChange/requestApproval", "{}", files) != `{"decision":"accept"}` || strings.Contains(got.Detail, "private") || !strings.Contains(got.Detail, "delete") {
		t.Fatal("unsafe file prompt")
	}
	if !strings.Contains(run("item/permissions/requestApproval", `{"permissions":{"network":{"enabled":true}}}`, ""), `"scope":"turn"`) {
		t.Fatal("permission scope")
	}
	decision = protocol.TaskDecision{Decision: "answer", Answer: "2"}
	const question = "item/tool/requestUserInput"
	if run(question, `{"questions":[{"id":"q","question":"Pick","options":[{"label":"A"},{"label":"B"}]}]}`, "") != `{"answers":{"q":{"answers":["B"]}}}` {
		t.Fatal("answer not resolved")
	}
	got = protocol.TaskInteraction{}
	if run(question, `{"questions":[{"id":"q","question":"Secret","isSecret":true}]}`, "") != `{"answers":{}}` || got.Kind != "" {
		t.Fatal("secret forwarded")
	}
}

func TestCodexPermissionBatches(t *testing.T) {
	c := &codexClient{}
	dir := t.TempDir()
	requests := 0
	c.cfg.CodexInteraction = func(in protocol.TaskInteraction) protocol.TaskDecision {
		requests++
		if strings.Contains(in.Detail, `"read"`) {
			if strings.Contains(in.Detail, `"write"`) {
				t.Fatal("read and write combined")
			}
			return protocol.TaskDecision{Decision: "approve"}
		}
		return protocol.TaskDecision{Decision: "deny"}
	}
	raw, _ := json.Marshal(map[string]any{"permissions": map[string]any{"network": map[string]bool{"enabled": true}, "fileSystem": map[string][]string{"read": {dir}, "write": {dir}}}})
	result, _ := json.Marshal(c.interactionResult("item/permissions/requestApproval", raw, ""))
	if requests != 3 || !strings.Contains(string(result), `"read"`) || strings.Contains(string(result), `"write"`) || strings.Contains(string(result), `"network"`) {
		t.Fatal(string(result), requests)
	}
}
