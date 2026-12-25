package shell

import (
	"hash/fnv"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

// The stones are alive, quietly. At rest a stone blinks now and then, each
// on its own rhythm (its id's), so a row of them never blinks together,
// and once in a while glances aside. What it is doing shows in its face: at
// work it reads, eyes lowered, looking from side to side; waiting on the
// user it looks out, eyes wide, and gives a small hop now and then; when its
// last run failed it frowns, still; offline, disabled or not there, it
// sleeps, dim. With reduced motion each mood is a still pose. Between
// movements nothing is drawn: a face asks for frames only while it moves,
// and for one frame when it next will.

// faceMood is what a face says.
type faceMood uint8

const (
	faceIdle faceMood = iota
	faceWork
	faceWait
	faceFail
	faceAsleep
)

// faceClock is the faces' time: seconds since the first face was drawn,
// run on by the frames that draw them. Pinned, it stands where it is set,
// for screenshots that come out the same every run.
type faceClock struct {
	at     time.Time
	t      float64
	pinned bool
}

// tick runs the clock on to now and returns it.
func (k *faceClock) tick(now time.Time) float64 {
	if k.pinned {
		return k.t
	}
	if !k.at.IsZero() {
		k.t += max(now.Sub(k.at).Seconds(), 0)
	}
	k.at = now
	return k.t
}

// faceUI is the living faces' state kept on Shell.
type faceUI struct {
	clock faceClock
	// still draws every face in its mood's still pose, as with reduced
	// motion (the tests' screens).
	still bool
	// indexMood is Index's mood, worked out once a build.
	indexMood   faceMood
	indexMoodOK bool
}

// stoneFace draws stone f, size across and cropped round, in mood; key
// (the bot's id, as its face is picked by) sets its own rhythm, the same on
// every device.
func (s *Shell) stoneFace(c *ui.Context, f stoneface.Face, mood faceMood, key string, size float32) {
	seed := faceSeed(key)
	still := s.faces.still || c.Preferences().ReduceMotion || s.settings.Appearance.ReduceMotion
	dark := stonesDark
	ui.Box(c).Size(size, size).Radius(size / 2).Clip().Shrink(0).Children(func() {
		ui.Box(c).Size(size, size).Draw(func(p *ui.Painter, r ui.Rect) {
			pose, hold, fps := facePose(mood, seed, s.faces.clock.tick(p.Now()), still)
			p.Image(poseBitmap(f, dark, pose), r, ui.Cover)
			switch {
			case still || s.faces.clock.pinned:
			case hold == 0:
				p.AnimationFrameRate(fps)
			case !math.IsInf(hold, 1):
				p.After(time.Duration(hold * float64(time.Second)))
			}
		})
	})
}

// faceSeed is the rhythm of the face of key.
func faceSeed(key string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(key))
	return h.Sum64()
}

// moodPose is a mood's pose at rest, and its still pose.
func moodPose(m faceMood) stoneface.Pose {
	switch m {
	case faceWork:
		return stoneface.Pose{Open: .75, LookY: .012}
	case faceWait:
		return stoneface.Pose{Open: 1, Wide: true, LookY: -.002}
	case faceFail:
		return stoneface.Pose{Open: 1, LookY: .012, Worry: true}
	case faceAsleep:
		return stoneface.Pose{Asleep: true}
	}
	return stoneface.Rest
}

// The faces' timing, in seconds. Each face's time is cut in slots of
// blinkSlot, one blink in each in its first blinkSpread, so blinks come 4 to
// 8 s apart; now and then a second follows the first. At rest, a slot now
// and then holds a glance after its blink. At work the eyes read: they hold
// on one side readHold, cross in readMove, hold on the other. Waiting, the
// stone hops for bobLen every bobEvery.
const (
	blinkSlot   = 6.0
	blinkSpread = 2.0
	blinkLen    = .18
	readHold    = 1.45
	readMove    = .25
	bobEvery    = 2.6
	bobLen      = .7
)

