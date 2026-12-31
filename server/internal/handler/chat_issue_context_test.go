package handler

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestChatProjectIssueRefs(t *testing.T) {
	id := uuid.NewString()
	link := "[DEV-90](mention://issue/" + id + ")"
	ids, numbers := projectChatIssueRefs("看下"+link+link+"和dev-8这个任务 DEV-8 OTHER-1 DEV-0 DEV-2147483648", "DEV")
	if len(ids) != 1 || ids[0].String() != id || !slices.Equal(numbers, []int32{8}) {
		t.Fatalf("unexpected references: %v %v", ids, numbers)
	}
	ids, numbers = projectChatIssueRefs("`"+link+"` [DEV-2](https://example.org) ![DEV-3](img)\n\n> DEV-4\n\n~~~\nDEV-5\n~~~", "DEV")
	if len(ids)+len(numbers) != 0 {
		t.Fatal("code, link labels or quoted text triggered a lookup")
	}
	ids, numbers = projectChatIssueRefs(link+" DEV-1 DEV-2 DEV-3 DEV-4", "DEV")
	if len(ids)+len(numbers) != maxChatIssueRefs || !slices.Equal(numbers, []int32{1, 2}) {
		t.Fatal("reference limit ignored")
	}
}

func TestChatProjectIssueClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("database required")
	}
	device := uuid.NewString()
	runtime := dbfx.Runtime(t, "fixture device", testutil.Cols{"daemon_id": device, "runtime_mode": "local", "provider": "codex", "owner_id": testUserID})
	agent := dbfx.Agent(t, "fixture agent", runtime)
	project := dbfx.Project(t, "fixture project")
	dbfx.Insert(t, "project_resource", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": project, "resource_type": "local_directory",
		"resource_ref": fmt.Sprintf(`{"daemon_id":%q,"local_path":"/example/project","execution_mode":"in_place"}`, device),
		"label":        "fixture", "created_by": testUserID,
	})
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{"project_id": project, "agent_id": agent}))
	var chat ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(201).JSON(&chat)
	issue := dbfx.Issue(t, "visible title", testutil.Cols{"project_id": project, "description": "visible description"})
	other := dbfx.Issue(t, "other project sentinel", testutil.Cols{"project_id": dbfx.Project(t, "other")})
	content := fmt.Sprintf("Review [selected](mention://issue/%s) [other](mention://issue/%s)", issue, other)
	send := withChatTestWorkspaceCtx(t, withURLParam(newRequest(http.MethodPost, "/api/chat/sessions/"+chat.ID+"/messages", map[string]any{"content": content}), "sessionId", chat.ID))
	testutil.Call(t, testHandler.SendChatMessage, send).Want(201)
	// Load at claim time, including comments added after enqueue.
	dbfx.Comment(t, issue, "old sentinel", testutil.Cols{"created_at": time.Now().Add(-time.Hour)})
	for i := range 5 {
		dbfx.Comment(t, issue, fmt.Sprintf("recent comment %d", i))
	}
	claim := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtime+"/claim", nil, testWorkspaceID, device)
	claim = claim.WithContext(middleware.WithDaemonTokenOwnerID(claim.Context(), testUserID))
	var result struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(claim, "runtimeId", runtime)).Want(200).JSON(&result)
	task := result.Task
	if task == nil || task.ChatSkillMessage == nil || *task.ChatSkillMessage != content || !strings.HasSuffix(task.ChatMessage, content) {
		t.Fatal("claim lost original input or treated context as member-authored text")
	}
	if !strings.Contains(task.ChatMessage, "visible title") || !strings.Contains(task.ChatMessage, "visible description") ||
		strings.Count(task.ChatMessage, "recent comment") != 5 || strings.Contains(task.ChatMessage, "sentinel") {
		t.Fatal("incorrect issue or comment scope")
	}
}

func TestChatProjectIssueScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database required")
	}
	ctx := t.Context()
	project := dbfx.Project(t, "project")
	id := dbfx.Issue(t, "fixture title", testutil.Cols{"project_id": project, "description": strings.Repeat("文", 4001) + "hidden tail"})
	var number int32
	if err := testPool.QueryRow(ctx, "SELECT number FROM issue WHERE id=$1", id).Scan(&number); err != nil {
		t.Fatal(err)
	}
	cs := db.ChatSession{WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(project), CreatorID: parseUUID(testUserID)}
	input := fmt.Sprintf("%s-%d", testHandler.getIssuePrefix(ctx, cs.WorkspaceID), number)
	check := func(visible pgtype.UUID, want bool) {
		t.Helper()
		got, err := testHandler.projectChatIssueContext(ctx, cs, visible, input)
		if err != nil || strings.Contains(got, "fixture title") != want || strings.Contains(got, "hidden tail") {
			t.Fatalf("unexpected visibility, want %t, err %v", want, err)
		}
	}
	check(cs.ProjectID, true)
	check(pgtype.UUID{}, false)
	check(parseUUID(uuid.NewString()), false)
	cs.CreatorID = parseUUID(dbfx.User(t, "non-member", uuid.NewString()+"@example.com"))
	check(cs.ProjectID, false)
	cs.CreatorID = parseUUID(testUserID)
	dbfx.Exec(t, "UPDATE issue SET project_id=NULL WHERE id=$1", id)
	check(cs.ProjectID, false)
}
