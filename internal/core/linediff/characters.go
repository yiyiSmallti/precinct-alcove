package linediff

import "strings"

// Characters compares one replacement pair on demand. Trim the common
// ends first so a small edit deep in a long line stays precise.
func Characters(a, b string) ([]Span, []Span) {
	if a == b {
		return nil, nil
	}
	x, y := []rune(a), []rune(b)
	i, j := 0, 0
	for i < min(len(x), len(y)) && x[i] == y[i] {
		i++
	}
	for j < min(len(x), len(y))-i && x[len(x)-1-j] == y[len(y)-1-j] {
		j++
	}
	left, right := string(x[i:len(x)-j]), string(y[i:len(y)-j])
	var l, r []Span
	if (len(x)-i-j+1)*(len(y)-i-j+1) > maxWordCells {
		l, r = []Span{{Text: left, Changed: true}}, []Span{{Text: right, Changed: true}}
	} else {
		l, r = tokenSpans(left, right, strings.Split(left, ""), strings.Split(right, ""))
	}
	join := func(mid []Span) []Span {
		if i > 0 {
			mid = append([]Span{{Text: string(x[:i])}}, mid...)
		}
		if j > 0 {
			mid = append(mid, Span{Text: string(x[len(x)-j:])})
		}
		return mid
	}
	return join(l), join(r)
}
