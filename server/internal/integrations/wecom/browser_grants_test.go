package wecom

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func browserScope() controlScope {
	return controlScope{
		installation: dbid.NewV7(), workspace: dbid.NewV7(), user: dbid.NewV7(), agent: dbid.NewV7(),
		binding: dbid.NewV7(), session: dbid.NewV7(), task: dbid.NewV7(), runtime: dbid.NewV7(),
		chat: "private", sender: "owner", revision: 1, contextRevision: 1, attempt: 1, createdAt: time.Now().Add(-time.Minute),
	}
}

func browserRequest(server, tool, args string) protocol.TaskInteraction {
	b := protocol.BrowserCall{Server: server, Tool: tool, Params: json.RawMessage(args)}
	return protocol.TaskInteraction{Kind: "browser", Detail: b.Detail(), BrowserAutomation: &b}
}

func TestBrowserGrantRun(t *testing.T) {
	for _, locale := range []Locale{LocaleZhHans, LocaleEn} {
		p := copyFor(locale).Control
		c := NewControls(nil, nil, nil)
		s := browserScope()
		list := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
		code, r, body, err := c.register(s, list, p)
		if err != nil || !strings.Contains(body, "/approve "+code+" auto") || !strings.Contains(body, "/approve "+code+" task") || !strings.Contains(body, "/approve "+code+" 30m") || !strings.Contains(body, "/revoke") || strings.Contains(body, r.token) {
			t.Fatal("missing scoped commands or token exposed", body, err)
		}
		fields := []string{"/approve", code, "task"}
		if c.decide(s, "/approve", fields, p) != p.ApprovedRun || c.decide(s, "/approve", fields, p) != p.Expired {
			t.Fatal("approval must consume the code once")
		}
		if got, err := c.poll(s, r.token); err != nil || got.Decision != "approve" {
			t.Fatal(got, err)
		}
		for _, in := range []protocol.TaskInteraction{list, browserRequest("demo", "browser_tabs", `{"action":"select","index":0}`), browserRequest("demo", "browser_snapshot", `{}`)} {
			id, next, text, err := c.register(s, in, p)
			if err != nil || next.decision.Decision != "approve" || id != "" || text != "" || next.token != "" || len(c.pending) != 0 {
				t.Fatal("expected immediate approval without a prompt or poll", err)
			}
		}
		other := s
		other.task = dbid.NewV7()
		other.createdAt = time.Now()
		if id, _, _, _ := c.register(other, list, p); id == "" {
			t.Fatal("run grant transferred to a new run")
		}
		if id, _, _, _ := c.register(s, browserRequest("other", "browser_snapshot", `{}`), p); id == "" {
			t.Fatal("server mismatch")
		}
	}
}

func TestBrowserGrantOneShot(t *testing.T) {
	p := copyFor(LocaleEn).Control
	s := browserScope()
	c := NewControls(nil, nil, nil)
	list := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
	code, r, _, _ := c.register(s, list, p)
	if c.decide(s, "/approve", []string{"/approve", code}, p) != p.Approved {
		t.Fatal("single approval failed")
	}
	if got, err := c.poll(s, r.token); err != nil || got.Decision != "approve" {
		t.Fatal(got, err)
	}
	code, _, _, _ = c.register(s, list, p)
	if code == "" || c.decide(s, "/approve", []string{"/approve", code, "task"}, p) != p.ApprovedRun {
		t.Fatal("single decision leaked")
	}
	for _, kind := range []string{"browser", "command", "files", "permissions", "question"} {
		// A legacy daemon may send identical-looking text without metadata.
		in := protocol.TaskInteraction{Kind: kind, Detail: list.Detail}
		code, _, body, err := c.register(s, in, p)
		if err != nil || code == "" || strings.Contains(body, "/approve "+code+" task") || strings.Contains(body, "30m") {
			t.Fatal(kind, err)
		}
		for _, mode := range []string{"30m", "task", "auto"} {
			if c.decide(s, "/approve", []string{"/approve", code, mode}, p) != p.Usage {
				t.Fatal("scope widened", kind)
			}
		}
		if c.decide(s, "/deny", []string{"/deny", code}, p) != p.Denied {
			t.Fatal("deny failed")
		}
	}
	badKind, badText := list, list
	badKind.Kind = "command"
	badText.Detail = "something else"
	for _, in := range []protocol.TaskInteraction{
		badKind, badText,
		browserRequest("demo", "browser_click", `{"target":"e2","script":"untrusted"}`),
		browserRequest("demo", "browser_tabs", `{"action":"close"}`),
		browserRequest("demo", "browser_snapshot", `{"filename":"save.txt"}`),
	} {
		if _, _, _, err := c.register(s, in, p); err == nil {
			t.Fatal("accepted mismatched browser metadata", in.Detail)
		}
	}
}

