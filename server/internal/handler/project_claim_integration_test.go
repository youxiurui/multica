//go:build agentintegration && linux

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/integrations/wecom"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/testutil/projectmount"
)

func TestProjectClaimSmoke(t *testing.T)           { projectClaimSmoke(t, false, false) }
func TestProjectClaimSmokeRevocation(t *testing.T) { projectClaimSmoke(t, true, false) }
func TestProjectClaimToolchain(t *testing.T) {
	if os.Getenv("MULTICA_TEST_FUSE2FS") == "" || os.Getenv("MULTICA_PROJECT_TOOLCHAIN") != "go-node-v1" {
		t.Skip("requires persistent toolchain fixture")
	}
	projectClaimSmoke(t, false, true)
}
func projectClaimSmoke(t *testing.T, revokeRunning, build bool) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" || testHandler == nil {
		t.Skip("requires temporary database and real Codex")
	}
	// Run the entire test binary once in its own PID and mount namespaces.
	// Re-executing TestMain would replace the shared handler fixtures.
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" {
		t.Skip("run with unshare -Urmpf --mount-proc --propagation private")
	}
	root := t.TempDir()
	var remount func()
	fuse := os.Getenv("MULTICA_TEST_FUSE2FS")
	if fuse != "" {
		image := filepath.Join(t.TempDir(), "fixture.img")
		if out, err := exec.Command("/usr/sbin/mkfs.ext4", "-q", "-F", image, "512M").CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		unmount := projectmount.Mount(t, fuse, image, root)
		identity := func() string {
			f, e := os.Open(root)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			id, e := agent.ProjectMountIdentity(f)
			if e != nil {
				t.Fatal(e)
			}
			return id
		}
		remount = func() {
			old := identity()
			marker := filepath.Join(root, "marker")
			if e := os.WriteFile(marker, []byte("persist"), 0600); e != nil {
				t.Fatal(e)
			}
			unmount()
			projectmount.Mount(t, fuse, image, root)
			if data, e := os.ReadFile(marker); e != nil || string(data) != "persist" {
				t.Fatal("lost persistent file", e)
			}
			if f, e := agent.OpenProjectMount(root, old); e == nil {
				f.Close()
				t.Fatal("stale mount accepted")
			}
			t.Setenv("MULTICA_FIXTURE_MOUNT_ID", identity())
		}
		t.Setenv("MULTICA_FIXTURE_MOUNT_ID", identity())
	} else if err := exec.CommandContext(t.Context(), "mount", "-t", "tmpfs", "-o", "size=8M,nodev,nosuid", "tmpfs", root).Run(); err != nil {
		t.Fatal(err)
	}
	if fuse == "" {
		t.Cleanup(func() {
			if err := syscall.Unmount(root, 0); err != nil {
				t.Error(err)
			}
		})
	}
	if build {
		init := exec.Command("/usr/bin/git", "init", "-q", "--template=", "-b", "main", root)
		init.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1"}
		if err := init.Run(); err != nil {
			t.Fatal(err)
		}
	}
	store := t.TempDir()
	file := filepath.Join(t.TempDir(), "single.txt")
	if err := os.WriteFile(file, []byte("synthetic-read-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	controls := wecom.NewControls(wecom.NewStore(testHandler.Queries), testHandler.TaskService, nil)
	other := dbfx.User(t, "Other approver", uuid.NewString()+"@example.com")
	dbfx.Member(t, testWorkspaceID, other, "member")
	var original string
	testSignedClaim(t, !revokeRunning, root, func(device string, delivered *AgentTaskResponse) {
		raw, err := json.Marshal(delivered)
		var task daemon.Task
		if err != nil || json.Unmarshal(raw, &task) != nil || task.ID != delivered.ID || task.ChatMessage == "" {
			t.Fatal("invalid task")
		}
		var decisions, requests, starts atomic.Int32
		var confirmed atomic.Bool
		permitPath := filepath.Join(os.Getenv("MULTICA_PROJECT_PERMIT_DIR"), task.ChatSessionID+".jwt")
		web := func(user, method string, body any) *httptest.ResponseRecorder {
			req := withURLParam(newRequest(method, "/file-approvals", body), "sessionId", task.ChatSessionID)
			req.Header.Set("X-User-ID", user)
			member, e := testHandler.Queries.GetMemberByUserAndWorkspace(t.Context(), db.GetMemberByUserAndWorkspaceParams{UserID: parseUUID(user), WorkspaceID: parseUUID(testWorkspaceID)})
			if e != nil {
				t.Error(e)
				return httptest.NewRecorder()
			}
			req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, member))
			w := httptest.NewRecorder()
			testHandler.ChatFileApprovals(controls)(w, req)
			return w
		}
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/cancel-ack") {
				var ack TaskCancelAckRequest
				if json.NewDecoder(r.Body).Decode(&ack) == nil && ack.ProcessCleanupConfirmed != nil && *ack.ProcessCleanupConfirmed {
					confirmed.Store(true)
				}
				req := newDaemonTokenRequest(http.MethodPost, r.URL.Path, ack, testWorkspaceID, device)
				req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
				testHandler.AckTaskCancelled(w, withURLParam(req, "taskId", task.ID))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/project-access") {
				req := newDaemonTokenRequest(http.MethodPost, r.URL.Path, nil, testWorkspaceID, device)
				req.Body = r.Body
				req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
				testHandler.ProjectTaskAccess(w, withURLParam(req, "taskId", task.ID))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/interaction") {
				req := newDaemonTokenRequest(http.MethodPost, r.URL.Path, nil, testWorkspaceID, device)
				req.Body = r.Body
				req.ContentLength = r.ContentLength
				req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
				rw := httptest.NewRecorder()
				testHandler.TaskInteraction(controls.Exchange)(rw, withURLParam(req, "taskId", task.ID))
				if rw.Code != 200 {
					t.Errorf("interaction %d", rw.Code)
				}
				var items []wecom.FileApproval
				list := web(testUserID, "GET", nil)
				if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &items) != nil {
					t.Errorf("list %d", list.Code)
				}
				if len(items) == 1 && !items[0].Approved {
					n := decisions.Add(1)
					if n == 1 {
						for _, method := range []string{"GET", "POST"} {
							got := web(other, method, map[string]string{"code": items[0].Code, "action": "approve"})
							if got.Code != 403 && got.Code != 404 {
								t.Errorf("other member %s got %d", method, got.Code)
							}
						}
					}
					actions := []string{"approve"}
					if n == 2 {
						actions = []string{"deny"}
					}
					if n == 3 {
						actions = []string{"approve", "revoke"}
					}
					for _, action := range actions {
						if got := web(testUserID, "POST", map[string]string{"code": items[0].Code, "action": action}); got.Code != 204 {
							t.Errorf("decision %s %d", action, got.Code)
						}
					}
				}
				w.WriteHeader(rw.Code)
				w.Write(rw.Body.Bytes())
				return
			}
			if strings.HasSuffix(r.URL.Path, "/start") {
				req := newDaemonTokenRequest(http.MethodPost, r.URL.Path, nil, testWorkspaceID, device)
				req.Body = r.Body
				req.ContentLength = r.ContentLength
				req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
				// Revoke after local preparation but before the server commits start.
				if starts.Add(1) == 1 {
					if err := os.Rename(permitPath, permitPath+".held"); err != nil {
						t.Error(err)
						w.WriteHeader(500)
						return
					}
					rec := httptest.NewRecorder()
					testHandler.StartTask(rec, withURLParam(req, "taskId", task.ID))
					if rec.Code != http.StatusForbidden {
						t.Errorf("revoked start returned %d", rec.Code)
					}
					w.WriteHeader(rec.Code)
					return
				}
				testHandler.StartTask(w, withURLParam(req, "taskId", task.ID))
				return
			}
			w.Write([]byte("{}"))
		}))
		defer api.Close()
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("Authorization") != "Bearer synthetic-project-key" || !bytes.Contains(body, []byte(task.ChatMessage)) {
				t.Error("missing claimed input or synthetic authentication")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			n := requests.Add(1)
			if revokeRunning {
				if err := os.Remove(permitPath); err != nil {
					t.Error(err)
				}
				select {
				case <-r.Context().Done():
				case <-time.After(20 * time.Second):
					t.Error("model still connected")
				}
				return
			}
			if !build && n == 2 && !bytes.Contains(body, []byte("synthetic-read-marker")) {
				t.Error("missing read result")
			}
			if !build && n == 5 && !bytes.Contains(body, []byte("Appended")) {
				t.Error("missing append result")
			}
			if build && n == 2 {
				checkBuildOutput(t, body, task.ID, original != "")
			}
			if build && n == 1 || !build && n <= 4 {
				op, text := "append", "forbidden"
				if n == 1 {
					op, text = "read", ""
				}
				if n == 4 {
					text = "-ok"
				}
				args, _ := json.Marshal(map[string]string{"operation": op, "path": file, "text": text, "reason": "fixture"})
				name := "project_external_file"
				if build {
					name = "exec_command"
					args, _ = json.Marshal(map[string]any{"cmd": buildScript(original != ""), "yield_time_ms": 60000, "login": false})
				}
				item, _ := json.Marshal(map[string]any{"name": name, "type": "function_call", "call_id": fmt.Sprintf("call_%s_%d", task.ID, n), "id": fmt.Sprintf("fc_%d", n), "arguments": string(args)})
				fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]d"}}

data: {"type":"response.output_item.done","item":%[2]s}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed"}}

`, n, item)
				return
			}
			io.WriteString(w, `data: {"type":"response.created","response":{"id":"resp_1"}}

data: {"type":"response.output_item.done","item":{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}}

data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[]}}

