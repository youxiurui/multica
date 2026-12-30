//go:build !linux

package daemon

import "github.com/multica-ai/multica/server/pkg/protocol"

func readChatPreview(protocol.ChatPreview) protocol.ChatPreviewResult {
	return protocol.ChatPreviewResult{Status: "unsupported"}
}
