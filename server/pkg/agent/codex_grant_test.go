package agent

import (
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCodexGrantMonitor(t *testing.T) {
	for _, tc := range []struct {
		response  string
		confirmed bool
		want      string
	}{
		{"stop", true, "stopped"}, {"stop", false, ""}, {"active", true, "ended"}, {"", true, "ended"},
	} {
		synctest.Test(t, func(t *testing.T) {
			cancelled, acks := false, 0
			g := codexGrants{done: make(chan struct{}), current: func(thread, turn string) bool { return thread == "t" && turn == "u" }, cancel: func() { cancelled = true }, exchange: func(r protocol.TaskInteraction) protocol.TaskDecision {
				if r.Kind == "watch" {
					return protocol.TaskDecision{Decision: tc.response}
				}
				if r.Kind != tc.want {
					t.Errorf("unexpected ack %s", r.Kind)
				}
				acks++
				if acks == 1 {
					return protocol.TaskDecision{}
				}
				return protocol.TaskDecision{Decision: r.Kind}
			}}
			req := protocol.TaskInteraction{Token: strings.Repeat("a", 40), ThreadID: "t", TurnID: "old"}
			if g.track(req) {
				t.Fatal("wrong turn")
			}
			req.TurnID = "u"
			if !g.track(req) {
				t.Fatal("grant rejected")
			}
			time.Sleep(3 * time.Second)
			synctest.Wait()
			if cancelled != (tc.response != "active") || acks != 0 {
				t.Fatal(cancelled, acks)
			}
			g.finish(tc.confirmed)
			if g.track(req) || tc.confirmed && acks != 2 || !tc.confirmed && acks != 0 {
				t.Fatal(acks)
			}
		})
	}
}

func TestCodexGrantInterruptProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process group")
	}
	path := writeFakeCodexAppServer(t, `
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thread"}}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thread","turn":{"id":"turn"}}}'
echo '{"jsonrpc":"2.0","id":99,"method":"item/permissions/requestApproval","params":{"threadId":"thread","turnId":"turn","itemId":"item","permissions":{"fileSystem":{"read":["/fixture"]}}}}'
read line
case "$line" in *fixture*) ;; *) exit 1;; esac
read line
case "$line" in *turn/interrupt*) ;; *) exit 1;; esac
echo '{"jsonrpc":"2.0","id":4,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"interrupted"}}}'
`)
	ack := make(chan string, 2)
	token := strings.Repeat("a", 40)
	backend, err := New("codex", Config{ExecutablePath: path, Logger: slog.Default(), CodexInteraction: func(r protocol.TaskInteraction) protocol.TaskDecision {
		if r.ThreadID != "thread" || r.TurnID != "turn" {
			t.Error("wrong scope")
		}
		if r.Kind == "permissions" {
			return protocol.TaskDecision{Decision: "approve", Token: token}
		}
		if r.Token != token {
			t.Error("wrong token")
		}
		if r.Kind == "watch" {
			return protocol.TaskDecision{Decision: "stop"}
		}
		ack <- r.Kind
		return protocol.TaskDecision{Decision: r.Kind}
	}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := backend.Execute(t.Context(), "fixture", ExecOptions{Model: "gpt-test", Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range run.Messages {
	}
	result := <-run.Result
	select {
	case kind := <-ack:
		if kind != "stopped" {
			t.Fatal(kind)
		}
	default:
		t.Fatal("missing confirmation", result.Status, result.Error)
	}
}
