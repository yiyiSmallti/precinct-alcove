package mesh

// Optional desktop extensions. Older hosts omit Snapshot.DesktopEpoch.
// No local path or Git arguments are accepted for a task operation.
const (
	MethodDesktopSend     = "remote.desktop.send"
	MethodTaskMerge       = "remote.task.merge"
	MethodTaskDelete      = "remote.task.delete"
	MethodAttachmentChunk = "remote.attachment.chunk"
	AttachmentChunkSize   = 256 << 10
	MaxAttachmentSize     = 128 << 20
)

type DesktopSend struct {
	Epoch  string          `json:"epoch"`
	ID     string          `json:"id"`
	Prompt TaskSendRequest `json:"prompt"`
}

type TaskMutation struct {
	WorkspaceID string `json:"workspaceId"`
	TaskID      string `json:"taskId"`
	Confirmed   bool   `json:"confirmed"`
	Discard     bool   `json:"discard,omitempty"`
}

type AttachmentChunk struct {
	Name   string `json:"name,omitempty"`
	Token  string `json:"token,omitempty"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
	Final  bool   `json:"final,omitempty"`
}

type AttachmentReceipt struct {
	Token string `json:"token,omitempty"`
	Path  string `json:"path,omitempty"`
}
