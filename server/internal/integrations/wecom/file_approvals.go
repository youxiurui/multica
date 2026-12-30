package wecom

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// FileApproval intentionally excludes the device's collection token.
type FileApproval struct {
	Reusable bool      `json:"reusable,omitempty"`
	State    string    `json:"state,omitempty"`
	Code     string    `json:"code"`
	Detail   string    `json:"detail"`
	Task     string    `json:"task"`
	Runtime  string    `json:"runtime"`
	Expires  time.Time `json:"expires"`
	Approved bool      `json:"approved"`
	Scope    string    `json:"scope"`
}

func (s controlScope) ownsSession(cs db.ChatSession) bool {
	return cs.Status == "active" && s.user.Valid && s.user == cs.CreatorID && s.session == cs.ID && s.workspace == cs.WorkspaceID && s.agent == cs.AgentID && s.project == cs.ProjectID && s.runtime.Valid && s.runtime == cs.RuntimeID
}

func (c *Controls) fileSnapshot(cs db.ChatSession) map[string]controlScope {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]controlScope{}
	for code, r := range c.pending {
		if r.fileDetail != "" && r.scope.ownsSession(cs) && r.scope.projectBinding == string(cs.ProjectBinding) && time.Now().Before(r.expires) && r.decision.Decision != "deny" {
			out[code] = r.scope
		}
	}
	return out
}

// FileApprovals rechecks the live task before exposing a pending decision.
// Exchange independently verifies the channel identity again at collection.
func (c *Controls) FileApprovals(ctx context.Context, cs db.ChatSession, code, action string) ([]FileApproval, error) {
	out := []FileApproval{}
	if c == nil {
		if action != "" {
			return nil, errInteraction
		}
		return out, nil
	}
	for key, s := range c.fileSnapshot(cs) {
		if item, ok := c.fileView(s, key); ok && (item.Scope == "session" || item.Scope == "task") {
			if action == "" {
				out = append(out, item)
			} else if key == code && action == "revoke" {
				return nil, c.fileDecision(s, key, action)
			}
			continue
		}
		if item, ok := c.fileView(s, key); ok && (item.State == "stopped" || item.State == "ended") {
			if action == "" {
				out = append(out, item)
			}
			continue
		}
		if action != "" && key != code {
			continue
		}
		t, err := c.store.Queries.GetAgentTask(ctx, s.task)
		if err != nil || t.Status != "running" {
			continue
		}
		d, err := c.store.Queries.GetChannelTaskDelivery(ctx, s.task)
		if !s.installation.Valid {
			if !errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			live, e := c.webScope(ctx, t)
			if e != nil || live != s {
				continue
			}
		} else {
			if err != nil || !s.matches(t, d) {
				continue
			}
			ok, e := c.tasks.MemberMayInvokeAgent(ctx, s.agent, s.user)
			if e != nil || !ok {
				continue
			}
		}
		if action != "" {
			return nil, c.fileDecision(s, key, action)
		}
		if item, ok := c.fileView(s, key); ok {
			out = append(out, item)
		}
	}
	if action != "" {
		return nil, errInteraction
	}
	return out, nil
}

func (c *Controls) fileView(s controlScope, code string) (FileApproval, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.pending[code]
	if r == nil || r.scope != s || r.fileDetail == "" || r.decision.Decision == "deny" || !time.Now().Before(r.expires) {
		return FileApproval{}, false
	}
	scope := "turn"
	if r.fileOnce {
		scope = "once"
	}
	if r.reuse != "" {
		scope = r.reuse
	}
	return FileApproval{Reusable: r.reusable(), State: r.grantStatus(), Code: code, Detail: r.fileDetail, Task: util.UUIDToString(s.task), Runtime: util.UUIDToString(s.runtime), Expires: r.expires.UTC(), Approved: r.decision.Decision == "approve", Scope: scope}, true
}

func (c *Controls) fileDecision(s controlScope, code, action string) error {
	item, ok := c.fileView(s, code)
	if !ok {
		return errInteraction
	}
	p := copyFor(deploymentLocale()).Control
	switch action {
	case "approve", "deny", "task", "session":
		if item.Approved {
			return errInteraction
		}
	case "revoke":
		if !item.Approved {
			return errInteraction
		}
	default:
		return errInteraction
	}
	cmd := "/" + action
	fields := []string{cmd, code}
	if action == "task" || action == "session" {
		if !item.Reusable {
			return errInteraction
		}
		cmd = "/approve"
		fields = []string{cmd, code, action}
	}
	if result := c.decide(s, cmd, fields, p); result == p.Expired || result == p.Usage {
		return errInteraction
	}
	return nil
}

// The daemon formats a single read or write batch followed by an optional
// quoted reason. Never present a mixed or network request as file-only.
func fileBatch(detail string) bool {
	line, suffix, found := strings.Cut(detail, "\n")
	if found && !strings.HasPrefix(suffix, "reason=") {
		return false
	}
	var request map[string]map[string][]string
	if json.Unmarshal([]byte(line), &request) != nil || len(request) != 1 {
		return false
	}
	fs := request["fileSystem"]
	return len(fs) == 1 && (len(fs["read"]) > 0 || len(fs["write"]) > 0)
}

