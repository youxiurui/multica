package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserCallReusable(t *testing.T) {
	for _, tc := range []struct {
		tool, params string
		want         bool
	}{
		{"browser_tabs", `{"action":"list"}`, true},
		{"browser_tabs", `{"action":"select","index":0}`, true},
		{"browser_tabs", `{"index":3,"action":"select"}`, true},
		{"browser_snapshot", `{}`, true},
		{"browser_snapshot", `{"depth":0}`, true},
		{"browser_snapshot", `{"depth":5}`, true},
		{"browser_tabs", `{"action":"list","index":0}`, false},
		{"browser_tabs", `{"action":"close","action":"list"}`, false},
		{"browser_tabs", `{"action":"select","index":1,"\u0069ndex":2}`, false},
		{"browser_tabs", `{"action":"new","url":"https://example.org"}`, false},
		{"browser_tabs", `{"action":"select","index":0,"url":""}`, false},
		{"browser_tabs", `{"action":"select"}`, false},
		{"browser_tabs", `{"action":"select","index":-1}`, false},
		{"browser_tabs", `{"action":"select","index":"1"}`, false},
		{"browser_tabs", `{"action":"select","index":null}`, false},
		{"browser_snapshot", `{"depth":1.1}`, false},
		{"browser_snapshot", `{"depth":true}`, false},
		{"browser_snapshot", `{"filename":"out.txt"}`, false},
		{"browser_snapshot", `{"unknown":null}`, false},
		{"browser_snapshot", `null`, false},
		{"browser_snapshot", `[]`, false},
		{"browser_snapshot", `{`, false},
		{"browser_snapshot", `{}{}`, false},
		{"browser_click", `{}`, false},
		{"browser_take_screenshot", `{}`, false},
		{"browser_network_requests", `{}`, false},
		{"browser_console_messages", `{}`, false},
		{"browser_run_code_unsafe", `{}`, false},
	} {
		call := BrowserCall{Server: "playwright-office.2", Tool: tc.tool, Params: json.RawMessage(tc.params)}
		if got := call.Reusable(); got != tc.want {
			t.Errorf("%s %s reusable = %t, want %t", tc.tool, tc.params, got, tc.want)
		}
	}
	for _, name := range []string{"", "bad\nserver", "with space", strings.Repeat("a", 101)} {
		if (BrowserCall{Server: name, Tool: "browser_snapshot", Params: json.RawMessage("{}")}).Reusable() {
			t.Errorf("accepted server name %q", name)
		}
	}
}

func TestBrowserCallWire(t *testing.T) {
	call := BrowserCall{
		Server: "playwright_office", Tool: "browser_tabs",
		Params:  json.RawMessage(`{ "action": "select", "index": 2 }`),
		Message: "Read <tabs>?\nAllow & continue",
	}
	in := TaskInteraction{Kind: "browser", Detail: call.Detail(), Browser: &call}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var got TaskInteraction
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Browser == nil || !got.Browser.Reusable() || got.Detail != got.Browser.Detail() || got.Detail != in.Detail {
		t.Fatalf("browser call changed in transit: %s", data)
	}
	var legacy struct{ Kind, Detail string }
	if err := json.Unmarshal(data, &legacy); err != nil || legacy.Kind != "browser" || legacy.Detail != "MCP=playwright_office\ntool=browser_tabs\nargs={\"action\":\"select\",\"index\":2}\nmessage=\"Read <tabs>?\\nAllow & continue\"" {
		t.Fatalf("unexpected legacy prompt: %s", data)
	}
}
