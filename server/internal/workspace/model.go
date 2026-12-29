package workspace

type File struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId"`
	RunID          string `json:"runId,omitempty"`
	Name           string `json:"name"`
	WorkspacePath  string `json:"workspacePath,omitempty"`
	Path           string `json:"-"`
	Size           int64  `json:"size"`
	Kind           string `json:"kind"`
	Checksum       string `json:"checksum"`
	Before         string `json:"before,omitempty"`
	Created        string `json:"created"`
}
