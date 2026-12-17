package termdaemon

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os/exec"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func socketName() (string, func(), error) {
	return "alcove-pty-" + rand.Text(), func() {}, nil
}
func dial(ctx context.Context, name string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, name)
}
func detach(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
	return nil
}

func endpointGone(err error) bool { return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) }
