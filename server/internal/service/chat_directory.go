package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type ChatDirectory struct {
	resourceOwner pgtype.UUID
	provider      string
	LeadBinding   string      `json:"lead_binding"`
	DeviceOwner   pgtype.UUID `json:"device_owner_id"`
	Project       pgtype.UUID `json:"project_id"`
	Agent         pgtype.UUID `json:"agent_id"`
	Runtime       pgtype.UUID `json:"runtime_id"`
	Resource      pgtype.UUID `json:"resource_id"`
	Daemon        string      `json:"daemon_id"`
	Path          string      `json:"local_path"`
	Mode          string      `json:"execution_mode"`
}

// OwnerDirectory identifies a local directory linked by its device owner.
func (b ChatDirectory) OwnerDirectory() bool {
	return b.DeviceOwner.Valid && b.resourceOwner == b.DeviceOwner && b.Mode == "in_place" && b.provider == "codex"
}

var (
	ErrChatDirectory = errors.New("project directory unavailable or changed")
	ErrChatDevice    = errors.New("original project device unavailable or changed")
	ErrChatOffline   = errors.New("original project device offline")
)

// ResolveChatDirectory compares the immutable creation snapshot with current
// workspace resources. Only the target daemon can verify the filesystem.
func ResolveChatDirectory(ctx context.Context, q *db.Queries, cs db.ChatSession) (ChatDirectory, error) {
	var b ChatDirectory
	if json.Unmarshal(cs.ProjectBinding, &b) != nil || !b.Project.Valid || b.Project != cs.ProjectID || !b.Runtime.Valid || b.Runtime != cs.RuntimeID || b.Agent != cs.AgentID || !b.Resource.Valid || b.Path == "" || b.Daemon == "" {
		return ChatDirectory{}, ErrChatDirectory
	}
	project, e := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: cs.ProjectID, WorkspaceID: cs.WorkspaceID})
	if e != nil || project.ArchivedAt.Valid {
		return ChatDirectory{}, ErrChatDirectory
	}
	if cs.IsProjectMain {
		if project.ChatSessionID != cs.ID || project.LeadAgentID != cs.AgentID || b.LeadBinding == "" {
			return ChatDirectory{}, ErrChatDevice
		}
	} else if b.LeadBinding != "" {
		return ChatDirectory{}, ErrChatDirectory
	}
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: cs.AgentID, WorkspaceID: cs.WorkspaceID})
	if err != nil || agent.ArchivedAt.Valid || agent.RuntimeID != b.Runtime {
		return ChatDirectory{}, ErrChatDevice
	}
	rt, err := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{ID: b.Runtime, WorkspaceID: cs.WorkspaceID})
	if err != nil || rt.RuntimeMode != "local" || rt.DaemonID.String != b.Daemon || !b.DeviceOwner.Valid || rt.OwnerID != b.DeviceOwner ||
		!RuntimeAllowsUser(rt, cs.CreatorID) || !RuntimeAllowsUser(rt, agent.OwnerID) {
		return ChatDirectory{}, ErrChatDevice
	}
	if rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time) > time.Duration(RuntimeHeartbeatStaleSeconds)*time.Second {
		return ChatDirectory{}, ErrChatOffline
	}
	rows, err := q.ListProjectResourcesInWorkspace(ctx, db.ListProjectResourcesInWorkspaceParams{ProjectID: b.Project, WorkspaceID: cs.WorkspaceID})
	if err != nil {
		return ChatDirectory{}, err
	}
	found := false
	for _, r := range rows {
		if r.ResourceType != "local_directory" {
			continue
		}
		var ref ChatDirectory
		if json.Unmarshal(r.ResourceRef, &ref) != nil {
			return ChatDirectory{}, ErrChatDirectory
		}
		if ref.Daemon != b.Daemon {
			continue
		}
		if ref.Mode == "" {
			ref.Mode = "in_place"
		}
		if found || r.ID != b.Resource || ref.Path != b.Path || ref.Mode != b.Mode || (b.Mode != "in_place" && b.Mode != "worktree") {
			return ChatDirectory{}, ErrChatDirectory
		}
		b.resourceOwner = r.CreatedBy
		b.provider = rt.Provider
		found = true
	}
	if !found {
		return ChatDirectory{}, ErrChatDirectory
	}
	return b, nil
}

// This is the result of independent verification, never a wire type.
// An absent verifier leaves every project read-only.
type projectPermit struct {
	workspace, chat, owner pgtype.UUID
	directory              ChatDirectory
	expires                time.Time
}

