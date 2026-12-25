package wecom

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errInteraction = errors.New("wecom: unavailable task interaction")

// A rotated binding, a retry, or a different sender cannot inherit a decision.
type controlScope struct {
	installation, workspace, agent, user, binding, session, task, runtime pgtype.UUID
	chat, sender                                                          string
	revision, contextRevision                                             int64
	createdAt                                                             time.Time
	attempt                                                               int32
}

type pendingControl struct {
	scope    controlScope
	token    string
	question bool
	browser  browserAccess
	viaGrant bool
	options  int
	expires  time.Time
	decision protocol.TaskDecision
}

// Controls is shared by the inbound router and the daemon endpoint on a
// single backend. A restart drops all pending requests and browser grants.
type Controls struct {
	store   *Store
	tasks   *service.TaskService
	replier *OutboundReplier
	mu      sync.Mutex
	pending map[string]*pendingControl
	grants  map[browserGrantKey]browserGrant
}

func NewControls(store *Store, tasks *service.TaskService, replier *OutboundReplier) *Controls {
	return &Controls{
		store: store, tasks: tasks, replier: replier,
		pending: make(map[string]*pendingControl), grants: make(map[browserGrantKey]browserGrant),
	}
}

func (c *Controls) current(ctx context.Context, inst engine.ResolvedInstallation, sender, chat string) (controlScope, error) {
	q := c.store.Queries
	b, err := q.GetChannelChatSessionBinding(ctx, db.GetChannelChatSessionBindingParams{InstallationID: inst.ID, ChannelChatID: chat})
	if err != nil || b.ChatType != "p2p" || b.ChannelType != channelTypeWecom || !b.ID.Valid {
		return controlScope{}, errInteraction
	}
	cs, err := q.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: b.ChatSessionID, WorkspaceID: inst.WorkspaceID})
	if err != nil || cs.CreatorID != inst.InstallerUserID || cs.AgentID != inst.AgentID {
		return controlScope{}, errInteraction
	}
	rows, err := q.ListPendingChatTasksForSession(ctx, cs.ID)
	if err != nil || len(rows) == 0 {
		return controlScope{}, errInteraction
	}
	// Only the visible head can be interrupted. Never search past a web run
	// or cancel queued follow-ups, even if their agent and owner match.
	task, err := q.GetAgentTask(ctx, rows[0].ID)
	if err != nil {
		return controlScope{}, errInteraction
	}
	d, err := q.GetChannelTaskDelivery(ctx, task.ID)
	if err != nil {
		return controlScope{}, errInteraction
	}
	scope := controlScope{
		installation: inst.ID, workspace: inst.WorkspaceID, agent: inst.AgentID, user: cs.CreatorID,
		binding: b.ID, session: cs.ID, task: task.ID, runtime: task.RuntimeID,
		chat: chat, sender: sender, revision: b.RouteRevision, attempt: task.Attempt,
	}
	// A fresh context can be scheduled while an older run is still active.
	// Never let the old run issue a grant for the new context.
	if task.ChannelContextRevision.Valid && task.ChannelContextRevision.Int64 == b.ContextRevision && !task.RetryOfTaskID.Valid && !task.RerunOfTaskID.Valid {
		scope.contextRevision = b.ContextRevision
	}
	if task.CreatedAt.Valid {
		scope.createdAt = task.CreatedAt.Time.UTC()
	}
	if !scope.matches(task, d) {
		return controlScope{}, errInteraction
	}
	return scope, nil
}

func (s controlScope) matches(t db.AgentTaskQueue, d db.ChannelTaskDelivery) bool {
	return s.user.Valid && s.task.Valid && s.sender != "" && s.chat != "" &&
		(t.Status == "running" || t.Status == "dispatched" || t.Status == "waiting_local_directory") &&
		t.ID == s.task && t.Attempt == s.attempt && t.RuntimeID == s.runtime && t.AgentID == s.agent &&
		t.ChatSessionID == s.session && t.InitiatorUserID == s.user &&
		d.TaskID == s.task && d.InstallationID == s.installation && d.ChannelType == channelTypeWecom &&
		d.BindingID == s.binding && d.RouteRevision == s.revision && d.ChatType == "p2p" &&
		d.ChannelChatID == s.chat && d.ChannelSenderID.Valid && d.ChannelSenderID.String == s.sender
}

func (s controlScope) cancelOptions() service.CancelTaskOptions {
	return service.CancelTaskOptions{
		UserInitiated: true,
		CancelledBy:   service.TaskCancellationActor{Type: "member", ID: s.user},
	}
}

