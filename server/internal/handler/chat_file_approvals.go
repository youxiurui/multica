package handler

import (
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/integrations/wecom"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/internal/service"
	"net/http"
)

func (h *Handler) ChatExecutionAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	uid, ok := requireUserID(w, r)
	if !ok {
		return
	}
	cs, ok := h.gatePublicChatSessionForUser(w, r, uid, ctxWorkspaceID(r.Context()), chi.URLParam(r, "sessionId"))
	if !ok {
		return
	}
	allowed := cs.Status == "active" && cs.ProjectID.Valid && uuidToString(cs.CreatorID) == uid
	if allowed && !h.requireChatProjectVisible(w, r, ctxWorkspaceID(r.Context()), cs.ProjectID, cs.AgentID) {
		return
	}
	result := struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason,omitempty"`
	}{}
	if allowed {
		err := h.TaskService.AuthorizeChatExecution(r.Context(), h.Queries, cs, cs.CreatorID)
		result.Allowed = err == nil
		switch {
		case errors.Is(err, projectpermit.ErrExpired):
			result.Reason = "expired"
		case errors.Is(err, service.ErrChatOffline):
			result.Reason = "offline"
		case errors.Is(err, service.ErrChatDirectory):
			result.Reason = "directory"
		case errors.Is(err, service.ErrChatDevice):
			result.Reason = "device"
		}
	}
	writeJSON(w, 200, result)
}

func (h *Handler) ChatFileApprovals(c *wecom.Controls) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		uid, ok := requireUserID(w, r)
		if !ok {
			return
		}
		cs, ok := h.gatePublicChatSessionForUser(w, r, uid, ctxWorkspaceID(r.Context()), chi.URLParam(r, "sessionId"))
		if !ok {
			return
		}
		if uuidToString(cs.CreatorID) != uid || cs.Status != "active" {
			writeError(w, 403, "active session owner required")
			return
		}
		if cs.ProjectID.Valid && !h.requireChatProjectVisible(w, r, ctxWorkspaceID(r.Context()), cs.ProjectID, cs.AgentID) {
			return
		}
		var input struct{ Code, Action string }
		if r.Method == http.MethodPost {
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&input) != nil || len(input.Code) != 8 || input.Action == "" {
				writeError(w, 400, "invalid decision")
				return
			}
		}
		items, err := c.FileApprovals(r.Context(), cs, input.Code, input.Action)
		if err != nil {
			writeError(w, 409, "approval no longer available")
			return
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, 200, items)
	}
}
