package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrChatCheckpoint = errors.New("project chat resume binding or checkpoint unavailable")

// ProjectCheckpoint resolves only the original runtime's last completed
// turn. A digest identifies local bytes, never an execution capability.
func ProjectCheckpoint(ctx context.Context, q *db.Queries, cs db.ChatSession, t db.AgentTaskQueue) (string, error) {
	var owner struct {
		Workspace pgtype.UUID `json:"workspace_id"`
		Chat      pgtype.UUID `json:"chat_id"`
		Creator   pgtype.UUID `json:"creator_id"`
	}
	if json.Unmarshal(cs.ProjectBinding, &owner) != nil || owner.Workspace != cs.WorkspaceID || owner.Chat != cs.ID || owner.Creator != cs.CreatorID ||
		cs.Status != "active" || !t.ID.Valid || t.ChatSessionID != cs.ID || t.AgentID != cs.AgentID || t.RuntimeID != cs.RuntimeID || t.InitiatorUserID != cs.CreatorID || t.ForceFreshSession {
		return "", ErrChatCheckpoint
	}
	b, err := ResolveChatDirectory(ctx, q, cs)
	if err != nil {
		return "", err
	}
	prior, err := q.LatestProjectChatCheckpoint(ctx, db.LatestProjectChatCheckpointParams{WorkspaceID: cs.WorkspaceID, ChatID: cs.ID, ClaimID: t.ID})
	if errors.Is(err, pgx.ErrNoRows) && !cs.SessionID.Valid && !cs.WorkDir.Valid {
		return "", nil
	}
	if err != nil || prior.Status != "completed" || prior.SessionRolloutMissing || prior.AgentID != cs.AgentID || prior.RuntimeID != cs.RuntimeID || prior.InitiatorUserID != cs.CreatorID || prior.ChannelContextRevision != t.ChannelContextRevision ||
		!cs.SessionID.Valid || cs.SessionID.String == "" || cs.SessionID != prior.SessionID || !cs.WorkDir.Valid || cs.WorkDir.String != b.Path || cs.WorkDir != prior.WorkDir {
		return "", ErrChatCheckpoint
	}
	if len(prior.ResumeDigest) != 64 {
		return "", ErrChatCheckpoint
	}
	if _, err := hex.DecodeString(prior.ResumeDigest); err != nil {
		return "", ErrChatCheckpoint
	}
	return prior.ResumeDigest, nil
}
