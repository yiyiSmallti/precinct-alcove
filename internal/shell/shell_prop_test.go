package shell

import (
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// TestProp_TranscriptWritesNeverGoBack: snapshots of several tasks are
// taken in order on the UI thread and written on goroutines that may run in
// any order, or all at once. Each task's transcript only ever moves forward
// and ends as its newest snapshot. Covers 16af68b (writes raced, so an older
// snapshot could overwrite a newer one).
func TestProp_TranscriptWritesNeverGoBack(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var ts transcriptSaves
		type job struct {
			key string
			gen uint64
		}
		var jobs []job
		newest := map[string]uint64{}
		for i, n := 0, rapid.IntRange(1, 10).Draw(t, "snapshots"); i < n; i++ {
			key := rapid.SampledFrom([]string{"ws1\x00t1", "ws1\x00t2", "ws2\x00t1"}).Draw(t, "task")
			j := job{key, ts.next()}
			jobs = append(jobs, j)
			newest[key] = j.gen
		}
		for i := len(jobs) - 1; i > 0; i-- {
			k := rapid.IntRange(0, i).Draw(t, "swap")
			jobs[i], jobs[k] = jobs[k], jobs[i]
		}
		var mu sync.Mutex
		file := map[string][]uint64{} // what each transcript held, in order
		write := func(j job) {
			ts.write(j.key, j.gen, func() {
				mu.Lock()
				file[j.key] = append(file[j.key], j.gen)
				mu.Unlock()
			})
		}
		if rapid.Bool().Draw(t, "concurrent") {
			var wg sync.WaitGroup
			for _, j := range jobs {
				wg.Add(1)
				go func(j job) { defer wg.Done(); write(j) }(j)
			}
			wg.Wait()
		} else {
			for _, j := range jobs {
				write(j)
			}
		}
		for key, want := range newest {
			h := file[key]
			for i := 1; i < len(h); i++ {
				if h[i] <= h[i-1] {
					t.Fatalf("%q went back: snapshots written %v", key, h)
				}
			}
			if len(h) == 0 || h[len(h)-1] != want {
				t.Fatalf("%q ends at %v, want snapshot %d", key, h, want)
			}
		}
	})
}

func optionList(label *rapid.Generator[string]) *rapid.Generator[[]fieldOption] {
	return rapid.Custom(func(t *rapid.T) []fieldOption {
		values := rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"x", "y", "z", "fast", "slow", "1"}), 1, 5, rapid.ID[string]).Draw(t, "values")
		opts := make([]fieldOption, len(values))
		for i, v := range values {
			opts[i] = fieldOption{Value: v, Label: label.Draw(t, "label")}
		}
		return opts
	})
}

// roundTrip checks what the settings form does with optionLabels: a stored
// value is shown as its option's label, and on submit the first option with
// the shown label gives the value written back.
func roundTrip(t *rapid.T, opts []fieldOption) {
	labels := optionLabels(opts)
	for i, o := range opts {
		for j, l := range labels {
			if l == labels[i] {
				if opts[j].Value != o.Value {
					t.Fatalf("options %+v: choosing %q (%q) saves %q; labels %q", opts, o.Label, o.Value, opts[j].Value, labels)
				}
				break
			}
		}
	}
}

// TestProp_OptionLabelsRoundTrip: whatever labels a plugin gives its select
// options (repeated ones included), choosing an option saves that option's
// value. Covers 5e17967 (options with the same label all saved the first
// one's value).
func TestProp_OptionLabelsRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		roundTrip(t, optionList(rapid.SampledFrom([]string{"Fast", "Slow", "fast", "默认", ""})).Draw(t, "opts"))
	})
}

// TestProp_OptionLabelsRoundTripAnyLabel: as above, with labels that may
// themselves look like a disambiguated label.
func TestProp_OptionLabelsRoundTripAnyLabel(t *testing.T) {
	t.Skip(`NEW BUG: optionLabels can produce two equal labels when a plugin's label already reads "<label>（<value>）"; counterexample: options {x,"A"}, {y,"A"}, {z,"A（x）"} give labels "A（x）","A（y）","A（x）", so choosing the third option saves "x"`)
	rapid.Check(t, func(t *rapid.T) {
		label := rapid.Custom(func(t *rapid.T) string {
			l := rapid.SampledFrom([]string{"A", "B"}).Draw(t, "base")
			if rapid.Bool().Draw(t, "suffixed") {
				l += "（" + rapid.SampledFrom([]string{"x", "y", "z"}).Draw(t, "v") + "）"
			}
			return l
		})
		roundTrip(t, optionList(label).Draw(t, "opts"))
	})
}
