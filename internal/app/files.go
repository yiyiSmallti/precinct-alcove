package app

import "github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"

// FilesSettings is how the file tree shows a workspace and what its files
// open in.
type FilesSettings struct {
	// ShowHidden shows files whose names start with a dot.
	ShowHidden bool `json:"showHidden,omitempty"`
	// NoFollowLinks keeps links to folders from opening in the tree.
	NoFollowLinks bool `json:"noFollowLinks,omitempty"`
	// HideIgnored leaves out what git ignores.
	HideIgnored bool `json:"hideIgnored,omitempty"`
	// Editors are the editors of 用…打开; none is fileops.BuiltinEditors.
	Editors []fileops.ExternalEditor `json:"editors,omitempty"`
	// DefaultEditor is the id of the one offered first; "" is the first.
	DefaultEditor string `json:"defaultEditor,omitempty"`
}
