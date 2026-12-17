package bots

// TemplateEvent is an automation a template suggests that starts on an event.
// It names no repository, team or token: those are the owner's to fill in, and
// the rule is made on this device like any other.
type TemplateEvent struct {
	Event string // as the app's rules name it
	When  string
	Task  string
	// Prompt is what the bot does about one event.
	Prompt string
}

const reportOnly = "只在这里汇报结论和建议，未经主人同意不要评论、修改或合并。"

// templateEvents are kept by the template's name.
var templateEvents = map[string]TemplateEvent{
	"议题分诊": {"github.issue_opened", "GitHub 有新议题时", "分诊新议题", "仓库里来了一条新议题。查找重复项，判断类型、影响和缺失的复现信息，建议标签和负责人。" + reportOnly},
	"代码评审": {"github.pr_opened", "GitHub 有新 PR 时", "评审新 PR", "仓库里来了一个新 PR。对照需求审阅差异，按严重性列出缺陷、文件位置、影响和缺少的测试。" + reportOnly},
	"故障复现": {"linear.assigned", "Linear 问题指派给我时", "复现指派给我的问题", "有一个 Linear 问题指派给了主人。若是缺陷，写出最小复现步骤并找出起因，附上证据。" + reportOnly},
	"更新说明": {"github.tag", "GitHub 推送标签时", "起草这个版本的更新说明", "仓库推送了一个新标签。对照上一个标签整理用户能感知的改动，分成新功能、修复和升级注意事项。" + reportOnly},
	"构建排障": {"github.ci_failed", "GitHub CI 失败时", "排查失败的检查", "仓库有一次检查失败。找到日志里第一处有效错误，判断是环境抖动还是代码回归，给出起因提交、复现命令和最小修复。" + reportOnly},
	"缺陷接收": {"github.issue_opened", "GitHub 有新议题时", "整理新报告", "仓库里来了一条新议题。若是缺陷报告，整理环境、操作、预期和实际，列出阻碍复现的缺失信息，并起草追问。" + reportOnly},
	"部署观察": {"github.pr_merged", "GitHub PR 合并时", "观察这次合并的部署", "仓库合并了一个 PR。对照合并前后的版本、错误率和延迟，圈出异常时间窗，给出是否需要回滚的依据。" + reportOnly},
	"需求草拟": {"linear.mentioned", "Linear 里提及我时", "整理提及我的讨论", "有人在 Linear 里提及了主人。概括讨论和对方要的答复，列出范围、待定问题和建议回复。" + reportOnly},
}

// EventRule is the event the template suggests starting on, if it has one.
func (t Template) EventRule() (TemplateEvent, bool) {
	e, ok := templateEvents[t.Name]
	return e, ok
}