`)
		}))
		defer model.Close()
		d := daemon.New(daemon.Config{DaemonID: device, WorkspacesRoot: store, ServerBaseURL: api.URL}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if _, _, err := d.ProjectClaimSmoke(t.Context(), task, model.URL); err == nil || requests.Load() != 0 || decisions.Load() != 0 || starts.Load() != 1 {
			t.Fatal("revocation failed to block execution")
		}
		if err := os.Rename(permitPath+".held", permitPath); err != nil {
			t.Fatal(err)
		}
		thread, digest, e := d.ProjectClaimSmoke(t.Context(), task, model.URL)
		if revokeRunning {
			row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(task.ID))
			if e == nil || err != nil || row.Status != "cancelled" || requests.Load() != 1 || !confirmed.Load() {
				t.Fatalf("stop result %v, db %v, status %s, requests %d, confirmed %t", e, err, row.Status, requests.Load(), confirmed.Load())
			}
			return
		}
		if e != nil || thread == "" || len(digest) != 64 {
			t.Fatal("launch", e)
		}
		if original != "" && (thread != original || task.PriorSessionID != original) {
			t.Fatal("lost original thread")
		}
		if build {
			if decisions.Load() != 0 || requests.Load() != 2 {
				t.Fatal("unexpected build interaction")
			}
			want := "42"
			if original != "" {
				want = "7"
			}
			for name, expected := range map[string]string{"empty": "", "out": want} {
				if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != expected {
					t.Fatalf("unexpected %s content after build: %v", name, err)
				}
			}
			for _, path := range []string{"demo", "pnpm-lock.yaml"} {
				info, e := os.Lstat(filepath.Join(root, path))
				if e != nil || !info.Mode().IsRegular() || info.Size() == 0 {
					t.Fatal("missing build artifact", path)
				}
			}
		} else if decisions.Load() != 4 || requests.Load() != 5 {
			t.Fatalf("decisions %d requests %d", decisions.Load(), requests.Load())
		}
		first := original == ""
		original = thread
		complete := newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+task.ID+"/complete", TaskCompleteRequest{SessionID: thread, WorkDir: root, ProjectResumeSHA256: digest, Output: "ok"}, testWorkspaceID, device)
		complete = complete.WithContext(middleware.WithDaemonTokenOwnerID(complete.Context(), testUserID))
		testutil.Call(t, testHandler.CompleteTask, withURLParam(complete, "taskId", task.ID)).Want(200)
		if first && remount != nil {
			remount()
		}
	}, file)
	if revokeRunning || build {
		return
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "synthetic-read-marker-ok-ok" {
		t.Fatal("unexpected file content", err)
	}
}

func checkBuildOutput(t *testing.T, body []byte, id string, resume bool) {
	var response struct {
		Input []struct {
			Type, Output string
			CallID       string `json:"call_id"`
		}
	}
	if json.Unmarshal(body, &response) != nil {
		t.Error("invalid tool response")
		return
	}
	marker := "FIRST_OK"
	if resume {
		marker = "RESUMED_OK"
	}
	for _, it := range response.Input {
		if it.Type == "function_call_output" && it.CallID == "call_"+id+"_1" {
			if !strings.Contains(it.Output, "Process exited with code 0\n") || !strings.HasSuffix(strings.TrimSpace(it.Output), marker) {
				t.Errorf("build failed: %.900s", it.Output)
			}
			return
		}
	}
	t.Error("missing current build result")
}

func buildScript(resume bool) string {
	const env = `set -eu
