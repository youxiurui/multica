package wecom

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSharedFileApproval(t *testing.T) {
	c := NewControls(nil, nil, nil)
	s := browserScope()
	s.project = dbid.NewV7()
	cs := db.ChatSession{ID: s.session, WorkspaceID: s.workspace, CreatorID: s.user, AgentID: s.agent, ProjectID: s.project, RuntimeID: s.runtime, Status: "active"}
	p := copyFor(deploymentLocale()).Control
	register := func() (string, *pendingControl) {
		code, r, _, err := c.register(s, protocol.TaskInteraction{Kind: "permissions", Detail: `{"fileSystem":{"read":["/fixture"]}}`}, p)
		if err != nil {
			t.Fatal(err)
		}
		return code, r
	}
	code, r := register()
	if len(c.fileSnapshot(cs)) != 1 {
		t.Fatal("missing request")
	}
	for _, field := range []string{"workspace", "user", "runtime", "session", "project", "agent", "status"} {
		other := cs
		switch field {
		case "workspace":
			other.WorkspaceID = dbid.NewV7()
		case "user":
			other.CreatorID = dbid.NewV7()
		case "runtime":
			other.RuntimeID = dbid.NewV7()
		case "session":
			other.ID = dbid.NewV7()
		case "project":
			other.ProjectID = dbid.NewV7()
		case "agent":
			other.AgentID = dbid.NewV7()
		case "status":
			other.Status = "archived"
		}
		if len(c.fileSnapshot(other)) != 0 {
			t.Fatal(field)
		}
	}
	if c.fileDecision(s, code, "session") == nil {
		t.Fatal("scope expanded")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, action := range []string{"approve", "deny"} {
		wg.Go(func() {
			if c.fileDecision(s, code, action) == nil {
				wins.Add(1)
			}
		})
	}
	wg.Go(func() {
		if c.decide(s, "/approve", []string{"/approve", code}, p) == p.Approved {
			wins.Add(1)
		}
	})
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal(wins.Load())
	}
	if _, err := c.poll(s, r.token); err != nil {
		t.Fatal(err)
	}
	if c.fileDecision(s, code, "revoke") == nil {
		t.Fatal("recalled after collection")
	}
	code, r = register()
	if c.decide(s, "/approve", []string{"/approve", code}, p) != p.Approved {
		t.Fatal("approval")
	}
	if item, ok := c.fileView(s, code); !ok || !item.Approved || item.Scope != "turn" {
		t.Fatal(item)
	}
	if err := c.fileDecision(s, code, "revoke"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.poll(s, r.token); err != nil || got.Decision != "deny" {
		t.Fatal(got, err)
	}
	code, r = register()
	c.mu.Lock()
	r.expires = time.Now().Add(-time.Minute)
	c.mu.Unlock()
	if len(c.fileSnapshot(cs)) > 0 || c.fileDecision(s, code, "approve") == nil {
		t.Fatal("expired request")
	}
}

func TestSharedFileApprovalRejectsMixedScopes(t *testing.T) {
	for _, detail := range []string{`{"fileSystem":{"write":["/one"],"read":["/two"]}}`, `{"fileSystem":{"read":["/one"]},"network":{"enabled":true}}`, `{"fileSystem":{"read":[]}}`} {
		if fileBatch(detail) {
			t.Fatal(detail)
		}
	}
	if !fileBatch("{\"fileSystem\":{\"write\":[\"/one\"]}}\nreason=\"fixture\"") {
		t.Fatal("write-only request missing")
	}
}

func TestSingleFileClaim(t *testing.T) {
	c := NewControls(nil, nil, nil)
	s := browserScope()
	p := copyFor(deploymentLocale()).Control
	for _, revoke := range []bool{true, false} {
		req := protocol.TaskInteraction{Kind: "permissions", ThreadID: "thread", TurnID: "turn", FileOnce: true, Detail: `{"fileSystem":{"read":["/fixture"]}}`}
		code, r, _, err := c.register(s, req, p)
		if err != nil || c.fileDecision(s, code, "approve") != nil {
			t.Fatal(err)
		}
		poll := protocol.TaskInteraction{Token: r.token, FileOnce: true, ThreadID: req.ThreadID, TurnID: "other"}
		if _, err = c.pollScoped(s, poll); err == nil {
			t.Fatal("wrong turn")
		}
		poll.TurnID = req.TurnID
		if revoke && c.fileDecision(s, code, "revoke") != nil {
			t.Fatal("revoke")
		}
		var wg sync.WaitGroup
		var wins atomic.Int32
		for range 8 {
			wg.Go(func() {
				if d, e := c.pollScoped(s, poll); e == nil && d.Decision == "execute_once" {
					wins.Add(1)
				}
			})
		}
		wg.Wait()
		if revoke && wins.Load() != 0 || !revoke && wins.Load() != 1 {
			t.Fatal(wins.Load())
		}
	}
}

func TestFileReuse(t *testing.T) {
	for _, mode := range []string{"task", "session"} {
		t.Run(mode, func(t *testing.T) {
			c := NewControls(nil, nil, nil)
			s := browserScope()
			s.project = dbid.NewV7()
			s.projectBinding = "lead-a"
			p := copyFor(deploymentLocale()).Control
			req := protocol.TaskInteraction{Kind: "permissions", FileOnce: true, FileCall: "first", FileIdentity: "inode", ThreadID: "thread", TurnID: "turn", Detail: `{"fileSystem":{"read":["/file"]}}`}
			code, r, _, err := c.register(s, req, p)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := c.register(s, req, p); err == nil {
				t.Fatal("duplicate pending request")
			}
			if mode == "task" {
				if err = c.fileDecision(s, code, mode); err != nil {
					t.Fatal(err)
				}
			} else if c.decide(s, "/approve", []string{"/approve", code, mode}, p) == p.Expired {
				t.Fatal("approval")
			}
			poll := protocol.TaskInteraction{Token: r.token, FileOnce: true, ThreadID: "thread", TurnID: "turn"}
			if d, e := c.pollScoped(s, poll); e != nil || d.Decision != "execute_once" {
				t.Fatal(e)
			}
			if _, e := c.pollScoped(s, poll); e == nil {
				t.Fatal("duplicate collection")
			}
			req.FileCall = "next"
			var count atomic.Int32
			var wg sync.WaitGroup
			for range 16 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, a, _, e := c.register(s, req, p)
					if e == nil && a.decision.Decision == "execute_once" {
						count.Add(1)
					}
				}()
			}
			wg.Wait()
			if count.Load() != 1 {
				t.Fatal(count.Load())
			}
			req.FileCall = "later"
			check := func(scope controlScope, in protocol.TaskInteraction, want bool) {
				t.Helper()
				c.mu.Lock()
				d, _ := c.reuseFileLocked(scope, in, "token")
				c.mu.Unlock()
				if (d.Decision == "execute_once") != want {
					t.Fatalf("unexpected reuse %v", d.Decision)
				}
			}
			other := s
			other.session = dbid.NewV7()
			check(other, req, false)
			other = s
			other.projectBinding = "lead-b"
			check(other, req, false)
			other = s
			other.user = dbid.NewV7()
			check(other, req, false)
			other = s
			other.runtime = dbid.NewV7()
			check(other, req, false)
			other = s
			other.attempt++
			check(other, req, false)
			changed := req
			changed.FileIdentity = "replacement"
			check(s, changed, false)
			changed = req
			changed.Detail = `{"fileSystem":{"write":["/file"]}}`
			check(s, changed, false)
			other = s
			other.task = dbid.NewV7()
			other.retry = true
			check(other, req, false)
			other.retry = false
			req.TurnID = "next"
			check(other, req, mode == "session")
			req.FileCall = "expiry"
			c.mu.Lock()
			expiry := r.expires
			r.expires = time.Now().Add(-time.Minute)
			c.mu.Unlock()
			check(s, req, false)
			c.mu.Lock()
			r.expires = expiry
			c.mu.Unlock()
			// No task store or runtime is available during this withdrawal.
			cs := db.ChatSession{ID: s.session, CreatorID: s.user, AgentID: s.agent, RuntimeID: s.runtime, WorkspaceID: s.workspace, ProjectID: s.project, Status: "active", ProjectBinding: []byte(s.projectBinding)}
			if _, e := c.FileApprovals(t.Context(), cs, code, "revoke"); e != nil {
				t.Fatal(e)
			}
			check(s, req, false)
		})
	}
}
