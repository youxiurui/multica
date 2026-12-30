package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
)

func (d *Daemon) handleChatPreview(ctx context.Context, runtime string, req protocol.ChatPreview) {
	var roots map[string]string
	result := protocol.ChatPreviewResult{Status: "denied"}
	// A remote project resource alone cannot authorize reading this device.
	if req.DaemonID != "" && req.DaemonID == d.cfg.DaemonID && req.Directory != "" && json.Unmarshal([]byte(os.Getenv("MULTICA_CHAT_PREVIEW_ROOTS")), &roots) == nil && roots[req.ProjectID] == req.Directory {
		result = readChatPreview(req)
	}
	if err := d.client.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/chat-preview/%s", runtime, req.ID), result, nil); err != nil {
		d.logger.Warn("chat preview response failed", "runtime", runtime)
	}
}
