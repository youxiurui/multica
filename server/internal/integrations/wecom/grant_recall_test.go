package wecom

import (
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGrantRecall(t *testing.T) {
	c := NewControls(nil, nil, nil)
	s := browserScope()
	p := copyFor(deploymentLocale()).Control
	claim := func(scope controlScope) (string, protocol.TaskInteraction) {
		req := protocol.TaskInteraction{Kind: "permissions", Detail: `{"fileSystem":{"read":["/fixture"]}}`, ThreadID: "thread", TurnID: "turn"}
		code, r, _, err := c.register(scope, req, p)
		if err != nil || c.fileDecision(scope, code, "approve") != nil {
			t.Fatal(err)
		}
		d, err := c.poll(scope, r.token)
		if err != nil || d.Token != r.token || d.Decision != "approve" {
			t.Fatal(d, err)
		}
		if _, err = c.poll(scope, r.token); err == nil {
			t.Fatal("double claim")
		}
		return code, protocol.TaskInteraction{Token: d.Token, Kind: "watch", ThreadID: req.ThreadID, TurnID: req.TurnID}
	}
	code, req := claim(s)
	for _, change := range []func(*controlScope, *protocol.TaskInteraction){
		func(x *controlScope, _ *protocol.TaskInteraction) { x.runtime = dbid.NewV7() },
		func(x *controlScope, _ *protocol.TaskInteraction) { x.user = dbid.NewV7() },
		func(x *controlScope, _ *protocol.TaskInteraction) { x.task = dbid.NewV7() },
		func(x *controlScope, _ *protocol.TaskInteraction) { x.attempt++ },
		func(_ *controlScope, x *protocol.TaskInteraction) { x.ThreadID += "x" },
		func(_ *controlScope, x *protocol.TaskInteraction) { x.TurnID += "x" },
		func(_ *controlScope, x *protocol.TaskInteraction) { x.Token = x.Token[:39] + "!" },
		func(_ *controlScope, x *protocol.TaskInteraction) { x.Kind = "stopped" },
	} {
		x, y := s, req
		change(&x, &y)
		if _, err := c.watchGrant(x, y); err == nil {
			t.Fatal("accepted invalid monitor")
		}
	}
	revoke := func() string { return c.decide(s, "/revoke", []string{"/revoke", code}, p) }
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if revoke() != p.Revoking {
				t.Error("premature confirmation")
			}
		})
		wg.Go(func() {
			if err := c.fileDecision(s, code, "revoke"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	c.mu.Lock()
	c.pending[code].lastSeen = time.Now().Add(-time.Minute)
	c.mu.Unlock()
	if item, _ := c.fileView(s, code); item.State != "offline" || revoke() != p.OfflineGrant {
		t.Fatal(item)
	}
	next := s
	next.task = dbid.NewV7()
	_, other := claim(next)
	for range 2 {
		if d, e := c.watchGrant(s, req); e != nil || d.Decision != "stop" || revoke() != p.Revoking {
			t.Fatal(d, e)
		}
	}
	req.Kind = "stopped"
	for range 2 {
		if d, e := c.watchGrant(s, req); e != nil || d.Decision != "stopped" || revoke() != p.StoppedGrant {
			t.Fatal(d, e)
		}
	}
	if d, e := c.watchGrant(next, other); e != nil || d.Decision != "active" {
		t.Fatal(d, e)
	}
	other.Kind = "ended"
	if d, e := c.watchGrant(next, other); e != nil || d.Decision != "ended" {
		t.Fatal(d, e)
	}
}
