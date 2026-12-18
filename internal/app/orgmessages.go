package app

import (
	"errors"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// What a member reads when an organization workspace cannot run here. The
// shell translates whole sentences only, so the fixed ones stay fixed; the
// organization's own reason and an executor's name are the only parts that
// vary. Never the plugin's package name, an organization ID or the hook's
// raw error: those go to the plugin log.
const (
	msgOrgHookFailed = "组织插件没能确认这个组织工作区能不能运行。请检查网络后重试；一直不行就联系组织管理员。"
	msgOrgHookSilent = "组织插件没有回应，暂时确认不了这个组织工作区能不能运行。请检查网络后重试；一直不行就联系组织管理员。"
	msgOrgPluginGone = "这是组织工作区，但本机已经没有组织插件了。请重新安装组织插件，或移除这个工作区。"
	msgOrgNoRoute    = "这台设备还没拿到组织的模型通道。设备还在等批准的话，请等组织管理员批准；已经批准的话，请检查网络后重试，一直不行就联系组织管理员。"
)

// orgRefusal is an organization workspace's launch gate saying no: the
// message is the member's to read.
type orgRefusal string

func (e orgRefusal) Error() string { return string(e) }

// orgBlockedWhy is the one wording of an organization's own refusal
// (PRECINCT_ORG_BLOCKED), whichever entry hits it.
func orgBlockedWhy(why string) string {
	return orgBlockedPrefix + strings.TrimPrefix(why, orgBlockedPrefix)
}

// orgBlockedPrefix opens every refusal of the organization's own; the
// plugin may already have put it on the reason it gives.
const orgBlockedPrefix = "组织暂不允许在本机运行："

// OrgBlockedReason is the organization's reason without orgBlockedPrefix,
// for the window to put in its own sentence.
func OrgBlockedReason(why string) string { return strings.TrimPrefix(why, orgBlockedPrefix) }

// readOnlyRefusal is why an executor that cannot keep to read-only does not
// start in an organization workspace while another place holds its write
// permission.
func readOnlyRefusal(title string) string {
	return "执行者「" + title + "」做不到只读。组织工作区现在只读（写入权在别处），请换一个能只读的执行者，比如 Index。"
}

// executorTitle is the name the member knows an executor by, as the
// runtime picker has it: the legacy kind is 旧版 Index, a native mode says
// 本机.
func executorTitle(kind, title, mode string) string {
	switch alrt.NormalizeKind(kind) {
	case alrt.KindIndex:
		return "Index"
	case "dsh":
		return "旧版 Index"
	}
	if title == "" {
		title = kind
	}
	if mode == "native" {
		return strings.TrimSuffix(title, "（本机）") + " · 本机"
	}
	return title
}

// orgNativeRefusal is why a native executor does not start in an
// organization workspace: its model calls would bypass the organization's
// gateway (no redaction, no audit). It names the executors that would run
// here instead.
func (a *App) orgNativeRefusal() string {
	var names []string
	for _, p := range a.Runtimes.Providers() {
		if p.Ready && p.Mode != "native" {
			names = append(names, executorTitle(p.Kind, p.Title, p.Mode))
		}
	}
	msg := "组织工作区的模型调用要经过组织网关，本机模式不支持。"
	switch len(names) {
	case 0:
		return msg + "请在运行时设置里装好一个托管模式的执行者再试。"
	case 1:
		return msg + "请换用 " + names[0] + "。"
	}
	return msg + "请换用 " + strings.Join(names[:len(names)-1], "、") + " 或 " + names[len(names)-1] + "。"
}

// noWorktree is why a workspace a plugin holds cannot grow a separate copy:
// the owner keeps its files in step, and a copy would fall out of it.
func noWorktree(w *workspace.Workspace) error {
	if w.OwnerName() == CloisterOwner {
		return errors.New("组织工作区的文件由组织同步管理，不能用独立副本")
	}
	return errors.New("挂载的工作区不能用独立副本")
}
