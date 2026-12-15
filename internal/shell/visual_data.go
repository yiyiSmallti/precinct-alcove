package shell

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Reply diagrams are data. Only accept a complete, bounded chart or a
// supported Mermaid diagram; never silently drop an unfamiliar statement.
type replyFigure struct {
	Type   string
	Title  string
	Labels []string
	Values []float64
	flow   *replyFlow
}

func parseFigure(lang, src string) *replyFigure {
	if len(src) > 32768 {
		return nil
	}
	f := new(replyFigure)
	switch lang {
	case "chart":
		var input struct {
			Type, Title string
			Labels      []string
			Values      []*float64
		}
		if json.Unmarshal([]byte(src), &input) != nil {
			return nil
		}
		f.Type, f.Title, f.Labels = input.Type, input.Title, input.Labels
		for _, v := range input.Values {
			if v == nil {
				return nil
			}
			f.Values = append(f.Values, *v)
		}
	case "mermaid":
		var lines []string
		for _, s := range strings.FieldsFunc(src, func(r rune) bool { return r == '\n' || r == ';' }) {
			if s = strings.TrimSpace(s); s != "" && !strings.HasPrefix(s, "%%") {
				lines = append(lines, s)
			}
		}
		if len(lines) < 2 {
			return nil
		}
		if h := pieHead.FindStringSubmatch(lines[0]); h != nil {
			f.Type, f.Title = "pie", h[1]
			for _, s := range lines[1:] {
				m := pieItem.FindStringSubmatch(s)
				if m == nil {
					return nil
				}
				v, err := strconv.ParseFloat(m[2], 64)
				if err != nil {
					return nil
				}
				f.Labels = append(f.Labels, m[1])
				f.Values = append(f.Values, v)
			}
		} else {
			f.flow = parseFlow(lines)
			if f.flow == nil {
				return nil
			}
			f.Type = "flow"
			return f
		}
	default:
		return nil
	}
	if f.Type != "bar" && f.Type != "line" && f.Type != "pie" || len(f.Values) == 0 || len(f.Values) > 64 || len(f.Values) != len(f.Labels) {
		return nil
	}
	positive := false
	for i, v := range f.Values {
		if strings.TrimSpace(f.Labels[i]) == "" || math.Abs(v) > 1e12 || v != 0 && math.Abs(v) < 1e-9 || f.Type == "pie" && v < 0 {
			return nil
		}
		positive = positive || v > 0
	}
	if f.Type == "pie" && (!positive || len(f.Values) > 12) {
		return nil
	}
	return f
}

var (
	pieHead  = regexp.MustCompile("^pie(?:\\s+showData)?(?:\\s+title\\s+(.+))?$")
	pieItem  = regexp.MustCompile("^\"([^\"]+)\"\\s*:\\s*([0-9]+(?:\\.[0-9]+)?)$")
	flowHead = regexp.MustCompile("^(?:graph|flowchart)\\s+(TD|TB|BT|LR|RL)$")
	flowNode = regexp.MustCompile("^([\\p{L}\\p{N}_-]+)\\s*(?:\\[([^\\[\\]]+)\\]|\\(([^()]+)\\)|\\{([^{}]+)\\})?$")
)

type flowLink struct {
	from, to int
	label    string
}
type flowPoint struct{ x, y float32 }
type replyFlow struct {
	names         []string
	ids           []int // repeated nodes in edge rows retain their original identity
	edges         []flowLink
	points        []flowPoint
	width, height float32
	horizontal    bool
}

func parseFlow(lines []string) *replyFlow {
	h := flowHead.FindStringSubmatch(lines[0])
	if h == nil {
		return nil
	}
	g := &replyFlow{horizontal: h[1] == "LR" || h[1] == "RL"}
	ids := map[string]int{}
	for _, line := range lines[1:] {
		prev := -1
		for _, raw := range strings.Split(line, "-->") {
			part := strings.TrimSpace(raw)
			var label string
			if prev >= 0 && strings.HasPrefix(part, "|") {
				var ok bool
				label, part, ok = strings.Cut(part[1:], "|")
				if !ok {
					return nil
				}
			}
			m := flowNode.FindStringSubmatch(strings.TrimSpace(part))
			if m == nil {
				return nil
			}
			id, ok := ids[m[1]]
			if !ok {
				id = len(g.names)
				ids[m[1]] = id
				g.names = append(g.names, m[1])
				g.ids = append(g.ids, id)
			}
			if name := strings.Trim(strings.TrimSpace(m[2]+m[3]+m[4]), "\""); name != "" {
				g.names[id] = name
			}
			if prev >= 0 {
				g.edges = append(g.edges, flowLink{prev, id, label})
			}
			if len(g.names) > 32 || len(g.edges) > 48 {
				return nil
			}
			prev = id
		}
	}
	if len(g.edges) == 0 {
		return nil
	}
	// Longest path assigns a layer to each node, including joined branches.
	// A cycle or an edge skipping a layer gets an explicit row per connection
	// instead of drawing through another node.
	rank := make([]int, len(g.names))
	for range g.names {
		changed := false
		for _, e := range g.edges {
			if rank[e.to] <= rank[e.from] {
				rank[e.to] = rank[e.from] + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, e := range g.edges {
		if rank[e.to] != rank[e.from]+1 {
			names := g.names
			g.names = nil
			g.ids = nil
			g.horizontal = true
			for i, e := range g.edges {
				g.names = append(g.names, names[e.from], names[e.to])
				g.ids = append(g.ids, e.from, e.to)
				g.edges[i] = flowLink{i * 2, i*2 + 1, e.label}
				g.points = append(g.points, flowPoint{60, float32(24 + i*60)}, flowPoint{264, float32(24 + i*60)})
			}
			g.width, g.height = 324, float32(len(g.edges)*60)
			return g
		}
	}
	count := make([]int, len(rank))
	depth, breadth := 0, 0
	for _, r := range rank {
		count[r]++
		depth = max(depth, r+1)
		breadth = max(breadth, count[r])
	}
	slots := make([]int, len(rank))
	for _, r := range rank {
		lane := float32(slots[r]) + float32(breadth-count[r])/2
		slots[r]++
		if h[1] == "BT" || h[1] == "RL" {
			r = depth - r - 1
		}
		if g.horizontal {
			g.width, g.height = float32(204*depth-84), float32(64*breadth-16)
			g.points = append(g.points, flowPoint{60 + 204*float32(r), 24 + 64*lane})
		} else {
			g.width, g.height = float32(136*breadth-16), float32(96*depth-48)
			g.points = append(g.points, flowPoint{60 + 136*lane, 24 + 96*float32(r)})
		}
	}
	return g
}
