//go:build agentintegration && linux

package daemon

import (
	"context"
	"github.com/multica-ai/multica/server/pkg/agent"
	"os"
)

// Run the delivered fixture through the same directory and history binding.
func (d *Daemon) ProjectClaimSmoke(ctx context.Context, t Task, endpoint string) (string, string, error) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		return "", "", os.ErrPermission
	}
	d.projectModel = agent.LoopbackProjectModel(endpoint)
	result, err := d.runTask(ctx, t, "codex", 0, d.logger)
	return result.SessionID, result.ProjectResumeSHA256, err
}
