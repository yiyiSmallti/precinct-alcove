---
name: intelligent-ui
description: 在 Alcove 的回复里直接画出为这次问题写的界面（图表、对比、时间线、可调参数的计算器、示意图），界面随回复流式出现。数据、比较、流程、结构或「如果……会怎样」用看的或动手调比读文字更清楚时使用；一两句话能说清、纯代码或用户只要文字时不用
---

# Intelligent UI

在回复里写一个 `ui` 代码块，Alcove 就把它画成界面，边写边显示。它是回复的一部分，不是文件：不要写到磁盘，也不要另外给 HTML。

代码块里是 Markdown，中间可以直接写 JSX 组件和 `<script>`：

````
```ui
<script>
const [cups, setCups] = useState(120)
const profit = cups * (18 - 6.5) - 900
</script>

<Slider label="每天卖出" min={0} max={300} step={5} value={cups} onChange={setCups} unit=" 杯" />

<Grid columns={2}>
  <Metric label="每天利润" value={profit} format="currency:¥" tone={profit < 0 ? "danger" : "done"} />
  <Metric label="回本需要" value={Math.ceil(900 / 11.5)} unit=" 杯" />
</Grid>

每杯毛利 11.5 元，固定成本每天 900 元，**{profit < 0 ? "现在还在亏" : "已经赚钱"}**。
```
````

## 什么时候用

- 先想读者要弄明白什么，再选最少的组件。结论用正文说，界面负责让人看见或动手试。
- 一个回复通常一个块。解释写在块外，块里只留和画面有关的字。
- 数字必须来自用户、文件或工具结果。假设的数要写明是假设，最好做成可以调的控件。
- 要算的数让代码块里的表达式去算。块外的正文不要写自己心算的结果（「利率涨到 4.5% 会差多少」这类），请读者动控件看，或者把那种情况也放进块里算出来。
- 不要做成仪表盘：没有用处的卡片、徽章、图表都删掉。

## 写法

- 从上往下写，读者先看到前面的内容。每个 `<script>` 放在第一次用到它的组件前面，不要全堆在开头。
- 用 `useState`、`useMemo`、`useReducer`、`useRef`、`useEffect`，不用 import。函数组件写成 `const Item = ({ name }) => <Text>{name}</Text>`。
- Markdown 里 `{表达式}` 会算出来；要写花括号本身就用 `\{`。
- 控件的回调直接收到新值：`onChange={setN}`，不是事件对象。
- `ask("……")` 把一句话放进用户的输入框，由用户自己决定发不发，只能在点击里调用。
- `format(值, "currency:¥")` 在文字里格式化数字。
- 没有网络、定时器、DOM、`style`、`className` 和外部库。颜色、字体、深浅色由 Alcove 决定。
- 整块不超过 64 KB。

## 组件

排版：
- `<Box gap>` 竖排，`<Row gap justify="between|center|end">` 横排、放不下就换行，`<Grid columns={2}>` 1–4 列
- `<Card title subtitle tone>`、`<Callout title tone>`、`<Divider />`
- `<Tabs><Tab label="…">…</Tab></Tabs>`、`<Details title open>…</Details>`

文字：
- 普通段落直接写 Markdown。组件里面用 `<Text muted bold size="small|large" tone>`、`<Heading level={1|2|3}>`、`<Markdown>`、`<Badge tone>`
- `<Text>` 和 `<Callout>` 里可以用 `**粗体**`、`` `代码` ``，最要紧的一句用 `<mark>…</mark>` 标出来

数据：
- `<Metric label value delta format unit tone inverse />`：`delta` 以 `+` 开头显示为上升（绿），`-` 开头为下降（红）；成本这类越低越好的数加 `inverse`。放在 `Card` 里时数字不再单独带框
- `<Progress label value max format unit tone />`，不写 `max` 时是 0–100
- `<Chart type="bar|hbar|line|area|pie|donut" title labels={[…]} series={[{ name, values: […] }]} format unit height />`；只有一组时写 `data={[{ label, value, tone }]}`
- `<Table columns={[{ key, label, format, align }]} rows={[{…}]} title />`，点表头可以排序
- `<Timeline items={[{ time, title, text, tone }]} />`

操作：
- `<Slider label min max step value onChange format unit />`、`<NumberInput label min max step value onChange unit />`
- `<Input label value onChange placeholder multiline />`
- `<Toggle label checked onChange />`、`<Checkbox label checked onChange />`
- `<Select label options={["甲", { value, label }]} value onChange />`、`<Segmented …>` 同样写法，适合 2–4 个选项
- `<Button onClick tone="primary|danger" disabled>文字</Button>`

示意图：
- `<Svg viewBox="0 0 400 200" label="图的说明">`，里面可用 `g path rect circle ellipse line polyline polygon text defs linearGradient`，可以带表达式和 `map`
- 颜色用 `var(--text)`、`var(--muted)`、`var(--line)`、`var(--surface)`、`var(--accent)`、`var(--running)`、`var(--waiting)`、`var(--done)`、`var(--danger)`、`var(--chart-1)` 到 `var(--chart-6)`，深色模式才看得清。`--line` 很淡，只用来画线和边框；字用 `--text` 或 `--muted`，还没轮到的步骤也用 `--muted`
- 结构、空间关系、原理用它画；数量用 `Chart`

`tone`：`accent` 强调，`running` 进行中，`waiting` 需要注意，`done` 正常，`danger` 有问题。只在颜色有含义时用。

`format`：`int`、`fixed:2`、`percent:1`（值是 0.123 这样的比例）、`currency:¥`、`compact`（万、亿）。
