package issues

import (
	"fmt"
	"slices"
	"strings"
)

// Missing says which of the assignees and labels asked for are not on iss, or
// "" when all are. Services drop what they may not set without an error:
// GitHub ignores an assignee without access to the repository, and GitLab's
// free edition keeps one assignee of several.
func Missing(iss Issue, assignees, labels []string) string {
	var lost []string
	for _, want := range assignees {
		if want = strings.TrimSpace(strings.TrimPrefix(want, "@")); want == "" {
			continue
		}
		if !slices.ContainsFunc(iss.Assignees, func(u User) bool { return u.is(want) }) {
			lost = append(lost, fmt.Sprintf("负责人「%s」", want))
		}
	}
	for _, want := range labels {
		if want = strings.TrimSpace(want); want == "" {
			continue
		}
		if !slices.ContainsFunc(iss.Labels, func(l Label) bool { return l.ID == want || strings.EqualFold(l.Name, want) }) {
			lost = append(lost, fmt.Sprintf("标签「%s」", want))
		}
	}
	if len(lost) == 0 {
		return ""
	}
	return fmt.Sprintf("%s 没有接受%s，可能是没有权限，或只允许一位负责人", ProviderLabel(iss.Provider), strings.Join(lost, "、"))
}

// is reports whether q names u: its ID, login, name or email.
func (u User) is(q string) bool {
	q = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), "@"))
	return q != "" && (u.ID == q || strings.EqualFold(u.Login, q) || strings.EqualFold(u.Name, q) || strings.EqualFold(u.Email, q))
}

// pickUser finds the one user q names. An ID or a login is exact; a name two
// people share is refused rather than given to the first of them.
func pickUser(users []User, q string) (User, error) {
	q = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), "@"))
	for _, u := range users {
		if q != "" && (strings.EqualFold(u.Login, q) || strings.EqualFold(u.Email, q)) {
			return u, nil
		}
	}
	for _, u := range users {
		if q != "" && u.ID == q {
			return u, nil
		}
	}
	var named []User
	for _, u := range users {
		if strings.EqualFold(u.Name, q) {
			named = append(named, u)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		return User{}, fmt.Errorf("找不到用户「%s」，请核对用户名", q)
	}
	return User{}, fmt.Errorf("有 %d 个人都叫「%s」，请改填用户名或账号 ID", len(named), q)
}

// pickLabels finds the labels names name, refusing one that does not exist.
func pickLabels(labels []Label, names []string) ([]Label, error) {
	out := make([]Label, 0, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		i := slices.IndexFunc(labels, func(l Label) bool { return strings.EqualFold(l.Name, n) })
		if i < 0 {
			i = slices.IndexFunc(labels, func(l Label) bool { return l.ID == n })
		}
		if i < 0 {
			return nil, fmt.Errorf("没有叫「%s」的标签，请先在平台上建好", n)
		}
		out = append(out, labels[i])
	}
	return out, nil
}
