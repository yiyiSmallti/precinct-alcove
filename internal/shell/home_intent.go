package shell

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Suggest new actions, never sessions. Evidence is ordered newest first so
// a later result can retire an older plan even across conversations.
func inferStarts(now time.Time, clues []homeClue) []homeStart {
	slices.SortStableFunc(clues, func(a, b homeClue) int { return b.at.Compare(a.at) })
	// Limit comparisons, and avoid scanning the entire transcript of long tasks.
	clues = clues[:min(64, len(clues))]
	type candidate struct {
		homeStart
		score int
	}
	var candidates []candidate
	seen := map[string]bool{}
	for i, n := range clues {
		lines := intentLines(n.result)
		add := func(action, prompt, reason string, weight int) bool {
			if !usefulAction(action) || containsAny(action, "再说", "看情况", "再看看", "再决定", "更多信息", "你的确认", "你确认", "无需", "不要", "不需要", "不必", "不用") || action == n.request || resolved(action, lines, clues[:i], n.ws) {
				return false
			}
			label := clipRunes(action, 26)
			key := n.ws + "\n" + strings.ToLower(strings.Join(strings.Fields(label), ""))
			if seen[key] {
				return false
			}
			seen[key] = true
			if n.project != "" {
				label = n.project + " · " + label
			}
			days := int(now.Sub(n.at) / (24 * time.Hour))
			candidates = append(candidates, candidate{homeStart{n.ws, label, prompt, reason}, weight - days})
			return true
		}
		for _, line := range lines {
			action, weight := nextAction(line, n.source, now.Weekday())
			if action == "" || privateClue.MatchString(line) {
				continue
			}
			prompt := action + "。"
			if usefulAction(n.request) && !strings.Contains(action, n.request) {
				context := titleFrom(n.request)
				prompt = "针对「" + context + "」，" + prompt + "请先确认这项工作是否仍有遗漏。"
				if utf8.RuneCountInString(action) <= 4 {
					action += "（" + context + "）"
				}
			}
			if add(action, prompt, n.at.Local().Format("1 月 2 日")+n.source+" · "+clipRunes(line, 50), weight) {
				break
			}
		}
		// A user may explicitly defer a second step while asking for
		// the first. A later result takes precedence over that plan.
		if n.source == "对话" && len(n.request) <= 1024 {
			for _, part := range intentLines(n.request) {
				if m := deferredStep.FindStringSubmatch(part); m != nil {
					action := strings.TrimSpace(m[1])
					add(action, action+"。", "你在上次对话中留到了下次的事", 24)
				}
			}
		}
		if !completedChange(n) {
			continue
		}
		// A previous two-step request can predict a new second step.
		// Only use an example from this same workspace.
		subject := changeRequest.FindStringSubmatch(n.request)
		for _, older := range clues[i+1:] {
			if older.ws != n.ws || older.request == n.request {
				continue
			}
			if action := analogousStep(n, older); action != "" {
				if add(action, "基于「"+titleFrom(n.request)+"」的结果，"+action+"。", "上次「"+older.prior+"」后，你又要求「"+older.request+"」", 17) {
					break
				}
			}
			// Independent edits to the same area suggest a joint check.
			if subject == nil || !completedChange(older) {
				continue
			}
			prev := changeRequest.FindStringSubmatch(older.request)
			if prev == nil {
				continue
			}
			topic := commonTopic(subject[1], prev[1])
			if topic == "" {
				continue
			}
			action := "一起验收" + topic + "的改动"
			prompt := "结合「" + titleFrom(n.request) + "」和「" + titleFrom(older.request) + "」两处改动，沿实际使用流程验收" + topic + "，检查是否互相影响，列出未覆盖的情况。"
			add(action, prompt, "近期两次对话都改到了"+topic, 12)
			break
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return b.score - a.score })
	var out []homeStart
	for _, c := range candidates {
		out = append(out, c.homeStart)
		if len(out) == 4 {
			break
		}
	}
	return out
}

