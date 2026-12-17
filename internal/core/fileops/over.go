package fileops

// Ops makes the changes a Root makes somewhere else than on this computer's
// disk: in a workspace of another device.
type Ops interface {
	CreateFile(dir, name string) (Change, error)
	CreateDir(dir, name string) (Change, error)
	Rename(path, name string) (Change, error)
	Move(path, dir string) (Change, error)
	Copy(path, dir string) (Change, error)
	Trash(path string) (Change, error)
}

// Over is a Root whose changes ops makes.
func Over(ops Ops) *Root { return &Root{ops: ops} }
