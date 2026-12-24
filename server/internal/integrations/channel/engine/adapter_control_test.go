package engine

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestAdapterControlAuthAndDedup(t *testing.T) {
	for _, denied := range []bool{true, false} {
		h := newHarness(t)
		h.tasks.denyInvoke = denied
		msg := p2pMessage(t)
		msg.Text = "/stop"
		msg.CommandText = msg.Text
		calls := 0
		set := ResolverSet{Installation: h.inst, Identity: h.ident, Dedup: h.dedup, Session: h.binder, Audit: h.audit,
			Control: func(ctx context.Context, inst ResolvedInstallation, id ResolvedIdentity, got channel.InboundMessage) (string, bool) {
				calls++
				if inst.ID != h.inst.inst.ID || id.UserID != h.ident.id.UserID || got.CommandText != "/stop" {
					t.Fatal("incorrect identity or command")
				}
				return "handled", true
			}}
		res, _, err := h.router.dispatch(context.Background(), set, msg, false, false)
		if err != nil || h.dedup.markCalls != 1 || h.binder.ensureCalls != 0 || h.tasks.called {
			t.Fatalf("unexpected side effects: %+v %v", res, err)
		}
		if denied {
			if calls != 0 || res.Outcome != OutcomeInvokeDenied {
				t.Fatal("control ran before authorization")
			}
		} else if calls != 1 || res.Outcome != OutcomeControlReply || res.ControlReply != "handled" {
			t.Fatal("control not routed")
		}
	}
}
