package shell

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// iuiChat opens a conversation and returns what streams text into it.
func iuiChat(t *testing.T) (*Shell, *ui.Tester, *wsView, *ev, func(string)) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1100, 1200)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-ui"}
	r.status(s, "running")
	r.user(s, "算一下咖啡摊每天赚多少")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, "chat-ui"
	s.mu.Unlock()
	return s, tt, v, r, func(text string) {
		b, _ := json.Marshal(map[string]any{
			"sessionId": "chat-ui", "kind": "chunk", "turn": 1, "step": 1, "attempt": "a1",
			"chunk": map[string]any{"type": "text-delta", "index": 0, "text": text},
		})
		s.OnEvent("rt1", alrt.Event{Method: "session.live", Params: b})
	}
}

func iuiSay(s *Shell, r *ev, text string) {
	r.emit(s, "assistant/message", map[string]any{"turn": 1, "step": 1,
		"message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": text}}}})
	r.status(s, "idle")
}

// iuiWait draws frames until text shows: a block runs off the window's thread.
func iuiWait(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		if tt.HasText(text) {
			return
		}
	}
	t.Fatalf("no %q; texts: %q", text, tt.Texts())
}

const stand = "<script>\nconst [cups, setCups] = useState(120)\nconst profit = cups * 11.5 - 900\n</script>\n\n" +
	"<Metric label=\"每天利润\" value={profit} format=\"currency:¥\" />\n<Button onClick={() => setCups(cups + 100)}>多卖 100 杯</Button>\n"

func TestIntelligentUIStreamsAndKeepsState(t *testing.T) {
	s, tt, v, r, stream := iuiChat(t)
	stream("先看结论。\n\n```ui\n" + stand)
	iuiWait(t, tt, "¥480.00")
	iuiWait(t, tt, "多卖 100 杯")
	if tt.HasText("查看源码") {
		t.Fatal("the source is offered before the block is whole")
	}
	clickLine(t, tt, "多卖 100 杯")
	iuiWait(t, tt, "¥1,630.00")

	rest := "\n<Callout title=\"结论\">卖出 {cups} 杯</Callout>\n<Button onClick={() => ask(`分析 ${cups} 杯`)}>继续问</Button>\n"
	stream(rest + "```\n")
	iuiWait(t, tt, "卖出 220 杯")
	iuiSay(s, r, "先看结论。\n\n```ui\n"+stand+rest+"```\n")
	iuiWait(t, tt, "查看源码")
	iuiWait(t, tt, "卖出 220 杯")

	clickLine(t, tt, "继续问")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		tt.Frame()
		s.mu.Lock()
		task := v.tasks["chat-ui"]
		got := task != nil && task.input == "分析 220 杯"
		s.mu.Unlock()
		if got {
			return
		}
	}
	t.Fatal("the question is not in the draft")
}

func TestIntelligentUIBrokenShowsSource(t *testing.T) {
	s, tt, _, r, _ := iuiChat(t)
	iuiSay(s, r, "```ui\n<Card><Text>{missing.value}</Text></Card>\n```")
	iuiWait(t, tt, "<Card><Text>{missing.value}</Text></Card>")
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "这个界面没能画出来") {
			return
		}
	}
	t.Fatalf("no reason given: %q", tt.Texts())
}

func TestIntelligentUIOffIsText(t *testing.T) {
	s, tt, _, r, _ := iuiChat(t)
	s.setChat(func(o *app.ChatOptions) { o.PlainFigures = true })
	iuiSay(s, r, "```ui\n<Badge>甲</Badge>\n```")
	iuiWait(t, tt, "<Badge>甲</Badge>")
}

func TestIntelligentUIMenuDraft(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	v.draft = "指标看板"
	tt.Frame()
	boardClick(t, tt, "加到这条消息")
	item, ok := tt.Find("可视化回复")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.Move(item.X+10, item.Y+6)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("智能界面") {
		boardClick(t, tt, "可视化回复")
	}
	boardClick(t, tt, "智能界面")
	if !strings.HasPrefix(v.draft, "指标看板\n\n/intelligent-ui ") || len(v.tasks) != 0 {
		t.Fatal(v.draft)
	}
}

