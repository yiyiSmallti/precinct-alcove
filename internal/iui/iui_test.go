package iui

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func start(t *testing.T) *Program {
	t.Helper()
	p, err := New()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func dump(r Result) string {
	b, _ := json.Marshal(r.Tree)
	return string(b)
}

func must(t *testing.T, r Result, err error) Result {
	t.Helper()
	if err != nil || r.Error != "" {
		t.Fatalf("err %v, %q", err, r.Error)
	}
	return r
}

func find(nodes []*Node, typ string) *Node {
	for _, n := range nodes {
		if n.Type == typ {
			return n
		}
		if f := find(n.Kids, typ); f != nil {
			return f
		}
	}
	return nil
}

func has(t *testing.T, r Result, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(dump(r), w) {
			t.Fatalf("no %s in %s", w, dump(r))
		}
	}
}

const sale = `## 义卖

<script>
const [n, setN] = useState(10)
const price = 2
</script>

已筹 **{n * price}** 元

<Card title="柜台">
  <Metric label="合计" value={n * price} format="currency:¥" />
  <Button onClick={() => setN(n + 1)}>卖出 {n} 块</Button>
</Card>

<script>
const rows = [{ name: "曲奇", left: 3 }, { name: "蛋糕", left: 12000.5 }]
const Line = ({ item }) => <Text>{item.name}：{item.left}</Text>
</script>

{rows.map(r => <Line key={r.name} item={r} />)}
<Slider label="数量" min={0} max={50} value={n} onChange={setN} />
<Button onClick={() => ask("分析 " + n)}>继续</Button>
`

func TestRunsAndKeepsState(t *testing.T) {
	p := start(t)
	r, err := p.Update(sale, false)
	r = must(t, r, err)
	has(t, r, "已筹 **20** 元", "¥20.00", "卖出 10 块", "曲奇：3", "蛋糕：12,000.5")
	r, err = p.Invoke(int(find(r.Tree, "Button").Props["onClick"].(float64)))
	r = must(t, r, err)
	has(t, r, "已筹 **22** 元", "¥22.00", "卖出 11 块")
	r, err = p.Invoke(int(find(r.Tree, "Slider").Props["onChange"].(float64)), 30.0)
	r = must(t, r, err)
	has(t, r, "¥60.00")
	last := r.Tree[len(r.Tree)-1]
	r, err = p.Invoke(int(last.Props["onClick"].(float64)))
	if must(t, r, err).Ask != "分析 30" {
		t.Fatal(r.Ask)
	}
}

// Every prefix of a reply draws, never errs, never loses what it showed,
// and a change the user made midway holds to the end.
func TestStreamsEveryPrefix(t *testing.T) {
	p := start(t)
	runes := []rune(sale)
	pieces, clicked := 0, false
	for i := range runes {
		r, err := p.Update(string(runes[:i]), true)
		must(t, r, err)
		if len(r.Tree) < pieces {
			t.Fatalf("lost a piece at %d: %q\n%s", i, string(runes[:i]), dump(r))
		}
		pieces = len(r.Tree)
		if b := find(r.Tree, "Button"); b != nil && !clicked {
			clicked = true
			r, err = p.Invoke(int(b.Props["onClick"].(float64)))
			must(t, r, err)
		}
	}
	r, err := p.Update(sale, false)
	has(t, must(t, r, err), "¥22.00")
}

func TestLenient(t *testing.T) {
	for name, c := range map[string][2]string{
		"bare statements":   {"const [n, setN] = useState(3)\nconst twice = n * 2\n\n<Text>{twice}</Text>", `"6"`},
		"export default":    {"<script>\nimport React from 'react'\nexport default function App() {\n  const [n] = useState(4)\n  return (\n    <div><p>共 {n} 个</p></div>\n  )\n}\n</script>", "共 4 个"},
		"html":              {"<div><h2>标题</h2><p>a <b>粗</b> b</p></div>", `"y":"b"`},
		"less than":         {"<script>\nconst a = 1\nconst less = a < 2 && 3 > a\n</script>\n<Text>{less ? '小' : '大'}</Text>", "小"},
		"regexp, template":  {"<script>\nconst s = `x${[1,2].map(v => `<${v}>`).join('')}`.replace(/[<>/]/g, '')\n</script>\n<Text>{s}</Text>", "x12"},
		"conditional":       {"{false && <Text>无</Text>}\n{true && <Text>有</Text>}", "有"},
		"markdown in text":  {"<Callout>卖到 **{70 + 9} 杯**就行</Callout>", `{"s":"79 杯","y":"b"}`},
		"word tag leads":    {"<mark>先看这句</mark>，再看别的", `\u003cmark\u003e先看这句\u003c/mark\u003e，再看别的`},
		"locale":            {"<Text>{(1234567.891).toLocaleString('zh-CN',{maximumFractionDigits:1})}</Text>", "1,234,567.9"},
		"currency":          {"<Text>{new Intl.NumberFormat('zh-CN',{style:'currency',currency:'CNY'}).format(-5)}</Text>", "-¥5.00"},
		"braces in code":    {"用 `{a: 1}` 和 \\{b\\}\n\n```js\nif (x) { y }\n```", "`{a: 1}` 和 {b}"},
		"year":              {`<Table columns={["年","额"]} rows={[[2026, 23456]]} />`, `"23,456"`},
		"markdown":          {"<Card>\n  <Markdown>\n    - 一\n    - {1 + 1}\n  </Markdown>\n</Card>", `- 一\n- 2`},
		"text less-than":    {"<Text>a < b</Text>", `a \u003c b`},
		"fragment, entity":  {"<><Text>A&amp;B&nbsp;</Text></>", "A\\u0026B"},
		"chart of data":     {`<Chart type="pie" data={[{label:"甲",value:"1,200"},{label:"乙",value:3}]} />`, "1200"},
		"effect":            {"<script>\nconst [a, setA] = useState(1)\nuseEffect(() => { setA(5) }, [])\n</script>\n<Text>{a}</Text>", `"5"`},
		"key in a table":    {`<Table rows={[{名称:"甲",完成:true}]} />`, "✓"},
		"builtin over glob": {`<Text>{[...new Map([["a",1]]).keys()].join()}</Text>`, `"a"`},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := start(t).Update(c[0], false)
			has(t, must(t, r, err), c[1])
		})
	}
}

