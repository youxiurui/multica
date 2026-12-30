package wecom

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type menuOwner struct {
	installation, workspace, user, agent pgtype.UUID
	chat, sender                         string
}

type chatChoice struct{ session, project, agent, runtime pgtype.UUID }
type chatChoices struct {
	rows    []chatChoice
	expires time.Time
}

func (c *Controls) rememberMenu(owner menuOwner, rows []chatChoice, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, menu := range c.menus {
		if !now.Before(menu.expires) {
			delete(c.menus, key)
		}
	}
	c.menus[owner] = chatChoices{rows: rows, expires: now.Add(5 * time.Minute)}
}

func (c *Controls) menuChoice(owner menuOwner, n int, now time.Time) (chatChoice, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	menu := c.menus[owner]
	if n < 1 || n > len(menu.rows) || !now.Before(menu.expires) {
		return chatChoice{}, false
	}
	return menu.rows[n-1], true
}

func menuText(s string) string {
	return truncateRunes(strings.NewReplacer("[", "［", "]", "］", "<", "＜", ">", "＞", "@", "＠", "*", "＊").Replace(strings.Join(strings.Fields(s), " ")), 40)
}

func (c *Controls) chatMenu(ctx context.Context, inst engine.ResolvedInstallation, chat, sender, message string, fields []string, txt chatCopy) string {
	unavailable := txt.Unavailable
	q := c.store.Queries
	ok, err := c.tasks.MemberMayInvokeAgent(ctx, inst.AgentID, inst.InstallerUserID)
	if err != nil || !ok {
		return unavailable
	}
	hidden, err := projectaccess.ForPrincipals(ctx, q, inst.WorkspaceID, inst.InstallerUserID)
	if err != nil {
		return unavailable
	}
	projects, err := q.ListProjects(ctx, db.ListProjectsParams{WorkspaceID: inst.WorkspaceID})
	if err != nil {
		return unavailable
	}
	names := make(map[pgtype.UUID]string)
	var lines []string
	filter := strings.Join(fields[1:], " ")
	for _, p := range projects {
		if !hidden.CanSeeProject(p.ID) {
			continue
		}
		names[p.ID] = p.Title
		if fields[0] == cmdProject && filter == "" {
			lines = append(lines, menuText(p.Title))
		}
	}
	if fields[0] == cmdProject && filter == "" {
		if len(lines) == 0 {
			return txt.EmptyProjects
		}
		return txt.ProjectHint + strings.Join(lines, "\n")
	}
	owner := menuOwner{inst.ID, inst.WorkspaceID, inst.InstallerUserID, inst.AgentID, chat, sender}
	if fields[0] == cmdNew {
		var project pgtype.UUID
		if filter != cmdNone {
			for id, title := range names {
				if strings.Join(strings.Fields(title), " ") == filter {
					if project.Valid {
						return txt.Duplicate
					}
					project = id
				}
			}
			if !project.Valid {
				return txt.NewHint
			}
		}
		if err := c.startPrivateChat(ctx, owner, project, message); err != nil {
			return txt.NewFailed
		}
		if project.Valid {
			return txt.NewReadOnly + menuText(filter)
		}
		return txt.NewPlain
	}
	var target chatChoice
	var choices []chatChoice
	if fields[0] == cmdResume && filter != "" {
		n, e := strconv.Atoi(filter)
		var found bool
		target, found = c.menuChoice(owner, n, time.Now())
		if e != nil || !found {
			return txt.Invalid
		}
		filter = ""
	} else if fields[0] == cmdNone && filter != "" {
		return txt.PlainHint
	}
	rows, err := q.ListChatSessionsByCreator(ctx, db.ListChatSessionsByCreatorParams{WorkspaceID: inst.WorkspaceID, CreatorID: inst.InstallerUserID})
	if err != nil {
		return unavailable
	}
	slices.SortStableFunc(rows, func(a, b db.ListChatSessionsByCreatorRow) int { return b.UpdatedAt.Time.Compare(a.UpdatedAt.Time) })
	allowed := map[pgtype.UUID]bool{inst.AgentID: true}
	for _, row := range rows {
		choice := chatChoice{row.ID, row.ProjectID, row.AgentID, row.RuntimeID}
		if target.session.Valid && choice != target {
			continue
		}
		if row.Status != "active" || row.IsProjectMain || row.IsAgentIntro || !hidden.CanSeeProject(row.ProjectID) {
			continue
		}
		name := cmdNone
		if row.ProjectID.Valid {
			var visible bool
			name, visible = names[row.ProjectID]
			if !visible || fields[0] == cmdNone || (filter != "" && strings.Join(strings.Fields(name), " ") != filter) {
				continue
			}
		} else if fields[0] == cmdProject {
			continue
		}
		if _, seen := allowed[row.AgentID]; !seen {
			canInvoke, checkErr := c.tasks.MemberMayInvokeAgent(ctx, row.AgentID, inst.InstallerUserID)
			allowed[row.AgentID] = checkErr == nil && canInvoke
		}
		if !allowed[row.AgentID] {
			continue
		}
		device := txt.Unknown
		if row.RuntimeID.Valid {
			if rt, e := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{WorkspaceID: inst.WorkspaceID, ID: row.RuntimeID}); e == nil {
				device = rt.Name
			}
		}
		title := menuText(row.Title)
		if title == "" {
			title = txt.Untitled
		}
		link := chatSessionLink(ctx, q, LocaleZhHans, inst.WorkspaceID, row.ID)
		if target.session.Valid {
			if row.AgentID != inst.AgentID {
				return txt.OtherAgent + link
			}
			if err := c.resumePrivateChat(ctx, owner, target, message); err != nil {
				return txt.SwitchFailed + link
			}
			prefix := txt.Switched
			if row.ProjectID.Valid {
				prefix += txt.ReadOnly
			}
			return fmt.Sprintf("%s · %s · %s · %s", prefix, menuText(name), title, menuText(device))
		}
		choices = append(choices, choice)
		lines = append(lines, fmt.Sprintf("%d. %s · %s · %s %s", len(lines)+1, menuText(name), title, menuText(device), link))
		if len(lines) == 5 {
			break
		}
	}
	if target.session.Valid {
		return txt.Changed
	}
	c.rememberMenu(owner, choices, time.Now())
	if len(lines) == 0 {
		return txt.Empty
	}
	return txt.Recent + strings.Join(lines, "\n")
}
