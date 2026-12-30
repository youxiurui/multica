package wecom

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (c *Controls) startPrivateChat(ctx context.Context, o menuOwner, project pgtype.UUID, message string) error {
	sessions := engine.NewChatSession(c.store.Queries, c.tasks.TxStarter, TypeWecom, engine.SessionTitles{})
	_, err := sessions.StartSession(ctx, engine.StartSessionInput{
		EnsureSessionInput: engine.EnsureSessionInput{WorkspaceID: o.workspace, AgentID: o.agent, InstallationID: o.installation, Sender: o.user, BindingKey: o.chat, ChatType: channel.ChatTypeP2P},
		Initiator:          o.user, SenderChannelID: o.sender, MessageID: message,
		BeforeWrite: func(ctx context.Context, tx pgx.Tx) error {
			if !project.Valid {
				return nil
			}
			_, err := c.store.Queries.WithTx(tx).LockProjectForChatSessionCreate(ctx, db.LockProjectForChatSessionCreateParams{ID: project, WorkspaceID: o.workspace})
			return err
		},
		BeforeCommit: func(ctx context.Context, tx pgx.Tx, s db.ChatSession) error {
			q := c.store.Queries.WithTx(tx)
			if project.Valid {
				if _, err := q.UpdateChatSessionProject(ctx, db.UpdateChatSessionProjectParams{ID: s.ID, WorkspaceID: o.workspace, ProjectID: project}); err != nil {
					return err
				}
				var err error
				s, err = q.PinChatProjectBinding(ctx, db.PinChatProjectBindingParams{SessionID: s.ID, WorkspaceID: o.workspace})
				if err != nil {
					return err
				}
			}
			return validatePrivateChat(ctx, q, o, s)
		}})
	return err
}

func validatePrivateChat(ctx context.Context, q *db.Queries, o menuOwner, s db.ChatSession) error {
	if s.WorkspaceID != o.workspace || s.CreatorID != o.user || s.AgentID != o.agent || s.Status != "active" || s.IsProjectMain || s.IsAgentIntro || !s.RuntimeID.Valid {
		return errInteraction
	}
	a, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: o.agent, WorkspaceID: o.workspace})
	if err != nil || a.ArchivedAt.Valid || a.RuntimeID != s.RuntimeID {
		return errInteraction
	}
	hidden, err := projectaccess.ForPrincipals(ctx, q, o.workspace, o.user, a.OwnerID)
	if err != nil || !hidden.CanSeeProject(s.ProjectID) {
		return errInteraction
	}
	if s.ProjectID.Valid {
		_, err = service.ResolveChatDirectory(ctx, q, s)
		return err
	}
	rt, err := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{ID: s.RuntimeID, WorkspaceID: o.workspace})
	if err != nil || rt.Status != "online" {
		return service.ErrChatOffline
	}
	return nil
}

// A switch only changes delivery for future messages. Do not transplant a
// session from a different channel, or rotate the route of a pending run.
func (c *Controls) resumePrivateChat(ctx context.Context, o menuOwner, target chatChoice, message string) error {
	tx, err := c.tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := c.store.Queries.WithTx(tx)
	if _, err = q.LockWorkspaceForChatSessionCreate(ctx, o.workspace); err != nil {
		return err
	}
	s, err := q.LockChatSessionForEnqueue(ctx, target.session)
	if err != nil || s.ProjectID != target.project || s.RuntimeID != target.runtime || s.AgentID != target.agent {
		return errInteraction
	}
	if err = validatePrivateChat(ctx, q, o, s); err != nil {
		return err
	}
	old, err := q.GetChannelChatSessionBindingBySessionAny(ctx, s.ID)
	fresh := errors.Is(err, pgx.ErrNoRows)
	if !fresh {
		if err != nil || old.InstallationID != o.installation || old.ChannelChatID != o.chat || old.ChatType != "p2p" || old.ChannelType != channelTypeWecom {
			return errInteraction
		}
		if !old.RetiredAt.Valid {
			return nil
		}
	}
	pending, err := q.ListPendingChatTasksForSession(ctx, s.ID)
	if err != nil || len(pending) > 0 {
		return errInteraction
	}
	current, err := q.GetChannelChatSessionBinding(ctx, db.GetChannelChatSessionBindingParams{InstallationID: o.installation, ChannelChatID: o.chat})
	cursor := pgtype.Text{String: message, Valid: message != ""}
	if err == nil {
		if _, err = q.LockChatSessionForAppend(ctx, current.ChatSessionID); err != nil {
			return err
		}
		if _, err = q.RetireChannelChatSessionBinding(ctx, db.RetireChannelChatSessionBindingParams{ID: current.ID, HistoryEndMessageID: cursor}); err != nil {
			return err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if fresh {
		_, err = q.CreateChannelChatSessionBindingGeneration(ctx, db.CreateChannelChatSessionBindingGenerationParams{ChatSessionID: s.ID, InstallationID: o.installation, ChannelType: channelTypeWecom, ChannelChatID: o.chat, ChatType: "p2p", Config: []byte("{}"), RouteRevision: 1, HistoryStartMessageID: cursor})
	} else {
		_, err = q.ResumeWeComPrivateBinding(ctx, db.ResumeWeComPrivateBindingParams{SessionID: s.ID, InstallationID: o.installation, ChatID: o.chat})
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (c *Controls) checkPrivateRoute(ctx context.Context, inst engine.ResolvedInstallation, id engine.ResolvedIdentity, msg channel.InboundMessage) (string, bool) {
	if msg.Source.ChatType != channel.ChatTypeP2P || c.store == nil || !id.UserID.Valid {
		return "", false
	}
	txt := copyFor(localeFor(ctx, c.store.Queries, inst.ID, aibotChatTypeFromChannel(msg.Source.ChatType), msg.Source.SenderID)).Chat
	b, err := c.store.GetChannelChatSessionBinding(ctx, db.GetChannelChatSessionBindingParams{InstallationID: inst.ID, ChannelChatID: msg.Source.ChatID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false
	}
	if err != nil {
		return txt.VerifyFailed, true
	}
	s, err := c.store.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: b.ChatSessionID, WorkspaceID: inst.WorkspaceID})
	if err != nil || s.CreatorID != id.UserID || s.AgentID != inst.AgentID || s.Status != "active" {
		return txt.Missing, true
	}
	if err := validatePrivateChat(ctx, c.store.Queries, menuOwner{workspace: inst.WorkspaceID, user: id.UserID, agent: inst.AgentID}, s); err != nil {
		return txt.Binding, true
	}
	if s.ProjectID.Valid {
		return txt.ReadOnlyBlocked, true
	}
	return "", false
}
