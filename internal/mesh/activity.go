package mesh

// 新完成 (the activity feed of ended turns). Its read state is the task's
// own Unread flag, the one Snapshot.Tasks carries, so a phone that reads
// either sees the same thing.
const (
	MethodActivityList  = "remote.activity.list"
	MethodActivityRead  = "remote.activity.read"
	MethodActivityClear = "remote.activity.clear"
)

// ActivityRequest is the parameter of the remote.activity methods.
type ActivityRequest struct {
	// WorkspaceID and TaskID name the task remote.activity.read marks read.
	WorkspaceID string `json:"workspaceId,omitempty"`
	TaskID      string `json:"taskId,omitempty"`
	// All, with remote.activity.read, marks every line read.
	All bool `json:"all,omitempty"`
	// IDs are the lines remote.activity.clear clears; Read clears every
	// line already read instead.
	IDs  []string `json:"ids,omitempty"`
	Read bool     `json:"read,omitempty"`
}
