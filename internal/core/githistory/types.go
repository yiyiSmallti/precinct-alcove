// Package githistory implements Git commit history, swimlane graph layout,
// commit diffs, commit mutations (checkout, create branch, cherry-pick, revert),
// and inline file blame for Alcove.
package githistory

import "time"

// DefaultLimit and MaxLimit bound one history page.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// RefCategory classifies a Git reference attached to a commit.
type RefCategory string

const (
	RefBranch       RefCategory = "branches"
	RefRemoteBranch RefCategory = "remote branches"
	RefTag          RefCategory = "tags"
	RefCommit       RefCategory = "commits"
)

// LaneColor identifies a semantic or rotating swimlane color.
type LaneColor int

const (
	ColorNone   LaneColor = -1
	ColorHead   LaneColor = 0
	ColorRemote LaneColor = 1
	ColorBase   LaneColor = 2
	ColorLane0  LaneColor = 3
	ColorLane1  LaneColor = 4
	ColorLane2  LaneColor = 5
	ColorLane3  LaneColor = 6
	ColorLane4  LaneColor = 7
	ColorLane5  LaneColor = 8
	ColorLane6  LaneColor = 9
	ColorLane7  LaneColor = 10
)

// lanePalette lists the rotating colors assigned to branches without a pinned semantic color.
var lanePalette = []LaneColor{
	ColorLane0, ColorLane1, ColorLane2, ColorLane3,
	ColorLane4, ColorLane5, ColorLane6, ColorLane7,
}

// Ref is a branch, remote branch, tag, or detached commit reference.
type Ref struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Revision     string      `json:"revision"`
	Category     RefCategory `json:"category"`
	Color        LaneColor   `json:"color"`
	WorktreePath string      `json:"worktreePath,omitempty"`
}

// Commit is one entry returned by git log.
type Commit struct {
	ID          string    `json:"id"`
	ShortID     string    `json:"shortId"`
	ParentIDs   []string  `json:"parentIds"`
	Subject     string    `json:"subject"`
	Message     string    `json:"message"`
	Author      string    `json:"author"`
	AuthorEmail string    `json:"authorEmail"`
	Timestamp   time.Time `json:"timestamp"`
	References  []Ref     `json:"references,omitempty"`
}

// FilterMode chooses which refs a history query walks from.
type FilterMode string

const (
	FilterAll  FilterMode = "all"
	FilterHead FilterMode = "head"
	FilterRefs FilterMode = "refs"
)

// HistoryOptions configures LoadHistory.
type HistoryOptions struct {
	Filter       FilterMode
	Refs         []string // full ref names (refs/heads/..., refs/remotes/..., refs/tags/...) when Filter == FilterRefs
	Query        string   // optional case-insensitive search across message, author, email, hash, and refs
	Limit        int
	Skip         int
	HistoryToken string // pins revisions across paginated requests
}

// HistoryResult is one page of commit history.
type HistoryResult struct {
	Items          []Commit   `json:"items"`
	CurrentRef     *Ref       `json:"currentRef,omitempty"`
	RemoteRef      *Ref       `json:"remoteRef,omitempty"`
	HasMore        bool       `json:"hasMore"`
	Limit          int        `json:"limit"`
	Skip           int        `json:"skip"`
	Filter         FilterMode `json:"filter"`
	ResolvedRefs   []string   `json:"resolvedRefs,omitempty"`
	HistoryToken   string     `json:"historyToken,omitempty"`
	HistoryChanged bool       `json:"historyChanged,omitempty"`
}

// GraphNode is one active swimlane edge targeting a commit ID.
type GraphNode struct {
	ID    string
	Color LaneColor
}

// RowKind distinguishes HEAD from regular commits in the graph.
type RowKind string

const (
	RowHead RowKind = "HEAD"
	RowNode RowKind = "node"
)

// GraphRow holds a commit together with its computed swimlanes for rendering.
type GraphRow struct {
	Commit      Commit
	InputLanes  []GraphNode
	OutputLanes []GraphNode
	Kind        RowKind
	LaneIndex   int
	NodeColor   LaneColor
	IsMerge     bool
}

// GraphState carries incremental swimlane state across appended pages.
type GraphState struct {
	ColorIndex int
	Frontier   []GraphNode
}

// CommitFileDiff is one changed file inside a commit diff.
type CommitFileDiff struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Status  string `json:"status"` // added, modified, deleted, renamed
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
	TooBig  bool   `json:"tooBig,omitempty"`
	Text    string `json:"text,omitempty"`
}

// CommitDiffResult is the parsed diff of a single commit against its first parent (or empty tree for root).
type CommitDiffResult struct {
	CommitOID string           `json:"commitOid"`
	ParentOID string           `json:"parentOid,omitempty"`
	ShortOID  string           `json:"shortOid"`
	BaseShort string           `json:"baseShort"`
	Files     []CommitFileDiff `json:"files"`
}

// ActionOutcome classifies the result of a commit mutation.
type ActionOutcome string

const (
	OutcomeLanded            ActionOutcome = "landed"
	OutcomeLandedWithWarning ActionOutcome = "landed-with-warning"
	OutcomeConflicted        ActionOutcome = "conflicted"
	OutcomeEmpty             ActionOutcome = "empty"
	OutcomeRefused           ActionOutcome = "refused"
)

// ActionResult reports what a checkout, create-branch, cherry-pick, or revert did.
type ActionResult struct {
	Outcome  ActionOutcome `json:"outcome"`
	CommitID string        `json:"commitId,omitempty"`
	Branch   string        `json:"branch,omitempty"`
	Message  string        `json:"message,omitempty"`
}

// BlameKind describes the availability of inline git blame for a file.
type BlameKind string

const (
	BlameReady       BlameKind = "ready"
	BlameUntracked   BlameKind = "untracked"
	BlameTooLarge    BlameKind = "too-large"
	BlameUnavailable BlameKind = "unavailable"
)

// BlameCommit holds deduplicated metadata for a commit referenced by git blame.
type BlameCommit struct {
	OID         string `json:"oid"`
	ShortOID    string `json:"shortOid"`
	Author      string `json:"author"`
	AuthorEmail string `json:"authorEmail,omitempty"`
	AuthorTime  int64  `json:"authorTime"` // Unix timestamp in seconds
	Summary     string `json:"summary"`
}

// BlameLine maps a 1-based line in the current file to either a commit or uncommitted edits.
type BlameLine struct {
	Line        int  `json:"line"`
	Uncommitted bool `json:"uncommitted,omitempty"`
	CommitIndex int  `json:"commitIndex"` // -1 when Uncommitted is true
}

// BlameResult is the complete inline blame response for a file.
type BlameResult struct {
	Kind    BlameKind     `json:"kind"`
	HeadOID string        `json:"headOid,omitempty"`
	Commits []BlameCommit `json:"commits,omitempty"`
	Lines   []BlameLine   `json:"lines,omitempty"`
}
