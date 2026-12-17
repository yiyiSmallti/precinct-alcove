package mesh

import (
	"encoding/json"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

// The files and the Git history of a workspace, for the window of another
// desktop: what it shows goes through MethodTreeRead, which a read-only
// device may call, and every change through MethodTreeWrite. A device says it
// answers them with Snapshot.Trees.
const (
	MethodTreeRead  = "remote.tree.read"
	MethodTreeWrite = "remote.tree.write"
)

// What TreeRequest.Op asks for. Those of MethodTreeRead:
const (
	TreeList    = "list"    // a folder's entries
	TreeFile    = "file"    // a file's content, a piece at a time
	TreeSearch  = "search"  // the text of the files
	TreeFiles   = "files"   // the paths of all files
	TreeSymbols = "symbols" // functions, types and headings by name
	TreeLookup  = "lookup"  // where a name in a file is defined or used
	TreeStatus  = "status"  // what Git says of the files
	TreeHistory = "history" // a page of commits
	TreeRefs    = "refs"    // branches and tags
	TreeCommit  = "commit"  // what a commit changed
	TreeBlame   = "blame"   // the commit of each line of a file
)

// Those of MethodTreeWrite:
const (
	TreeSave      = "save"
	TreeNewFile   = "newFile"
	TreeNewFolder = "newFolder"
	TreeRename    = "rename"
	TreeMove      = "move"
	TreeCopy      = "copy"
	TreeTrash     = "trash"
	TreeUndo      = "undo"   // takes back the change Token names
	TreeForget    = "forget" // it will not be taken back
)

const (
	// MaxTreeFile is the largest file read from another device.
	MaxTreeFile = 64 << 20
	// TreePiece is how much of a file one answer carries.
	TreePiece = 1 << 20
)

// Codes of the errors the caller tells from others.
const (
	CodeTreeGone    = -32070 // the file is not there any more
	CodeTreeChanged = -32071 // the file is not as the caller last read it
)

// TreeRequest asks about the files of a workspace, or of a task with a
// checkout of its own. Paths are relative to that folder, with slashes; ""
// is the folder itself.
type TreeRequest struct {
	Op          string `json:"op"`
	WorkspaceID string `json:"workspaceId"`
	TaskID      string `json:"taskId,omitempty"`
	Path        string `json:"path,omitempty"`
	// To is the folder something is moved or copied to; Name the new name.
	To   string `json:"to,omitempty"`
	Name string `json:"name,omitempty"`
	// Have is the sum of the content the caller has: an answer that would
	// be the same says only so.
	Have   string `json:"have,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	// Data is what to save, over the content Base names; Force saves over
	// anything.
	Data  []byte `json:"data,omitempty"`
	Base  string `json:"base,omitempty"`
	Force bool   `json:"force,omitempty"`
	Token string `json:"token,omitempty"`

	Search  *fileops.SearchOptions     `json:"search,omitempty"`
	Query   string                     `json:"query,omitempty"`
	Uses    bool                       `json:"uses,omitempty"` // TreeLookup: all uses, not the definition
	Limit   int                        `json:"limit,omitempty"`
	History *githistory.HistoryOptions `json:"history,omitempty"`
	Depth   int                        `json:"depth,omitempty"`
}

// TreeResponse answers a TreeRequest; which field is set goes by its Op.
type TreeResponse struct {
	Same    bool                         `json:"same,omitempty"`
	Sum     string                       `json:"sum,omitempty"`
	Size    int64                        `json:"size,omitempty"`
	Data    []byte                       `json:"data,omitempty"`
	Entries []TreeEntry                  `json:"entries,omitempty"`
	Search  *fileops.SearchResult        `json:"search,omitempty"`
	Files   []string                     `json:"files,omitempty"`
	Cut     bool                         `json:"cut,omitempty"`
	Symbols []fileops.SymbolMatch        `json:"symbols,omitempty"`
	Lookup  json.RawMessage              `json:"lookup,omitempty"` // editorx.Lookup
	Status  *fileops.GitStatusData       `json:"status,omitempty"`
	History *TreeHistoryPage             `json:"history,omitempty"`
	Refs    []githistory.Ref             `json:"refs,omitempty"`
	Commit  *githistory.CommitDiffResult `json:"commit,omitempty"`
	Blame   *githistory.BlameResult      `json:"blame,omitempty"`
	// Path is where a changed item is now; Undo names the change to take it
	// back, "" when it cannot be.
	Path string `json:"path,omitempty"`
	Undo string `json:"undo,omitempty"`
}

// TreeEntry is one row of a folder.
type TreeEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir,omitempty"`
	Link bool   `json:"link,omitempty"`
}

// TreeHistoryPage is a page of commits and the Git operation left half done
// there, if any.
type TreeHistoryPage struct {
	*githistory.HistoryResult
	Operation   string `json:"operation,omitempty"`
	OperationID string `json:"operationId,omitempty"`
	Sequencer   bool   `json:"sequencer,omitempty"`
}
