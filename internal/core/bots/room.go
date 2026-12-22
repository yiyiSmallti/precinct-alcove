package bots

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Member struct{ ID, Name string }
type Post struct {
	Sender, Text string
	At           time.Time
	Failed       bool
}
type Room struct {
	ID, Name string
	Members  []Member
	Posts    []Post
	All      bool
}

var quoted = regexp.MustCompile("(?ms)\x60\x60\x60.*?(?:\x60\x60\x60|\\z)|~~~.*?(?:~~~|\\z)|\x60[^\x60\\n]*\x60|^[ \\t]*>[^\\n]*|^(?:    |\\t)[^\\n]*|“[^”]*”|\"[^\"\\n]*\"|<quoted_room_history>.*?</quoted_room_history>")

func word(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// Recipients are the members the owner's words name; none named, everyone in
// a room that says so, else the first. Members never bring in each other.
func (r Room) Recipients(text string) ([]Member, error) {
	text = quoted.ReplaceAllString(text, " ")
	members := append(slices.Clone(r.Members), Member{Name: "everyone"}, Member{Name: "所有人"})
	var out []Member
	for i, v := range text {
		if v != '@' {
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		if word(before) || before == '.' || before == '@' {
			continue
		}
		rest := text[i+1:]
		var best Member
		clash := false
		for _, m := range members {
			if m.Name == "" || len(rest) < len(m.Name) || !strings.EqualFold(rest[:len(m.Name)], m.Name) {
				continue
			}
			tail, _ := utf8.DecodeRuneInString(rest[len(m.Name):])
			// Chinese runs on without a space: "@编辑请看" names 编辑.
			last, _ := utf8.DecodeLastRuneInString(m.Name)
			if word(tail) && !(unicode.Is(unicode.Han, last) && unicode.Is(unicode.Han, tail)) || tail == '/' || tail == '\\' {
				continue
			}
			switch {
			case len(m.Name) > len(best.Name):
				best = m
				clash = false
			case len(m.Name) == len(best.Name):
				clash = true
			}
		}
		if clash {
			return nil, fmt.Errorf("@%s 对应多个成员，请改名后再试", best.Name)
		}
		if best.Name == "" {
			if strings.TrimSpace(text[:i]) == "" {
				return nil, fmt.Errorf("没有这个群成员，请检查 @ 后的名字")
			}
			continue
		}
		if best.ID == "" {
			return slices.Clone(r.Members), nil
		}
		if !slices.Contains(out, best) {
			out = append(out, best)
		}
	}
	if len(out) == 0 && len(r.Members) > 0 {
		if r.All {
			return slices.Clone(r.Members), nil
		}
		return r.Members[:1:1], nil
	}
	return out, nil
}
