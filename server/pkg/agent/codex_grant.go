package agent

import (
	"context"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A monitor belongs to a single non-pooled process. Cancellation interrupts
// its run context. Only the process-tree cleanup result can acknowledge exit.
type codexGrants struct {
	mu        sync.Mutex
	done      chan struct{}
	wg        sync.WaitGroup
	cancel    context.CancelFunc
	exchange  func(protocol.TaskInteraction) protocol.TaskDecision
	current   func(string, string) bool
	confirmed bool
}

func (g *codexGrants) track(req protocol.TaskInteraction) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.done:
		return false
	default:
	}
	if len(req.Token) != 40 || !g.current(req.ThreadID, req.TurnID) {
		return false
	}
	g.wg.Go(func() {
		stopped := false
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if stopped || !g.current(req.ThreadID, req.TurnID) {
					continue
				}
				req.Kind = "watch"
				decision := g.exchange(req).Decision
				if decision != "active" && g.current(req.ThreadID, req.TurnID) {
					stopped = decision == "stop"
					g.cancel()
				}
			case <-g.done:
				if !g.confirmed {
					return
				}
				req.Kind = "ended"
				if stopped {
					req.Kind = "stopped"
				}
				for range 2 {
					if g.exchange(req).Decision == req.Kind {
						return
					}
				}
				return
			}
		}
	})
	return true
}

func (g *codexGrants) finish(confirmed bool) {
	g.mu.Lock()
	g.confirmed = confirmed
	close(g.done)
	g.mu.Unlock()
	g.wg.Wait()
}
