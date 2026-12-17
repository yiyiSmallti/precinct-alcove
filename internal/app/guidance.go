package app

import (
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// OnboardingSettings persists first-launch wizard progress and setup-guide visibility.
type OnboardingSettings struct {
	Completed      bool   `json:"completed,omitempty"`
	Skipped        bool   `json:"skipped,omitempty"`
	LastStep       int    `json:"lastStep,omitempty"`
	CompletedAt    string `json:"completedAt,omitempty"`
	GuideDismissed bool   `json:"guideDismissed,omitempty"`
}

// TipsSettings persists contextual tip preferences.
type TipsSettings struct {
	Disabled  bool     `json:"disabled,omitempty"`
	Dismissed []string `json:"dismissed,omitempty"`
}

// IsDismissed reports whether tipID has been dismissed by the user.
func (t TipsSettings) IsDismissed(tipID string) bool {
	return slices.Contains(t.Dismissed, tipID)
}

// WithDismissed returns a copy of TipsSettings with tipID recorded as dismissed.
func (t TipsSettings) WithDismissed(tipID string) TipsSettings {
	if tipID == "" || t.IsDismissed(tipID) {
		return t
	}
	next := t
	next.Dismissed = append(append([]string(nil), t.Dismissed...), tipID)
	return next
}

// NotificationsOn reports whether desktop notifications are enabled (default true).
func (st Settings) NotificationsOn() bool {
	return st.NotificationsEnabled == nil || *st.NotificationsEnabled
}

// BoolPtr returns a pointer to v (for tri-state bool settings).
func BoolPtr(v bool) *bool { return &v }

// EffectiveUpdateChannel returns the normalized release channel ("stable" or "prerelease").
func (st Settings) EffectiveUpdateChannel() string {
	return update.NormalizeChannel(st.UpdateChannel)
}

// EffectiveUpdateMode returns the normalized automatic update mode ("auto", "notify", or "off").
func (st Settings) EffectiveUpdateMode() string {
	return update.NormalizeMode(st.UpdateMode, st.ManualUpdates)
}

// EffectiveUpdateDelayDays returns the normalized update delay in days.
func (st Settings) EffectiveUpdateDelayDays() int {
	return update.NormalizeDelayDays(st.UpdateDelayDays)
}

// ShouldShowOnboarding reports whether the first-launch wizard should open automatically.
// Existing installs that already configured a project or credential are not interrupted.
func ShouldShowOnboarding(st Settings, projectCount, credCount int) bool {
	if st.Onboarding.Completed || st.Onboarding.Skipped {
		return false
	}
	return projectCount == 0 && credCount == 0
}

// SetupGuideStepID identifies one checklist item in the setup guide.
type SetupGuideStepID string

const (
	StepChooseExecutor      SetupGuideStepID = "choose-executor"
	StepConnectModel        SetupGuideStepID = "connect-model"
	StepAddProject          SetupGuideStepID = "add-project"
	StepStartTask           SetupGuideStepID = "start-task"
	StepConfigureNotif      SetupGuideStepID = "configure-notifications"
	StepCustomizeAppearance SetupGuideStepID = "customize-appearance"
	StepMultiProject        SetupGuideStepID = "multi-project"
)

// SetupGuideStep describes one item in the setup checklist.
type SetupGuideStep struct {
	ID          SetupGuideStepID
	Section     string // "setup" or "parallel"
	Title       string
	Description string
	ActionLabel string
	Done        bool
}

// SetupGuideInput carries live state used to compute setup checklist progress.
type SetupGuideInput struct {
	Settings           Settings
	CredentialCount    int
	ProjectCount       int
	TaskCount          int
	InstalledAgents    int
	NotificationsReady bool
}

// SetupGuideProgress is the evaluated setup checklist and completion metrics.
type SetupGuideProgress struct {
	Steps      []SetupGuideStep
	DoneCount  int
	TotalCount int
	Percent    int
	AllDone    bool
	NextStepID SetupGuideStepID
}

// EvaluateSetupGuide computes live setup checklist progress from real Alcove state.
func EvaluateSetupGuide(in SetupGuideInput) SetupGuideProgress {
	ap := in.Settings.Appearance
	appearanceCustomized := ap.Mode != "" || ap.Accent != "" || ap.Zoom != 0 || ap.CodeFont != ""
	executorReady := strings.TrimSpace(in.Settings.DefaultRuntime) != "" || in.InstalledAgents > 0 || in.Settings.Onboarding.Completed
	notifDone := in.Settings.NotificationsEnabled != nil || in.NotificationsReady

	steps := []SetupGuideStep{
		{
			ID:          StepChooseExecutor,
			Section:     "setup",
			Title:       "选择默认执行者",
			Description: "检测本机已安装的编码代理，或使用内置 Index 执行日常与开发任务。",
			ActionLabel: "前往执行者设置",
			Done:        executorReady,
		},
		{
			ID:          StepConnectModel,
			Section:     "setup",
			Title:       "连接模型服务",
			Description: "添加你的模型服务密钥或兼容网关，凭据会加密保存在本机系统钥匙串中。",
			ActionLabel: "配置模型服务",
			Done:        in.CredentialCount > 0,
		},
		{
			ID:          StepAddProject,
			Section:     "setup",
			Title:       "添加第一个项目文件夹",
			Description: "把常用代码仓库或工作目录添加到 Alcove，方便随时发起隔离任务。",
			ActionLabel: "添加项目…",
			Done:        in.ProjectCount > 0,
		},
		{
			ID:          StepConfigureNotif,
			Section:     "setup",
			Title:       "配置桌面通知",
			Description: "任务完成、需要确认或出现异常时及时提醒，切走窗口也不会错过。",
			ActionLabel: "管理通知设置",
			Done:        notifDone,
		},
		{
			ID:          StepCustomizeAppearance,
			Section:     "setup",
			Title:       "个性化外观与主题",
			Description: "选择浅色、深色或跟随系统，搭配你喜欢的主题色与界面缩放比例。",
			ActionLabel: "打开外观设置",
			Done:        appearanceCustomized,
		},
		{
			ID:          StepStartTask,
			Section:     "parallel",
			Title:       "发起第一个任务",
			Description: "在项目中描述目标，体验对话、工具执行、审批确认与改动审查完整流程。",
			ActionLabel: "新建任务",
			Done:        in.TaskCount > 0,
		},
		{
			ID:          StepMultiProject,
			Section:     "parallel",
			Title:       "并行推进多个项目或任务",
			Description: "添加多个项目或在看板中同时跟进多个任务，高效切换不同工作流。",
			ActionLabel: "查看任务看板",
			Done:        in.ProjectCount >= 2 || in.TaskCount >= 2,
		},
	}

	done := 0
	var nextID SetupGuideStepID
	for _, st := range steps {
		if st.Done {
			done++
		} else if nextID == "" {
			nextID = st.ID
		}
	}
	if nextID == "" && len(steps) > 0 {
		nextID = steps[0].ID
	}
	total := len(steps)
	pct := 0
	if total > 0 {
		pct = done * 100 / total
	}
	return SetupGuideProgress{
		Steps:      steps,
		DoneCount:  done,
		TotalCount: total,
		Percent:    pct,
		AllDone:    total > 0 && done == total,
		NextStepID: nextID,
	}
}

// ContextualTipStep is one step in a contextual tip or mini-tour.
type ContextualTipStep struct {
	Title string
	Body  string
}

// ContextualTip defines a dismissible, context-sensitive tip for a screen.
type ContextualTip struct {
	ID    string
	Scope string // "tasks", "workspace-home", "conversation", "settings-other", "plugins"
	Steps []ContextualTipStep
}

// ContextualTips returns all built-in contextual tips in priority order.
func ContextualTips() []ContextualTip {
	return []ContextualTip{
		{
			ID:    "tip-tasks-board",
			Scope: "tasks",
			Steps: []ContextualTipStep{
				{
					Title: "全局任务看板",
					Body:  "在这里可以集中查看所有工作区的任务状态，右上角可在看板和列表视图间切换。",
				},
				{
					Title: "快捷命令面板",
					Body:  "按 ⌘K（Windows 为 Ctrl+K）可快速搜索任务、切换项目，或直达设置与引导清单。",
				},
			},
		},
		{
			ID:    "tip-workspace-home",
			Scope: "workspace-home",
			Steps: []ContextualTipStep{
				{
					Title: "按任务灵活选择执行者与权限",
					Body:  "输入框下方可以切换执行者、模型与权限级别；需要并行修改代码时，可为任务开启独立分支文件夹。",
				},
			},
		},
		{
			ID:    "tip-conversation-side",
			Scope: "conversation",
			Steps: []ContextualTipStep{
				{
					Title: "右侧辅助面板",
					Body:  "使用快捷键可快速打开文件改动、内置终端与内置浏览器，边对话边验证结果。",
				},
			},
		},
		{
			ID:    "tip-settings-updates",
			Scope: "settings-other",
			Steps: []ContextualTipStep{
				{
					Title: "可控的更新策略",
					Body:  "可以在「更新」里切换稳定版或预发布渠道、选择自动下载或仅提示，并设置更新延迟天数。",
				},
			},
		},
		{
			ID:    "tip-plugins",
			Scope: "plugins",
			Steps: []ContextualTipStep{
				{
					Title: "按需扩展能力",
					Body:  "插件可为执行者补充工具和界面面板，权限在安装时明确声明，也可以随时在设置中停用或卸载。",
				},
			},
		},
	}
}

// MatchContextualTip returns the first undismissed tip for scope, or nil when
// tips are disabled or none applies.
func MatchContextualTip(scope string, tips TipsSettings) *ContextualTip {
	if tips.Disabled || scope == "" {
		return nil
	}
	for _, tip := range ContextualTips() {
		if tip.Scope == scope && !tips.IsDismissed(tip.ID) {
			cp := tip
			return &cp
		}
	}
	return nil
}