func TestBrowserGrantScopeAndExpiry(t *testing.T) {
	for _, mode := range []string{"30m", "task", "auto"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := browserScope()
				access := browserAccess{server: "demo", read: true, automation: true}
				p := copyFor(LocaleEn).Control
				in := browserRequest("demo", "browser_snapshot", `{}`)
				c := NewControls(nil, nil, nil)
				code, r, _, _ := c.register(s, in, p)
				c.decide(s, "/approve", []string{"/approve", code, mode}, p)
				if got, err := c.poll(s, r.token); err != nil || got.Decision != "approve" {
					t.Fatal(got, err)
				}
				ttl := 24 * time.Hour
				if mode == "30m" {
					ttl = 30 * time.Minute
				}
				time.Sleep(ttl - time.Second)
				if !c.grantedLocked(s, access) {
					t.Fatal("expired early")
				}
				next := s
				next.task = dbid.NewV7()
				if c.grantedLocked(next, access) {
					t.Fatal("pre-existing queued run acquired grant")
				}
				next.createdAt = time.Now()
				if c.grantedLocked(next, access) != (mode == "30m") {
					t.Fatal("unexpected scope on new run")
				}
				for _, change := range []func(*controlScope){
					func(s *controlScope) { s.sender = "different" }, func(s *controlScope) { s.chat = "another" },
					func(s *controlScope) { s.installation = dbid.NewV7() }, func(s *controlScope) { s.workspace = dbid.NewV7() },
					func(s *controlScope) { s.agent = dbid.NewV7() }, func(s *controlScope) { s.runtime = dbid.NewV7() },
					func(s *controlScope) { s.user = dbid.NewV7() }, func(s *controlScope) { s.binding = dbid.NewV7() },
					func(s *controlScope) { s.session = dbid.NewV7() }, func(s *controlScope) { s.attempt++ },
					func(s *controlScope) { s.revision++ }, func(s *controlScope) { s.contextRevision++ },
				} {
					other := s
					change(&other)
					if c.grantedLocked(other, access) {
						t.Fatal("grant crossed identity, context or retry")
					}
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if c.grantedLocked(s, access) || c.grantedLocked(next, access) || len(c.grants) != 0 {
					t.Fatal("grant survived expiry")
				}
			})
		})
	}
}

