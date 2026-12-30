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

func TestProjectDirectoryClaim(t *testing.T) {
	p := projectpermit.Permit{Workspace: uuid.NewString(), Creator: uuid.NewString(), Chat: uuid.NewString(), Project: uuid.NewString(), Resource: uuid.NewString(), Runtime: uuid.NewString(), Agent: uuid.NewString(), Daemon: uuid.NewString(), Mode: "in_place", Path: filepath.Join(t.TempDir(), "project")}
	if err := os.Mkdir(p.Path, 0700); err != nil {
		t.Fatal(err)
	}
	p.DeviceOwner = p.Creator
	fingerprint, err := p.DirectoryFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := json.Marshal(localDirectoryRef{DaemonID: p.Daemon, LocalPath: p.Path})
	task := Task{StartClaimSupported: true, ProjectPermitFingerprint: fingerprint, ChatSessionID: p.Chat, ProjectID: p.Project, InitiatorID: p.Creator, RuntimeID: p.Runtime, AgentID: p.Agent, WorkspaceID: p.Workspace, ProjectResources: []ProjectResourceData{{ResourceType: "local_directory", ResourceRef: ref, ID: p.Resource}}}
	check := func(task Task, device string, allowed bool) {
		t.Helper()
		a, e := localDirectoryAssignmentForTask(task, device)
		if (e == nil) != allowed || (a != nil) != allowed {
			t.Fatalf("allowed=%v, got %v", allowed, e)
		}
	}
	check(task, p.Daemon, true)
	if runtime.GOOS == "linux" {
		file := filepath.Join(filepath.Dir(p.Path), "note.txt")
		if e := os.WriteFile(file, []byte("before"), 0600); e != nil {
			t.Fatal(e)
		}
		req := agent.ProjectFileRequest{ThreadID: "thread", TurnID: "turn", CallID: "call"}
		req.Arguments.Reason = "test"
		req.Arguments.Path = file
		req.Arguments.Operation = "read"
		decisions := 0
		ask := func(r protocol.TaskInteraction) protocol.TaskDecision {
			decisions++
			if !r.FileOnce || !strings.Contains(r.Detail, file) {
				t.Fatal("incorrect approval")
			}
			if strings.Contains(r.Detail, `"read"`) {
				return protocol.TaskDecision{Decision: "execute_once", Token: strings.Repeat("t", 40)}
			}
			return protocol.TaskDecision{Decision: "deny"}
		}
		run := func() (string, error) { return projectFile(task, p.Daemon, req, func() bool { return true }, ask) }
		if got, err := run(); err != nil || got != "before" {
			t.Fatalf("read: %q %v", got, err)
		}
		req.Arguments.Operation = "append"
		req.Arguments.Text = "after"
		req.CallID = "second"
		if _, err := run(); err == nil || decisions != 2 {
			t.Fatal("append did not ask separately")
		}
		if b, e := os.ReadFile(file); e != nil || string(b) != "before" {
			t.Fatal("denied write changed file")
		}
		req.Arguments.Path = filepath.Join(filepath.Dir(file), ".hidden")
		if _, err := run(); err == nil || decisions != 2 {
			t.Fatal("hidden path requested")
		}
	}

	check(task, uuid.NewString(), false)
	changed := task
	changed.ChatSessionID = uuid.NewString()
	check(changed, p.Daemon, false)
	changed = task
	changed.InitiatorID = uuid.NewString()
	check(changed, p.Daemon, false)
	changed = task
	changed.StartClaimSupported = false
	check(changed, p.Daemon, false)
	changed = task
	changed.ProjectResources = append([]ProjectResourceData(nil), task.ProjectResources...)
	changed.ProjectResources[0].ResourceRef, _ = json.Marshal(localDirectoryRef{DaemonID: p.Daemon, LocalPath: t.TempDir()})
	check(changed, p.Daemon, false)
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", "")
	check(task, p.Daemon, false)
}
