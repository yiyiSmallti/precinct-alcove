package githistory

import "sort"

// NewGraphState creates an initialized swimlane state for incremental graph layout.
func NewGraphState() *GraphState {
	return &GraphState{ColorIndex: -1}
}

// DefaultColorMap maps HEAD and upstream tracking refs to their pinned colors.
func DefaultColorMap(currentRef, remoteRef *Ref) map[string]LaneColor {
	m := map[string]LaneColor{}
	if currentRef != nil {
		m[currentRef.ID] = ColorHead
	}
	if remoteRef != nil {
		m[remoteRef.ID] = ColorRemote
	}
	return m
}

func labelColor(c Commit, colors map[string]LaneColor) LaneColor {
	for _, ref := range c.References {
		if col, ok := colors[ref.ID]; ok && col != ColorNone {
			return col
		}
	}
	return ColorNone
}

func resolveNodeColor(id string, hasParents bool, input, output []GraphNode) LaneColor {
	inputIdx := -1
	for i, n := range input {
		if n.ID == id {
			inputIdx = i
			break
		}
	}
	circleIdx := inputIdx
	if circleIdx < 0 {
		circleIdx = len(input)
	}
	if !hasParents && inputIdx >= 0 {
		return input[inputIdx].Color
	}
	if circleIdx < len(output) {
		return output[circleIdx].Color
	}
	if circleIdx < len(input) {
		return input[circleIdx].Color
	}
	return ColorHead
}

func refSortOrder(ref Ref, currentRef, remoteRef *Ref) int {
	if currentRef != nil && ref.ID == currentRef.ID {
		return 1
	}
	if remoteRef != nil && ref.ID == remoteRef.ID {
		return 2
	}
	if ref.Color != ColorNone {
		return 4
	}
	return 99
}

// BuildGraph computes swimlane rows for a full slice of commits in topological order.
func BuildGraph(items []Commit, currentRef, remoteRef *Ref) []GraphRow {
	if len(items) == 0 {
		return nil
	}
	byID := make(map[string]Commit, len(items))
	for _, it := range items {
		if _, exists := byID[it.ID]; !exists {
			byID[it.ID] = it
		}
	}
	colors := DefaultColorMap(currentRef, remoteRef)
	state := NewGraphState()
	return AppendGraph(items, state, func(id string) (Commit, bool) {
		c, ok := byID[id]
		return c, ok
	}, colors, currentRef, remoteRef)
}

// AppendGraph extends an existing GraphState with additional commits.
func AppendGraph(
	items []Commit,
	state *GraphState,
	parentByID func(id string) (Commit, bool),
	colors map[string]LaneColor,
	currentRef, remoteRef *Ref,
) []GraphRow {
	rows := make([]GraphRow, 0, len(items))
	for _, item := range items {
		var firstParent string
		if len(item.ParentIDs) > 0 {
			firstParent = item.ParentIDs[0]
		}
		kind := RowNode
		if currentRef != nil && item.ID == currentRef.Revision {
			kind = RowHead
		}
		input := make([]GraphNode, len(state.Frontier))
		copy(input, state.Frontier)

		output := make([]GraphNode, 0, len(input)+len(item.ParentIDs))
		firstParentAdded := false
		for _, node := range input {
			if node.ID == item.ID {
				if !firstParentAdded && firstParent != "" {
					col := labelColor(item, colors)
					if col == ColorNone {
						col = node.Color
					}
					output = append(output, GraphNode{ID: firstParent, Color: col})
					firstParentAdded = true
				}
				continue
			}
			output = append(output, node)
		}

		startIdx := 0
		if firstParentAdded {
			startIdx = 1
		}
		for i := startIdx; i < len(item.ParentIDs); i++ {
			var col LaneColor = ColorNone
			if i == 0 {
				col = labelColor(item, colors)
			} else if parentByID != nil {
				if p, ok := parentByID(item.ParentIDs[i]); ok {
					col = labelColor(p, colors)
				}
			}
			if col == ColorNone {
				state.ColorIndex = (state.ColorIndex + 1) % len(lanePalette)
				col = lanePalette[state.ColorIndex]
			}
			output = append(output, GraphNode{
				ID:    item.ParentIDs[i],
				Color: col,
			})
		}

		laneIdx := len(input)
		for i, n := range input {
			if n.ID == item.ID {
				laneIdx = i
				break
			}
		}
		nodeCol := resolveNodeColor(item.ID, firstParent != "", input, output)

		var refs []Ref
		if len(item.References) > 0 {
			refs = make([]Ref, len(item.References))
			for i, ref := range item.References {
				col, has := colors[ref.ID]
				if has && col == ColorNone {
					col = nodeCol
				}
				if !has {
					col = ColorNone
				}
				ref.Color = col
				refs[i] = ref
			}
			sort.SliceStable(refs, func(i, j int) bool {
				return refSortOrder(refs[i], currentRef, remoteRef) < refSortOrder(refs[j], currentRef, remoteRef)
			})
		}

		commitCopy := item
		commitCopy.References = refs
		state.Frontier = output
		rows = append(rows, GraphRow{
			Commit:      commitCopy,
			InputLanes:  input,
			OutputLanes: output,
			Kind:        kind,
			LaneIndex:   laneIdx,
			NodeColor:   nodeCol,
			IsMerge:     len(item.ParentIDs) > 1,
		})
	}
	return rows
}

// MaxLanes returns the maximum number of simultaneous swimlanes across rows.
func MaxLanes(rows []GraphRow) int {
	n := 1
	for _, r := range rows {
		if len(r.InputLanes) > n {
			n = len(r.InputLanes)
		}
		if len(r.OutputLanes) > n {
			n = len(r.OutputLanes)
		}
		if r.LaneIndex+1 > n {
			n = r.LaneIndex + 1
		}
	}
	return n
}

// BuildVisibleGraph omits edges to commits excluded by a search. Carrying
// them forward would create a phantom lane for every non-adjacent hit.
func BuildVisibleGraph(items []Commit, current, remote *Ref, filtered bool) []GraphRow {
	if !filtered {
		return BuildGraph(items, current, remote)
	}
	shown := make(map[string]bool, len(items))
	for _, c := range items {
		shown[c.ID] = true
	}
	visible := make([]Commit, len(items))
	for i, c := range items {
		visible[i] = c
		visible[i].ParentIDs = nil
		for _, p := range c.ParentIDs {
			if shown[p] {
				visible[i].ParentIDs = append(visible[i].ParentIDs, p)
			}
		}
	}
	rows := BuildGraph(visible, current, remote)
	for i := range rows {
		rows[i].IsMerge = len(items[i].ParentIDs) > 1
	}
	return rows
}