export PATH=/usr/local/go/bin:/usr/bin:/bin GOMAXPROCS=2 CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local NEXT_TELEMETRY_DISABLED=1 DO_NOT_TRACK=1 npm_config_offline=true
test "$HOME" = /run/multica-work
test "$TMPDIR" = "$HOME"
test -z "${MULTICA_MODEL_SESSION+x}${CODEX_HOME+x}${OPENAI_API_KEY+x}${MULTICA_PROJECT_RESPONSES_KEY+x}"
test ! -e "$HOME/previous"
touch "$HOME/previous"
test ! -e .cache
test ! -w /usr/local/go/bin/go
test ! -e /etc/passwd
`
	if resume {
		return env + `test "$(git status --porcelain -- main.go)" = '?? main.go'
test "$(./demo 2>&1)" = 42
test "$(cat out)" = 42
test -f empty
test ! -s empty
echo "module.exports=7" > dep/index.js
echo 'package main
func main(){println(7)}' > main.go
pnpm install --frozen-lockfile --offline --ignore-scripts
pnpm build
pnpm test
test "$(cat out)" = 7
go build -buildvcs=false -o demo .
test "$(./demo 2>&1)" = 7
go test -count=1 .
echo RESUMED_OK`
	}
	return env + `mkdir dep
echo '{"name":"dep","version":"1.0.0"}' >dep/package.json
echo 'module.exports=42' >dep/index.js
echo '{"name":"fixture","version":"1.0.0","dependencies":{"dep":"link:./dep"},"scripts":{"build":"node build.js","test":"node test.js"}}' >package.json
echo 'require("fs").writeFileSync("out",String(require("dep")))' >build.js
echo 'require("assert").strictEqual(require("fs").readFileSync("out","utf8"),String(require("dep")))' >test.js
echo 'module example.test/fixture' >go.mod
echo 'package main
func main(){println(42)}' >main.go
echo 'package main
import "testing"
func TestValue(t *testing.T){if 6*7!=42 {t.Fatal()}}' >main_test.go
echo "stale output" >out
echo "pending" >empty
: >empty
pnpm install --offline --ignore-scripts
pnpm build
pnpm test
go build -buildvcs=false -o demo .
go test -count=1 .
echo FIRST_OK`
}
