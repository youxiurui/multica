package handler

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type previewQueue struct{ sync.Map }
type pendingPreview struct {
	request   protocol.ChatPreview
	delivered sync.Once
	result    chan protocol.ChatPreviewResult
}

func (h *Handler) previewBinding(w http.ResponseWriter, r *http.Request) (service.ChatDirectory, bool) {
	var zero service.ChatDirectory
	uid, ok := requireUserID(w, r)
	if !ok {
		return zero, false
	}
	ws := ctxWorkspaceID(r.Context())
	cs, ok := h.gatePublicChatSessionForUser(w, r, uid, ws, chi.URLParam(r, "sessionId"))
	if !ok {
		return zero, false
	}
	if !cs.ProjectID.Valid || cs.Status != "active" || uuidToString(cs.CreatorID) != uid {
		writeError(w, 403, "active project chat required")
		return zero, false
	}
	if !h.requireChatProjectVisible(w, r, ws, cs.ProjectID, cs.AgentID) {
		return zero, false
	}
	b, err := service.ResolveChatDirectory(r.Context(), h.Queries, cs)
	if err != nil {
		reason := "project directory unavailable or changed"
		if err == service.ErrChatOffline || err == service.ErrChatDevice {
			reason = err.Error()
		}
		writeError(w, 409, reason)
		return zero, false
	}
	rt, err := h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{ID: b.Runtime, WorkspaceID: cs.WorkspaceID})
	if err != nil || rt.OwnerID != cs.CreatorID {
		writeError(w, 403, "device owner required")
		return zero, false
	}
	return b, true
}

func (h *Handler) PreviewChatFile(w http.ResponseWriter, r *http.Request) {
	var input struct {
		File string `json:"file"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.File != "" && !fs.ValidPath(input.File) {
		writeError(w, 400, "invalid relative path")
		return
	}
	b, ok := h.previewBinding(w, r)
	if !ok {
		return
	}
	key := uuidToString(b.Runtime)
	p := &pendingPreview{
		request: protocol.ChatPreview{
			ID: uuidToString(dbid.NewV7()), DaemonID: b.Daemon, ProjectID: uuidToString(b.Project),
			Directory: b.Path, File: input.File, OwnerInPlace: !projectpermit.SignedPolicy() && b.OwnerDirectory(),
		},
		result: make(chan protocol.ChatPreviewResult, 1),
	}
	if _, loaded := h.chatPreviews.LoadOrStore(key, p); loaded {
		writeError(w, 409, "device preview busy")
		return
	}
	defer h.chatPreviews.CompareAndDelete(key, p)
	select {
	case <-r.Context().Done():
		return
	case <-time.After(45 * time.Second):
		writeError(w, 504, "device did not respond")
	case result := <-p.result:
		current, ok := h.previewBinding(w, r)
		if !ok {
			return
		}
		if b != current {
			writeError(w, 409, "project directory changed")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, result)
	}
}

func (h *Handler) ReportChatPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "runtimeId")
	rt, ok := h.requireDaemonRuntimeAccess(w, r, id)
	if !ok {
		return
	}
	value, ok := h.chatPreviews.Load(uuidToString(rt.ID))
	if !ok {
		writeError(w, 404, "expired request")
		return
	}
	p := value.(*pendingPreview)
	if p.request.ID != chi.URLParam(r, "requestId") || p.request.DaemonID != rt.DaemonID.String {
		writeError(w, 404, "expired request")
		return
	}
	var result protocol.ChatPreviewResult
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&result) != nil || len(result.Text) > 65536 {
		writeError(w, 400, "invalid preview")
		return
	}
	select {
	case p.result <- result:
		w.WriteHeader(204)
	default:
		writeError(w, 409, "already answered")
	}
}
