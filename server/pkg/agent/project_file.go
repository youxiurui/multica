package agent

import "encoding/json"

type ProjectFileRequest struct {
	ThreadID, TurnID, CallID, Tool string
	Arguments                      struct{ Operation, Path, Reason, Text string }
}

func projectFileTools() []any {
	return []any{map[string]any{
		"name":        "project_external_file",
		"description": "Request one approved text file operation. For read, supply empty text. For append, supply the exact nonempty text to add.",
		"inputSchema": map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"operation": map[string]any{"type": "string", "enum": []string{"read", "append"}},
				"path":      map[string]string{"type": "string"},
				"reason":    map[string]string{"type": "string"},
				"text":      map[string]string{"type": "string"},
			},
			"required": []string{"operation", "path", "reason", "text"},
		},
	}}
}
func (c *codexClient) projectFileResult(raw json.RawMessage) any {
	var req ProjectFileRequest
	valid := func() bool {
		return req.ThreadID != "" && req.TurnID != "" && req.ThreadID == c.getThreadID() && req.TurnID == c.activeTurnID()
	}
	success, text := false, "External file access unavailable"
	if json.Unmarshal(raw, &req) == nil && req.Tool == "project_external_file" && req.CallID != "" && valid() {
		if result, err := c.cfg.ProjectFile(req, valid); err == nil && valid() {
			success, text = true, result
		}
	}
	return map[string]any{"success": success, "contentItems": []any{map[string]string{"type": "inputText", "text": text}}}
}
