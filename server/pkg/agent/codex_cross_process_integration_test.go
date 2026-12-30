//go:build agentintegration && linux

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCodexCrossProcess(t *testing.T) {
	requireRealAgentSmoke(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	root := t.TempDir()
	isolated := os.Getenv("MULTICA_FIXTURE_FS") == "private"
	if isolated {
		self, e := os.Readlink("/proc/self/ns/mnt")
		parent := os.Getenv("MULTICA_PARENT_NS")
		if e != nil || parent == "" || self == parent {
			t.Fatal("private mount namespace required")
		}
		if out, e := exec.CommandContext(ctx, "mount", "-t", "tmpfs", "-o", "size=8M,nosuid,nodev", "tmpfs", root).CombinedOutput(); e != nil {
			t.Fatalf("fixture mount: %v %s", e, out)
		}
		t.Cleanup(func() {
			if err := syscall.Unmount(root, 0); err != nil {
				t.Error(err)
			}
		})
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic-project-key" {
			t.Error("missing model authentication")
		}
		raw, _ := io.ReadAll(r.Body)
		n := calls.Add(1)
		if isolated {
			if err := os.Link(outside, filepath.Join(root, "alias")); !errors.Is(err, syscall.EXDEV) {
				t.Errorf("runtime link: %v", err)
			}
			if err := os.WriteFile(filepath.Join(root, "inside"), []byte("ok"), 0600); err != nil {
				t.Error(err)
			}
		}
		if n == 3 && (!bytes.Contains(raw, []byte("fixture-first")) || !bytes.Contains(raw, []byte("fixture-second"))) {
			t.Error("missing history")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 || n == 3 {
			if !bytes.Contains(raw, []byte("project_external_file")) {
				t.Error("file tool unavailable")
			}
			item, _ := json.Marshal(map[string]any{"type": "function_call", "name": "project_external_file", "arguments": `{"operation":"read","path":"/fixture","reason":"test","text":""}`, "call_id": fmt.Sprintf("call%d", n), "id": fmt.Sprintf("fc_%d", n)})
			fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]d"}}

data: {"type":"response.output_item.done","item":%[2]s}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed"}}

`, n, item)
			return
		}
		if !bytes.Contains(raw, []byte(fmt.Sprintf("file-result-call%d", n-1))) {
			t.Error("missing file tool result")
		}
		fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]d"}}

data: {"type":"response.output_item.done","item":{"type":"message","id":"msg_%[1]d","role":"assistant","content":[{"type":"output_text","text":"ok"}]}}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed","output":[]}}

`, n)
	}))
	defer model.Close()
	cmd := exec.CommandContext(ctx, "codex", "app-server", "--listen", "stdio://")
	launcher := cmd.Path
	cmd.Dir = root
	state, err := newProjectSession(cmd, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(state.home); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(state.home, "config.toml")
	data := state.config
	t.Setenv("OPENAI_API_KEY", "synthetic-official-key")
	resolve, _ := syntheticProvider(t, model.URL+"/v1")
	t.Setenv(proxyKeyVar, "synthetic-project-key")
	state.model, err = takeProjectResponsesProxy(resolve, "/")
	if err != nil || state.model == nil {
		t.Fatal("proxy configuration rejected")
	}
	var logs bytes.Buffer
	run := func(id, prompt string) Result {
		b := codexBackend{projectSession: state, cfg: Config{ProjectFile: func(r ProjectFileRequest, current func() bool) (string, error) {
			if !current() || r.Arguments.Path != "/fixture" {
				t.Error("invalid scope")
			}
			return "file-result-" + r.CallID, nil
		}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), ExecutablePath: launcher, CodexProjectRoot: root, CodexInteraction: func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{Decision: "deny"} }}}
		sess, err := b.Execute(ctx, prompt, ExecOptions{Model: "gpt-5", Cwd: root, ResumeSessionID: id, ResumeExpected: id != "", Timeout: 10 * time.Second})
		if err != nil {
			return Result{Status: "failed", Error: err.Error()}
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}
	first := run("", "fixture-first")
	if first.Status != "completed" || first.SessionID == "" {
		t.Fatalf("first %s %.300s", first.Status, first.Error)
	}
	second := run(first.SessionID, "fixture-second")
	if second.Status != "completed" || second.SessionID != first.SessionID || calls.Load() != 4 {
		t.Fatalf("second %s %.300s calls=%d", second.Status, second.Error, calls.Load())
	}
	launches := regexp.MustCompile(`phase=spawn .*pid=([0-9]+) `).FindAllStringSubmatch(logs.String(), -1)
	if len(launches) != 2 || launches[0][1] == launches[1][1] {
		t.Fatal("expected distinct Codex processes")
	}
	if bytes.Contains(logs.Bytes(), []byte("synthetic-project-key")) || bytes.Contains(logs.Bytes(), []byte("synthetic-official-key")) {
		t.Fatal("upstream key in logs")
	}
	t.Log("distinct processes restored the same thread and original prompt")
	if run("00000000-0000-4000-8000-000000000001", "invalid").Status != "failed" || calls.Load() != 4 {
		t.Fatal("fallback")
	}
	if err := state.check(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# changed"), 0600); err != nil {
		t.Fatal(err)
	}
	client := codexClient{projectSession: state}
	for _, method := range []string{"thread/start", "thread/resume", "turn/start"} {
		if _, err := client.request(ctx, method, nil); err == nil || err.Error() != "Codex project configuration changed" {
			t.Fatalf("late config edit: %s %v", method, err)
		}
	}
	if run(first.SessionID, "changed").Status != "failed" || calls.Load() != 4 {
		t.Fatal("configuration change accepted")
	}

	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if state.check() == nil {
		t.Fatal("replacement with identical bytes accepted")
	}
}

func TestProjectRuntimeFilesystem(t *testing.T) {
	requireRealAgentSmoke(t)
	cmd := exec.CommandContext(t.Context(), "unshare", "-Urm", "--propagation", "private", os.Args[0], "-test.run=^TestCodexCrossProcess$")
	parent, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = []string{"MULTICA_PARENT_NS=" + parent, "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "MULTICA_RUN_REAL_AGENT_SMOKE=1", "MULTICA_FIXTURE_FS=private"}
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("runtime fixture: %v %.500s", e, out)
	}
}

func TestProjectFixtureTargets(t *testing.T) {
	for _, target := range []string{"https://invalid.example", "http://localhost:1", "http://bad@127.0.0.1:1", "http://127.0.0.1:1/other", "http://127.0.0.1:1?target=x"} {
		r, err := http.NewRequest("POST", "https://api.openai.com/v1/responses", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (fixtureTransport{target}).RoundTrip(r); err != errProjectModel {
			t.Fatal("invalid fixture route")
		}
	}
}
