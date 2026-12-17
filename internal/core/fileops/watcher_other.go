//go:build !darwin && !windows

package fileops

func newDirWatchBackend(onEvent func(dir string)) dirWatchBackend {
	return newPollWatchBackend(onEvent)
}
