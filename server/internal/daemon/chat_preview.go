package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func canPreviewDirectory(device string, req protocol.ChatPreview) bool {
	if device == "" || req.DaemonID != device || req.ProjectID == "" || req.Directory == "" {
		return false
	}
	if raw, configured := os.LookupEnv("MULTICA_CHAT_PREVIEW_ROOTS"); configured {
		var roots map[string]string
		return json.Unmarshal([]byte(raw), &roots) == nil && roots[req.ProjectID] == req.Directory
	}
	return !projectpermit.SignedPolicy() && req.OwnerInPlace
}

func (d *Daemon) handleChatPreview(ctx context.Context, runtime string, req protocol.ChatPreview) {
	result := protocol.ChatPreviewResult{Status: "denied"}
	if canPreviewDirectory(d.cfg.DaemonID, req) {
		result = readChatPreview(req)
	}
	if err := d.client.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/chat-preview/%s", runtime, req.ID), result, nil); err != nil {
		d.logger.Warn("chat preview response failed", "runtime", runtime)
	}
}
