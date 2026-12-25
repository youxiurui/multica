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
		if tc.want && !call.Automatable() {
			t.Errorf("auto did not include read operation %s %s", tc.tool, tc.params)
		}
	}
	for _, name := range []string{"", "bad\nserver", "with space", strings.Repeat("a", 101)} {
		call := BrowserCall{Server: name, Tool: "browser_snapshot", Params: json.RawMessage("{}")}
		if call.Reusable() || call.Automatable() {
			t.Errorf("accepted server name %q", name)
		}
	}
}

func TestBrowserCallAutomatable(t *testing.T) {
	for _, tc := range []struct {
		tool, params string
		want         bool
	}{
		{"browser_tabs", `{"action":"new"}`, true},
		{"browser_tabs", `{"action":"new","url":"http://example.org:8080/job/1"}`, true},
		{"browser_navigate", `{"url":"https://example.org/?page=1&item=2"}`, true},
		{"browser_navigate_back", `{}`, true},
		{"browser_click", `{"target":"e125","element":"Show <logs> & details"}`, true},
		{"browser_click", `{"target":"f1e15","element":"Show build"}`, true},
		{"browser_hover", `{"ref":"e42"}`, true},
		{"browser_find", `{"query":"Logs"}`, true},
		{"browser_find", `{"text":"Logs"}`, true},
		{"browser_wait_for", `{"time":0.5}`, true},
		{"browser_wait_for", `{"text":"Complete"}`, true},
		{"browser_wait_for", `{"textGone":"Loading"}`, true},
		{"browser_tabs", `{"action":"close","index":1}`, false},
		{"browser_tabs", `{"action":"new","url":null}`, false},
		{"browser_tabs", `{"action":"new","url":"javascript:void(0)"}`, false},
		{"browser_navigate", `{"url":"file:///tmp/file"}`, false},
		{"browser_navigate", `{"url":"https:///path"}`, false},
		{"browser_navigate", `{"url":"https://user:pass@example.org/"}`, false},
		{"browser_navigate", `{"url":"https://example.org/?q=1&%74oken=test"}`, false},
		{"browser_navigate", `{"url":"https://example.org/#access_token=test"}`, false},
		{"browser_navigate", `{"url":"https://example.org","headers":{}}`, false},
		{"browser_navigate_back", `{"script":"test"}`, false},
		{"browser_click", `{"target":"e1","\u0074arget":"e2"}`, false},
		{"browser_click", `{"target":"e1","ref":"e2"}`, false},
		{"browser_click", `{"target":"e1","button":"right"}`, false},
		{"browser_click", `{"target":"e1","element":null}`, false},
		{"browser_hover", `{"target":"#page"}`, false},
		{"browser_find", `{"query":"logs","filename":"out"}`, false},
		{"browser_wait_for", `{"time":"2"}`, false},
		{"browser_wait_for", `{"time":-1}`, false},
		{"browser_wait_for", `{"text":" "}`, false},
		{"browser_snapshot", `{"filename":"out"}`, false},
		{"browser_run_code_unsafe", `{"code":"test"}`, false},
		{"browser_take_screenshot", `{}`, false},
		{"browser_network_requests", `{}`, false},
		{"browser_console_messages", `{}`, false},
	} {
		call := BrowserCall{Server: "playwright", Tool: tc.tool, Params: json.RawMessage(tc.params)}
		if call.Reusable() || call.Automatable() != tc.want {
			t.Errorf("%s %s should be read=false auto=%v", tc.tool, tc.params, tc.want)
		}
		if tc.want {
			in := TaskInteraction{Kind: "browser", Detail: call.Detail(), BrowserAutomation: &call}
			data, err := json.Marshal(in)
			var got TaskInteraction
			if err != nil || json.Unmarshal(data, &got) != nil || got.Browser != nil || got.BrowserAutomation == nil || !got.BrowserAutomation.Automatable() || got.Detail != got.BrowserAutomation.Detail() {
				t.Errorf("auto call changed in transit: %s", data)
			}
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
