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
	for _, in := range requests {
		if in.Browser == nil || !in.Browser.Reusable() || in.Detail != in.Browser.Detail() {
			t.Fatalf("missing browser metadata: %+v", in)
		}
	}
	for _, tc := range []struct{ tool, params string }{
		{"browser_tabs", `{"action":"new","url":"https://example.org"}`},
		{"browser_click", `{"target":"e1","element":"View logs"}`},
		{"browser_snapshot", `{"filename":"out.txt"}`},
	} {
		data := strings.Replace(raw, "browser_tabs", tc.tool, 1)
		data = strings.Replace(data, `{"action":"select","index":2}`, tc.params, 1)
		previous := len(requests)
		if run(data) != "accept" || len(requests) != previous+1 || requests[previous].Browser != nil {
			t.Fatalf("%s should request one-shot approval", tc.tool)
		}
	}
}
