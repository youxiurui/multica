package handler

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/integrations/wecom"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"testing"
)

func TestChatBindingSnapshot(t *testing.T) {
	if testHandler == nil {
		t.Skip("database required")
	}
	daemon := uuid.NewString()
	runtime := dbfx.Runtime(t, "project device", testutil.Cols{"daemon_id": daemon, "runtime_mode": "local", "owner_id": testUserID})
	agent := dbfx.Agent(t, "project agent", runtime)
	project := createChatProjectTestProject(t, testWorkspaceID, "bound", "chat")
	id := dbfx.Insert(t, "project_resource", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory", "resource_ref": `{"daemon_id":"` + daemon + `","local_path":"/example/project"}`, "label": "project"})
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
	t.Run("retry after first-turn preflight and legacy checkpoint rejection", func(t *testing.T) {
		ctx := t.Context()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		q := db.New(tx)
		claim := db.AgentTaskQueue{ID: parseUUID(uuid.NewString()), AgentID: cs.AgentID, RuntimeID: cs.RuntimeID, ChatSessionID: cs.ID, InitiatorUserID: cs.CreatorID}
		insert := func(reason, message string, started bool) {
			t.Helper()
			_, err := tx.Exec(ctx, `INSERT INTO agent_task_queue
				(agent_id,runtime_id,chat_session_id,initiator_user_id,status,failure_reason,error,started_at,completed_at)
				VALUES ($1,$2,$3,$4,'failed',$5,$6,CASE WHEN $7 THEN now() END,clock_timestamp())`,
				cs.AgentID, cs.RuntimeID, cs.ID, cs.CreatorID, reason, message, started)
			if err != nil {
				t.Fatal(err)
			}
		}
		insert("agent_error.unknown", "project contains linked, mounted or special files", true)
		insert("agent_error.unknown", "project model unavailable", true)
		insert("runtime_access_denied", service.ErrChatCheckpoint.Error(), false)
		insert("agent_error.unknown", "project model unavailable", false)
		if digest, err := service.ProjectCheckpoint(ctx, q, cs, claim); err != nil || digest != "" {
			t.Fatalf("first-turn retry: %q %v", digest, err)
		}
		insert("agent_error.unknown", "execution failed after launch", true)
		insert("agent_error.unknown", "project model unavailable", false)
		insert("runtime_access_denied", service.ErrChatCheckpoint.Error(), false)
		if _, err := service.ProjectCheckpoint(ctx, q, cs, claim); err != service.ErrChatCheckpoint {
			t.Fatal("skipped an ambiguous failure", err)
		}
	})
	t.Run("persisted checkpoint", func(t *testing.T) {
		ctx := t.Context()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		q := db.New(tx)
		claim := db.AgentTaskQueue{ID: parseUUID(uuid.NewString()), AgentID: cs.AgentID, RuntimeID: cs.RuntimeID, ChatSessionID: cs.ID, InitiatorUserID: cs.CreatorID}
		digest := strings.Repeat("a", 64)
		var prior pgtype.UUID
		err = tx.QueryRow(ctx, `INSERT INTO agent_task_queue(agent_id,runtime_id,chat_session_id,initiator_user_id,status) VALUES($1,$2,$3,$4,'running') RETURNING id`, cs.AgentID, cs.RuntimeID, cs.ID, cs.CreatorID).Scan(&prior)
		if err != nil {
			t.Fatal(err)
		}
		report := TaskCompleteRequest{SessionID: "fixture", WorkDir: "/example/project", ProjectResumeSHA256: digest}
		payload, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		completed, err := q.CompleteAgentTask(ctx, db.CompleteAgentTaskParams{ID: prior, Result: payload, SessionID: pgtype.Text{String: report.SessionID, Valid: true}, WorkDir: pgtype.Text{String: report.WorkDir, Valid: true}})
		if err != nil {
			t.Fatal(err)
		}
		err = q.UpdateChatSessionSession(ctx, db.UpdateChatSessionSessionParams{ID: cs.ID, AgentID: completed.AgentID, RuntimeID: completed.RuntimeID, SessionID: completed.SessionID, WorkDir: completed.WorkDir})
		if err != nil {
			t.Fatal(err)
		}
		current, err := q.GetChatSession(ctx, cs.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := service.ProjectCheckpoint(ctx, db.New(tx), current, claim)
		if err != nil || got != digest {
			t.Fatal(err, got)
		}
		var failed pgtype.UUID
		err = tx.QueryRow(ctx, `INSERT INTO agent_task_queue
			(agent_id,runtime_id,chat_session_id,initiator_user_id,status,failure_reason,error,completed_at)
			VALUES ($1,$2,$3,$4,'failed','agent_error.unknown','project model unavailable',clock_timestamp())
			RETURNING id`, cs.AgentID, cs.RuntimeID, cs.ID, cs.CreatorID).Scan(&failed)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := service.ProjectCheckpoint(ctx, q, current, claim); err != nil || got != digest {
			t.Fatal("preflight lost the last checkpoint", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_task_queue SET started_at=now() WHERE id=$1`, failed); err != nil {
			t.Fatal(err)
		}
		if _, err := service.ProjectCheckpoint(ctx, q, current, claim); err != service.ErrChatCheckpoint {
			t.Fatal("skipped a started turn on an existing thread", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_task_queue SET started_at=NULL WHERE id=$1`, failed); err != nil {
			t.Fatal(err)
		}
		other := claim
		other.RuntimeID = parseUUID(uuid.NewString())
		if _, err := service.ProjectCheckpoint(ctx, q, current, other); err == nil {
			t.Fatal("accepted changed runtime")
		}
		_, err = tx.Exec(ctx, `UPDATE agent_task_queue SET result='{}' WHERE id=$1`, prior)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.ProjectCheckpoint(ctx, q, current, claim); err == nil {
			t.Fatal("accepted missing digest")
		}
	})

	fileReq := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/", map[string]string{"file": "README.md"})), "sessionId", response.ID)
	ctx, cancel := context.WithCancel(fileReq.Context())
	defer cancel()
	fileReq = fileReq.WithContext(ctx)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { w := httptest.NewRecorder(); testHandler.PreviewChatFile(w, fileReq); done <- w }()
	for {
		select {
		case w := <-done:
			t.Fatalf("premature response %d %s", w.Code, w.Body.String())
		default:
		}
		if v, ok := testHandler.chatPreviews.Load(runtime); ok {
			p := v.(*pendingPreview)
			if p.request.Directory != "/example/project" || p.request.File != "README.md" {
				t.Fatal("wrong preview request")
			}
			report := func(id string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				r := withURLParams(newOwnerDaemonRequest(http.MethodPost, "/", map[string]string{"status": "ready", "text": "sample"}), "runtimeId", runtime, "requestId", id)
				testHandler.ReportChatPreview(w, r)
				return w
			}
			if w := report(uuid.NewString()); w.Code != 404 {
				t.Fatal(w.Code)
			}
			if w := report(p.request.ID); w.Code != 204 {
				t.Fatalf("report %d %s", w.Code, w.Body.String())
			}
			break
		}
		goruntime.Gosched()
	}
	if w := <-done; w.Code != 200 || !strings.Contains(w.Body.String(), "sample") {
		t.Fatalf("preview %d %s", w.Code, w.Body.String())
	}
	install := dbfx.Insert(t, "channel_installation", testutil.Cols{"workspace_id": testWorkspaceID, "agent_id": agent, "channel_type": "wecom", "installer_user_id": testUserID})
	inst := engine.ResolvedInstallation{ID: parseUUID(install), WorkspaceID: cs.WorkspaceID, AgentID: cs.AgentID, InstallerUserID: cs.CreatorID}
	controls := wecom.NewControls(wecom.NewStore(testHandler.Queries), testHandler.TaskService, &wecom.OutboundReplier{})
	send := func(cmd string) string {
		msg := channel.InboundMessage{MessageID: uuid.NewString(), CommandText: cmd, Raw: []byte(`{"msg_type":"text"}`)}
		msg.Source.ChatType = channel.ChatTypeP2P
		msg.Source.SenderID = "sender"
		msg.Source.ChatID = "sender"
		reply, _ := controls.Handle(t.Context(), inst, engine.ResolvedIdentity{UserID: cs.CreatorID}, msg)
		return reply
	}
	binding := func() db.ChannelChatSessionBinding {
		b, e := testHandler.Queries.GetChannelChatSessionBinding(t.Context(), db.GetChannelChatSessionBindingParams{InstallationID: inst.ID, ChannelChatID: "sender"})
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	if text := send("项目 bound"); !strings.Contains(text, "1.") {
		t.Fatal(text)
	}
	if text := send("继续 1"); !strings.Contains(text, "已切换") {
		t.Fatal(text)
	}
	if binding().ChatSessionID != cs.ID {
		t.Fatal("wrong session")
	}
	if text := send("hello"); !strings.Contains(text, "只读") {
		t.Fatal(text)
	}
	if text := send("新建 无项目"); !strings.Contains(text, "已切换") {
		t.Fatal(text)
	}
	second := binding()
	if second.ChatSessionID == cs.ID {
		t.Fatal("same session")
	}
	if text := send("继续 1"); !strings.Contains(text, "已切换") {
		t.Fatal(text)
	}
	if resumed := binding(); resumed.ChatSessionID != cs.ID || resumed.RouteRevision <= second.RouteRevision {
		t.Fatal("rotation failed")
	}
	if text := send("新建 bound"); !strings.Contains(text, "只读") {
		t.Fatal(text)
	}

	dbfx.Exec(t, "UPDATE agent_runtime SET status='offline' WHERE id=$1", runtime)
	check(service.ErrChatOffline)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", runtime)
	dbfx.Exec(t, `UPDATE project_resource SET resource_ref=resource_ref||'{"local_path":"/other"}' WHERE id=$1`, id)
	check(service.ErrChatDirectory)
}
