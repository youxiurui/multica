//go:build agentintegration && linux

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestProjectDatabaseResume(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" || testHandler == nil {
		t.Skip("requires isolated database and real Codex")
	}
	root := t.TempDir()
	ctx := t.Context()
	daemon := uuid.NewString()
	runtime := dbfx.Runtime(t, "project device", testutil.Cols{"daemon_id": daemon, "runtime_mode": "local", "owner_id": testUserID})
	agentID := dbfx.Agent(t, "project agent", runtime)
	project := createChatProjectTestProject(t, testWorkspaceID, "bound", "chat")
	dbfx.Insert(t, "project_resource", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory", "resource_ref": `{"daemon_id":"` + daemon + `","local_path":"` + root + `"}`, "label": "project"})
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{"project_id": project, "agent_id": agentID}))
	var response ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(201).JSON(&response)
	cs, err := testHandler.Queries.GetChatSession(t.Context(), parseUUID(response.ID))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

	h := agent.ProjectHistory{Root: root, Store: filepath.Join(t.TempDir(), "history"), Device: daemon, Workspace: testWorkspaceID, User: testUserID, Runtime: runtime, Agent: agentID, Project: project, Chat: response.ID}
	thread, digest, err := agent.ProjectSmokeTurn(ctx, root, model.URL, "", "fixture-first", h)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	claim := db.AgentTaskQueue{ID: parseUUID(uuid.NewString()), AgentID: cs.AgentID, RuntimeID: cs.RuntimeID, ChatSessionID: cs.ID, InitiatorUserID: cs.CreatorID}

	var prior pgtype.UUID
	err = tx.QueryRow(ctx, `INSERT INTO agent_task_queue(agent_id,runtime_id,chat_session_id,initiator_user_id,status) VALUES($1,$2,$3,$4,'running') RETURNING id`, cs.AgentID, cs.RuntimeID, cs.ID, cs.CreatorID).Scan(&prior)
	if err != nil {
		t.Fatal(err)
	}
	report := TaskCompleteRequest{SessionID: thread, WorkDir: root, ProjectResumeSHA256: digest}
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

	var rejected pgtype.UUID
	err = tx.QueryRow(ctx, `INSERT INTO agent_task_queue(agent_id,runtime_id,chat_session_id,initiator_user_id,status,failure_reason,completed_at) VALUES($1,$2,$3,$4,'failed','project_not_delivered',clock_timestamp()) RETURNING id`, cs.AgentID, cs.RuntimeID, cs.ID, cs.CreatorID).Scan(&rejected)
	if err != nil {
		t.Fatal(err)
	}
	if saved, e := service.ProjectCheckpoint(ctx, q, current, claim); e != nil || saved != digest {
		t.Fatal("lost prior checkpoint", e)
	}
	if _, err = tx.Exec(ctx, "UPDATE agent_task_queue SET started_at=now() WHERE id=$1", rejected); err != nil {
		t.Fatal(err)
	}
	if _, e := service.ProjectCheckpoint(ctx, q, current, claim); e != service.ErrChatCheckpoint {
		t.Fatal("skipped started failure", e)
	}
	h.Thread = current.SessionID.String
	h.Digest = got
	resumed, newDigest, err := agent.ProjectSmokeTurn(ctx, root, model.URL, h.Thread, "fixture-second", h)
	if err != nil || resumed != thread || newDigest == digest {
		t.Fatal("restore", err)
	}
	if err := os.WriteFile(filepath.Join(h.Store, got), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agent.ProjectSmokeTurn(ctx, root, model.URL, h.Thread, "reject", h); err == nil || calls.Load() != 2 {
		t.Fatal("tampered history accepted")
	}
}