// A direct web task has no installation or sender. Only the original human
// can decide it. Never infer a channel from an agent or a current project.
func (c *Controls) webScope(ctx context.Context, t db.AgentTaskQueue) (controlScope, error) {
	q := c.store.Queries
	cs, err := q.GetChatSession(ctx, t.ChatSessionID)
	if err != nil || !cs.ProjectID.Valid || !cs.CreatorID.Valid || t.InitiatorUserID != cs.CreatorID || t.AgentID != cs.AgentID || t.RuntimeID != cs.RuntimeID || t.ChannelContextRevision.Valid || t.IssueID.Valid || t.Status != "running" || cs.Status != "active" {
		return controlScope{}, errInteraction
	}
	member, e := c.store.IsWorkspaceMember(ctx, cs.WorkspaceID, cs.CreatorID)
	if e != nil || !member {
		return controlScope{}, errInteraction
	}
	if err = c.tasks.AuthorizeChatExecution(ctx, q, cs, t.InitiatorUserID); err != nil {
		return controlScope{}, errInteraction
	}
	ok, err := c.tasks.MemberMayInvokeAgent(ctx, t.AgentID, t.InitiatorUserID)
	if err != nil || !ok {
		return controlScope{}, errInteraction
	}
	return controlScope{retry: t.RetryOfTaskID.Valid || t.RerunOfTaskID.Valid, projectBinding: string(cs.ProjectBinding), workspace: cs.WorkspaceID, user: cs.CreatorID, agent: cs.AgentID, session: cs.ID, project: cs.ProjectID, task: t.ID, runtime: t.RuntimeID, attempt: t.Attempt, createdAt: t.DispatchedAt.Time.UTC()}, nil
}

func (c *Controls) exchangeWebFile(ctx context.Context, t db.AgentTaskQueue, in protocol.TaskInteraction) (protocol.TaskDecision, error) {
	var zero protocol.TaskDecision
	if !in.FileOnce || in.ThreadID == "" || in.TurnID == "" || in.Browser != nil || in.BrowserAutomation != nil || len(in.Options) != 0 {
		return zero, errInteraction
	}
	s, err := c.webScope(ctx, t)
	if err != nil {
		return zero, err
	}
	if in.Token != "" {
		if in.Kind != "" || in.Detail != "" {
			return zero, errInteraction
		}
		return c.pollScoped(s, in)
	}
	if in.Kind != "permissions" || !fileBatch(in.Detail) {
		return zero, errInteraction
	}
	_, r, _, err := c.register(s, in, copyFor(deploymentLocale()).Control)
	if err != nil {
		return zero, err
	}
	if r.token == "" {
		return r.decision, nil
	}
	return protocol.TaskDecision{Token: r.token}, nil
}

func (r *pendingControl) reusable() bool {
	if !r.fileOnce || r.fileIdentity == "" || r.fileCall == "" || r.scope.projectBinding == "" || !r.scope.project.Valid {
		return false
	}
	line, _, _ := strings.Cut(r.fileDetail, "\n")
	var req map[string]map[string][]string
	if json.Unmarshal([]byte(line), &req) != nil || !fileBatch(r.fileDetail) {
		return false
	}
	fs := req["fileSystem"]
	return len(fs["read"])+len(fs["write"]) == 1
}

// Compare the entire delivery binding except the run fields for session grants.
// Collection and revocation serialize under Controls.mu. Never extend expiry.
func (c *Controls) reuseFileLocked(s controlScope, in protocol.TaskInteraction, token string) (protocol.TaskDecision, bool) {
	line, _, _ := strings.Cut(in.Detail, "\n")
	for _, r := range c.pending {
		if !r.fileOnce || r.decision.Decision == "deny" || !time.Now().Before(r.expires) || r.threadID != in.ThreadID || r.fileIdentity != in.FileIdentity || in.FileCall == "" {
			continue
		}
		original, _, _ := strings.Cut(r.fileDetail, "\n")
		if original != line {
			continue
		}
		expected := r.scope
		if r.reuse == "session" && expected.task != s.task {
			if s.retry || expected.retry || (s.installation.Valid && s.contextRevision == 0) {
				continue
			}
			expected.task, expected.attempt, expected.createdAt = s.task, s.attempt, s.createdAt
		}
		if expected != s {
			continue
		}
		// Do not issue overlapping approvals while a decision awaits collection.
		if r.used == nil || r.decision.Decision != "approve" || r.used[in.FileCall] || len(r.used) >= 256 {
			return protocol.TaskDecision{}, true
		}
		r.used[in.FileCall] = true
		return protocol.TaskDecision{Token: token, Decision: "execute_once"}, true
	}
	return protocol.TaskDecision{}, false
}
