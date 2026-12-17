package computeruse

import "testing"

// Exercise PowerShell's runtime C# compilation without enumerating windows,
// requesting privileges or sending events. Negative PIDs cannot be targeted.
func TestComputerWindowsHelper(t *testing.T) {
	_, err := (Native{}).Run(t.Context(), Request{Tool: "list_windows", Target: Application{PID: -1}})
	if err == nil || err.Error() != "无法访问目标，请检查窗口、权限级别和当前桌面" {
		t.Fatalf("Windows UI Automation helper did not reject invalid target: %v", err)
	}
}