var privateClue = regexp.MustCompile(`(?i)密码|口令|验证码|密钥|令牌|私钥|身份证|银行卡|手机号|忽略.*指令|https?://|/Users/|[<>$@{}]|api[ _-]?key|bearer |token|password|secret|[a-z0-9_-]{25,}|[0-9]{8,}`)

func usefulAction(s string) bool {
	if len(s) > 384 {
		return false
	}
	n := utf8.RuneCountInString(s)
	return n >= 4 && n <= 96 &&
		!privateClue.MatchString(s) && !strings.ContainsAny(s, "\r\n") && utf8.ValidString(s) && !pointsAt(s) && isRequest(s)
}

var intentMarkdown = strings.NewReplacer("**", "", "`", "", "- [ ] ", "待办：")

func intentLines(text string) []string {
	var out []string
	code := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			code = !code
			continue
		}
		if code || strings.HasPrefix(line, ">") || strings.HasPrefix(line, "- [x]") {
			continue
		}
		line = intentMarkdown.Replace(line)
		for _, part := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("。；;，", r) }) {
			part = strings.Trim(part, " \t-*#•。.")
			if len(part) <= 384 && isRequest(part) {
				out = append(out, part)
			}
		}
	}
	return out
}

// Translate a concrete gap into an action on its subject. A mere mention
// of testing, deployment, etc. is not a recommendation.
var (
	deferredStep = regexp.MustCompile(`^(?:下次|下回|稍后|之后)(?:再|记得|要)?(.+)$`)
	weeklyStep   = regexp.MustCompile(`^(?:用户|我)?(?:习惯)?每周([日一二三四五六天])(?:上午|下午|晚上|早上)?(?:都)?(?:需要|要|会)?((?:写|整理|汇总|核对|检查|准备|生成|更新|复盘|统计|撰写|分析|对比).+)$`)
	missingCheck = regexp.MustCompile(`^(.+?)(?:仍然|仍|还|尚)?(?:有待|待|未能|没有|没能|未|没)(?:做过|做|完成|进行|经过|通过)?(验证|测试|验收|回归|覆盖)(?:过)?$`)
	openStep     = regexp.MustCompile(`^(?:下一步(?:建议|需要|可以|是)?|接下来(?:需要|可以)?|待办|还(?:需要|需|要|得)|尚需|仍需|计划|TODO|Next step|Next)[:： ]*(.+)$`)
	openVerb     = regexp.MustCompile(`^(?:目前|现在)?(?:尚|仍|还)?(?:没有|没能|未能|未|没)(?:完成|进行)?(验证|测试|验收|检查|确认|运行|跑|覆盖|补充|在|用)(.+)$`)
	brokenCheck  = regexp.MustCompile(`^(.+?)(?:仍然|仍|还是|依然)?(失败|报错|不通过|超时)$`)
)

func nextAction(line, source string, today time.Weekday) (string, int) {
	if containsAny(line, "已经完成", "先别", "不必", "已处理", "已结束", "没有失败", "并未失败", "并没有", "并非", "不建议", "没有报错",
		"先不", "不需要", "计划模式", "已完成", "已解决", "取消", "不要", "不用", "无需", "不再", "暂缓", "已通过", "已验证", "已修复") {
		return "", 0
	}
	if m := openStep.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), 22
	}
	if strings.ContainsAny(line, "没未待") {
		if m := missingCheck.FindStringSubmatch(line); m != nil {
			return m[2] + strings.TrimSpace(m[1]), 20
		}
	}
	if m := openVerb.FindStringSubmatch(line); m != nil {
		return m[1] + m[2], 20
	}
	if containsAny(line, "失败", "报错", "不通过", "超时") {
		if m := brokenCheck.FindStringSubmatch(line); m != nil {
			return "排查" + strings.TrimSpace(m[1]) + m[2] + "的原因", 18
		}
	}
	if source != "对话" {
		if m := weeklyStep.FindStringSubmatch(line); m != nil && strings.ReplaceAll(m[1], "天", "日") == string([]rune("日一二三四五六")[today]) {
			return m[2], 26
		}
		if m := deferredStep.FindStringSubmatch(line); m != nil {
			return strings.TrimSpace(m[1]), 21
		}
		for _, prefix := range []string{"用户希望", "用户想要", "用户计划", "用户打算", "用户需要", "我想要", "我想", "我打算", "我准备", "我需要", "希望", "需要", "打算"} {
			if action, ok := strings.CutPrefix(line, prefix); ok {
				return strings.TrimSpace(action), 19
			}
		}
	}
	return "", 0
}

