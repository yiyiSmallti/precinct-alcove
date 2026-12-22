package mesh

import "slices"

// The mail between two devices (internal/core/mailbox). Both need a
// full-trust desktop on the other side; a device that does not know them
// answers CodeMethodNotFound.
const (
	// MethodMailExchange takes a mailbox.Frame and answers one.
	MethodMailExchange = "remote.mail.exchange"
	// MethodMailDirectory lists whom the device's mail reaches.
	MethodMailDirectory = "remote.mail.directory"
)

// MailContact is somebody mail can be sent to.
type MailContact struct {
	Address   string `json:"address"`
	Title     string `json:"title"`
	Agent     string `json:"agent,omitempty"` // the executor, or "bot"
	Workspace string `json:"workspace,omitempty"`
	Busy      bool   `json:"busy,omitempty"`
	// Live is a session that runs now, not one only kept: groups reach
	// these alone.
	Live bool `json:"live,omitempty"`
}

// WorkFact is how busy a device's scheduler is.
type WorkFact struct {
	Running int `json:"running"`
	Queued  int `json:"queued"`
	Limit   int `json:"limit,omitempty"` // 0: no limit
}

// MailPeer reports whether p may exchange mail with this device.
func MailPeer(p TrustedPeer) bool { return pluginPeerOK(p) }

// mailOps are the methods a device may have run through the mail: work that
// must run once, whatever happens to the connection.
var mailOps = []string{MethodTaskStart, MethodTaskInput, MethodDispatchStart, MethodDispatchPrompt, MethodDispatchCancel, MethodDispatchWait}

func IsMailOp(method string) bool { return slices.Contains(mailOps, method) }
