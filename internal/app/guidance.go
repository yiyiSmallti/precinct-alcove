package app

import (
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// OnboardingSettings persists first-launch wizard progress and setup-guide visibility.
type OnboardingSettings struct {
	// Started is set when the wizard opened by itself: quitting halfway
	// resumes it at Step, whatever was set up by then.
	Started bool `json:"started,omitempty"`
	// Completed and Skipped end the wizard for good.
	Completed bool `json:"completed,omitempty"`
	Skipped   bool `json:"skipped,omitempty"`
	// LastStep is the old five-step wizard's step number (0-4), kept so
	// settings written before the three-step wizard resume on the step
	// they were on. New settings leave it 0 and use Step.
	LastStep int `json:"lastStep,omitempty"`
	// Step is the current wizard's step id (one of the checklist ids below);
	// empty for old settings whose LastStep still needs mapping.
	Step           SetupGuideStepID `json:"step,omitempty"`
	CompletedAt    string           `json:"completedAt,omitempty"`
	GuideDismissed bool             `json:"guideDismissed,omitempty"`
	// Reviewed are the checklist items the user looked at and left as they
	// were: a default one is happy with is done too.
	Reviewed []SetupGuideStepID `json:"reviewed,omitempty"`
}

// Review returns o with step marked as looked at.
func (o OnboardingSettings) Review(step SetupGuideStepID) OnboardingSettings {
	if !slices.Contains(o.Reviewed, step) {
		o.Reviewed = append(slices.Clone(o.Reviewed), step)
	}
	return o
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

// NotificationsOn reports whether desktop notifications are enabled: both
// the legacy switch and the detailed notification settings must allow them.
func (st Settings) NotificationsOn() bool {
	return (st.NotificationsEnabled == nil || *st.NotificationsEnabled) && st.Notifications.Resolve().Enabled
}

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

// ShouldShowOnboarding reports whether the first-launch wizard opens by
// itself: on an installation nothing was done with yet, or where it was
// left halfway.
func ShouldShowOnboarding(st Settings, projects, creds, tasks int) bool {
	switch o := st.Onboarding; {
	case o.Completed || o.Skipped:
		return false
	case o.Started:
		return true
	}
	return projects == 0 && creds == 0 && tasks == 0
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
	// Optional suggestions stay on the list without counting toward
	// completion.
	Optional bool
}

// SetupGuideInput carries live state used to compute setup checklist progress.
type SetupGuideInput struct {
	Settings        Settings
	CredentialCount int
	ProjectCount    int
	TaskCount       int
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
	ap, o := in.Settings.Appearance, in.Settings.Onboarding
	reviewed := func(id SetupGuideStepID) bool { return slices.Contains(o.Reviewed, id) }
	appearanceCustomized := ap.Mode != "" || ap.Accent != "" || ap.Zoom != 0 || ap.CodeFont != "" || reviewed(StepCustomizeAppearance)
	executorReady := strings.TrimSpace(in.Settings.DefaultRuntime) != "" || reviewed(StepChooseExecutor)
	notifDone := in.Settings.NotificationsEnabled != nil || reviewed(StepConfigureNotif)

	steps := []SetupGuideStep{
		{
			ID:          StepChooseExecutor,
			Section:     "setup",
			Title:       "选择默认执行者",
			Description: "新任务默认交给谁做：内置执行者，或这台电脑上已经就绪的其他执行者。",
			ActionLabel: "前往执行者设置",
			Done:        executorReady,
		},
		{
			ID:          StepConnectModel,
			Section:     "setup",
			Title:       "连接模型服务",
			Description: "填一个模型服务的密钥，内置执行者就能干活。密钥存在这台电脑的系统凭据库里。",
			ActionLabel: "配置模型服务",
			Done:        in.CredentialCount > 0,
		},
		{
			ID:          StepAddProject,
			Section:     "setup",
			Title:       "添加第一个项目文件夹",
			Description: "把常用的代码仓库或文件夹加进来，任务就在里面做。",
			ActionLabel: "添加项目…",
			Done:        in.ProjectCount > 0,
			Optional:    true,
		},
		{
			ID:          StepConfigureNotif,
			Section:     "setup",
			Title:       "配置桌面通知",
			Description: "有新消息、有事等你确认时用系统通知提醒你。",
			ActionLabel: "管理通知设置",
			Done:        notifDone,
		},
		{
			ID:          StepCustomizeAppearance,
			Section:     "setup",
			Title:       "个性化外观与主题",
			Description: "浅色、深色或跟随系统，再挑一个主题色和合适的缩放。",
			ActionLabel: "打开外观设置",
			Done:        appearanceCustomized,
		},
		{
			ID:          StepStartTask,
			Section:     "parallel",
			Title:       "发起第一个任务",
			Description: "说清楚要做什么，看它一步步做，需要你点头的地方会停下来问。",
			ActionLabel: "新建任务",
			Done:        in.TaskCount > 0,
		},
		{
			ID:          StepMultiProject,
			Section:     "parallel",
			Title:       "并行推进多个项目或任务",
			Description: "再加一个项目或多开一个任务，在看板里一起跟进。",
			ActionLabel: "查看任务看板",
			Done:        in.ProjectCount >= 2 || in.TaskCount >= 2,
		},
	}

	done, total := 0, 0
	var nextID SetupGuideStepID
	for _, st := range steps {
		if st.Optional {
			continue
		}
		total++
		if st.Done {
			done++
		} else if nextID == "" {
			nextID = st.ID
		}
	}
	if nextID == "" && len(steps) > 0 {
		nextID = steps[0].ID
	}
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
	// Body writes a shortcut as {K} or {⇧D}; the window fills in how this
	// platform writes it.
	Body string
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
					Body:  "所有项目的任务都在这里，等你处理的排在前面。",
				},
				{
					Title: "快捷命令面板",
					Body:  "按 {K} 可以搜索任务、切换项目，也能直接打开设置、引导和反馈。",
				},
			},
		},
		{
			ID:    "tip-workspace-home",
			Scope: "workspace-home",
			Steps: []ContextualTipStep{
				{
					Title: "每个任务自己选执行者和权限",
					Body:  "输入框下方可以换执行者、模型和权限；想让几个任务同时改代码，就让任务在自己的独立副本里做。",
				},
			},
		},
		{
			ID:    "tip-conversation-side",
			Scope: "conversation",
			Steps: []ContextualTipStep{
				{
					Title: "右侧辅助面板",
					Body:  "{⇧D} 看改动，{J} 开终端，{⇧B} 开浏览器，边聊边检查结果。",
				},
			},
		},
		{
			ID:    "tip-settings-updates",
			Scope: "settings-other",
			Steps: []ContextualTipStep{
				{
					Title: "更新听你的",
					Body:  "在「更新」里可以选稳定版或预发布、自动下载或只提示，还能等新版本发布几天后再装。",
				},
			},
		},
		{
			ID:    "tip-plugins",
			Scope: "plugins",
			Steps: []ContextualTipStep{
				{
					Title: "按需扩展能力",
					Body:  "插件给执行者添工具、给界面添面板。安装前会列出它要的权限，之后随时可以停用或卸载。",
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
