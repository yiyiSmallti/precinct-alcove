package browserctl

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"
)

//go:embed native.js
var nativeScript string

// ByHand reports whether a command is one a person does with the mouse or the
// keyboard, which the host sends as real input where it can.
func ByHand(c Command) bool {
	op := c.Op
	if op == "find" {
		op = c.Action
	}
	switch op {
	case "click", "dblclick", "hover", "check", "uncheck", "drag", "keypress", "type", "inserttext",
		"mouse_click", "mouse_move", "mouse_down", "mouse_up", "mouse_wheel":
		return true
	}
	return false
}

// Aim is where a command's real input goes.
type Aim struct {
	Native bool
	Why    string // why it cannot be real input
	Op     string // the command, or what find does
	Skip   bool   // nothing to do: the box is as wanted
	// The points are in the page's own pixels, as drawn at zoom 1.
	X, Y, ToX, ToY float64
	Frame          bool // it lands in another document, which is not listened to
}

// AimAt does what a command does up to the input itself: it finds the element,
// refuses one that is disabled or hidden and scrolls to it.
func AimAt(ctx context.Context, p Page, c Command, approvedURL string) (Aim, error) {
	if approvedURL == "" {
		approvedURL = c.ExpectURL
	}
	c.Aim = true
	v, err := p.EvalContext(ctx, script(pageScript, c.Op, c, nil, approvedURL))
	if err != nil {
		return Aim{}, err
	}
	var a Aim
	data, err := json.Marshal(v)
	if err != nil || json.Unmarshal(data, &a) != nil {
		return Aim{}, errors.New("无法确定操作位置")
	}
	return a, nil
}

// Arm has the page count the trusted events named event that come next; Settled
// waits for the last of them, for which the page has patience.
func Arm(ctx context.Context, p Page, event string, count int, patience time.Duration) error {
	_, err := p.EvalContext(ctx, script(nativeScript, "arm", event, count, (patience+3*time.Second).Milliseconds()))
	return err
}

// Landed is what became of real input.
type Landed struct {
	Seen      bool
	File      bool // it was kept from opening a file picker
	Prevented bool // the page took the last key for itself
}

func Settled(ctx context.Context, p Page, patience time.Duration) Landed {
	ctx, cancel := context.WithTimeout(ctx, patience+2*time.Second)
	defer cancel()
	v, err := p.EvalContext(ctx, script(nativeScript, "settle", "", 0, patience.Milliseconds()))
	if err != nil {
		return Landed{Seen: true} // the page went on to another document
	}
	var l Landed
	data, _ := json.Marshal(v)
	_ = json.Unmarshal(data, &l)
	return l
}
