package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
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
	// LocalService cannot read a program inside somebody's profile.
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(strings.ToLower(exe), strings.ToLower(home)+`\`) {
		return fmt.Errorf("后台服务读不到用户目录里的程序。请把整个 Alcove 文件夹复制到 %s 之类的公共位置，再从那里安装", filepath.Join(os.Getenv("ProgramFiles"), "Alcove"))
	}
	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("请在管理员终端里执行：%w", err)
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
	err = windows.CreateDirectory(path, &attrs)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// Left by an earlier install.
		err = ownedByAdmins(dir)
	}
	if err != nil {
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
	if err = s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if err = s.Start(); err != nil {
		return err
	}
	fmt.Println("已安装并启动服务 " + serviceName)
	return nil
}

// ownedByAdmins refuses a service folder somebody else could have prepared:
// any user may create folders in ProgramData.
func ownedByAdmins(dir string) error {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid) {
		return nil
	}
	// Some policies make the elevated user the owner instead.
	if me, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && owner.Equals(me.User.Sid) {
		return nil
	}
	return errors.New("目录已存在，而且不属于管理员，请先检查它")
}

func withService(access uint32, do func(*mgr.Service) error) error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, access)
	if err != nil {
		return err
	}
	s := &mgr.Service{Name: serviceName, Handle: h}
	defer s.Close()
	return do(s)
}

// hostServiceState reports whether the service is installed and its state.
func hostServiceState() (bool, string) {
	state := "没有在运行"
	err := withService(windows.SERVICE_QUERY_STATUS, func(s *mgr.Service) error {
		st, err := s.Query()
		if err == nil && st.State == svc.Running {
			state = "正在运行"
		}
		return nil
	})
	return err == nil, state
}

// uninstallHostService stops and deletes the service; its data stays in
// ProgramData.
func uninstallHostService() error {
	err := withService(windows.SERVICE_QUERY_STATUS|windows.SERVICE_STOP|windows.DELETE, func(s *mgr.Service) error {
		if st, err := s.Query(); err != nil {
			return err
		} else if st.State != svc.Stopped {
			if _, err = s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
				return err
			}
			for range 60 {
				if st, err = s.Query(); err != nil || st.State == svc.Stopped {
					break
				}
				time.Sleep(500 * time.Millisecond)
			}
			if st.State != svc.Stopped {
				return errors.New("服务没有在 30 秒内停下，请稍后再试")
			}
		}
		return s.Delete()
	})
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return errors.New("没有安装后台服务")
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return errors.New("请在管理员终端里执行")
	}
	return err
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
	stopping := false
	for {
		select {
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				status <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending}
				status <- current
				stopping = true
				cancel()
			}
		case err := <-done:
			if err != nil {
				log.Print(err)
				return false, 1
			}
			if !stopping {
				// `alcove --host stop`: the recovery action starts it again.
				return false, 1
			}
			return false, 0
		}
	}
}
