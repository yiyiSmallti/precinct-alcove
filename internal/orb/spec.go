package orb

import "math"

// mode is the geometry a state draws with.
type mode int

const (
	modeOrbits mode = iota
	modeGlobe
	modeRubik
	modeWave
	modeWeb
	modeBraid
	modeRibbon
	modeRing
	modeMorph
)

// stateMode maps each state to its geometry, indexed by State.
var stateMode = [numStates]mode{
	Working:    modeOrbits,
	Searching:  modeGlobe,
	Solving:    modeRubik,
	Listening:  modeWave,
	Connecting: modeWeb,
	Weaving:    modeBraid,
	Composing:  modeRibbon,
	Breathing:  modeRing,
	Shaping:    modeMorph,
}

// opts are a mode's named density, geometry and ink numbers. A frame
// function reads each with the default ThinkingOrbsKit gives it, since not
// every mode sets every name.
type opts map[string]float64

func (o opts) get(k string, def float64) float64 {
	if v, ok := o[k]; ok {
		return v
	}
	return def
}

// baseProfiles are each mode's numbers before the size preset scales them.
var baseProfiles = map[mode]opts{
	modeOrbits: {"orbitN": 12, "ghostN": 40, "ghostR": 0.9, "ghostA": 0.5, "particles": 3, "partR": 1.2, "partRDepth": 1.6, "rsPow": 0.6, "rMin": 0.3},
	modeGlobe:  {"latRings": 17, "lonDensity": 44, "rBase": 0.6, "rDepth": 1.7, "rBoost": 1, "inkFar": 0.62, "inkSpan": 0.54, "rsPow": 0.6, "rMin": 0.3},
	modeRubik:  {"latRings": 15, "lonDensity": 40, "moveCount": 14, "rBase": 0.6, "rDepth": 1.7, "rActive": 0.3, "inkFar": 0.62, "inkSpan": 0.54, "rsPow": 0.6, "rMin": 0.3},
	modeWave:   {"rings": 15, "lonDensity": 40, "rBase": 0.6, "rDepth": 1.7, "rsPow": 0.6, "rMin": 0.3},
	modeWeb:    {"nodeN": 30, "thr": 0.72, "signals": 5, "nodeR": 1.4, "nodeRDepth": 1.8, "lineW": 0.8, "rsPow": 0.6, "rMin": 0.3},
	modeBraid:  {"strandN": 52, "turns": 3, "ghostN": 150, "rBase": 1.2, "rDepth": 1.8, "rsPow": 0.6, "rMin": 0.3},
	modeRibbon: {"lanes": 5, "segs": 88, "ghostN": 150, "rBase": 1.1, "rDepth": 1.7, "rsPow": 0.6, "rMin": 0.3},
	modeRing:   {"lanes": 5, "segs": 88, "ghostN": 0, "faceOn": 1, "rBase": 1.1, "rDepth": 1.7, "rsPow": 0.6, "rMin": 0.3},
	modeMorph:  {"rDot": 0.021, "iconD": 1, "rMin": 0.25},
}

// sizePreset is one mode's tuning at one size: its speed, how its dot counts
// and radii scale, and numbers it sets outright.
type sizePreset struct {
	speed, count, size float64
	extra              opts
}

