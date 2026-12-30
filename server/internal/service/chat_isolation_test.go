package service

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestChatExecutionIsolation(t *testing.T) {
	if err := CheckChatExecution(db.ChatSession{}); err != nil {
		t.Fatal(err)
	}
	for _, cs := range []db.ChatSession{{ProjectID: pgtype.UUID{Valid: true}}, {IsProjectMain: true}} {
		if err := CheckChatExecution(cs); err != ErrChatIsolationRequired {
			t.Fatalf("unexpected decision: %v", err)
		}
	}
}

func TestChatPermit(t *testing.T) {
	id := func(n byte) pgtype.UUID { return pgtype.UUID{Valid: true, Bytes: [16]byte{n}} }
	d := ChatDirectory{DeviceOwner: id(1), Project: id(2), Agent: id(3), Runtime: id(4), Resource: id(5), Daemon: "device", Path: "/project", Mode: "in_place"}
	cs := db.ChatSession{WorkspaceID: id(6), ID: id(7), Status: "active", CreatorID: d.DeviceOwner, RuntimeID: d.Runtime, ProjectID: d.Project, AgentID: d.Agent}
	p := projectPermit{owner: cs.CreatorID, workspace: cs.WorkspaceID, chat: cs.ID, directory: d, expires: time.Now().Add(time.Minute)}
	if !p.matches(cs, d, cs.CreatorID) {
		t.Fatal("original binding rejected")
	}
	if (&TaskService{}).AuthorizeChatExecution(t.Context(), nil, cs, cs.CreatorID) != ErrChatIsolationRequired {
		t.Fatal("missing verifier")
	}
	for _, mutate := range []func(*projectPermit){
		func(v *projectPermit) { v.expires = time.Now().Add(-time.Second) },
		func(v *projectPermit) { v.workspace = id(8) }, func(v *projectPermit) { v.chat = id(8) }, func(v *projectPermit) { v.owner = id(8) },
		func(v *projectPermit) { v.directory.Daemon = "new" }, func(v *projectPermit) { v.directory.Path = "/other" },
		func(v *projectPermit) { v.directory.Resource = id(8) }, func(v *projectPermit) { v.directory.Runtime = id(8) }, func(v *projectPermit) { v.directory.Agent = id(8) }, func(v *projectPermit) { v.directory.Project = id(8) },
	} {
		other := p
		mutate(&other)
		if other.matches(cs, d, cs.CreatorID) {
			t.Fatal("stale or foreign authorization")
		}
	}
}