func (c *Controls) Handle(ctx context.Context, inst engine.ResolvedInstallation, id engine.ResolvedIdentity, msg channel.InboundMessage) (string, bool) {
	fields := strings.Fields(msg.CommandText)
	if len(fields) == 0 {
		return "", false
	}
	cmd := strings.ToLower(fields[0])
	switch cmd {
	case "/stop", "/approve", "/deny", "/answer", "/revoke":
	default:
		return "", false
	}
	src := msg.Source
	p := copyFor(localeFor(ctx, c.replier.languages, inst.ID, aibotChatTypeFromChannel(src.ChatType), src.SenderID)).Control
	if src.ChatType != channel.ChatTypeP2P || !id.UserID.Valid || id.UserID != inst.InstallerUserID {
		return p.Private, true
	}
	raw, err := wecomMsgFromRaw(msg)
	if err != nil || raw.MsgType != "text" || msg.MessageID == "" || msg.HasSelectedContext {
		return p.Usage, true
	}
	if !validControlArgs(cmd, fields) {
		return p.Usage, true
	}
	// Timed grants can outlive a run. Revocation must work between runs.
	if cmd == "/revoke" {
		c.revoke(controlScope{installation: inst.ID, workspace: inst.WorkspaceID, user: id.UserID, chat: src.ChatID, sender: src.SenderID})
		return p.Revoked, true
	}
	s, err := c.current(ctx, inst, src.SenderID, src.ChatID)
	if err != nil {
		return p.None, true
	}
	if cmd == "/stop" {
		result, err := c.tasks.CancelTaskWithResult(ctx, s.task, s.cancelOptions())
		if err != nil {
			slog.WarnContext(ctx, "wecom: stop failed", "task_id", util.UUIDToString(s.task), "error", err)
			return p.Failed, true
		}
		// The service also returns the existing row when the run finished first.
		if result.Task.Status != "cancelled" {
			return p.None, true
		}
		c.revoke(s)
		return p.Stopped, true
	}
	return c.decide(s, cmd, fields, p), true
}

func validControlArgs(cmd string, fields []string) bool {
	switch cmd {
	case "/revoke", "/stop":
		return len(fields) == 1
	case "/deny":
		return len(fields) == 2
	case "/answer":
		return len(fields) >= 3
	case "/approve":
		return len(fields) == 2 || (len(fields) == 3 && (fields[2] == "task" || fields[2] == "30m" || fields[2] == "auto"))
	}
	return false
}

func (c *Controls) decide(s controlScope, cmd string, fields []string, p controlCopy) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.pending[strings.ToLower(fields[1])]
	if r == nil || r.scope != s || !time.Now().Before(r.expires) || r.decision.Decision != "" {
		return p.Expired
	}
	switch cmd {
	case "/deny":
		r.decision.Decision = "deny"
		return p.Denied
	case "/approve":
		if r.question {
			return p.Usage
		}
		if len(fields) != 2 {
			if len(fields) != 3 || !r.browser.permits(fields[2]) {
				return p.Usage
			}
			mode := fields[2]
			if mode == "30m" && !s.timedBrowserScope() {
				return p.Usage
			}
			c.grantLocked(s, r.browser.server, mode)
			switch mode {
			case "auto":
				return p.ApprovedAuto
			case "30m":
				return p.ApprovedTimed
			}
			return p.ApprovedRun
		}
		r.decision.Decision = "approve"
		return p.Approved
	case "/answer":
		if !r.question {
			return p.Usage
		}
		answer := strings.Join(fields[2:], " ")
		if len(answer) > 1500 {
			return p.Usage
		}
		if n, err := strconv.Atoi(answer); err == nil && r.options > 0 && (n < 1 || n > r.options) {
			return p.Usage
		}
		r.decision = protocol.TaskDecision{Decision: "answer", Answer: answer}
		return p.Answered
	}
	return p.Usage
}

// Exchange accepts either a new request or a poll, never both. Revalidate
// the delivery snapshot, live binding and actor before releasing a decision.
func (c *Controls) Exchange(ctx context.Context, t db.AgentTaskQueue, in protocol.TaskInteraction) (protocol.TaskDecision, error) {
	var zero protocol.TaskDecision
	if t.Status != "running" || !t.ChatSessionID.Valid {
		return zero, errInteraction
	}
	d, err := c.store.Queries.GetChannelTaskDelivery(ctx, t.ID)
	if err != nil || d.ChannelType != channelTypeWecom || d.ChatType != "p2p" || !d.ChannelSenderID.Valid {
		return zero, errInteraction
	}
	i, err := c.store.GetInstallation(ctx, d.InstallationID)
	if err != nil || i.Status != InstallationActive || i.InstallerUserID != t.InitiatorUserID || i.AgentID != t.AgentID {
		return zero, errInteraction
	}
	inst := engine.ResolvedInstallation{ID: i.ID, WorkspaceID: i.WorkspaceID, AgentID: i.AgentID, InstallerUserID: i.InstallerUserID, Active: true}
	msg := channel.InboundMessage{}
	msg.Source.SenderID = d.ChannelSenderID.String
	identity, err := (&identityResolver{store: c.store}).ResolveSender(ctx, inst, msg)
	if err != nil || identity.UserID != inst.InstallerUserID || auth.CheckAccountAccess(ctx, util.UUIDToString(identity.UserID), "") != nil {
		return zero, errInteraction
	}
	ok, err := c.tasks.MemberMayInvokeAgent(ctx, t.AgentID, identity.UserID)
	if err != nil || !ok {
		return zero, errInteraction
	}
	s, err := c.current(ctx, inst, msg.Source.SenderID, d.ChannelChatID)
	if err != nil || !s.matches(t, d) {
		return zero, errInteraction
	}
	if in.Token != "" {
		if in.Kind != "" || in.Detail != "" || len(in.Options) > 0 || in.Browser != nil || in.BrowserAutomation != nil {
			return zero, errInteraction
		}
		return c.poll(s, in.Token)
	}
	p := copyFor(localeForUser(ctx, c.replier.languages, s.user)).Control
	code, r, body, err := c.register(s, in, p)
	if err != nil {
		return zero, err
	}
	if r.token == "" {
		// A grant matched this exact call. Nothing to send or poll.
		return r.decision, nil
	}
	if err = c.replier.postPrivate(ctx, inst, s.sender, body); err != nil {
		c.mu.Lock()
		if c.pending[code] == r {
			delete(c.pending, code)
		}
		c.mu.Unlock()
		return zero, errInteraction
	}
	return protocol.TaskDecision{Token: r.token}, nil
}

