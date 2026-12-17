package issues

import (
	"fmt"
	"strings"
)

// FormatTaskPrompt builds the initial prompt sent to an Alcove agent task when
// launching a task directly from an Issue.
func FormatTaskPrompt(issue Issue) string {
	var b strings.Builder
	ref := strings.TrimSpace(issue.Key)
	if ref == "" && issue.Number > 0 {
		ref = fmt.Sprintf("#%d", issue.Number)
	}
	header := strings.TrimSpace(issue.Title)
	if ref != "" {
		fmt.Fprintf(&b, "请处理以下 %s Issue：%s %s\n", ProviderLabel(issue.Provider), ref, header)
	} else {
		fmt.Fprintf(&b, "请处理以下 %s Issue：%s\n", ProviderLabel(issue.Provider), header)
	}
	if issue.Repo != "" {
		fmt.Fprintf(&b, "- 来源仓库/项目：%s\n", issue.Repo)
	}
	if issue.URL != "" {
		fmt.Fprintf(&b, "- 链接：%s\n", issue.URL)
	}
	if issue.State != "" {
		fmt.Fprintf(&b, "- 当前状态：%s\n", issue.State)
	}
	if len(issue.Labels) > 0 {
		names := make([]string, 0, len(issue.Labels))
		for _, l := range issue.Labels {
			if l.Name != "" {
				names = append(names, l.Name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "- 标签：%s\n", strings.Join(names, ", "))
		}
	}
	if len(issue.Assignees) > 0 {
		names := make([]string, 0, len(issue.Assignees))
		for _, u := range issue.Assignees {
			if d := u.Display(); d != "" {
				names = append(names, d)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "- 负责人：%s\n", strings.Join(names, ", "))
		}
	}
	if body := strings.TrimSpace(issue.Body); body != "" {
		b.WriteString("\n## Issue 描述\n\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	if len(issue.Comments) > 0 {
		start := 0
		if len(issue.Comments) > 5 {
			start = len(issue.Comments) - 5
		}
		b.WriteString("\n## 最近评论\n")
		for _, cm := range issue.Comments[start:] {
			author := cm.Author.Display()
			if author == "" {
				author = "匿名"
			}
			fmt.Fprintf(&b, "\n### %s\n%s\n", author, strings.TrimSpace(cm.Body))
		}
	}
	b.WriteString("\n请先了解相关代码并提出实现计划，然后完成修改并验证。")
	return b.String()
}

// FormatProjectItemPrompt builds a task prompt from a GitHub Project v2 row/card.
func FormatProjectItemPrompt(projectTitle string, item ProjectItem) string {
	iss := Issue{
		Provider:  ProviderGitHub,
		Number:    item.Number,
		Repo:      item.Repo,
		Title:     item.Title,
		Body:      item.Body,
		State:     item.State,
		URL:       item.URL,
		Assignees: item.Assignees,
		Labels:    item.Labels,
	}
	if item.Number > 0 {
		iss.Key = fmt.Sprintf("#%d", item.Number)
	}
	prompt := FormatTaskPrompt(iss)
	if strings.TrimSpace(projectTitle) != "" {
		return fmt.Sprintf("（来自 GitHub Project：%s）\n\n%s", strings.TrimSpace(projectTitle), prompt)
	}
	return prompt
}