// gallery has every component in it, so that none draws nothing or fails.
const gallery = `<script>
const [cups, setCups] = useState(120)
const [who, setWho] = useState("甲")
const [on, setOn] = useState(true)
const [note, setNote] = useState("")
const months = ["7 月", "8 月", "9 月", "10 月"]
</script>

## 咖啡摊一天能赚多少

每杯毛利 **11.5 元**，固定成本 900 元。

<Slider label="每天卖出" min={0} max={300} step={5} value={cups} onChange={setCups} unit=" 杯" />

<Grid columns={3}>
  <Metric label="每天利润" value={cups * 11.5 - 900} format="currency:¥" tone="done" />
  <Metric label="回本需要" value={79} unit=" 杯" />
  <Metric label="毛利率" value={0.639} format="percent:1" delta="+2.1 个点" />
</Grid>

<Chart type="bar" title="上周每天" data={[{ label: "一", value: 96 }, { label: "二", value: 104 }, { label: "三", value: 88 }, { label: "四", value: 121 }, { label: "五", value: 143 }]} unit=" 杯" height={160} />

<Grid columns={4}><Metric label="一月" value={41200} format="currency:¥" /><Metric label="二月" value={1238400} format="currency:¥" /><Metric label="三月" value={79} /><Metric label="四月" value={2600} format="currency:¥" /></Grid>

<Card title="本月" subtitle="和上月比"><Row><Metric label="收入" value={41200} format="currency:¥" delta="+12%" /><Metric label="损耗" value={0.031} format="percent:1" delta="-0.4 个点" /></Row></Card>

<Chart type="line" title="两个摊位" labels={months} series={[{ name: "东门", values: [120, 132, 151, 170] }, { name: "西门", values: [90, 118, 109, 140] }]} unit=" 杯" />

<Grid columns={2}>
  <Card title="每周收入"><Chart type="area" labels={["一周", "二周", "三周", "四周"]} data={[{ label: "一周", value: 8200 }, { label: "二周", value: 9100 }, { label: "三周", value: 8800 }, { label: "四周", value: 11300 }]} height={150} /></Card>
  <Card title="盈亏"><Chart type="bar" data={[{ label: "5 月", value: -1200 }, { label: "6 月", value: 300 }, { label: "7 月", value: 1500 }, { label: "8 月", value: 2100 }]} format="currency:¥" height={150} /></Card>
</Grid>

<Grid columns={2}>
  <Card title="构成"><Chart type="donut" data={[{ label: "拿铁", value: 60 }, { label: "美式", value: 30 }, { label: "其他", value: 10 }]} height={150} /></Card>
  <Card title="渠道"><Chart type="hbar" data={[{ label: "门店", value: 80 }, { label: "外卖", value: 40, tone: "waiting" }]} /></Card>
</Grid>

<Table columns={[{ key: "n", label: "方案" }, { key: "p", label: "价格", format: "currency:¥" }, { key: "ok", label: "可退" }]} rows={[{ n: "包月", p: 1200, ok: true }, { n: "按杯", p: 6.5, ok: false }]} />

<Row><Segmented label="摊位" options={["甲", "乙"]} value={who} onChange={setWho} /><Toggle label="含人工" checked={on} onChange={setOn} /><Checkbox label="含税" checked={!on} onChange={v => setOn(!v)} /><Badge tone="running">进行中</Badge></Row>
<Row><Select label="地点" options={["东门", "西门"]} value="东门" onChange={() => {}} /><NumberInput label="单价" value={18} onChange={() => {}} unit="元" /></Row>
<Input label="备注" placeholder="写点什么" value={note} onChange={setNote} />
<Progress label="完成" value={64} />

<Timeline items={[{ time: "9:00", title: "开摊", text: "先备 40 杯", tone: "done" }, { time: "12:00", title: "高峰", tone: "running" }, { time: "18:00", title: "收摊" }]} />

<Tabs><Tab label="算法"><Text>利润 = 杯数 × 毛利 − 固定成本</Text></Tab><Tab label="来源"><Text>你给的数</Text></Tab></Tabs>
<Details title="假设" open><Text muted>不含损耗</Text></Details>

<Svg viewBox="0 0 400 120" label="流程"><rect x="10" y="30" width="120" height="60" rx="8" fill="var(--surface)" stroke="var(--accent)" /><text x="70" y="65" textAnchor="middle" fontSize="14" fill="var(--text)">进货</text><path d="M130 60 L230 60" stroke="var(--muted)" strokeWidth="2" /><circle cx="270" cy="60" r="36" fill="var(--done)" /><text x="270" y="60" textAnchor="middle" dominantBaseline="middle" fill="white">卖出</text></Svg>

<Callout title="结论" tone="done">卖到 <mark>79 杯</mark>就回本，周末多备 **20 杯**。</Callout>
<Row><Button tone="primary" onClick={() => setCups(200)}>按 200 杯算</Button><Button onClick={() => ask("怎么提高客单价？")}>继续问</Button></Row>
`

func TestIntelligentUIGallery(t *testing.T) {
	s, tt, _, r, _ := iuiChat(t)
	tt.SetSize(1000, 2900)
	iuiSay(s, r, "```ui\n"+gallery+"```")
	iuiWait(t, tt, "¥480.00")
	for _, want := range []string{"63.9%", "拿铁", "外卖", "¥1,200.00", "✓", "含人工", "开摊", "利润 = 杯数 × 毛利 − 固定成本", "不含损耗", "结论", "查看源码"} {
		if !tt.HasText(want) {
			t.Errorf("no %q", want)
		}
	}
	shot := func(name string) {
		dir := os.Getenv("ALCOVE_SCREENS")
		if dir == "" {
			return
		}
		tt.Advance(2 * time.Second)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	shot("iui-light")
	clickLine(t, tt, "来源")
	iuiWait(t, tt, "你给的数")
	clickLine(t, tt, "按 200 杯算")
	iuiWait(t, tt, "¥1,400.00")
	clickLine(t, tt, "假设")
	tt.Advance(time.Second)
	if tt.HasText("不含损耗") {
		t.Error("the details stay open")
	}
	tt.SetDark(true)
	shot("iui-dark")
}

// A chart of many points names only as many as fit under it.
func TestIntelligentUIThinsAxis(t *testing.T) {
	s, tt, _, r, _ := iuiChat(t)
	iuiSay(s, r, "```ui\n<Chart type=\"line\" data={Array.from({ length: 30 }, (_, i) => ({ label: `第${i + 1}年`, value: i }))} />\n```")
	iuiWait(t, tt, "第1年")
	tt.Advance(time.Second)
	tt.Frame()
	n := 0
	for _, x := range tt.Texts() {
		if strings.HasPrefix(x, "第") && strings.HasSuffix(x, "年") {
			n++
		}
	}
	if n < 5 || n > 20 {
		t.Errorf("%d labels under 30 points", n)
	}
}