func (p projectPermit) matches(cs db.ChatSession, directory ChatDirectory, initiator pgtype.UUID) bool {
	return time.Now().Before(p.expires) && cs.Status == "active" && cs.IsProjectMain == (directory.LeadBinding != "") &&
		cs.ID.Valid && p.chat == cs.ID && cs.WorkspaceID.Valid && p.workspace == cs.WorkspaceID &&
		initiator.Valid && p.owner == initiator && cs.CreatorID == initiator &&
		directory.DeviceOwner == initiator && directory.Mode == "in_place" && p.directory == directory &&
		directory.Runtime == cs.RuntimeID && directory.Agent == cs.AgentID && directory.Project == cs.ProjectID
}

func (s *TaskService) AuthorizeChatExecution(ctx context.Context, q *db.Queries, cs db.ChatSession, initiator pgtype.UUID) error {
	_, err := s.ChatExecutionFingerprint(ctx, q, cs, initiator)
	return err
}

func (s *TaskService) ChatExecutionFingerprint(ctx context.Context, q *db.Queries, cs db.ChatSession, initiator pgtype.UUID) (string, error) {
	if CheckChatExecution(cs) == nil {
		return "", nil
	}
	if s == nil || q == nil || !cs.ID.Valid || !cs.ProjectID.Valid {
		return "", ErrChatIsolationRequired
	}
	directory, err := ResolveChatDirectory(ctx, q, cs)
	if err != nil {
		return "", err
	}
	if !projectpermit.SignedPolicy() {
		if cs.Status != "active" || !initiator.Valid || cs.CreatorID != initiator || directory.DeviceOwner != initiator || !directory.OwnerDirectory() {
			return "", ErrChatIsolationRequired
		}
		var grant projectpermit.Permit
		if json.Unmarshal(cs.ProjectBinding, &grant) != nil || grant.Workspace != cs.WorkspaceID.String() || grant.Chat != cs.ID.String() || grant.Creator != initiator.String() {
			return "", ErrChatDirectory
		}
		fingerprint, err := grant.DirectoryFingerprint()
		if err != nil {
			return "", ErrChatIsolationRequired
		}
		return fingerprint, nil
	}
	// Read the signed permit after potentially blocking database lookups.
	grant, err := projectpermit.Load(cs.ID.String())
	if errors.Is(err, projectpermit.ErrExpired) {
		return "", errors.Join(ErrChatIsolationRequired, projectpermit.ErrExpired)
	}
	if err != nil {
		return "", ErrChatIsolationRequired
	}
	if grant.LeadBinding != directory.LeadBinding || grant.Workspace != cs.WorkspaceID.String() || grant.Creator != initiator.String() || grant.Runtime != directory.Runtime.String() || grant.Project != directory.Project.String() || grant.Agent != directory.Agent.String() || grant.Daemon != directory.Daemon || grant.DeviceOwner != directory.DeviceOwner.String() {
		return "", errors.Join(ErrChatIsolationRequired, ErrChatDevice)
	}
	if grant.Resource != directory.Resource.String() || grant.Path != directory.Path {
		return "", errors.Join(ErrChatIsolationRequired, ErrChatDirectory)
	}
	permit := projectPermit{workspace: cs.WorkspaceID, chat: cs.ID, owner: initiator, directory: directory, expires: grant.ExpiresAt.Time}
	if !permit.matches(cs, directory, initiator) {
		return "", ErrChatIsolationRequired
	}
	return grant.Fingerprint, nil
}

// VerifyProjectExecution rechecks inside the start transaction, including acknowledgements replayed
// after a lost response. A failed check rolls back any tentative transition.
func (s *TaskService) VerifyProjectExecution(ctx context.Context, q *db.Queries, t db.AgentTaskQueue, claimed string) error {
	if !t.ChatSessionID.Valid {
		if claimed != "" {
			return ErrChatIsolationRequired
		}
		return nil
	}
	cs, err := q.GetChatSession(ctx, t.ChatSessionID)
	if err != nil {
		return err
	}
	if CheckChatExecution(cs) == nil && claimed == "" && len(cs.ProjectBinding) == 0 {
		return nil
	}
	if claimed == "" || !cs.ProjectID.Valid || cs.AgentID != t.AgentID || cs.RuntimeID != t.RuntimeID || cs.CreatorID != t.InitiatorUserID {
		return ErrChatIsolationRequired
	}
	live, err := s.ChatExecutionFingerprint(ctx, q, cs, t.InitiatorUserID)
	if err != nil || live != claimed {
		return ErrChatIsolationRequired
	}
	return nil
}
