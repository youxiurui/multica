package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// Only the status crosses the channel boundary. The response can contain
// issue content and is reserved for the authenticated web client.
type questionStatus struct {
	header http.Header
	code   int
}

func (w *questionStatus) Header() http.Header            { return w.header }
func (w *questionStatus) WriteHeader(code int)           { w.code = code }
func (w *questionStatus) Write(data []byte) (int, error) { return len(data), nil }

// AnswerWeComQuestion reuses the member route in-process, including workspace
// membership, visibility, invocation rights, the answer transaction and events.
func (h *Handler) AnswerWeComQuestion(ctx context.Context, workspace, user, comment pgtype.UUID, answers []agentquestion.Answer) int {
	if !workspace.Valid || !user.Valid || !comment.Valid {
		return http.StatusForbidden
	}
	body, err := json.Marshal(AnswerCommentQuestionRequest{Answers: answers})
	if err != nil {
		return http.StatusBadRequest
	}
	rc := chi.NewRouteContext()
	rc.URLParams.Add("commentId", uuidToString(comment))
	r, err := http.NewRequestWithContext(context.WithValue(ctx, chi.RouteCtxKey, rc), http.MethodPost, "/api/comments/"+uuidToString(comment)+"/question-answer", bytes.NewReader(body))
	if err != nil {
		return http.StatusInternalServerError
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Workspace-ID", uuidToString(workspace))
	r.Header.Set("X-User-ID", uuidToString(user))
	w := &questionStatus{header: make(http.Header)}
	middleware.RequireWorkspaceMember(h.Queries)(http.HandlerFunc(h.AnswerCommentQuestion)).ServeHTTP(w, r)
	return w.code
}
