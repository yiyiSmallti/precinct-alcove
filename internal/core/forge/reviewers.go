package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Person is someone a pull request can ask for a review: ID is what the
// forge's API takes, a login, a number, a UUID or a GUID.
type Person struct{ ID, Name string }

var (
	numberID = regexp.MustCompile(`^[1-9][0-9]*$`)
	guidID   = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	loginID  = regexp.MustCompile(`^[\pL\pN_.-]+(/[\pL\pN_.-]+)?$`)
)

// PersonID reads text the user typed as the id the provider takes; "" when
// it can only be a name to search for.
func PersonID(provider, text string) string {
	text = strings.TrimPrefix(strings.TrimSpace(text), "@")
	ok := false
	switch provider {
	case "gitlab":
		ok = numberID.MatchString(text)
	case "bitbucket":
		text = strings.Trim(text, "{}")
		ok = guidID.MatchString(text)
	case "azure":
		ok = guidID.MatchString(text)
	case "github", Gitea:
		ok = loginID.MatchString(text)
	}
	if !ok {
		return ""
	}
	return text
}

// checkPeople refuses ids the provider cannot take.
func checkPeople(provider string, ids []string) error {
	for _, id := range ids {
		if PersonID(provider, id) != id {
			return fmt.Errorf("%s 认不出审阅人 %q，请从查找结果里选", ProviderName(provider), id)
		}
	}
	return nil
}

// reviewerFields is GitHub's and Gitea's request for reviews: a team is
// org/team.
func reviewerFields(ids []string) fields {
	out := fields{}
	var users, teams []string
	for _, id := range ids {
		if _, team, ok := strings.Cut(id, "/"); ok {
			teams = append(teams, team)
		} else {
			users = append(users, id)
		}
	}
	if users != nil {
		out["reviewers"] = users
	}
	if teams != nil {
		out["team_reviewers"] = teams
	}
	return out
}

const peopleMax = 20

// people finds who can review by part of a name.
func (c *client) people(ctx context.Context, text string) ([]Person, error) {
	text = strings.TrimSpace(text)
	var out []Person
	add := func(id, name string, more ...string) {
		match := text == ""
		for _, s := range append(more, id, name) {
			match = match || strings.Contains(strings.ToLower(s), strings.ToLower(text))
		}
		if id != "" && match && len(out) < peopleMax {
			out = append(out, Person{id, name})
		}
	}
	switch c.Provider {
	case "github":
		for page := 1; page <= 10 && len(out) < peopleMax; page++ {
			var list []member
			if err := c.get(ctx, "/assignees?per_page=100&page="+strconv.Itoa(page), &list); err != nil {
				return nil, err
			}
			for _, u := range list {
				add(u.Login, u.Login)
			}
			if len(list) < 100 {
				break
			}
		}
	case Gitea:
		var list []struct {
			Login string
			Full  string `json:"full_name"`
		}
		if err := c.get(ctx, "/reviewers", &list); err != nil {
			return nil, err
		}
		for _, u := range list {
			add(u.Login, u.Login, u.Full)
		}
	case "gitlab":
		var list []member
		if err := c.get(ctx, fmt.Sprintf("/users?per_page=%d&search=%s", peopleMax, url.QueryEscape(text)), &list); err != nil {
			return nil, err
		}
		for _, u := range list {
			name := u.label()
			if u.Name != "" && u.Name != name {
				name += "（" + u.Name + "）"
			}
			out = append(out, Person{u.key(), name})
		}
	case "bitbucket":
		workspace, _, _ := strings.Cut(strings.TrimPrefix(c.Web, c.root+"/"), "/")
		for page := 1; page <= 10 && len(out) < peopleMax; page++ {
			var list struct {
				Next   string
				Values []struct{ User member }
			}
			if err := c.get(ctx, "https://api.bitbucket.org/2.0/workspaces/"+workspace+"/members?pagelen=100&page="+strconv.Itoa(page), &list); err != nil {
				return nil, err
			}
			for _, v := range list.Values {
				add(v.User.key(), v.User.label(), v.User.Nickname)
			}
			if list.Next == "" {
				break
			}
		}
	case "azure":
		if text == "" {
			return nil, errors.New("请填写要查找的姓名或邮箱")
		}
		type property struct {
			Value string `json:"$value"`
		}
		var list struct {
			Value []struct {
				ID, ProviderDisplayName string
				Properties              struct{ Mail, Account property }
			}
		}
		if err := c.get(ctx, "https://vssps.dev.azure.com/"+c.organization()+"/_apis/identities?searchFilter=General&queryMembership=None&filterValue="+url.QueryEscape(text), &list); err != nil {
			return nil, err
		}
		for _, v := range list.Value {
			name := v.ProviderDisplayName
			if mail := first(v.Properties.Mail.Value, v.Properties.Account.Value); mail != "" && mail != name {
				name += "（" + mail + "）"
			}
			if v.ID != "" && len(out) < peopleMax {
				out = append(out, Person{v.ID, name})
			}
		}
	}
	return out, nil
}

