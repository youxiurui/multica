package wecom

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Stop at the transaction boundary after the real service validates the actor.
type stopTxProbe struct{ err error }

func (p stopTxProbe) Begin(context.Context) (pgx.Tx, error) { return nil, p.err }

func TestWeComStopMemberCancellation(t *testing.T) {
	s := controlScope{task: dbid.NewV7(), user: dbid.NewV7()}
	opts := s.cancelOptions()
	reachedTx := errors.New("reached cancellation transaction")
	tasks := service.TaskService{TxStarter: stopTxProbe{err: reachedTx}}
	_, err := tasks.CancelTaskWithResult(t.Context(), s.task, opts)
	if !errors.Is(err, reachedTx) {
		t.Fatalf("service rejected the WeCom cancellation before starting the transaction: %v", err)
	}
	if !opts.UserInitiated || opts.CancelledBy.Type != "member" || opts.CancelledBy.ID != s.user || opts.QueuedOnly {
		t.Fatal("stop must cancel the active task as the verified chat owner")
	}
}

func TestControlScope(t *testing.T) {
	s := controlScope{installation: dbid.NewV7(), binding: dbid.NewV7(), agent: dbid.NewV7(), task: dbid.NewV7(), session: dbid.NewV7(), user: dbid.NewV7(), runtime: dbid.NewV7(), revision: 1, chat: "dm", sender: "person"}
	task := db.AgentTaskQueue{ID: s.task, ChatSessionID: s.session, RuntimeID: s.runtime, AgentID: s.agent, InitiatorUserID: s.user, Status: "running"}
	d := db.ChannelTaskDelivery{TaskID: s.task, BindingID: s.binding, InstallationID: s.installation, ChannelType: channelTypeWecom, ChatType: "p2p", ChannelChatID: s.chat, ChannelSenderID: pgtype.Text{String: s.sender, Valid: true}, RouteRevision: 1}
	if !s.matches(task, d) {
		t.Fatal("owner cannot control run")
	}
	for _, change := range []func(*controlScope){
		func(s *controlScope) { s.sender = "other" }, func(s *controlScope) { s.user = dbid.NewV7() }, func(s *controlScope) { s.installation = dbid.NewV7() },
		func(s *controlScope) { s.revision++ }, func(s *controlScope) { s.attempt++ }, func(s *controlScope) { s.session = dbid.NewV7() },
	} {
		other := s
		change(&other)
		if other.matches(task, d) {
			t.Fatal("wrong scope accepted")
		}
	}
	for _, state := range []string{"queued", "completed", "cancelled", "failed"} {
		task.Status = state
		if s.matches(task, d) {
			t.Fatal(state)
		}
	}
	task.Status = "running"
	if s.matches(task, db.ChannelTaskDelivery{}) {
		t.Fatal("web task accepted")
	}
	d.ChatType = "group"
	if s.matches(task, d) {
		t.Fatal("group accepted")
	}
}

func TestControlOnce(t *testing.T) {
	c := NewControls(nil, nil, nil)
	s := controlScope{project: dbid.NewV7(), task: dbid.NewV7()}
	p := copyFor(deploymentLocale()).Control
	code, r, body, err := c.register(s, protocol.TaskInteraction{Kind: "command", Detail: "git status"}, p)
	if err != nil || !strings.Contains(body, "/approve "+code) || strings.Contains(body, r.token) {
		t.Fatal("bad prompt")
	}
	fields := []string{"/approve", code}
	switched := s
	switched.project = dbid.NewV7()
	if c.decide(switched, fields[0], fields, p) != p.Expired {
		t.Fatal("cross-project approval")
	}
	if _, err := c.poll(switched, r.token); err == nil {
		t.Fatal("cross-project poll")
	}
	if c.decide(controlScope{}, fields[0], fields, p) != p.Expired {
		t.Fatal("cross task")
	}
	if c.decide(s, fields[0], fields, p) != p.Approved || c.decide(s, "/deny", fields, p) != p.Expired {
		t.Fatal("replay")
	}
	if _, err := c.poll(controlScope{}, r.token); err == nil {
		t.Fatal("cross task read")
	}
	if got, err := c.poll(s, r.token); err != nil || got.Decision != "approve" {
		t.Fatal(got, err)
	}
	if _, err := c.poll(s, r.token); err == nil {
		t.Fatal("duplicate response")
	}
	code, r, _, err = c.register(s, protocol.TaskInteraction{Kind: "question", Detail: "Proceed?", Options: []string{"Yes", "No"}}, p)
	if err != nil {
		t.Fatal(err)
	}
	if c.decide(s, "/approve", []string{"", code}, p) != p.Usage || c.decide(s, "/answer", []string{"", code, "3"}, p) != p.Usage {
		t.Fatal("invalid answer")
	}
	if c.decide(s, "/answer", []string{"", code, "2"}, p) != p.Answered {
		t.Fatal("answer failed")
	}
	if got, _ := c.poll(s, r.token); got.Answer != "2" {
		t.Fatal("answer lost")
	}
	code, r, _, _ = c.register(s, protocol.TaskInteraction{Kind: "files", Detail: "a.txt"}, p)
	r.expires = time.Now().Add(-time.Minute)
	if c.decide(s, "/approve", []string{"", code}, p) != p.Expired {
		t.Fatal("expired")
	}
	if _, ok := controlPrompt(protocol.TaskInteraction{Kind: "command", Detail: strings.Repeat("x", 2700)}, code, p); ok {
		t.Fatal("oversized prompt")
	}
}