func TestBrowserGrantConcurrentAndRevoke(t *testing.T) {
	c := NewControls(nil, nil, &OutboundReplier{})
	s := browserScope()
	p := copyFor(deploymentLocale()).Control
	in := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
	code, r, _, _ := c.register(s, in, p)
	_, also, _, _ := c.register(s, in, p)
	refuse, denied, _, _ := c.register(s, in, p)
	c.decide(s, "/deny", []string{"/deny", refuse}, p)
	var wg sync.WaitGroup
	var wins atomic.Int32
	for range 8 {
		wg.Go(func() {
			if c.decide(s, "/approve", []string{"/approve", code, "30m"}, p) == p.ApprovedTimed {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("expected one approval", wins.Load())
	}
	if got, err := c.poll(s, also.token); err != nil || got.Decision != "approve" {
		t.Fatal("concurrent read was not covered")
	}
	if got, err := c.poll(s, denied.token); err != nil || got.Decision != "deny" {
		t.Fatal("prior denial lost")
	}

	// No task store is available here. The installer can still revoke.
	inst := engine.ResolvedInstallation{ID: s.installation, WorkspaceID: s.workspace, InstallerUserID: s.user}
	identity := engine.ResolvedIdentity{UserID: s.user}
	msg := channel.InboundMessage{CommandText: "/revoke", MessageID: "1", Raw: []byte(`{"msg_type":"text"}`)}
	msg.Source.ChatType = channel.ChatTypeP2P
	msg.Source.ChatID = s.chat
	msg.Source.SenderID = "other"
	c.Handle(t.Context(), inst, identity, msg)
	msg.Source.SenderID = s.sender
	msg.Source.ChatType = channel.ChatTypeGroup
	if reply, ok := c.Handle(t.Context(), inst, identity, msg); !ok || reply != p.Private {
		t.Fatal("group command")
	}
	msg.Source.ChatType = channel.ChatTypeP2P
	if reply, ok := c.Handle(t.Context(), inst, engine.ResolvedIdentity{UserID: dbid.NewV7()}, msg); !ok || reply != p.Private {
		t.Fatal("wrong owner")
	}
	if !c.grantedLocked(s, browserAccess{server: "demo", read: true, automation: true}) {
		t.Fatal("cross-DM revocation")
	}
	if reply, ok := c.Handle(t.Context(), inst, identity, msg); !ok || reply != p.Revoked {
		t.Fatal("idle revoke failed")
	}
	if _, err := c.poll(s, r.token); err == nil {
		t.Fatal("unclaimed approval survived revocation")
	}
	if id, _, _, _ := c.register(s, in, p); id == "" {
		t.Fatal("approval survived revocation")
	}
}

func TestBrowserGrantCommands(t *testing.T) {
	for _, cmd := range []string{"/approve code 1h", "/approve code 30m extra", "/deny code task", "/revoke code", "/stop now", "/approve"} {
		fields := strings.Fields(cmd)
		if validControlArgs(fields[0], fields) {
			t.Error(cmd)
		}
	}
	s := browserScope()
	s.attempt++
	p := copyFor(LocaleEn).Control
	c := NewControls(nil, nil, nil)
	code, r, body, err := c.register(s, browserRequest("demo", "browser_snapshot", `{}`), p)
	if err != nil || strings.Contains(body, "30m") || c.decide(s, "/approve", []string{"/approve", code, "30m"}, p) != p.Usage {
		t.Fatal("retry offered a timed grant")
	}
	if c.decide(s, "/approve", []string{"/approve", code, "task"}, p) != p.ApprovedRun {
		t.Fatal("retry cannot get own grant")
	}
	c.revoke(s)
	if _, err := c.poll(s, r.token); err == nil || len(c.grants) != 0 {
		t.Fatal("stop failed to clear pending decisions")
	}
}

// Model a session that follows four links between tab operations. Only
// explicit automation may cover the navigations and clicks.
func TestBrowserGrantMixedSession(t *testing.T) {
	list := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
	selectTab := browserRequest("demo", "browser_tabs", `{"action":"select","index":1}`)
	open := browserRequest("demo", "browser_tabs", `{"action":"new","url":"https://example.org"}`)
	click := browserRequest("demo", "browser_click", `{"target":"e5","element":"View results"}`)
	frameClick := browserRequest("demo", "browser_click", `{"target":"f3e318","element":"Open folder"}`)
	for _, tc := range []struct {
		mode string
		want int
	}{{"", 9}, {"task", 6}, {"30m", 6}, {"auto", 1}} {
		c := NewControls(nil, nil, nil)
		p := copyFor(LocaleZhHans).Control
		s := browserScope()
		prompts := 0
		for i, in := range []protocol.TaskInteraction{list, selectTab, open, click, frameClick, frameClick, click, selectTab, list} {
			code, r, _, err := c.register(s, in, p)
			if err != nil {
				t.Fatal(err)
			}
			if code == "" {
				if (tc.mode != "auto" && !in.BrowserAutomation.Reusable()) || r.decision.Decision != "approve" {
					t.Fatal("unexpected automatic decision", i)
				}
				continue
			}
			prompts++
			fields := []string{"/approve", code}
			if i == 0 && tc.mode != "" {
				fields = append(fields, tc.mode)
			}
			c.decide(s, "/approve", fields, p)
			if got, err := c.poll(s, r.token); err != nil || got.Decision != "approve" {
				t.Fatal(got, err)
			}
		}
		if prompts != tc.want {
			t.Errorf("mode %q got %d prompts, want %d", tc.mode, prompts, tc.want)
		}
	}
}

func TestBrowserGrantAutomationBoundaries(t *testing.T) {
	p := copyFor(LocaleEn).Control
	s := browserScope()
	c := NewControls(nil, nil, nil)
	click := browserRequest("demo", "browser_click", `{"target":"f3e101","element":"Open results"}`)
	list := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
	code, r, body, err := c.register(s, click, p)
	if err != nil || !strings.Contains(body, "/approve "+code+" auto") || !strings.Contains(body, "submit forms") || strings.Contains(body, "/approve "+code+" task") || strings.Contains(body, "/approve "+code+" 30m") {
		t.Fatal("click must only offer explicit automation or one-shot approval", body, err)
	}
	for _, mode := range []string{"task", "30m"} {
		if c.decide(s, "/approve", []string{"/approve", code, mode}, p) != p.Usage {
			t.Fatal("read grant accepted a click")
		}
	}
	if c.decide(s, "/approve", []string{"/approve", code, "auto"}, p) != p.ApprovedAuto {
		t.Fatal("automation not granted")
	}
	if decision, err := c.poll(s, r.token); err != nil || decision.Decision != "approve" {
		t.Fatal(decision, err)
	}
	if _, next, _, err := c.register(s, list, p); err != nil || next.decision.Decision != "approve" {
		t.Fatal("missing read authorization")
	}
	for _, in := range []protocol.TaskInteraction{
		{Kind: "command", Detail: "git status"},
		{Kind: "browser", Detail: "browser_console_messages"},
		{Kind: "browser", Detail: click.Detail},
		browserRequest("other", "browser_click", `{"target":"e3"}`),
	} {
		if id, _, _, err := c.register(s, in, p); err != nil || id == "" {
			t.Fatal("unexpected authorization", err)
		}
	}
	c.revoke(controlScope{installation: s.installation, workspace: s.workspace, user: s.user, chat: s.chat, sender: s.sender})
	if id, _, _, err := c.register(s, click, p); err != nil || id == "" {
		t.Fatal("revoked click still authorized")
	}
}

func TestBrowserGrantOldDaemonAndConcurrentClick(t *testing.T) {
	s := browserScope()
	p := copyFor(LocaleZhHans).Control
	c := NewControls(nil, nil, nil)
	list := browserRequest("demo", "browser_tabs", `{"action":"list"}`)
	list.Browser = list.BrowserAutomation
	if _, _, _, err := c.register(s, list, p); err == nil {
		t.Fatal("ambiguous payload")
	}
	list.BrowserAutomation = nil
	code, _, body, err := c.register(s, list, p)
	if err != nil || strings.Contains(body, "/approve "+code+" auto") || c.decide(s, "/approve", []string{"/approve", code, "auto"}, p) != p.Usage {
		t.Fatal("legacy client offered automation")
	}
	click := browserRequest("demo", "browser_click", `{"target":"e33"}`)
	id, r, _, err := c.register(s, click, p)
	if err != nil {
		t.Fatal(err)
	}
	if c.decide(s, "/approve", []string{"/approve", code, "task"}, p) != p.ApprovedRun {
		t.Fatal("legacy client lost task mode")
	}
	if wait, err := c.poll(s, r.token); err != nil || wait.Decision != "" || wait.Token != r.token {
		t.Fatal("read approval covered a concurrent click")
	}
	if c.decide(s, "/approve", []string{"/approve", id, "auto"}, p) != p.ApprovedAuto {
		t.Fatal("upgrade to automation failed")
	}
}