// invite asks who to review, or takes the request back.
func (c *client) invite(ctx context.Context, p *PR, who Person, on bool) error {
	if who.ID == "" {
		return errors.New("请选择审阅人")
	}
	if err := checkPeople(c.Provider, []string{who.ID}); err != nil {
		return err
	}
	path := c.pull(p.Number)
	switch c.Provider {
	case "github", Gitea:
		method := "DELETE"
		if on {
			method = "POST"
		}
		return c.call(ctx, method, path+"/requested_reviewers", reviewerFields([]string{who.ID}), nil)
	case "azure":
		if !on {
			return c.call(ctx, "DELETE", path+"/reviewers/"+who.ID, nil, nil)
		}
		return c.call(ctx, "PUT", path+"/reviewers/"+who.ID, fields{"vote": 0}, nil)
	}
	// GitLab and Bitbucket take the whole list: it is read again, so whoever
	// was added meanwhile stays.
	var fresh hostedPull
	if err := c.get(ctx, path, &fresh); err != nil {
		return err
	}
	ids := []string{}
	for _, u := range fresh.Reviewers {
		if id := u.key(); id != who.ID {
			ids = append(ids, id)
		}
	}
	if slices.Contains(ids, "") {
		return errors.New("读不全现有的审阅人，没有改动")
	}
	if on {
		ids = append(ids, who.ID)
	}
	data := fields{"reviewer_ids": gitlabPeople(ids)}
	if c.Provider == "bitbucket" {
		data = fields{"reviewers": bitbucketPeople(ids), "title": fresh.Title, "description": fresh.Description}
	}
	var after hostedPull
	if err := c.call(ctx, "PUT", path, data, &after); err != nil {
		return err
	}
	// The answer says who is asked now: a GitLab that keeps one reviewer, or
	// a user without access, is dropped without an error.
	asked := slices.ContainsFunc(after.Reviewers, func(u member) bool { return u.key() == who.ID })
	switch {
	case on && !asked:
		return errors.New("服务端没有加上这位审阅人，请确认对方能访问此仓库")
	case !on && asked:
		return errors.New("服务端没有移除这位审阅人")
	case len(after.Reviewers) < len(ids):
		return errors.New("服务端没有保留全部审阅人（免费版 GitLab 只能有一位），请刷新后核对")
	}
	return nil
}

func gitlabPeople(ids []string) []int {
	out := []int{}
	for _, id := range ids {
		n, _ := strconv.Atoi(id)
		out = append(out, n)
	}
	return out
}

func bitbucketPeople(ids []string) []fields {
	out := []fields{}
	for _, id := range ids {
		out = append(out, fields{"uuid": "{" + id + "}"})
	}
	return out
}
