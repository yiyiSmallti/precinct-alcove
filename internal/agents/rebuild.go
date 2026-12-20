package agents

import (
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A conversation rewound or forked on an executor that cannot fork its
// agent's session starts a new session instead, and its first message
// carries the conversation up to where it was cut. The user's own words
// come after the end mark; the window shows only those.

const (
	rebuildHead = "[接上之前的对话：下面是这次对话此前的记录，当作已经发生过的上下文，不要重做里面已经做完的事]"
	rebuildEnd  = "[之前的对话到此为止，下面是用户的新消息]"
)

// maxRebuild bounds the history carried in a first message.
const maxRebuild = 48 * 1024

// RebuildBrief is the history entries make, "" when there is none worth
// carrying.
func RebuildBrief(entries []*events.Entry) string {
	clean := make([]*events.Entry, 0, len(entries))
	for _, e := range entries {
		if e == nil {
			continue
		}
		if e.Kind == events.User {
			// A rebuilt message carries an older history: its user's words
			// alone go on, the history is already in the rows before it.
			c := *e
			c.Text = StripRebuild(e.Text)
			e = &c
		}
		clean = append(clean, e)
	}
	conv := transcript(clean, maxRebuild)
	if strings.TrimSpace(conv) == "" {
		return ""
	}
	return conv
}

// WithRebuild puts brief before text, the first message of a rebuilt
// session.
func WithRebuild(brief, text string) string {
	if brief == "" {
		return text
	}
	return rebuildHead + "\n\n" + brief + "\n\n" + rebuildEnd + "\n\n" + text
}

// StripRebuild is text without the history WithRebuild put before it.
func StripRebuild(text string) string {
	if !strings.Contains(text, rebuildHead) {
		return text
	}
	if _, after, ok := strings.Cut(text, rebuildEnd+"\n\n"); ok {
		return after
	}
	return text
}

// IsRebuilt reports whether text is the first message of a rebuilt
// session.
func IsRebuilt(text string) bool {
	return strings.Contains(text, rebuildHead) && strings.Contains(text, rebuildEnd)
}
