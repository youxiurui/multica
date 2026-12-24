package handler

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TaskInteraction checks the daemon's current runtime binding on every poll.
func (h *Handler) TaskInteraction(exchange func(context.Context, db.AgentTaskQueue, protocol.TaskInteraction) (protocol.TaskDecision, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		task, ok := h.requireDaemonTaskAccess(w, r, chi.URLParam(r, "taskId"))
		if !ok {
			return
		}
		var req protocol.TaskInteraction
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid task interaction")
			return
		}
		resp, err := exchange(r.Context(), task, req)
		if err != nil {
			writeError(w, http.StatusConflict, "task interaction unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, resp)
	}
}
