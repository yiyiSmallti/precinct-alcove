package bots

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a five-field schedule (minute hour day-of-month month
// day-of-week) in a time zone: a bot's schedule trigger (design 1).
type Cron struct {
	min, hour, dom, mon, dow uint64 // bit sets
	domAny, dowAny           bool
	loc                      *time.Location
}

// MinInterval is the densest a schedule trigger may fire.
const MinInterval = 15 * time.Minute

var fieldRange = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}

// ParseCron parses spec in tz ("" is UTC). Fields take *, numbers, a-b,
// lists and /step; day of week 7 is Sunday too. A schedule that can fire
// more often than every MinInterval is refused.
func ParseCron(spec, tz string) (*Cron, error) {
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron %q: five fields", spec)
	}
	loc := time.UTC
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, fmt.Errorf("cron time zone %q: %w", tz, err)
		}
		loc = l
	}
	c := &Cron{loc: loc}
	sets := []*uint64{&c.min, &c.hour, &c.dom, &c.mon, &c.dow}
	for i, f := range fields {
		lo, hi := fieldRange[i][0], fieldRange[i][1]
		if i == 4 {
			hi = 7
		}
		set, err := parseField(f, lo, hi)
		if err != nil {
			return nil, fmt.Errorf("cron %q: %w", spec, err)
		}
		*sets[i] = set
	}
	if c.dow&(1<<7) != 0 {
		c.dow |= 1
	}
	c.domAny, c.dowAny = fields[2] == "*", fields[4] == "*"
	if gap := c.minGap(); gap < MinInterval {
		return nil, fmt.Errorf("cron %q fires every %s; the densest allowed is every %s", spec, gap, MinInterval)
	}
	return c, nil
}

func parseField(f string, lo, hi int) (uint64, error) {
	var set uint64
	for _, part := range strings.Split(f, ",") {
		step, stepped := 1, false
		if r, s, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("step %q", s)
			}
			part, step, stepped = r, n, true
		}
		a, b := lo, hi
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			x, y, _ := strings.Cut(part, "-")
			var err1, err2 error
			a, err1 = strconv.Atoi(x)
			b, err2 = strconv.Atoi(y)
			if err1 != nil || err2 != nil {
				return 0, fmt.Errorf("range %q", part)
			}
		default:
			n, err := strconv.Atoi(part)
			if err != nil {
				return 0, fmt.Errorf("value %q", part)
			}
			a, b = n, n
			if stepped { // "9/1" is 9 through the top, as "9-23/1"
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			set |= 1 << uint(v)
		}
	}
	if set == 0 {
		return 0, errors.New("empty field")
	}
	return set, nil
}

// minGap is the shortest distance between two minutes of one day the
// schedule fires on (a day boundary counts too).
func (c *Cron) minGap() time.Duration {
	var mins []int
	for h := 0; h < 24; h++ {
		if c.hour&(1<<uint(h)) == 0 {
			continue
		}
		for m := 0; m < 60; m++ {
			if c.min&(1<<uint(m)) != 0 {
				mins = append(mins, h*60+m)
			}
		}
	}
	if len(mins) < 2 {
		return 24 * time.Hour
	}
	gap := mins[0] + 24*60 - mins[len(mins)-1]
	for i := 1; i < len(mins); i++ {
		gap = min(gap, mins[i]-mins[i-1])
	}
	return time.Duration(gap) * time.Minute
}

func (c *Cron) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<uint(t.Day())) != 0
	dow := c.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dow
	case c.dowAny:
		return dom
	}
	return dom || dow // cron's rule when both are restricted
}

// Next is the first time after t the schedule fires, within four years;
// zero when there is none.
func (c *Cron) Next(t time.Time) time.Time {
	t = t.In(c.loc).Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(4, 0, 0)
	// A local time in a daylight-saving gap normalizes to one before it
	// (02:00 on a spring-forward day may come back as 01:00): step on by a
	// minute then, so the search always moves forward.
	step := func(n time.Time) time.Time {
		if !n.After(t) {
			return t.Add(time.Minute)
		}
		return n
	}
	for t.Before(end) {
		if c.mon&(1<<uint(t.Month())) == 0 {
			t = step(time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, c.loc))
			continue
		}
		if !c.dayMatches(t) {
			t = step(time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, c.loc))
			continue
		}
		if c.hour&(1<<uint(t.Hour())) == 0 {
			t = step(time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, c.loc))
			continue
		}
		if c.min&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}
