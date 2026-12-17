package termsess

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestConversationUIDDoesNotDependOnPosition(t *testing.T) {
	a := NewConversation(Claude)
	a.add(&events.Entry{Kind: events.User, Text: "unrelated earlier turn"})
	target := a.add(&events.Entry{Kind: events.Assistant, Text: "```html\n<p>hi</p>\n```"})
	b := NewConversation(Claude)
	again := b.add(&events.Entry{Kind: events.Assistant, Text: "```html\n<p>hi</p>\n```"})
	if target.Key == again.Key {
		t.Fatalf("test setup expected positional keys to differ: %q", target.Key)
	}
	if target.UID == "" || target.UID != again.UID {
		t.Fatalf("UID depends on transcript position: %q vs %q", target.UID, again.UID)
	}
	// Two identical records still get distinct stable identities.
	c := NewConversation(Claude)
	one := c.add(&events.Entry{Kind: events.Assistant, Text: "same"})
	two := c.add(&events.Entry{Kind: events.Assistant, Text: "same"})
	if one.UID == two.UID {
		t.Fatalf("identical entries share UID %q", one.UID)
	}
	d := NewConversation(Claude)
	d.add(&events.Entry{Kind: events.Assistant, Text: "same"})
	dup := d.add(&events.Entry{Kind: events.Assistant, Text: "same"})
	if dup.UID != two.UID {
		t.Fatalf("duplicate occurrence identity changed: %q vs %q", dup.UID, two.UID)
	}
}
