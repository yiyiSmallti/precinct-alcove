package shell

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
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

// A flowchart is laid out in layers (Sugiyama's way): every node once, a
// cycle's closing edge drawn round the side, an edge that skips layers bent
// through free slots of the layers between. Positions are on two axes:
// main runs with the arrows (down for TD), cross across them.
type flowLink struct {
	from, to int
	label    string
	back     bool      // closes a cycle; drawn round the right of the graph
	via      []float32 // the cross position in each layer the edge passes
}
type flowItem struct {
	name        string
	shape       byte    // 'r' a step, 'd' a decision, 't' a start or an end
	w, h        float32 // the node's size on screen
	main, cross float32 // its center
	rank, order int
	tw          float32 // the text's width, for the line it may wrap to
}
type replyFlow struct {
	names         []string
	nodes         []flowItem
	edges         []flowLink
	width, height float32 // on screen
	span          float32 // the main axis's extent, to flip BT and RL
	horizontal    bool
	reverse       bool
	backLane      float32 // the cross position of the lane back edges run in
	first, pitch  float32 // the first layer's main position, the step between layers
}

// flowTextWidth guesses a label's width at the node's 12.5px: a CJK
// character is square, Latin about half.
func flowTextWidth(s string) float32 {
	w := float32(0)
	for _, r := range s {
		if r < 0x2E80 {
			w += 7.2
		} else {
			w += 12.5
		}
	}
	return w
}

func parseFlow(lines []string) *replyFlow {
	h := flowHead.FindStringSubmatch(lines[0])
	if h == nil {
		return nil
	}
	g := &replyFlow{horizontal: h[1] == "LR" || h[1] == "RL", reverse: h[1] == "BT" || h[1] == "RL"}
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
				g.nodes = append(g.nodes, flowItem{shape: 'r'})
			}
			if name := strings.Trim(strings.TrimSpace(m[2]+m[3]+m[4]), "\""); name != "" {
				g.names[id] = name
				switch {
				case m[4] != "":
					g.nodes[id].shape = 'd'
				case m[3] != "":
					g.nodes[id].shape = 't'
				default:
					g.nodes[id].shape = 'r'
				}
			}
			if prev >= 0 {
				g.edges = append(g.edges, flowLink{from: prev, to: id, label: strings.TrimSpace(label)})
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
	g.layout()
	return g
}

