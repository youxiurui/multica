package wecom

import (
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"strings"
	"time"
)

func (r *pendingControl) grantStatus() string {
	if (r.state == "active" || r.state == "revoking") && time.Since(r.lastSeen) > 15*time.Second {
		return "offline"
	}
	return r.state
}

func (r *pendingControl) recall(p controlCopy) string {
	switch r.state {
	case "stopped":
		return p.StoppedGrant
	case "ended":
		return p.EndedGrant
	}
	r.state = "revoking"
	if r.grantStatus() == "offline" {
		return p.OfflineGrant
	}
	return p.Revoking
}

func (c *Controls) finishedRecall(inst engine.ResolvedInstallation, sender, chat, code string, p controlCopy) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.pending[strings.ToLower(code)]
	if r == nil || !time.Now().Before(r.expires) {
		return ""
	}
	s := r.scope
	if s.user != inst.InstallerUserID || s.agent != inst.AgentID || s.workspace != inst.WorkspaceID || s.installation != inst.ID || s.sender != sender || s.chat != chat {
		return ""
	}
	if r.reuse != "" && r.decision.Decision == "approve" {
		r.decision.Decision = "deny"
		return p.RevokeFile
	}
	if r.state != "ended" && r.state != "stopped" {
		return ""
	}
	return r.recall(p)
}

func (c *Controls) watchGrant(s controlScope, in protocol.TaskInteraction) (protocol.TaskDecision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero protocol.TaskDecision
	if len(in.Token) != 40 {
		return zero, errInteraction
	}
	r := c.pending[in.Token[:8]]
	if r == nil || r.state == "" || r.scope != s || r.token != in.Token || r.threadID != in.ThreadID || r.turnID != in.TurnID || !time.Now().Before(r.expires) {
		return zero, errInteraction
	}
	if r.state == "ended" || r.state == "stopped" {
		return protocol.TaskDecision{Decision: r.state}, nil
	}
	r.lastSeen = time.Now()
	r.expires = r.lastSeen.Add(5 * time.Minute)
	switch in.Kind {
	case "watch":
		if r.state == "revoking" {
			return protocol.TaskDecision{Decision: "stop"}, nil
		}
		return protocol.TaskDecision{Decision: "active"}, nil
	case "stopped":
		if r.state != "revoking" {
			return zero, errInteraction
		}
		r.state = "stopped"
	case "ended":
		r.state = "ended"
	default:
		return zero, errInteraction
	}
	return protocol.TaskDecision{Decision: r.state}, nil
}