// facePose is the pose of a face in mood m at time t, seed its rhythm; how
// long it holds (0 while it moves, +Inf for good) and, moving, the frame
// rate its motion wants.
func facePose(m faceMood, seed uint64, t float64, still bool) (pose stoneface.Pose, hold float64, fps float32) {
	pose = moodPose(m)
	if still || m == faceFail || m == faceAsleep {
		return pose, math.Inf(1), 0
	}
	hold = math.Inf(1)
	moving := func(rate float32) { hold, fps = 0, max(fps, rate) }
	until := func(d float64) {
		if hold > 0 {
			hold = min(hold, d)
		}
	}
	// Blinks, in this slot and the next.
	start := blinkSlot * faceRand(seed, 0, 1)
	n := math.Floor((t - start) / blinkSlot)
	shut := 0.0
	for _, k := range []float64{n, n + 1} {
		at := start + k*blinkSlot + blinkSpread*faceRand(seed, int64(k), 2)
		blinks := []float64{at}
		if faceRand(seed, int64(k), 3) < .2 {
			blinks = append(blinks, at+.3)
		}
		for _, b := range blinks {
			switch {
			case t >= b && t < b+blinkLen:
				shut = blinkShut(t - b)
				moving(30)
			case b > t:
				until(b - t)
			}
		}
	}
	pose.Open = math.Round(pose.Open*(1-shut)*8) / 8
	switch m {
	case faceIdle:
		// A glance aside, in about one slot of three, after its blink.
		if faceRand(seed, int64(n), 4) < .3 {
			g := start + n*blinkSlot + 2.6 + 1.4*faceRand(seed, int64(n), 5)
			to := -.022
			if faceRand(seed, int64(n), 6) < .5 {
				to = .024
			}
			stay := .7 + .5*faceRand(seed, int64(n), 7)
			a := 0.0
			switch d := t - g; {
			case d < 0:
				until(-d)
			case d < .16:
				a = easeInOut(d / .16)
				moving(30)
			case d < .16+stay:
				a = 1
				until(.16 + stay - d)
			case d < .34+stay:
				a = 1 - easeInOut((d-.16-stay)/.18)
				moving(30)
			}
			pose.LookX = quant(lerp64(stoneface.Rest.LookX, to, a), .004)
			pose.LookY = quant(lerp64(stoneface.Rest.LookY, -.004, a), .004)
		}
	case faceWork:
		// Reading: left, across, right, back.
		const turn = 2 * (readHold + readMove)
		pos := math.Mod(t+turn*faceRand(seed, 0, 8), turn)
		g := -1.0
		switch {
		case pos < readHold:
			until(readHold - pos)
		case pos < readHold+readMove:
			g = -1 + 2*easeInOut((pos-readHold)/readMove)
			moving(30)
		case pos < turn-readMove:
			g = 1
			until(turn - readMove - pos)
		default:
			g = 1 - 2*easeInOut((pos-turn+readMove)/readMove)
			moving(30)
		}
		pose.LookX = quant(.016*g, .004)
	case faceWait:
		// A small hop, up and down.
		pos := math.Mod(t+bobEvery*faceRand(seed, 0, 9), bobEvery)
		if pos < bobLen {
			pose.Lift = quant(.036*math.Sin(math.Pi*pos/bobLen), .004)
			moving(30)
		} else {
			until(bobEvery - pos)
		}
	}
	return pose, hold, fps
}

// blinkShut is how shut the eyes are d into a blink: they close quickly,
// stay shut a moment, and open a little slower.
func blinkShut(d float64) float64 {
	switch {
	case d < .06:
		return d / .06
	case d < .1:
		return 1
	}
	return max(0, 1-(d-.1)/.08)
}

func easeInOut(x float64) float64 {
	x = min(max(x, 0), 1)
	return x * x * (3 - 2*x)
}

func lerp64(a, b, k float64) float64 { return a + (b-a)*k }

// quant rounds v to a step, so poses come from a few that are kept.
func quant(v, step float64) float64 { return math.Round(v/step) * step }

// faceRand is a number in [0, 1) for a face's seed, a slot and a use: the
// same every run.
func faceRand(seed uint64, slot int64, use uint64) float64 {
	x := seed ^ uint64(slot)*0x9e3779b97f4a7c15 ^ use*0xd1b54a32d192ed03
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return float64(x>>11) / (1 << 53)
}

// botMood is what a bot's face says, from what the window already knows of
// it: its status, and its cards on the board (waiting on the user, at
// work, or its latest one failed). Index's is her own (indexMoodNow).
func (s *Shell) botMood(ct app.Contact) faceMood {
	if ct.ID == bots.IndexID {
		return s.indexMoodNow()
	}
	if ct.Status == "offline" || ct.Status == "disabled" {
		return faceAsleep
	}
	m := faceIdle
	if ct.Status == "busy" {
		m = faceWork
	}
	var latest *app.BoardItem
	items := s.boardItems()
	for i, it := range items {
		if it.ReadOnly || isOrchCard(it) || it.Assignee != ct.ID || (it.Home != "" && ct.Home != it.Home) {
			continue
		}
		switch k, _ := s.itemMark(it); k {
		case markWait:
			return faceWait
		case markRun:
			m = faceWork
		}
		if latest == nil || it.UpdatedAt.After(latest.UpdatedAt) {
			latest = &items[i]
		}
	}
	if m == faceIdle && latest != nil && latest.State == board.Failed {
		return faceFail
	}
	return m
}

// indexMoodNow is Index's mood: asleep while her runtime is not there or
// not ready; else as her sidebar line reads (indexState): troubled when the
// line names a failure of hers, waiting while her share of 待处理 holds
// anything (indexWaiting), else at work while her own work runs (indexWork).
func (s *Shell) indexMoodNow() faceMood {
	if s.faces.indexMoodOK {
		return s.faces.indexMood
	}
	m := faceIdle
	if s.indexRuntime() != indexReady {
		m = faceAsleep
	} else {
		switch sum, w := s.indexWaiting(), s.indexWork(); {
		case w.failNamed(sum) != "":
			m = faceFail
		case sum.n > 0:
			m = faceWait
		case w.running > 0:
			m = faceWork
		}
	}
	s.faces.indexMood, s.faces.indexMoodOK = m, true
	return m
}
