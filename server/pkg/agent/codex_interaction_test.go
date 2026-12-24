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
