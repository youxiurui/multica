package agent

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCodexProjectThread(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume"} {
		t.Run(method, func(t *testing.T) {
			c, fs, _ := newTestCodexClient(t)
			root := t.TempDir()
			c.cfg.CodexProjectRoot = root
			c.cfg.CodexInteraction = func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }
			opts := ExecOptions{Cwd: root}
			if method == "thread/resume" {
				opts.ResumeSessionID = "original"
			}
			wait := drainRPCScript(t, c, fs, []rpcResponse{{method: method, result: json.RawMessage(`{"thread":{"id":"original"}}`), assertFn: func(t *testing.T, p map[string]any) {
				cfg := p["config"].(map[string]any)
				if cfg["default_permissions"] != "multica-project" || p["approvalPolicy"] != "on-request" || p["sandbox"] != nil || p["cwd"] != root {
					t.Fatal(p)
				}
				profile := cfg["permissions"].(map[string]any)["multica-project"].(map[string]any)
				if profile["filesystem"].(map[string]any)[root] != "write" || profile["network"].(map[string]any)["enabled"] != false {
					t.Fatal(profile)
				}
			}}})
			defer wait()
			id, _, err := c.startOrResumeThread(t.Context(), opts, slog.Default())
			if err != nil || id != "original" {
				t.Fatal(err, id)
			}
			opts.Cwd = t.TempDir()
			if _, _, err := c.startOrResumeThread(t.Context(), opts, slog.Default()); err == nil {
				t.Fatal("directory change accepted")
			}
		})
	}
}

func TestCodexProjectApproval(t *testing.T) {
	c := &codexClient{}
	root := t.TempDir()
	c.cfg.CodexProjectRoot = root
	c.setThreadID("thread")
	c.setActiveTurnID("turn")
	count := 0
	c.cfg.CodexInteraction = func(in protocol.TaskInteraction) protocol.TaskDecision {
		count++
		if strings.Contains(in.Detail, `"read"`) {
			return protocol.TaskDecision{Decision: "approve"}
		}
		return protocol.TaskDecision{Decision: "deny"}
	}
	path := t.TempDir()
	entries := []any{}
	for _, op := range []string{"read", "write"} {
		entries = append(entries, map[string]any{"access": op, "path": map[string]string{"type": "path", "path": path}})
	}
	request := map[string]any{"cwd": root, "threadId": "thread", "turnId": "turn", "itemId": "item", "permissions": map[string]any{"network": map[string]bool{"enabled": true}, "fileSystem": map[string]any{"entries": entries}}}
	call := func(method string) string {
		data, _ := json.Marshal(request)
		out, _ := json.Marshal(c.interactionResult(method, data, ""))
		return string(out)
	}
	const perm = "item/permissions/requestApproval"
	result := call(perm)
	if count != 2 || !strings.Contains(result, `"read"`) || strings.Contains(result, `"write"`) || strings.Contains(result, "network") {
		t.Fatal(result, count)
	}
	for _, key := range []string{"threadId", "turnId", "cwd", "environmentId"} {
		prev := request[key]
		request[key] = "different"
		if strings.Contains(call(perm), `"read"`) {
			t.Fatal(key)
		}
		request[key] = prev
	}
	for _, method := range []string{"item/commandExecution/requestApproval", "item/fileChange/requestApproval", "mcpServer/elicitation/request"} {
		if !strings.Contains(call(method), "decline") {
			t.Fatal(method)
		}
	}
	if count != 2 {
		t.Fatal("unexpected callback")
	}
	c.cfg.CodexInteraction = func(protocol.TaskInteraction) protocol.TaskDecision {
		c.setActiveTurnID("next")
		return protocol.TaskDecision{Decision: "approve"}
	}
	if strings.Contains(call(perm), `"read"`) {
		t.Fatal("stale approval accepted")
	}
}

func TestCodexProjectNoFallback(t *testing.T) {
	c, fs, _ := newTestCodexClient(t)
	c.cfg.CodexProjectRoot = t.TempDir()
	c.cfg.CodexInteraction = func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }
	wait := drainRPCScript(t, c, fs, []rpcResponse{{method: "thread/resume", errMsg: "missing thread", errCode: -32602}})
	defer wait()
	if _, _, err := c.startOrResumeThread(t.Context(), ExecOptions{Cwd: c.cfg.CodexProjectRoot, ResumeSessionID: "missing"}, slog.Default()); err == nil {
		t.Fatal("unexpected fallback")
	}
	b := codexBackend{cfg: Config{CodexProjectRoot: c.cfg.CodexProjectRoot, ExecutablePath: "/missing-test-agent"}}
	if _, err := b.Execute(t.Context(), "", ExecOptions{}); err == nil || !strings.Contains(err.Error(), "isolation") {
		t.Fatal("execution gate", err)
	}
}

func TestCodexProjectDualPermissionFields(t *testing.T) {
	c := &codexClient{}
	c.cfg.CodexProjectRoot = t.TempDir()
	calls := 0
	c.cfg.CodexInteraction = func(protocol.TaskInteraction) protocol.TaskDecision {
		calls++
		return protocol.TaskDecision{Decision: "approve"}
	}
	path := t.TempDir()
	for _, legacy := range []string{path, t.TempDir()} {
		data, _ := json.Marshal(map[string]any{"fileSystem": map[string]any{"read": []string{legacy}, "entries": []any{map[string]any{"access": "read", "path": map[string]string{"type": "path", "path": path}}}}})
		result, _ := json.Marshal(c.approvePermissionBatches(data, "", nil))
		if strings.Contains(string(result), `"read"`) != (legacy == path) {
			t.Fatalf("inconsistent grant %s", result)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestCodexProjectPinnedResume(t *testing.T) {
	original := ProjectHistory{Root: t.TempDir(), Thread: "original", Chat: "chat", Digest: "digest"}
	current := original
	b := codexBackend{projectSession: &codexProjectSession{history: &original}, cfg: Config{CodexProjectRoot: original.Root, ProjectHistory: &current, CodexInteraction: func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }}}
	for _, opts := range []ExecOptions{{}, {ResumeSessionID: "other", ResumeExpected: true}, {ResumeSessionID: "original"}} {
		opts.Cwd = original.Root
		if _, err := b.executeProject(t.Context(), "fixture", opts); err != errHistory {
			t.Fatal(err)
		}
	}
	current.Chat = "other"
	if _, err := b.executeProject(t.Context(), "fixture", ExecOptions{Cwd: original.Root, ResumeSessionID: "original", ResumeExpected: true}); err != errHistory {
		t.Fatal(err)
	}
}