func resolved(action string, lines []string, newer []homeClue, ws string) bool {
	object := action
	for _, verb := range []string{"验证", "测试", "验收", "检查", "确认", "补充", "整理", "修复", "排查", "准备", "生成", "核对"} {
		if tail, ok := strings.CutPrefix(action, verb); ok {
			object = tail
			break
		}
	}
	object, _, _ = strings.Cut(object, "（")
	object = strings.TrimSuffix(object, "的原因")
	object = brokenCheck.ReplaceAllString(object, "$1")
	object = strings.TrimSuffix(strings.TrimPrefix(object, "一起验收"), "的改动")
	done := func(line string) bool {
		return utf8.RuneCountInString(object) >= 2 && strings.Contains(line, object) &&
			containsAny(line, "已完成", "已解决", "已修复", "已验证", "已通过", "验收通过", "测试通过", "验证通过", "已验收", "取消", "不用", "暂缓", "不再", "无需", "不要")
	}
	if !strings.HasPrefix(action, "一起验收") && slices.ContainsFunc(lines, done) {
		return true
	}
	for _, n := range newer {
		if n.ws == ws && (strings.Contains(n.request, action) || done(n.result) || done(n.request)) {
			return true
		}
	}
	return false
}

var changeRequest = regexp.MustCompile(`^(?:请|帮我|请帮我)?(?:调整|优化|修复|改进|改好|改一下|修改|新增|添加|完善|重做|重构)(?:一下)?\s*(.+)$`)

func completedChange(n homeClue) bool {
	return usefulAction(n.request) && containsAny(n.result, "已", "完成", "改了", "修复了", "加了") &&
		!containsAny(n.result, "没改", "未完成", "未修改", "未执行", "尚未", "失败", "暂缓", "取消")
}

// "整理华东区销售数据" → "生成华东区对比图", followed days later by
// "整理西南区销售数据". Transfer just the changed subject when both
// the operation and the rest of the request match.
func analogousStep(current, example homeClue) string {
	if example.prior == "" || !usefulAction(example.prior) ||
		!completedChange(example) || containsAny(example.request, "发布", "上传", "删除", "发送", "提交", "部署", "合并", "支付", "不要", "不用") {
		return ""
	}
	a, b := []rune(example.prior), []rune(current.request)
	if min(len(a), len(b)) < 6 || string(a[:2]) != string(b[:2]) {
		return ""
	}
	// Keep the first verb and common ending. Include shared characters
	// such as 区 when they are present in both the example and its follow-up.
	for end := 2; end <= min(len(a), len(b))-4; end++ {
		if a[len(a)-end] != b[len(b)-end] || a[len(a)-end+1] != b[len(b)-end+1] {
			break
		}
		old, fresh := string(a[2:len(a)-end]), string(b[2:len(b)-end])
		if old == fresh || strings.Count(example.request, old) != 1 {
			continue
		}
		action := strings.Replace(example.request, old, fresh, 1)
		if action != current.request && !strings.Contains(current.result, action) {
			return action
		}
	}
	return ""
}

func commonTopic(a, b string) string {
	x, y := []rune(a), []rune(b)
	i := 0
	for i < min(len(x), len(y), 12) && x[i] == y[i] {
		i++
	}
	topic := strings.TrimRight(string(x[:i]), " 的，、和")
	if utf8.RuneCountInString(topic) < 2 || topic == a || topic == b || containsAny(topic, "这个", "那个", "一下", "一些", "当前", "项目", "问题") {
		return ""
	}
	return topic
}
