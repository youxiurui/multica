//go:build agentintegration && linux

package daemon

import (
	"bytes"
	"context"

	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/agent"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"

	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type restartFixture struct {
	Base, Endpoint, Thread, Chat string
	Digest                       [32]byte
}

func TestProjectDaemonRestart(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("requires real Codex")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if os.Getenv("MULTICA_RESTART_FIXTURE") == "1" {
		var input restartFixture
		if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
			t.Fatal(err)
		}
		d := New(Config{DaemonID: "device", WorkspacesRoot: input.Base, ServerBaseURL: input.Endpoint}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		task := Task{WorkspaceID: "ws", RuntimeID: "runtime", InitiatorID: "user", AgentID: "agent", ProjectID: "project", ChatSessionID: input.Chat, PriorSessionID: input.Thread}
		var st syscall.Stat_t
		if err := syscall.Stat(filepath.Join(input.Base, "project"), &st); err != nil {
			t.Fatal(err)
		}
		binding := []string{fmt.Sprint(st.Dev, ":", st.Ino), d.cfg.DaemonID, task.WorkspaceID, task.RuntimeID, task.InitiatorID, task.AgentID, task.ProjectID, task.ChatSessionID}
		file := filepath.Join(d.cfg.WorkspacesRoot, "checkpoint")
		var history string
		prompt := "fixture-first"
		if input.Thread != "" {
			raw, err := os.ReadFile(file)
			if err != nil || sha256.Sum256(raw) != input.Digest {
				t.Fatal("checkpoint unavailable")
			}
			var saved struct {
				Binding []string
				Thread  string
				History string
			}
			if json.Unmarshal(raw, &saved) != nil || !slices.Equal(saved.Binding, binding) || saved.Thread != task.PriorSessionID {
				t.Fatal("binding changed")
			}
			history = saved.History
			prompt = "fixture-second"
		}
		id, out, err := agent.ProjectSmokeTurn(ctx, filepath.Join(input.Base, "project"), input.Endpoint, input.Thread, prompt, agent.ProjectHistory{Store: filepath.Join(input.Base, "history"), Root: filepath.Join(input.Base, "project"), Device: d.cfg.DaemonID, Workspace: task.WorkspaceID, User: task.InitiatorID, Runtime: task.RuntimeID, Agent: task.AgentID, Project: task.ProjectID, Chat: task.ChatSessionID, Thread: input.Thread, Digest: history})
		if err != nil {
			t.Fatal(err)
		}
		if id != "" {
			raw, _ := json.Marshal(map[string]any{"Binding": binding, "Thread": id, "History": out})
			if err := os.WriteFile(file+".next", raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Rename(file+".next", file); err != nil {
			t.Fatal(err)
		}
		return
	}
	var calls atomic.Int32
	auth := "Bearer synthetic-project-key"
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != auth {
			t.Error("missing upstream authorization")
			w.WriteHeader(401)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		n := calls.Add(1)
		if n == 2 && (!bytes.Contains(raw, []byte("fixture-first")) || !bytes.Contains(raw, []byte("fixture-second"))) {
			t.Error("missing history")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]d"}}

data: {"type":"response.output_item.done","item":{"type":"message","id":"msg_%[1]d","role":"assistant","content":[{"type":"output_text","text":"ok"}]}}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed","output":[]}}

`, n)
	}))
	defer model.Close()
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	input := restartFixture{Base: base, Endpoint: model.URL, Chat: "first"}
	run := func(reason string) {
		data, _ := json.Marshal(input)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProjectDaemonRestart$")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "MULTICA_RESTART_FIXTURE=1", "MULTICA_RUN_REAL_AGENT_SMOKE=1", "HOME=" + base}
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		if (err != nil) != (reason != "") || !bytes.Contains(out, []byte(reason)) {
			t.Fatalf("expected %q: %v %.400s", reason, err, out)
		}
	}
	run("")
	file := filepath.Join(base, "checkpoint")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Thread string }
	if json.Unmarshal(raw, &saved) != nil || saved.Thread == "" {
		t.Fatal("missing thread")
	}
	input.Thread = saved.Thread
	input.Digest = sha256.Sum256(raw)
	input.Chat = "second"
	run("binding changed")
	input.Chat = "first"
	run("")
	run("checkpoint unavailable")
	updated, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(updated, []byte(input.Thread)) {
		t.Fatal("updated checkpoint missing")
	}
	input.Digest = sha256.Sum256(updated)
	dir := filepath.Join(base, "project")
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	run("binding changed")
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	run("checkpoint unavailable")
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	run("checkpoint unavailable")
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
