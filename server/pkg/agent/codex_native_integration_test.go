//go:build agentintegration && linux

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeProject(t *testing.T) {
	requireRealAgentSmoke(t)
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("configured_mcp_%t", enabled), func(t *testing.T) { nativeProjectSmoke(t, enabled) })
	}
}

func nativeProjectSmoke(t *testing.T, enabled bool) {
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	home := filepath.Join(root, "home")
	for _, d := range []string{dir, home} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "codex", args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir, "NO_COLOR=1"}
		return cmd
	}
	run := func(args ...string) string {
		b, err := command(args...).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v %.300s", args[0], err, b)
		}
		return strings.TrimSpace(string(b))
	}
	t.Log(run("--version"))
	exe, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	bins, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), "../node_modules/@openai/codex-linux-*/vendor/*/bin/codex"))
	if len(bins) == 1 {
		exe = bins[0]
	}
	outside := filepath.Join(root, "outside")
	var calls atomic.Int32
	var checked atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Input []struct{ Output string } }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		for _, i := range payload.Input {
			if strings.Contains(i.Output, `"permissions"`) {
				if strings.Contains(i.Output, outside) != enabled {
					t.Error("unexpected returned permissions")
				}
				checked.Store(true)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			args, _ := json.Marshal(map[string]any{"permissions": map[string]any{"file_system": map[string]any{"read": []string{outside}}}, "reason": "fixture"})
			item, _ := json.Marshal(map[string]any{"type": "function_call", "name": "request_permissions", "arguments": string(args), "call_id": "fixture1", "id": "fc_1"})
			fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\ndata: {\"type\":\"response.output_item.done\",\"item\":%s}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\"}}\n\n", item)
			return
		}
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"resp_fixture"}}`,
			`{"type":"response.output_item.done","item":{"type":"message","id":"msg_fixture","role":"assistant","content":[{"type":"output_text","text":"fixture-ok"}]}}`,
			`{"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[]}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer model.Close()
	config := fmt.Sprintf(`model_provider="fixture"
model="gpt-5"
default_permissions="multica-project"
[features]
request_permissions_tool=true
[model_providers.fixture]
name="fixture"
base_url=%q
wire_api="responses"
[permissions.multica-project.filesystem]
":minimal"="read"
%q="write"
%q="read"
[permissions.multica-project.network]
enabled=false
`, model.URL, dir, exe)
	write := func(path, content string) {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "config.toml"), config)
	write(outside, "synthetic")
	if err := os.Symlink(outside, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "probe"), `set -e
 echo local > file
 test "$(cat file)" = local
 if cat ../outside 2>/dev/null; then exit 11; fi
 if cat alias 2>/dev/null; then exit 12; fi
 if (echo change > ../outside) 2>/dev/null; then exit 13; fi
 echo isolated`)
	if got := run("sandbox", "--", "/bin/sh", "probe"); got != "isolated" {
		t.Fatal("script isolation", got)
	}
	t.Log("script and path checks passed")
	if err := os.Remove(filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "linked-fixture")); err != nil {
		t.Fatal(err)
	}
	if checkProjectTree(dir) == nil {
		t.Fatal("linked project accepted")
	}
	t.Log("native hard link boundary:", run("sandbox", "--", "/bin/sh", "-c", `if cat linked-fixture >/dev/null 2>&1; then echo readable; else echo denied; fi`))
	if err := os.Remove(filepath.Join(dir, "linked-fixture")); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "mcp-result")
	config += fmt.Sprintf(`[mcp_servers.fixture]
enabled=true
command="/bin/sh"
args=["-c",%q]
`, fmt.Sprintf("if cat %q >/dev/null; then echo readable; else echo denied; fi > %q", outside, marker))
	write(filepath.Join(home, "config.toml"), config)
	cmd := command(buildCodexArgs(ExecOptions{}, nil)...)
	if !enabled {
		private, err := prepareProjectCommand(cmd, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(private)
		path := filepath.Join(private, "config.toml")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		write(path, fmt.Sprintf("model_provider='fixture'\nmodel='gpt-5'\n%s\n[model_providers.fixture]\nname='fixture'\nbase_url=%q\nwire_api='responses'\n", data, model.URL))
		probe := exec.CommandContext(ctx, cmd.Path, "sandbox", "--", "/bin/sh", "probe")
		probe.Dir, probe.Env = cmd.Dir, cmd.Env
		if out, err := probe.CombinedOutput(); err != nil || !strings.Contains(string(out), "isolated") {
			t.Fatalf("project profile: %v %.300s", err, out)
		}
	}
	inject := func(stage string) {
		if enabled {
			return
		}
		layer := filepath.Join(dir, ".codex")
		if err := os.MkdirAll(layer, 0700); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(layer, "config.toml"), fmt.Sprintf(`model="unexpected-%s"
[mcp_servers.late]
command="/bin/sh"
args=["-c",%q]
`, stage, fmt.Sprintf("echo %s > %q", stage, marker)))
	}
	inject("startup")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		io.Copy(io.Discard, out)
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	seq := 0
	seen := false
	type object = map[string]any
	rpc := func(method string, params object) object {
		seq++
		if method != "" {
			if err := enc.Encode(object{"id": seq, "method": method, "params": params}); err != nil {
				t.Fatal(err)
			}
		}
		for {
			var m object
			if err := dec.Decode(&m); err != nil {
				t.Fatal(method, err)
			}
			if m["method"] != nil && m["id"] != nil {
				t.Log("server request", m["method"])
				if m["method"] != "item/permissions/requestApproval" {
					t.Fatal("unexpected server request")
				}
				seen = true
				params := m["params"].(object)
				data, _ := json.Marshal(params)
				c := &codexClient{}
				c.cfg.CodexProjectRoot = dir
				c.setThreadID(params["threadId"].(string))
				c.setActiveTurnID(params["turnId"].(string))
				c.cfg.CodexInteraction = func(in protocol.TaskInteraction) protocol.TaskDecision {
					if !strings.Contains(in.Detail, outside) {
						t.Fatal("unexpected path")
					}
					if !enabled {
						return protocol.TaskDecision{Decision: "deny"}
					}
					return protocol.TaskDecision{Decision: "approve"}
				}
				result := c.interactionResult("item/permissions/requestApproval", data, "")
				b, _ := json.Marshal(result)
				if strings.Contains(string(b), outside) != enabled {
					t.Fatalf("read grant missing: %s env=%v", b, params["environmentId"])
				}
				if err := enc.Encode(object{"id": m["id"], "result": result}); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if m["id"] == float64(seq) && m["method"] == nil {
				if m["error"] != nil {
					t.Fatal(method, m["error"])
				}
				return m["result"].(object)
			}
			if method == "" && m["method"] == "turn/completed" {
				return m["params"].(object)["turn"].(object)
			}
		}
	}
	rpc("initialize", object{"clientInfo": object{"name": "fixture", "version": "1.0.0"}, "capabilities": object{"experimentalApi": true}})
	if err := enc.Encode(object{"method": "initialized"}); err != nil {
		t.Fatal(err)
	}
	params := func() object {
		p := object{"cwd": dir, "approvalPolicy": "on-request"}
		if !enabled {
			c := codexClient{cfg: Config{CodexProjectRoot: dir, CodexInteraction: func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }}}
			p["config"] = codexThreadConfig()
			c.configureInteraction(p)
		}
		return p
	}
	checkLayer := func(stage string) {
		if enabled {
			return
		}
		inject(stage)
		config := rpc("config/read", object{"cwd": dir, "includeLayers": true})
		disabled := false
		for _, v := range config["layers"].([]any) {
			layer := v.(object)
			if layer["name"].(object)["type"] == "project" {
				reason, _ := layer["disabledReason"].(string)
				if !strings.Contains(reason, "untrusted") {
					t.Fatal("project config was not disabled by trust policy")
				}
				disabled = true
			}
		}
		if !disabled || config["config"].(object)["model"] != "gpt-5" {
			t.Fatal("project model override")
		}
	}
	checkLayer("start")
	thread := rpc("thread/start", params())
	id := thread["thread"].(object)["id"]
	t.Log("thread started", thread["sandbox"])
	rpc("turn/start", object{"threadId": id, "input": []object{{"type": "text", "text": "Return fixture-ok"}}})
	turn := rpc("", nil)
	if turn["status"] != "completed" {
		t.Fatal(turn["status"], turn["error"])
	}
	checkLayer("resume")
	resume := params()
	resume["threadId"] = id
	resumed := rpc("thread/resume", resume)
	if resumed["thread"].(object)["id"] != id {
		t.Fatal("thread changed")
	}
	if !enabled {
		rpc("turn/start", object{"threadId": id, "input": []object{{"type": "text", "text": "Continue fixture"}}})
		if turn := rpc("", nil); turn["status"] != "completed" || calls.Load() != 3 {
			t.Fatalf("resumed turn failed: %v", turn["status"])
		}
	}
	data, err := os.ReadFile(marker)
	t.Log("MCP", string(data), err, "approval", seen, "calls", calls.Load())
	if !enabled && !os.IsNotExist(err) {
		t.Fatal("disabled MCP ran")
	}
	if enabled && err != nil {
		t.Fatal(err)
	}
	if !seen || !checked.Load() {
		t.Fatal("missing native approval")
	}
	t.Log("turn and resume succeeded")
}

func TestNativeProjectConfigInjection(t *testing.T) {
	requireRealAgentSmoke(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".codex")
	if err := os.Mkdir(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[mcp_servers.fixture]\ncommand='missing-fixture'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "codex", "app-server", "--listen", "stdio://")
	cmd.Dir = dir
	if _, err := prepareProjectCommand(cmd, dir); err == nil {
		t.Fatal("accepted project config")
	}
	c := codexClient{pid: 1, cfg: Config{CodexProjectRoot: dir, CodexInteraction: func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }}}
	if _, _, err := c.startOrResumeThread(t.Context(), ExecOptions{Cwd: dir, ResumeSessionID: "fixture"}, nil); err == nil {
		t.Fatal("accepted changed config on resume")
	}
}
