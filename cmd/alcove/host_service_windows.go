package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceName = "AlcoveHost"

func serviceData() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, serviceName)
}

func installHostService(exe string, dry bool) error {
	dir := serviceData()
	if dir == "" {
		return fmt.Errorf("无法定位 ProgramData")
	}
	if dry {
		fmt.Printf("%s · LocalService · %q --host --service · %s\n", serviceName, exe, dir)
		return nil
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	// A service must not run as LocalSystem or share an interactive user's
	// secrets. Create the data directory with a protected ACL from the start.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;LS)")
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: sd}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	if err = windows.CreateDirectory(path, &attrs); err != nil {
		return fmt.Errorf("无法创建私有服务目录 %s: %w", dir, err)
	}
	s, err := manager.CreateService(serviceName, exe, mgr.Config{
		DisplayName: "Alcove Host", StartType: mgr.StartAutomatic, ServiceStartName: `NT AUTHORITY\LocalService`,
	}, "--host", "--service")
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 10 * time.Second}}, 86400); err != nil {
		return err
	}
	return s.Start()
}

func runHostService() error { return svc.Run(serviceName, hostService{}) }

type hostService struct{}

func (hostService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// LocalService's profile can exceed the AF_UNIX path limit. Keep the
	// control socket in the short protected service directory as well.
	dir := serviceData()
	if dir == "" || os.Setenv("ALCOVE_DATA_DIR", dir) != nil || os.Setenv("TMP", dir) != nil || os.Setenv("TEMP", dir) != nil {
		return false, 1
	}
	done := make(chan error, 1)
	go func() { done <- runHost(ctx, true, false) }()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for {
		select {
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				status <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending}
				status <- current
				cancel()
			}
		case err := <-done:
			if err != nil {
				log.Print(err)
				return false, 1
			}
			return false, 0
		}
	}
}
