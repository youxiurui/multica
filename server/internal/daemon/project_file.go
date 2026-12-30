package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func projectFile(task Task, device string, r agent.ProjectFileRequest, current func() bool, ask func(protocol.TaskInteraction) protocol.TaskDecision) (string, error) {
	a := r.Arguments
	if !(a.Operation == "read" && a.Text == "" || a.Operation == "append" && a.Text != "") {
		return "", projectpermit.ErrDenied
	}
	if r.ThreadID == "" || r.TurnID == "" || r.CallID == "" || !filepath.IsAbs(a.Path) || filepath.Clean(a.Path) != a.Path || strings.TrimSpace(a.Reason) == "" || len(a.Text) > 1024 || strings.ContainsRune(a.Text, 0) {
		return "", projectpermit.ErrDenied
	}
	op, detail := "read", "single read"
	if a.Text != "" {
		op, detail = "write", fmt.Sprintf("single append %q", a.Text)
	}
	valid := func() bool {
		if !projectpermit.SignedPolicy() {
			dir, err := findLocalDirectoryAssignment(task.ProjectResources, device)
			if err != nil || dir == nil || checkDirectoryClaim(task, device, dir) != nil {
				return false
			}
			// A project claim grants no external access on its own. Offer
			// individual visible files alongside the project for approval.
			parent := filepath.Dir(dir.RealPath)
			if parent == "/" || !strings.HasPrefix(a.Path, parent+"/") ||
				strings.HasPrefix(a.Path, dir.RealPath+"/") || strings.Contains(a.Path, "/.") {
				return false
			}
			return current()
		}
		p, e := projectpermit.Load(task.ChatSessionID)
		if e != nil || matchProjectPermit(task, device, p) != nil || strings.HasPrefix(a.Path, p.Path+"/") || !current() {
			return false
		}
		if op == "read" {
			return slices.Contains(p.ReadFiles, a.Path)
		}
		return slices.Contains(p.AppendFiles, a.Path)
	}
	if !valid() {
		return "", projectpermit.ErrDenied
	}
	data, _ := json.Marshal(map[string]any{"fileSystem": map[string][]string{op: {a.Path}}})
	req := protocol.TaskInteraction{Kind: "permissions", FileOnce: true, ThreadID: r.ThreadID, TurnID: r.TurnID, Detail: fmt.Sprintf("%s\nreason=%q", data, detail+" — "+a.Reason)}
	return approvedFile(a.Path, a.Text, func(identity string) bool {
		req.FileIdentity, req.FileCall = identity, r.CallID
		d := ask(req)
		return d.Decision == "execute_once" && len(d.Token) == 40 && valid()
	})
}
