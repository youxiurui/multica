package daemon

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/projectpermit"
)

func TestProjectPermitBinding(t *testing.T) {
	pub, priv, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", dir)
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	p := projectpermit.Permit{Workspace: uuid.NewString(), Creator: uuid.NewString(), Chat: uuid.NewString(), Project: uuid.NewString(), Resource: uuid.NewString(), Runtime: uuid.NewString(), Agent: uuid.NewString(), Daemon: uuid.NewString(), Mode: "in_place", Path: t.TempDir()}
	p.DeviceOwner = p.Creator
	p.RegisteredClaims = jwt.RegisteredClaims{Issuer: "multica-admin", Audience: jwt.ClaimStrings{"multica-project-execution"}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))}
	read, write := filepath.Join(dir, "read"), filepath.Join(dir, "write")
	for _, f := range []string{read, write} {
		if e := os.WriteFile(f, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	p.ReadFiles = []string{read}
	p.AppendFiles = []string{write}
	batch := p
	batch.Chat = ""
	batch.Chats = []string{p.Chat, uuid.NewString()}
	raw, e := jwt.NewWithClaims(jwt.SigningMethodEdDSA, batch).SignedString(priv)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, p.Chat+".jwt")
	if e = os.WriteFile(path, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	other := uuid.NewString()
	if e = os.WriteFile(filepath.Join(dir, other+".jwt"), []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	if _, err := projectpermit.Load(other); err == nil {
		t.Fatal("unlisted chat")
	}
	ref, _ := json.Marshal(localDirectoryRef{DaemonID: p.Daemon, LocalPath: p.Path})
	task := Task{ChatSessionID: p.Chat, ProjectID: p.Project, InitiatorID: p.Creator, RuntimeID: p.Runtime, AgentID: p.Agent, WorkspaceID: p.Workspace, ProjectResources: []ProjectResourceData{{ResourceType: "local_directory", ResourceRef: ref, ID: p.Resource}}}
	if err := verifyProjectPermit(task, p.Daemon); err != nil {
		t.Fatal(err)
	}
	lead, grant := task, p
	lead.IsProjectMainChat = true
	if matchProjectPermit(lead, p.Daemon, &grant) == nil {
		t.Fatal("ordinary permit accepted for lead")
	}
	grant.LeadBinding = uuid.NewString()
	lead.ProjectLeadBinding = grant.LeadBinding
	if err := matchProjectPermit(lead, p.Daemon, &grant); err != nil {
		t.Fatal(err)
	}
	lead.ProjectLeadBinding = uuid.NewString()
	if matchProjectPermit(lead, p.Daemon, &grant) == nil || matchProjectPermit(task, p.Daemon, &grant) == nil {
		t.Fatal("lead permit accepted outside binding")
	}
	if _, err := localDirectoryAssignmentForTask(task, p.Daemon); err == nil {
		t.Fatal("permit alone enabled execution")
	}
	if verifyProjectPermit(task, "other") == nil {
		t.Fatal("other device")
	}
	task.ProjectResources[0].ID = uuid.NewString()
	if verifyProjectPermit(task, p.Daemon) == nil {
		t.Fatal("other resource")
	}
	task.ProjectResources[0].ID = p.Resource
	if runtime.GOOS == "linux" {
		task.ProjectResources[0].ID = p.Resource
		req := agent.ProjectFileRequest{ThreadID: "thread", TurnID: "turn", CallID: "call"}
		req.Arguments.Reason = "fixture"
		active := true
		ask := func(r protocol.TaskInteraction) protocol.TaskDecision {
			if !r.FileOnce || r.ThreadID != "thread" || r.TurnID != "turn" {
				t.Fatal("binding")
			}
			return protocol.TaskDecision{Decision: "execute_once", Token: strings.Repeat("a", 40)}
		}
		run := func(file, text string) (string, error) {
			req.Arguments.Path = file
			req.Arguments.Text = text
			req.Arguments.Operation = "read"
			if text != "" {
				req.Arguments.Operation = "append"
			}
			return projectFile(task, p.Daemon, req, func() bool { return active }, ask)
		}
		if got, e := run(read, ""); e != nil || got != "fixture" {
			t.Fatal(got, e)
		}
		if _, e := run(read, "!"); e == nil {
			t.Fatal("read expanded")
		}
		if _, e := run(write, ""); e == nil {
			t.Fatal("append expanded")
		}
		if _, e := run(other, ""); e == nil {
			t.Fatal("other file")
		}
		if got, e := run(write, "!"); e != nil || got != "Appended" {
			t.Fatal(got, e)
		}
		active = false
		if _, e := run(write, "!"); e == nil {
			t.Fatal("expired turn")
		}
		if data, e := os.ReadFile(write); e != nil || string(data) != "fixture!" {
			t.Fatal("write")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if verifyProjectPermit(task, p.Daemon) == nil {
		t.Fatal("revoked")
	}
}
