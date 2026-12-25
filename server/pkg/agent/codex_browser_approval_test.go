package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCodexBrowserApproval(t *testing.T) {
	const raw = `{"mode":"form","serverName":"playwright","message":"Allow this tool?","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"browser_tabs","tool_params":{"action":"select","index":2}}}`
	var requests []protocol.TaskInteraction
	var answer string
	c := &codexClient{}
	c.cfg.CodexInteraction = func(req protocol.TaskInteraction) protocol.TaskDecision {
		requests = append(requests, req)
		return protocol.TaskDecision{Decision: answer}
	}
	run := func(data string) string {
		v := c.interactionResult("mcpServer/elicitation/request", json.RawMessage(data), "").(map[string]any)
		if v["_meta"] != nil {
			t.Fatal("unexpected grant metadata")
		}
		return v["action"].(string)
	}
	for _, answer = range []string{"", "deny", "answer", "approve"} {
		got := run(raw)
		if (got == "accept") != (answer == "approve") {
			t.Fatal(answer, got)
		}
	}
	if len(requests) != 4 || requests[0].Kind != "browser" || !strings.Contains(requests[0].Detail, "browser_tabs") || !strings.Contains(requests[0].Detail, "select") {
		t.Fatal(requests)
	}
	for _, pair := range [][2]string{{"form", "url"}, {"select", "close"}, {"browser_tabs", "browser_run_code_unsafe"}, {"mcp_tool_call", "login"}, {"index", "token"}, {"properties", "required"}} {
		if run(strings.Replace(raw, pair[0], pair[1], 1)) != "decline" {
			t.Fatal(pair)
		}
	}
	if len(requests) != 4 {
		t.Fatal("unsupported request forwarded")
	}
}