func (g *replyFlow) layout() {
	n := len(g.nodes)
	out := make([][]int, n) // edge indexes leaving each node
	in := make([]int, n)
	for i, e := range g.edges {
		out[e.from] = append(out[e.from], i)
		in[e.to]++
	}
	// A depth-first walk from the sources (then from whatever is left, a
	// graph that is all cycle) marks the edges that go back up the walk.
	state := make([]byte, n) // 0 new, 1 on the walk, 2 done
	var walk func(int)
	walk = func(u int) {
		state[u] = 1
		for _, i := range out[u] {
			e := &g.edges[i]
			switch state[e.to] {
			case 0:
				walk(e.to)
			case 1:
				e.back = true
			}
		}
		state[u] = 2
	}
	for u := range n {
		if in[u] == 0 && state[u] == 0 {
			walk(u)
		}
	}
	for u := range n {
		if state[u] == 0 {
			walk(u)
		}
	}
	// Longest path from the sources: a join sits below all its branches.
	rank := make([]int, n)
	for range n {
		changed := false
		for _, e := range g.edges {
			if !e.back && e.from != e.to && rank[e.to] <= rank[e.from] {
				rank[e.to] = rank[e.from] + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	depth := 0
	for _, r := range rank {
		depth = max(depth, r+1)
	}
	// The slots of each layer: a node, or a bend of an edge skipping it.
	type slot struct {
		node, edge int // node >= 0, or the edge whose bend it is
		pos        float32
		size       float32
		key        float32
	}
	layers := make([][]*slot, depth)
	maxMain := float32(0)
	for i := range g.nodes {
		nd := &g.nodes[i]
		nd.name = g.names[i]
		nd.tw = flowTextWidth(nd.name)
		lines := float32(1)
		tw := nd.tw
		if tw > 168 {
			tw, lines = 168, 2
		}
		switch nd.shape {
		case 'd':
			nd.w, nd.h = tw+76, 32+16*lines
		default:
			nd.w, nd.h = max(tw+40, 96), 24+16*lines
		}
		nd.rank = rank[i]
		size := nd.w
		if g.horizontal {
			size = nd.h
			maxMain = max(maxMain, nd.w)
		} else {
			maxMain = max(maxMain, nd.h)
		}
		layers[nd.rank] = append(layers[nd.rank], &slot{node: i, edge: -1, size: size})
	}
	bends := map[[2]int]*slot{} // edge, layer
	for i, e := range g.edges {
		if e.back {
			continue
		}
		for r := rank[e.from] + 1; r < rank[e.to]; r++ {
			sl := &slot{node: -1, edge: i, size: 16}
			bends[[2]int{i, r}] = sl
			layers[r] = append(layers[r], sl)
		}
	}
	// Order each layer by where its parents sit (the barycenter), placing
	// each slot under its parents' middle and pushing neighbors apart.
	gap := float32(36)
	parents := func(sl *slot, r int) []float32 {
		var ps []float32
		if sl.node < 0 {
			e := g.edges[sl.edge]
			if r-1 == rank[e.from] {
				ps = append(ps, g.nodes[e.from].cross)
			} else {
				ps = append(ps, bends[[2]int{sl.edge, r - 1}].pos)
			}
			return ps
		}
		for i, e := range g.edges {
			if e.back || e.to != sl.node {
				continue
			}
			if rank[e.from] == r-1 {
				ps = append(ps, g.nodes[e.from].cross)
			} else if b := bends[[2]int{i, r - 1}]; b != nil {
				ps = append(ps, b.pos)
			}
		}
		return ps
	}
	lo := float32(0)
	for r, layer := range layers {
		// A layer below the first: every slot has a parent a layer up.
		for i, sl := range layer {
			sl.key = float32(i)
			if ps := parents(sl, r); r > 0 && len(ps) > 0 {
				sum := float32(0)
				for _, p := range ps {
					sum += p
				}
				sl.key = sum / float32(len(ps))
			}
		}
		if r > 0 {
			sort.SliceStable(layer, func(a, b int) bool { return layer[a].key < layer[b].key })
		}
		// Each slot as near its parents as its left neighbor allows, then
		// the row moved so on the whole it sits where it wants to.
		var want, got float32
		for i, sl := range layer {
			sl.pos = sl.key
			if r == 0 {
				sl.pos = 0
			}
			if i > 0 {
				prev := layer[i-1]
				sl.pos = max(sl.pos, prev.pos+prev.size/2+gap+sl.size/2)
			}
			want += sl.key
			got += sl.pos
		}
		shift := (want - got) / float32(len(layer))
		if r == 0 {
			last := layer[len(layer)-1]
			shift = -last.pos / 2
		}
		for _, sl := range layer {
			sl.pos += shift
			lo = min(lo, sl.pos-sl.size/2)
			if sl.node >= 0 {
				g.nodes[sl.node].cross = sl.pos
			}
		}
	}
	// Shift everything right of the margin; find the far edge.
	margin := float32(16)
	hi := float32(0)
	pitch := maxMain + 44
	if g.horizontal {
		pitch = maxMain + 64
	}
	for r, layer := range layers {
		for _, sl := range layer {
			sl.pos += margin - lo
			hi = max(hi, sl.pos+sl.size/2)
			if sl.node >= 0 {
				g.nodes[sl.node].cross = sl.pos
				g.nodes[sl.node].main = margin + maxMain/2 + float32(r)*pitch
				g.first, g.pitch = margin+maxMain/2, pitch
			}
		}
	}
	for i := range g.edges {
		e := &g.edges[i]
		for r := rank[e.from] + 1; !e.back && r < rank[e.to]; r++ {
			e.via = append(e.via, bends[[2]int{i, r}].pos)
		}
		if e.back || e.from == e.to {
			e.back = true
			g.backLane = hi + 24
		}
	}
	cross := hi + margin
	if g.backLane > 0 {
		cross = g.backLane + margin
	}
	g.span = 2*margin + maxMain + float32(depth-1)*pitch
	g.width, g.height = cross, g.span
	if g.horizontal {
		g.width, g.height = g.span, cross
	}
}

// mainAt is the main position of layer r's centerline.
func (g *replyFlow) mainAt(r int) float32 { return g.first + float32(r)*g.pitch }