func TestControlPrivateTextOnly(t *testing.T) {
	c := NewControls(nil, nil, &OutboundReplier{})
	id := engine.ResolvedIdentity{UserID: dbid.NewV7()}
	inst := engine.ResolvedInstallation{InstallerUserID: id.UserID}
	msg := channel.InboundMessage{MessageID: "1", CommandText: "/stop"}
	msg.Source.ChatType = channel.ChatTypeGroup
	if _, ok := c.Handle(context.Background(), inst, id, msg); !ok {
		t.Fatal("group command reached agent")
	}
	msg.Source.ChatType = channel.ChatTypeP2P
	msg.Raw = []byte(`{"msg_type":"voice"}`)
	if _, ok := c.Handle(context.Background(), inst, id, msg); !ok {
		t.Fatal("voice reached agent")
	}
	msg.CommandText = "yes"
	if _, ok := c.Handle(context.Background(), inst, id, msg); ok {
		t.Fatal("ordinary message consumed")
	}
}

func TestChatMenuChoiceScope(t *testing.T) {
	c := NewControls(nil, nil, nil)
	owner := menuOwner{installation: dbid.NewV7(), user: dbid.NewV7(), chat: "dm", sender: "member"}
	now := time.Now()
	rows := []chatChoice{{session: dbid.NewV7()}, {session: dbid.NewV7(), project: dbid.NewV7()}}
	c.rememberMenu(owner, rows, now)
	other := owner
	other.user = dbid.NewV7()
	if _, ok := c.menuChoice(other, 2, now); ok {
		t.Fatal("another user inherited the selection")
	}
	if _, ok := c.menuChoice(owner, 2, now.Add(5*time.Minute)); ok {
		t.Fatal("accepted expired menu")
	}
	if got, ok := c.menuChoice(owner, 2, now); !ok || got != rows[1] {
		t.Fatal("lost the selected session")
	}
}

func TestControlRecallBeforeCollection(t *testing.T) {
	c := NewControls(nil, nil, nil)
	s := browserScope()
	p := copyFor(deploymentLocale()).Control
	code, r, _, err := c.register(s, protocol.TaskInteraction{Kind: "permissions", Detail: "read fixture"}, p)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"/revoke", code}
	if !validControlArgs("/revoke", args) || c.decide(s, "/approve", []string{"/approve", code}, p) != p.Approved {
		t.Fatal("missing approval")
	}
	for _, key := range []string{"user", "project", "runtime", "task", "session"} {
		other := s
		switch key {
		case "user":
			other.user = dbid.NewV7()
		case "project":
			other.project = dbid.NewV7()
		case "runtime":
			other.runtime = dbid.NewV7()
		case "task":
			other.task = dbid.NewV7()
		case "session":
			other.session = dbid.NewV7()
		}
		if c.decide(other, "/revoke", args, p) != p.Expired {
			t.Fatal(key)
		}
	}
	if c.decide(s, "/revoke", args, p) != p.Withdrawn {
		t.Fatal("recall failed")
	}
	if got, err := c.poll(s, r.token); err != nil || got.Decision != "deny" {
		t.Fatal(got, err)
	}
	if c.decide(s, "/revoke", args, p) != p.Expired {
		t.Fatal("consumed request recalled")
	}
}
