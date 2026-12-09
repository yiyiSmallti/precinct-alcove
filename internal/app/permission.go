package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Executors' permission tiers (ADR 0018). A task carries its tier; its
// runtime runs at it, a process of its own when it is not the default, with
// ALCOVE_PERMISSION set for the adapter. The tier only ever narrows: an
// organization's cap (PRECINCT_PERMISSION_MAX from the owner's launch hook)
// and a read-only period bound it, and an executor that cannot keep to it
// runs at the nearest stricter tier it can.

// PermissionEnv is the variable that tells an adapter its tier.
const PermissionEnv = "ALCOVE_PERMISSION"

type permissionKey struct{}

// withPermission has the runtime opened under ctx run at tier.
func withPermission(ctx context.Context, tier string) context.Context {
	if tier == "" {
		return ctx
	}
	return context.WithValue(ctx, permissionKey{}, tier)
}

func permissionFrom(ctx context.Context) string {
	t, _ := ctx.Value(permissionKey{}).(string)
	return t
}

// effectivePermission is the tier a launch runs at: the one asked for,
// bounded by the organization's cap, and fitted to what the executor
// keeps to (readOnly: under ALCOVE_READ_ONLY; declared: its other tiers).
func effectivePermission(want, orgMax string, readOnly bool, declared []string, title string) (string, error) {
	tier := permission.Min(want, orgMax)
	got, ok := permission.Fit(tier, func(t string) bool {
		return t == permission.ReadOnly && readOnly || slices.Contains(declared, t)
	})
	if !ok {
		return "", fmt.Errorf("执行者 %s 做不到「%s」，没有拉起", title, permission.Labels[tier])
	}
	return got, nil
}

// indexPermissions are the tiers the built-in Index keeps to besides
// workspace and read-only.
var indexPermissions = []string{permission.Ask, permission.Full}

// RuntimePermission is the tier the runtime with id runs its tasks at, ""
// when no such runtime runs.
func (a *App) RuntimePermission(id string) string {
	for _, info := range a.Runtimes.List() {
		if info.ID == id {
			return permission.Norm(info.Key.Permission)
		}
	}
	return ""
}

// permissionOfKey is k's tier.
func permissionOfKey(k alrt.Key) string { return permission.Norm(k.Permission) }

// DefaultPermission is the tier new tasks get: Settings.DefaultPermission,
// never full (ADR 0018 决定 1).
func (a *App) DefaultPermission() string {
	st, _ := a.Settings()
	if t := permission.Norm(st.DefaultPermission); t != permission.Full {
		return t
	}
	return permission.Workspace
}

// taskPermission is the tier of a plugin's task.start asking for want: the
// default when it names none; why it is refused when it asks for more than
// the default, the tier of the user's own conversations it came from.
func (a *App) taskPermission(want string) (tier, why string) {
	def := a.DefaultPermission()
	if want == "" {
		return def, ""
	}
	if want != permission.Norm(want) {
		return "", fmt.Sprintf("permission %q 不是 read-only、ask、workspace、full 之一", want)
	}
	if permission.Stricter(def, want) {
		return "", fmt.Sprintf("子任务的权限不能比发起它的更宽：要「%s」，上限是「%s」", permission.Labels[want], permission.Labels[def])
	}
	return want, ""
}
