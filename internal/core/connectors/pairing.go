package connectors

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

// A connection starts with no owner. Whoever sends the code shown in the
// settings, in a private chat with the bot, becomes it; until then the bot
// answers no one. The code lives in memory only.
const (
	pairingLife  = time.Hour
	pairingTries = 5
)

var pairingGuess = regexp.MustCompile(`(?i)^(?:pair|配对)\s*(\d{1,12})$`)

type pairing struct {
	digits string
	issued time.Time
	// Wrong guesses are counted for the connection, not the code: a new code
	// does not give a guesser another round.
	wrong int
	since time.Time
}

// current is the code to show, the same one until it is an hour old.
func (p *pairing) current(now time.Time) string {
	if p.digits == "" || now.Sub(p.issued) >= pairingLife {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return ""
		}
		p.digits, p.issued = fmt.Sprintf("%06d", n), now
	}
	return "配对 " + p.digits
}

// check is whether text is the live code. Only a message shaped like the
// code counts as a guess.
func (p *pairing) check(text string, now time.Time) bool {
	g := pairingGuess.FindStringSubmatch(text)
	if g == nil {
		return false
	}
	if now.Sub(p.since) >= time.Hour {
		p.since, p.wrong = now, 0
	}
	if p.wrong >= pairingTries {
		return false
	}
	if p.digits != "" && now.Sub(p.issued) < pairingLife && g[1] == p.digits {
		p.digits = ""
		return true
	}
	p.wrong++
	return false
}
