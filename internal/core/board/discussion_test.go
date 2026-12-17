package board

import (
	"strings"
	"testing"
	"time"
)

func TestBotCardDiscussion(t *testing.T) {
	c := Card{Body: "修复", State: Queued}
	for _, action := range []string{"criteria", "comment", "comment"} {
		if err := c.Discuss(action, "id", action, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	body := c.Assignment().Body
	if c.Body != "修复" || len(c.Comments) != 1 || !strings.Contains(body, "criteria") || !strings.Contains(body, "comment") {
		t.Fatal(c)
	}
	c.State = Done
	if c.Discuss("criteria", "", "修改", time.Now()) == nil {
		t.Fatal("terminal card changed")
	}
}
