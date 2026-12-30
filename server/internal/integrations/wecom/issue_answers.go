package wecom

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// IssueAnswer submits only a validated, recipient-bound issue question.
type IssueAnswer func(context.Context, pgtype.UUID, pgtype.UUID, pgtype.UUID, []agentquestion.Answer) int

func (txt chatCopy) issueAnswerHint(item map[string]any) string {
	if item["type"] != "agent_question" {
		return ""
	}
	id, _ := item["id"].(string)
	uuid, err := util.ParseUUID(id)
	if err != nil || !uuid.Valid {
		return ""
	}
	n, _ := strconv.ParseUint(util.UUIDToString(uuid)[24:], 16, 48)
	return fmt.Sprintf(txt.AnswerHint, n)
}

func parseIssueAnswers(p agentquestion.Payload, text string) ([]agentquestion.Answer, error) {
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == ';' || r == '；' })
	if len(parts) != len(p.Questions) || len(parts) == 0 || strings.Count(text, ";")+strings.Count(text, "；") != len(parts)-1 {
		return nil, fmt.Errorf("wrong question count")
	}
	answers := make([]agentquestion.Answer, len(parts))
	for i, part := range parts {
		q := p.Questions[i]
		a := agentquestion.Answer{QuestionID: q.ID}
		part = strings.TrimSpace(part)
		if other, ok := strings.CutPrefix(part, cmdCustom); ok {
			a.Other = strings.TrimSpace(other)
		} else {
			for _, v := range strings.Split(strings.ReplaceAll(part, "，", ","), ",") {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 || n > len(q.Options) {
					return nil, fmt.Errorf("invalid option")
				}
				a.OptionIDs = append(a.OptionIDs, q.Options[n-1].ID)
			}
		}
		answers[i] = a
	}
	return agentquestion.NormalizeAnswers(p, answers)
}

func (c *Controls) answerIssue(ctx context.Context, workspace, user pgtype.UUID, fields []string, txt chatCopy) string {
	if len(fields) < 3 {
		return txt.Usage
	}
	n, err := strconv.ParseUint(fields[1], 10, 48)
	if err != nil || !user.Valid || !workspace.Valid || c.SubmitIssueAnswer == nil || auth.CheckAccountAccess(ctx, util.UUIDToString(user), "") != nil {
		return txt.Expired
	}
	rows, err := c.store.Queries.ListWeComQuestionTargets(ctx, db.ListWeComQuestionTargetsParams{WorkspaceID: workspace, RecipientID: user, Suffix: fmt.Sprintf("%012x", n)})
	if err != nil || len(rows) != 1 {
		return txt.Expired
	}
	row := rows[0]
	if row.QuestionAnsweredAt.Valid {
		return txt.Answered
	}
	if row.Archived || row.DeletedAt.Valid {
		return txt.Expired
	}
	var p agentquestion.Payload
	if json.Unmarshal(row.Question, &p) != nil {
		return txt.Expired
	}
	answers, err := parseIssueAnswers(p, strings.Join(fields[2:], " "))
	if err != nil {
		return txt.Usage
	}
	switch c.SubmitIssueAnswer(ctx, workspace, user, row.ID, answers) {
	case http.StatusCreated:
		return txt.Submitted
	case http.StatusConflict:
		return txt.SubmitFailed
	case http.StatusBadRequest:
		return txt.Usage
	default:
		return txt.Expired
	}
}
