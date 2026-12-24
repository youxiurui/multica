package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Each server request has a private poll token. No retry of the initial
// prompt: delivery may have succeeded even when its response was lost.
func (c *Client) taskInteraction(ctx context.Context, taskID string, req protocol.TaskInteraction) protocol.TaskDecision {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute+10*time.Second)
	defer cancel()
	path := fmt.Sprintf("/api/daemon/tasks/%s/interaction", taskID)
	for {
		var res protocol.TaskDecision
		if err := c.postJSON(ctx, path, req, &res); err != nil || ctx.Err() != nil {
			return protocol.TaskDecision{}
		}
		if res.Decision != "" {
			return res
		}
		if res.Token == "" || (req.Token != "" && req.Token != res.Token) {
			return protocol.TaskDecision{}
		}
		req = protocol.TaskInteraction{Token: res.Token}
		select {
		case <-ctx.Done():
			return protocol.TaskDecision{}
		case <-time.After(2 * time.Second):
		}
	}
}
