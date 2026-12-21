package smartui

import (
	"math"
	"testing"
)

func TestCompileAndStreamingRepair(t *testing.T) {
	full := `{
		"title": "房贷计算器",
		"state": {"principal": 1000000, "rate": 3.5, "years": 30},
		"computed": {
			"months": "years * 12",
			"mr": "rate / 1200",
			"monthly": "principal * mr * (1 + mr)^months / ((1 + mr)^months - 1)"
		},
		"children": [
			{"type": "slider", "label": "贷款总额", "bind": "principal", "min": 100000, "max": 5000000, "step": 50000, "unit": "元"},
			{"type": "metrics", "items": [{"label": "月供", "expr": "monthly", "format": "currency:¥"}]}
		]
	}`

	doc, err := Compile(full, false)
	if err != nil {
		t.Fatalf("Compile full failed: %v", err)
	}
	if doc.Title != "房贷计算器" || len(doc.Nodes()) != 2 {
		t.Fatalf("unexpected doc: %+v", doc)
	}

	// Simulate streaming: progressively feed prefixes and ensure partial JSON
	// never panics and produces valid documents once the first component appears.
	parsedOnce := false
	for cut := 10; cut < len(full); cut += 17 {
		d, err := Compile(full[:cut], true)
		if err != nil {
			t.Fatalf("streaming Compile at %d failed: %v (prefix=%q)", cut, err, full[:cut])
		}
		if d.Title == "房贷计算器" && len(d.Nodes()) >= 1 {
			parsedOnce = true
		}
	}
	if !parsedOnce {
		t.Fatal("expected partial streaming document to produce components before closing")
	}
}

func TestStatePreservedAcrossStreamingUpdates(t *testing.T) {
	st := NewRuntimeState()

	// Chunk 1 arrives with initial state.
	d1, err := Compile(`{"title":"预算","state":{"people":2,"budget":200},"children":[{"type":"slider","bind":"people"}]}`, true)
	if err != nil {
		t.Fatal(err)
	}
	st.Sync(d1)
	if got := st.Float("people", 0); got != 2 {
		t.Fatalf("people = %v, want 2", got)
	}

	// User drags slider mid-stream!
	st.Set("people", 6.0)

	// Chunk 2 arrives with more state keys and same default for "people".
	d2, err := Compile(`{"title":"预算","state":{"people":2,"budget":200,"tip":10},"computed":{"each":"(budget * (1 + tip/100)) / people"},"children":[{"type":"slider","bind":"people"}]}`, false)
	if err != nil {
		t.Fatal(err)
	}
	st.Sync(d2)

	// User's "people" must stay 6, while new key "tip" is initialized to 10.
	if got := st.Float("people", 0); got != 6 {
		t.Fatalf("people overwritten during stream: got %v, want 6", got)
	}
	if got := st.Float("tip", 0); got != 10 {
		t.Fatalf("new state key tip not synced: got %v, want 10", got)
	}
	env := st.Env(d2)
	each := asFloat(env["each"])
	want := 220.0 / 6.0
	if math.Abs(each-want) > 1e-6 {
		t.Fatalf("computed each = %v, want %v", each, want)
	}

	// Reset restores defaults.
	st.Reset()
	if got := st.Float("people", 0); got != 2 {
		t.Fatalf("after Reset people = %v, want 2", got)
	}
}

func TestEvalAndInterpolate(t *testing.T) {
	env := map[string]any{"price": 49.5, "qty": 3.0, "vip": true, "name": "Alcove"}
	cases := []struct {
		tpl  string
		want string
	}{
		{"总计 {{ price * qty | currency:¥ }}", "总计 ¥148.50"},
		{"折扣 {{ vip ? 0.85 : 1 | percent:0 }}", "折扣 85%"},
		{"{{ name }} × {{ qty | int }}", "Alcove × 3"},
		{"最大 {{ max(10, 25, 18) }}，四舍五入 {{ round(3.14159, 2) }}", "最大 25，四舍五入 3.14"},
		{"{{ clamp(120, 0, 100) }}", "100"},
	}
	for _, tc := range cases {
		if got := Interpolate(tc.tpl, env); got != tc.want {
			t.Errorf("Interpolate(%q) = %q, want %q", tc.tpl, got, tc.want)
		}
	}
}

func TestCompileChartShorthand(t *testing.T) {
	src := `{"type":"line","title":"月度活跃","labels":["1月","2月","3月"],"series":[{"name":"Web","values":[120,180,240]}]}`
	doc, err := CompileChart(src, false)
	if err != nil {
		t.Fatalf("CompileChart failed: %v", err)
	}
	nodes := doc.Nodes()
	if len(nodes) != 1 || nodes[0].Type != "chart" || nodes[0].Kind != "line" {
		t.Fatalf("unexpected chart node: %+v", nodes)
	}
}
