package board

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Check is one acceptance result on a card.
type Check struct {
	By      string    `json:"by"`
	Verdict string    `json:"verdict"`
	Note    string    `json:"note,omitempty"`
	At      time.Time `json:"at"`
}

// Verdicts of a check.
const (
	CheckPass   = "pass"
	CheckReturn = "return"
	CheckAsk    = "ask"
)

// CheckUserWords validates the owner's words for a card.
func CheckUserWords(words string) error {
	if len(words) > MaxUserWords {
		return fmt.Errorf("用户原话最多 %d KiB", MaxUserWords>>10)
	}
	return nil
}

// CheckNeeds deduplicates and validates the cards id depends on: they must
// exist locally and the whole graph must stay acyclic. The error names the
// cards of a cycle so the person can see what to break.
func CheckNeeds(id string, needs []string, cards []Card) ([]string, error) {
	out := make([]string, 0, len(needs))
	seen := map[string]bool{}
	for _, raw := range needs {
		n := strings.TrimSpace(raw)
		if n == "" {
			return nil, errors.New("依赖的卡片编号不能为空")
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) > MaxNeeds {
		return nil, fmt.Errorf("依赖最多 %d 张", MaxNeeds)
	}
	byID := make(map[string]Card, len(cards))
	adj := make(map[string][]string, len(cards)+1)
	for _, c := range cards {
		byID[c.ID] = c
		adj[c.ID] = c.Needs
	}
	for _, n := range out {
		if n == id {
			return nil, fmt.Errorf("依赖形成环：%s → %s", id, id)
		}
		if _, ok := byID[n]; !ok {
			return nil, fmt.Errorf("依赖的卡片 %q 不在本机", n)
		}
	}
	adj[id] = out
	state := map[string]int{} // 0 unvisited, 1 on the path, 2 done
	var stack []string
	var walk func(string) error
	walk = func(cur string) error {
		state[cur] = 1
		stack = append(stack, cur)
		for _, next := range adj[cur] {
			switch state[next] {
			case 0:
				if err := walk(next); err != nil {
					return err
				}
			case 1:
				i := slices.Index(stack, next)
				cycle := append(slices.Clone(stack[i:]), next)
				return fmt.Errorf("依赖形成环：%s", strings.Join(cycle, " → "))
			}
		}
		stack = stack[:len(stack)-1]
		state[cur] = 2
		return nil
	}
	if err := walk(id); err != nil {
		return nil, err
	}
	return out, nil
}

// AwaitingCheck reports whether the card is waiting for its checker.
func (c Card) AwaitingCheck() bool {
	return c.Checker != "" && c.State == Waiting && c.Review
}

// AwaitingHand reports whether the card waits for cards it handed on: it
// gave up its place, but its owner has nothing to answer (WaitHand).
func (c Card) AwaitingHand() bool {
	return c.WaitHand && c.State == Waiting
}

// AddCheck appends one acceptance result, refusing more than MaxChecks.
func (c *Card) AddCheck(ch Check) error {
	switch ch.Verdict {
	case CheckPass, CheckReturn, CheckAsk:
	default:
		return fmt.Errorf("未知的验收结论 %q", ch.Verdict)
	}
	if len(c.Checks) >= MaxChecks {
		return fmt.Errorf("验收记录最多 %d 条", MaxChecks)
	}
	c.Checks = append(slices.Clone(c.Checks), ch)
	return nil
}
