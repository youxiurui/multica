package handler

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"github.com/golang-jwt/jwt/v5"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestChatDeviceClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("database required")
	}
	daemon := uuid.NewString()
	runtime := dbfx.Runtime(t, "project device", testutil.Cols{"daemon_id": daemon, "runtime_mode": "local", "owner_id": testUserID})
	agent := dbfx.Agent(t, "project agent", runtime)
	project := createChatProjectTestProject(t, testWorkspaceID, "bound", "chat")
	resource := dbfx.Insert(t, "project_resource", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory", "resource_ref": `{"daemon_id":"` + daemon + `","local_path":"/example/project"}`, "label": "project"})
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{"project_id": project, "agent_id": agent}))
	var response ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(201).JSON(&response)
	cs, err := testHandler.Queries.GetChatSession(t.Context(), parseUUID(response.ID))
	if err != nil {
		t.Fatal(err)
	}
	check := func(want error) {
		t.Helper()
		b, e := service.ResolveChatDirectory(t.Context(), testHandler.Queries, cs)
		if e != want || (want == nil && b.Path != "/example/project") {
			t.Fatalf("resolution %v %v", b, e)
		}
	}

	check(nil)
	other := dbfx.User(t, "Other owner", uuid.NewString()+"@example.com")
	dbfx.Member(t, testWorkspaceID, other, "member")
	dbfx.Exec(t, "UPDATE agent_runtime SET visibility='public',owner_id=$2 WHERE id=$1", runtime, other)
	check(service.ErrChatDevice)
	dbfx.Exec(t, "UPDATE agent_runtime SET owner_id=$2,daemon_id=$3 WHERE id=$1", runtime, testUserID, uuid.NewString())
	check(service.ErrChatDevice)
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id=$2,last_seen_at=now()-interval '1 hour' WHERE id=$1", runtime, daemon)
	check(service.ErrChatOffline)
	dbfx.Exec(t, "UPDATE agent_runtime SET last_seen_at=now(),status='offline' WHERE id=$1", runtime)
	check(service.ErrChatOffline)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", runtime)
	check(nil)
	send := withChatTestWorkspaceCtx(t, withURLParam(newRequest(http.MethodPost, "/api/chat/sessions/"+response.ID+"/messages", map[string]any{"content": "fixture", "isolation_verified": true}), "sessionId", response.ID))
	testutil.Call(t, testHandler.SendChatMessage, send).Want(http.StatusForbidden)
	var persisted bool
	if err := testPool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE chat_session_id=$1) OR EXISTS(SELECT 1 FROM chat_message WHERE chat_session_id=$1 AND role='user')`, cs.ID).Scan(&persisted); err != nil || persisted {
		t.Fatal("blocked send persisted", err)
	}
	task := dbfx.Insert(t, "agent_task_queue", testutil.Cols{"agent_id": agent, "runtime_id": runtime, "chat_session_id": response.ID, "initiator_user_id": testUserID, "status": "queued", "priority": 1000})
	claim := func(device, owner string, want int) {
		t.Helper()
		req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtime+"/claim", nil, testWorkspaceID, device)
		req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), owner))
		w := httptest.NewRecorder()
		testHandler.ClaimTaskByRuntime(w, withURLParam(req, "runtimeId", runtime))
		if w.Code != want {
			t.Fatalf("claim got %d want %d: %s", w.Code, want, w.Body.String())
		}
		if want == 200 {
			var body map[string]json.RawMessage
			if json.Unmarshal(w.Body.Bytes(), &body) != nil || string(body["task"]) != "null" {
				t.Fatal("unexpected task delivery")
			}
		}
	}
	status := func(want string) {
		t.Helper()
		var got string
		if err := testPool.QueryRow(t.Context(), "SELECT status FROM agent_task_queue WHERE id=$1", task).Scan(&got); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	claim(uuid.NewString(), testUserID, 404)
	claim(daemon, other, 404)
	status("queued")
	claim(daemon, testUserID, 200)
	status("failed")
	claim(daemon, testUserID, 200)
	status("failed")
	dbfx.Exec(t, "DELETE FROM project_resource WHERE id=$1", resource)
	check(service.ErrChatDirectory)
}

func TestSignedChatClaim(t *testing.T) {
	t.Run("accepted", func(t *testing.T) { testSignedClaim(t, false, "/example/project", nil) })
	t.Run("revoked", func(t *testing.T) { testSignedClaim(t, true, "/example/project", nil) })
}
func testSignedClaim(t *testing.T, revoke bool, root string, onClaim func(string, *AgentTaskResponse), files ...string) {
	if testHandler == nil {
		t.Skip("database required")
	}
	daemon := uuid.NewString()
	runtime := dbfx.Runtime(t, "project device", testutil.Cols{"daemon_id": daemon, "runtime_mode": "local", "owner_id": testUserID})
	agent := dbfx.Agent(t, "project agent", runtime)
	project := createChatProjectTestProject(t, testWorkspaceID, "bound", "chat")
	resource := dbfx.Insert(t, "project_resource", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory", "resource_ref": `{"daemon_id":"` + daemon + `","local_path":"` + root + `"}`, "label": "project"})
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{"project_id": project, "agent_id": agent}))
	var response ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(201).JSON(&response)
	cs, err := testHandler.Queries.GetChatSession(t.Context(), parseUUID(response.ID))
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", dir)
	var p projectpermit.Permit
	if err := json.Unmarshal(cs.ProjectBinding, &p); err != nil {
		t.Fatal(err)
	}
	p.MountIdentity = os.Getenv("MULTICA_FIXTURE_MOUNT_ID")
	p.ReadFiles = files
	p.AppendFiles = files
	path := filepath.Join(dir, response.ID+".jwt")
	sign := func(exp time.Time) {
		p.RegisteredClaims = jwt.RegisteredClaims{Issuer: "multica-admin", Audience: jwt.ClaimStrings{"multica-project-execution"}, ExpiresAt: jwt.NewNumericDate(exp)}
		raw, e := jwt.NewWithClaims(jwt.SigningMethodEdDSA, p).SignedString(priv)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	access := func(want bool, reason ...string) {
		req := withChatTestWorkspaceCtx(t, withURLParam(newRequest(http.MethodGet, "/execution-access", nil), "sessionId", response.ID))
		var result struct {
			Allowed *bool  `json:"allowed"`
			Reason  string `json:"reason"`
		}
		testutil.Call(t, testHandler.ChatExecutionAccess, req).Want(200).JSON(&result)
		if len(reason) > 0 && result.Reason != reason[0] {
			t.Fatalf("reason %q want %q", result.Reason, reason[0])
		}
		if result.Allowed == nil || *result.Allowed != want {
			t.Fatal("incorrect execution permission")
		}
	}
	send := func(want int) {
		access(want == 201)
		req := withChatTestWorkspaceCtx(t, withURLParam(newRequest(http.MethodPost, "/api/chat/sessions/"+response.ID+"/messages", map[string]any{"content": "fixture"}), "sessionId", response.ID))
		testutil.Call(t, testHandler.SendChatMessage, req).Want(want)
	}
	claim := func(want bool) {
		req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtime+"/claim", nil, testWorkspaceID, daemon)
		req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
		var body struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtime)).Want(200).JSON(&body)
		if (body.Task != nil) != want {
			t.Fatal("unexpected delivery", want)
		}
		if want && (body.Task.ChatSessionID != response.ID || body.Task.ProjectID != project || len(body.Task.ProjectResources) != 1 || body.Task.ProjectResources[0].ID != resource) {
			t.Fatal("missing project binding", body.Task.ProjectID, len(body.Task.ProjectResources))
		}
		if want && onClaim != nil {
			onClaim(daemon, body.Task)
		}
	}
	access(false)
	sign(time.Now().Add(-time.Minute))
	access(false, "expired")
	send(403)
	p.Daemon = "other"
	sign(time.Now().Add(time.Minute))
	access(false, "device")
	p.Daemon = daemon
	p.Path = "/other"
	sign(time.Now().Add(time.Minute))
	access(false, "directory")
	send(403)
	p.Path = root
	sign(time.Now().Add(time.Minute))
	send(201)
	if !revoke {
		claim(true)
		return
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	access(false)
	claim(false)
	sign(time.Now().Add(time.Minute))
	send(201)
	claim(true)
	if onClaim != nil {
		send(201)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		access(false)
		claim(false)
		p.MountIdentity = os.Getenv("MULTICA_FIXTURE_MOUNT_ID")
		sign(time.Now().Add(time.Minute))
		send(201)
		claim(true)
	}
}

// A lost start acknowledgement must revalidate the same claim, even after
// the task is already running. Denied starts must roll back the transition.
func TestSignedChatClaimStartReplay(t *testing.T) {
	testSignedClaim(t, false, "/example/project", func(device string, task *AgentTaskResponse) {
		if task.DispatchedAt == nil || task.ProjectPermitFingerprint == "" {
			t.Fatal("incomplete claim")
		}
		path := filepath.Join(os.Getenv("MULTICA_PROJECT_PERMIT_DIR"), task.ChatSessionID+".jwt")
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		batch := func(want int, state string) {
			t.Helper()
			results := make(chan int, 4)
			for range cap(results) {
				req := newDaemonTokenRequest(http.MethodPost, "/start", map[string]any{"runtime_id": task.RuntimeID, "dispatched_at": task.DispatchedAt, "project_permit_fingerprint": task.ProjectPermitFingerprint}, testWorkspaceID, device)
				req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
				go func() {
					rec := httptest.NewRecorder()
					testHandler.StartTask(rec, withURLParam(req, "taskId", task.ID))
					if rec.Code == 200 {
						var ack AgentTaskResponse
						if json.Unmarshal(rec.Body.Bytes(), &ack) != nil || ack.ProjectPermitFingerprint != task.ProjectPermitFingerprint {
							t.Error("invalid start confirmation")
						}
					}
					results <- rec.Code
				}()
			}
			for range cap(results) {
				if code := <-results; code != want {
					t.Errorf("start status %d, want %d", code, want)
				}
			}
			current, e := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(task.ID))
			if e != nil || current.Status != state || current.StartedAt.Valid != (state == "running") {
				t.Fatalf("task status %s, started %t, err %v", current.Status, current.StartedAt.Valid, e)
			}
		}
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
		batch(403, "dispatched")
		if err = os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		batch(200, "running")
		stale := newDaemonTokenRequest(http.MethodPost, "/project-access", map[string]any{"stop": true, "runtime_id": task.RuntimeID, "chat_session_id": task.ChatSessionID, "dispatched_at": "2000-01-01T00:00:00Z", "project_permit_fingerprint": task.ProjectPermitFingerprint}, testWorkspaceID, device)
		stale = stale.WithContext(middleware.WithDaemonTokenOwnerID(stale.Context(), testUserID))
		testutil.Call(t, testHandler.ProjectTaskAccess, withURLParam(stale, "taskId", task.ID)).Want(409)
		batch(200, "running")
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
		batch(403, "running")
		check := func(want int) {
			req := newDaemonTokenRequest(http.MethodPost, "/project-access", map[string]any{"runtime_id": task.RuntimeID, "chat_session_id": task.ChatSessionID, "dispatched_at": task.DispatchedAt, "project_permit_fingerprint": task.ProjectPermitFingerprint}, testWorkspaceID, device)
			req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), testUserID))
			testutil.Call(t, testHandler.ProjectTaskAccess, withURLParam(req, "taskId", task.ID)).Want(want)
		}
		check(403)
		if err = os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		check(200)
		replacement := dbfx.Agent(t, "replacement", task.RuntimeID)
		dbfx.Exec(t, "UPDATE chat_session SET agent_id=$2 WHERE id=$1", task.ChatSessionID, replacement)
		check(403)
	})
}

func TestChatDirectoryOwnerAccess(t *testing.T) {
	if testHandler == nil {
		t.Skip("database required")
	}
	daemon := uuid.NewString()
	runtime := dbfx.Runtime(t, "project device", testutil.Cols{"daemon_id": daemon, "provider": "codex", "runtime_mode": "local", "owner_id": testUserID})
	agent := dbfx.Agent(t, "project agent", runtime)
	project := createChatProjectTestProject(t, testWorkspaceID, "owner", "chat")
	resource := dbfx.Insert(t, "project_resource", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory", "resource_ref": `{"daemon_id":"` + daemon + `","local_path":"/example/project"}`, "created_by": testUserID, "label": "project"})
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{"project_id": project, "agent_id": agent}))
	var response ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(201).JSON(&response)
	cs, err := testHandler.Queries.GetChatSession(t.Context(), parseUUID(response.ID))
	if err != nil {
		t.Fatal(err)
	}
	check := func(allowed bool) {
		t.Helper()
		fp, err := testHandler.TaskService.ChatExecutionFingerprint(t.Context(), testHandler.Queries, cs, cs.CreatorID)
		if (err == nil) != allowed || (fp != "") != allowed {
			t.Fatalf("allowed=%v, got %v", allowed, err)
		}
	}
	check(true)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='offline' WHERE id=$1", runtime)
	check(false)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", runtime)
	other := dbfx.User(t, "Other", uuid.NewString()+"@example.com")
	dbfx.Exec(t, "UPDATE project_resource SET created_by=$2 WHERE id=$1", resource, other)
	check(false)
	dbfx.Exec(t, "UPDATE project_resource SET created_by=$2 WHERE id=$1", resource, testUserID)
	check(true)
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", t.TempDir())
	check(false)
}
