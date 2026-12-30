package protocol

// ChatPreview is a one-shot read from a previously pinned project directory.
type ChatPreview struct {
	ID           string `json:"id"`
	DaemonID     string `json:"daemon_id"`
	ProjectID    string `json:"project_id"`
	Directory    string `json:"directory"`
	File         string `json:"file"`
	OwnerInPlace bool   `json:"owner_in_place,omitempty"`
}
type ChatPreviewResult struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
}