func (c *Controls) register(s controlScope, in protocol.TaskInteraction, p controlCopy) (string, *pendingControl, string, error) {
	var key [20]byte
	rand.Read(key[:])
	token := hex.EncodeToString(key[:])
	code := token[:8]
	body, ok := controlPrompt(in, code, p)
	if !ok {
		return "", nil, "", errInteraction
	}
	var access browserAccess
	if in.Browser != nil || in.BrowserAutomation != nil {
		if in.Kind != "browser" || (in.Browser != nil && in.BrowserAutomation != nil) {
			return "", nil, "", errInteraction
		}
		b := in.BrowserAutomation
		if b == nil {
			b = in.Browser
		}
		read := b.Reusable()
		auto := in.BrowserAutomation != nil
		if (auto && !b.Automatable()) || (!auto && !read) || in.Detail != b.Detail() {
			return "", nil, "", errInteraction
		}
		if s.runtime.Valid {
			access = browserAccess{server: b.Server, read: read, automation: auto}
			if auto {
				body += fmt.Sprintf(p.BrowserAuto, code)
			}
			if read {
				body += fmt.Sprintf(p.BrowserRun, code)
				if s.timedBrowserScope() {
					body += fmt.Sprintf(p.BrowserTimed, code)
				}
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if access.server != "" && c.grantedLocked(s, access) {
		return "", &pendingControl{decision: protocol.TaskDecision{Decision: "approve"}}, "", nil
	}
	if c.pending[code] != nil {
		return "", nil, "", errInteraction
	}
	count := 0
	for _, item := range c.pending {
		if item.scope == s {
			count++
		}
	}
	if count >= 8 {
		return "", nil, "", errInteraction
	}
	r := &pendingControl{
		scope: s, token: token, question: in.Kind == "question", options: len(in.Options),
		browser: access, expires: time.Now().Add(5 * time.Minute),
	}
	c.pending[code] = r
	time.AfterFunc(time.Until(r.expires), func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.pending[code] == r {
			delete(c.pending, code)
		}
	})
	return code, r, body, nil
}

func (c *Controls) poll(s controlScope, token string) (protocol.TaskDecision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(token) != 40 {
		return protocol.TaskDecision{}, errInteraction
	}
	r := c.pending[token[:8]]
	if r == nil || r.scope != s || r.token != token || !time.Now().Before(r.expires) {
		return protocol.TaskDecision{}, errInteraction
	}
	if r.decision.Decision == "" {
		return protocol.TaskDecision{Token: token}, nil
	}
	delete(c.pending, token[:8])
	return r.decision, nil
}

func controlPrompt(in protocol.TaskInteraction, code string, p controlCopy) (string, bool) {
	title := map[string]string{"browser": p.Browser, "command": p.Command, "files": p.Files, "permissions": p.Permissions, "question": p.Question}[in.Kind]
	if title == "" || strings.TrimSpace(in.Detail) == "" || len(in.Options) > 12 || (in.Kind != "question" && len(in.Options) > 0) {
		return "", false
	}
	detail := in.Detail
	for i, opt := range in.Options {
		detail += fmt.Sprintf("\n%d. %s", i+1, opt)
	}
	// Never approve a truncated, redacted or visually reordered action.
	if strings.Contains(detail, "```") || len(detail) > 2600 || redactSecrets(detail) != detail || strings.ContainsAny(detail, "\x00\r\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
		return "", false
	}
	detail = "\x60\x60\x60\n" + breakMemberLinks(defuseThinkTags(detail)) + "\n\x60\x60\x60"
	format := p.Ask
	if in.Kind == "question" {
		format = p.Choose
	}
	return fmt.Sprintf(format, title, detail, code, code), true
}