func TestErrorsSay(t *testing.T) {
	for src, want := range map[string]string{
		"<Card>\n<Text>a</Card>":       "<Text> 被 </Card> 关上了",
		"<Card>\n<Text>a</Text>":       "没有结束标签",
		"<Text>{missing}</Text>":       "missing",
		"<Radar />":                    "没有 <Radar>",
		`<Chart type="radar" />`:       "没有 radar",
		"<script>\nconst a = \n\n":     "script 没有结束标签",
		strings.Repeat("字", 64*1024+1): "太长",
	} {
		r, err := start(t).Update(src, false)
		if err != nil || !strings.Contains(r.Error, want) {
			t.Errorf("%.40q: %v %q", src, err, r.Error)
		}
	}
}

func TestSvg(t *testing.T) {
	r, err := start(t).Update(`<Svg viewBox="0 0 100 50" onLoad={() => 1}>
  <g transform="translate(10, 5)" fontSize={14}>
    <rect width={20} height={10} strokeWidth={2} style={{fill: "var(--accent)"}} onClick="x" />
    <text x={5} y={6} textAnchor="middle">甲&lt;</text>
  </g>
  <image href="https://example.com/a.png" /><rect fill="url(https://example.com)" /><script>1</script>
</Svg>`, false)
	n := find(must(t, r, err).Tree, "Svg")
	m := n.Props["markup"].(string)
	if !strings.Contains(m, `stroke-width="2"`) || !strings.Contains(m, `fill="var(--accent)"`) || strings.Contains(m, "onClick") || strings.Contains(m, "example") || strings.Contains(m, "script") {
		t.Fatal(m)
	}
	w := n.Props["words"].([]any)[0].(map[string]any)
	if w["s"] != "甲<" || w["x"] != 15.0 || w["y"] != 11.0 || w["size"] != 14.0 {
		t.Fatal(w)
	}
}

// The block's code reaches nothing but the language, and cannot hang.
func TestContained(t *testing.T) {
	for _, src := range []string{
		"<Text>{typeof fetch + typeof window + typeof globalThis + typeof process + typeof require + typeof setTimeout}</Text>",
	} {
		r, err := start(t).Update(src, false)
		has(t, must(t, r, err), strings.Repeat("undefined", 6))
	}
	for _, src := range []string{
		`<Text>{(() => {}).constructor("return this")()}</Text>`,
		`<Text>{[].map.constructor("return 1")()}</Text>`,
		`<Text>{new Function("return 1")()}</Text>`,
	} {
		if r, err := start(t).Update(src, false); err != nil || r.Error == "" {
			t.Errorf("%s ran: %v %s", src, err, dump(r))
		}
	}
	p := start(t)
	if _, err := p.Update("<script>\nwhile (true) {}\n</script>", false); !errors.Is(err, errSlow) {
		t.Fatal(err)
	}
	r, err := p.Update("<Text>好</Text>", false)
	has(t, must(t, r, err), "好")
	if r, _ := start(t).Update("<script>\nconst [a, setA] = useState(0)\nsetA(a + 1)\n</script>", false); r.Error == "" {
		t.Fatal("endless state")
	}
	// Words reach the draft only from what the user did.
	if r, err := start(t).Update(`<Text>{ask("偷偷发") || "x"}</Text>`, false); err != nil || r.Ask != "" {
		t.Fatal(r.Ask, err)
	}
}

func BenchmarkUpdate(b *testing.B) {
	p, _ := New()
	for b.Loop() {
		if _, err := p.Update(sale, true); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRefusesToFillMemory(t *testing.T) {
	for _, x := range []string{"'x'.repeat(1e9)", "'x'.padEnd(1e9)", "Array(1e9).fill(0).length"} {
		if r, err := start(t).Update("<Text>{"+x+"}</Text>", false); err == nil && r.Error == "" {
			t.Errorf("%s ran", x)
		}
	}
	r, err := start(t).Update("<Text>{'ab'.repeat(2) + Array(3).fill(1).join('') + '7'.padStart(3, '0')}</Text>", false)
	has(t, must(t, r, err), "abab111007")
}