// presets are indexed by mode, then by Size.index.
var presets = map[mode][2]sizePreset{
	modeOrbits: {
		{speed: 1.885, count: 1, size: 1},
		{speed: 3.9, count: 0.238, size: 2.4},
	},
	modeGlobe: {
		{speed: 2.015, count: 0.42, size: 1.15, extra: opts{"scanMul": 4.08, "dimBase": 0.45}},
		{speed: 2.665, count: 0.105, size: 1.75, extra: opts{"scanMul": 4.335, "dimBase": 0.45}},
	},
	modeRubik: {
		{speed: 1.82, count: 0.35, size: 1.05},
		{speed: 1.95, count: 0.088, size: 1.9},
	},
	modeWave: {
		{speed: 4.388, count: 0.341, size: 1},
		{speed: 3.998, count: 0.105, size: 1.6},
	},
	modeWeb: {
		{speed: 3.315, count: 1.35, size: 0.95},
		{speed: 6.63, count: 0.25, size: 1.52},
	},
	modeBraid: {
		{speed: 1.625, count: 0.5, size: 1},
		{speed: 2.75, count: 0.1125, size: 1.36},
	},
	modeRibbon: {
		{speed: 2.34, count: 0.25, size: 0.85, extra: opts{"spin": 0, "bandMul": 3.9, "wobMul": 1}},
		{speed: 3.12, count: 0.051, size: 1.073, extra: opts{"spin": 0, "bandMul": 4.94, "wobMul": 1}},
	},
	modeRing: {
		{speed: 3.24, count: 0.25, size: 0.956, extra: opts{"spin": 0, "bandMul": 3.627, "wobMul": 0.368}},
		{speed: 3.78, count: 0.028, size: 1.622, extra: opts{"spin": 0, "bandMul": 3.968, "wobMul": 0.565}},
	},
	modeMorph: {
		{speed: 2.405, count: 0.702, size: 0.395, extra: opts{"spread": 1.45}},
		{speed: 2.08, count: 0.53, size: 1.011, extra: opts{"spread": 1.45}},
	},
}

// countPairs are 2D lattices: each axis scales by the square root of the
// count so the total scales by the count.
var countPairs = [][2]string{
	{"latRings", "lonDensity"},
	{"rings", "lonDensity"},
	{"lanes", "segs"},
}

var (
	countKeys       = []string{"orbitN", "ghostN", "nodeN", "strandN", "signals"}
	iconDensityKeys = []string{"iconD"}
	radiusKeys      = []string{"rBase", "rDepth", "rActive", "rDot", "ghostR", "partR", "partRDepth", "nodeR", "nodeRDepth"}
)

func scaleCounts(o opts, scale float64) {
	done := map[string]bool{}
	rt := math.Sqrt(scale)
	for _, p := range countPairs {
		a, b := p[0], p[1]
		va, okA := o[a]
		vb, okB := o[b]
		if okA && okB && !done[a] && !done[b] {
			o[a] = max(2, math.Round(va*rt))
			o[b] = max(2, math.Round(vb*rt))
			done[a], done[b] = true, true
		}
	}
	for _, k := range countKeys {
		// Zero means the mode has no such layer (ring has no ghost sphere),
		// and scaling must not bring it back as one stray dot.
		if v, ok := o[k]; ok && v != 0 && !done[k] {
			o[k] = max(1, math.Round(v*scale))
		}
	}
	for _, k := range iconDensityKeys {
		if v, ok := o[k]; ok {
			o[k] = max(0.02, v*scale)
		}
	}
}

func scaleRadii(o opts, scale float64) {
	for _, k := range radiusKeys {
		if v, ok := o[k]; ok {
			o[k] = v * scale
		}
	}
	o["rSizeMul"] = o.get("rSizeMul", 1) * scale
}

// preset is a state at a size resolved to its mode, speed and final numbers.
type preset struct {
	mode  mode
	speed float64
	opts  opts
}

// resolved holds every state at every size, worked out once: the numbers
// never change, and a frame should not redo the work.
var resolved = resolveAll()

func resolveAll() (out [numStates][2]preset) {
	for s := range numStates {
		m := stateMode[s]
		for zi := range 2 {
			ps := presets[m][zi]
			o := opts{}
			for k, v := range baseProfiles[m] {
				o[k] = v
			}
			if ps.count != 1 {
				scaleCounts(o, ps.count)
			}
			if ps.size != 1 {
				scaleRadii(o, ps.size)
			}
			for k, v := range ps.extra {
				o[k] = v
			}
			out[s][zi] = preset{mode: m, speed: ps.speed, opts: o}
		}
	}
	return out
}
