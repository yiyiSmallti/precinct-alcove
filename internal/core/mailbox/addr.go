package mailbox

import (
	"errors"
	"strings"
)

// Addr is who a message is from or for:
//
//	session:<workspace>/<session>   an agent's session
//	bot:<id>                        a bot, at home on its device
//	card:<id>                       the bot working on a card, about that card
//	user                            the owner
//	alcove                          the host itself (only as a sender)
//
// "@<device>" after it names another device; none is this one.
type Addr struct{ Kind, Workspace, ID, Device string }

const (
	KindSession = "session"
	KindBot     = "bot"
	KindCard    = "card"
	User        = "user"
	Host        = "alcove"
)

// ErrAddr is an address that names nobody.
var ErrAddr = errors.New("收件地址无效：要写成 session:<工作区>/<会话>、bot:<编号>、card:<编号> 或 user，其他设备加 @<设备编号>")

// SessionAddr is the address of a session on this device.
func SessionAddr(ws, id string) string {
	return Addr{Kind: KindSession, Workspace: ws, ID: id}.String()
}

func ParseAddr(s string) (Addr, error) {
	var a Addr
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		if a.Device = s[i+1:]; a.Device == "" {
			return Addr{}, ErrAddr
		}
		s = s[:i]
	}
	if len(s) > 512 || strings.ContainsAny(s, " \t\r\n") {
		return Addr{}, ErrAddr
	}
	if s == User || s == Host {
		a.Kind = s
		return a, nil
	}
	kind, rest, _ := strings.Cut(s, ":")
	a.Kind, a.ID = kind, rest
	switch kind {
	case KindSession:
		var ok bool
		if a.Workspace, a.ID, ok = strings.Cut(rest, "/"); !ok || a.Workspace == "" {
			return Addr{}, ErrAddr
		}
	case KindBot, KindCard:
	default:
		return Addr{}, ErrAddr
	}
	if a.ID == "" {
		return Addr{}, ErrAddr
	}
	return a, nil
}

func (a Addr) String() string {
	s := a.Kind
	switch a.Kind {
	case KindSession:
		s += ":" + a.Workspace + "/" + a.ID
	case KindBot, KindCard:
		s += ":" + a.ID
	}
	if a.Device != "" {
		s += "@" + a.Device
	}
	return s
}

// On is the address as another device says it: at device, "" for its own.
func (a Addr) On(device string) Addr {
	a.Device = device
	return a
}
