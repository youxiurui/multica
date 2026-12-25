package protocol

// TaskInteraction only carries the information needed for one decision.
// Poll with the opaque token alone after the initial request.
type TaskInteraction struct {
	Token   string   `json:"token,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Options []string `json:"options,omitempty"`
	// Older daemons only send Browser for reads. Use a separate field so
	// older backends fall back to one-shot prompts for automation calls.
	Browser           *BrowserCall `json:"browser,omitempty"`
	BrowserAutomation *BrowserCall `json:"browser_automation,omitempty"`
}

type TaskDecision struct {
	Token    string `json:"token,omitempty"`
	Decision string `json:"decision,omitempty"`
	Answer   string `json:"answer,omitempty"`
}
