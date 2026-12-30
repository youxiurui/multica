package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Supply sqlc's full-row reads without a database. Use the production
// signature verifier, directory resolution and start authorization.
type projectStartDB struct {
	db.DBTX
	beforeResources func()
	chat            db.ChatSession
	device          db.AgentRuntime
	resource        db.ProjectResource
}

func startRows(row any) *sliceRows {
	v := reflect.ValueOf(row)
	values := make([]any, v.NumField())
	for i := range values {
		values[i] = v.Field(i).Interface()
	}
	return &sliceRows{rows: [][]any{values}}
}
func (d projectStartDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	var r *sliceRows
	switch {
	case strings.Contains(sql, "GetChatSession"):
		r = startRows(d.chat)
	case strings.Contains(sql, "GetProjectInWorkspace"):
		r = startRows(db.Project{ID: d.chat.ProjectID})
	case strings.Contains(sql, "GetAgentInWorkspace"):
		r = startRows(db.Agent{ID: d.chat.AgentID, OwnerID: d.chat.CreatorID, RuntimeID: d.chat.RuntimeID})
	case strings.Contains(sql, "GetAgentRuntimeForWorkspace"):
		r = startRows(d.device)
	default:
		panic(sql)
	}
	r.Next()
	return r
}
func (d projectStartDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	if d.beforeResources != nil {
		d.beforeResources()
	}
	return startRows(d.resource), nil
}

func TestProjectStartRecheck(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", dir)
	cs := db.ChatSession{ID: dbid.NewV7(), WorkspaceID: dbid.NewV7(), CreatorID: dbid.NewV7(), ProjectID: dbid.NewV7(), RuntimeID: dbid.NewV7(), AgentID: dbid.NewV7(), Status: "active"}
	b := ChatDirectory{DeviceOwner: cs.CreatorID, Agent: cs.AgentID, Project: cs.ProjectID, Runtime: cs.RuntimeID, Resource: dbid.NewV7(), Daemon: "fixture", Path: "/fixture", Mode: "in_place"}
	cs.ProjectBinding, _ = json.Marshal(b)
	d := projectStartDB{chat: cs, device: db.AgentRuntime{ID: b.Runtime, OwnerID: b.DeviceOwner, Status: "online", RuntimeMode: "local", DaemonID: pgtype.Text{Valid: true, String: b.Daemon}, LastSeenAt: pgtype.Timestamptz{Valid: true, Time: time.Now()}}, resource: db.ProjectResource{ID: b.Resource, ResourceType: "local_directory", ResourceRef: cs.ProjectBinding}}
	task := db.AgentTaskQueue{ChatSessionID: cs.ID, RuntimeID: b.Runtime, AgentID: b.Agent, InitiatorUserID: cs.CreatorID}
	s := new(TaskService)
	path := filepath.Join(dir, cs.ID.String()+".jwt")
	sign := func(ttl time.Duration) {
		var p projectpermit.Permit
		if err := json.Unmarshal(cs.ProjectBinding, &p); err != nil {
			t.Fatal(err)
		}
		p.Workspace = cs.WorkspaceID.String()
		p.Creator = cs.CreatorID.String()
		p.Chat = cs.ID.String()
		p.RegisteredClaims = jwt.RegisteredClaims{Issuer: "multica-admin", Audience: jwt.ClaimStrings{"multica-project-execution"}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl))}
		raw, e := jwt.NewWithClaims(jwt.SigningMethodEdDSA, p).SignedString(key)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	sign(time.Hour)
	claimed, err := s.ChatExecutionFingerprint(t.Context(), db.New(d), cs, cs.CreatorID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if e := s.VerifyProjectExecution(t.Context(), db.New(d), task, claimed); (e == nil) != want {
					t.Errorf("want allowed %v, got %v", want, e)
				}
			})
		}
		wg.Wait()
	}
	check(true)
	d.device.Status = "offline"
	check(false)
	d.device.Status = "online"
	d.resource.ID = dbid.NewV7()
	check(false)
	d.resource.ID = b.Resource
	var once sync.Once
	d.beforeResources = func() {
		once.Do(func() {
			if e := os.Remove(path); e != nil {
				t.Error(e)
			}
		})
	}
	check(false)
	d.beforeResources = nil
	check(false)
	sign(-time.Hour)
	check(false)
	sign(2 * time.Hour)
	check(false)
}
