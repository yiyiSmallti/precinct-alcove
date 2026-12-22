# 编写 Alcove 原生界面插件

示例 [清单助手](examples/notes-plugin/package.json) 展示了 11 类贡献的声明写法，不含边车钩子、网页编辑器和插件网页；插件网页见 [网页示例](examples/web-page-plugin/package.json)。它使用 Alcove 协议 1，界面由 MyGo 渲染。宿主、签名和边车协议见 [SPEC 第 3.2 节](SPEC.md#32-插件包与宿主扩展协议-v1)。Orca 的插件包和 TextMate 文件不能直接加载。

## 先试示例

1. 在本机窗口打开「插件 → 来源与开发 → 开启开发者模式 → 加载开发目录」，选择 `docs/examples/notes-plugin`。核对目录、包名、命令、快捷键和事件后点「同意并加载」。
2. 按 macOS 的 ⌘⇧L 或 Windows 的 Ctrl+Shift+L 打开帮助。还可以按 ⌘K 或 Ctrl+K 搜索「查看清单帮助」，或点窗口底部的「清单助手」。
3. 将 [sample.notes](examples/notes-plugin/sample.notes) 复制到个人工作区，在「文件」里打开副本。检查进度，点「编辑 → 插入待办」，确认内容后保存。状态栏会显示「已保存文件」。用「原预览」切回内置视图。
4. 返回底部「开发工具」，点「主题 · 松林」试用配色，再点一次恢复。修改清单中面板的说明文字，保存后约一秒自动刷新。修改命令、快捷键、事件、面板 ID、状态项或编辑器的匹配规则会暂停插件，请在开发工具中重新检查并同意。
5. 点「关闭并卸载开发插件」。源文件保留，临时选择失效。开发模式只在当前窗口生效，重启默认关闭。

开发工具一次跟踪一个本机目录。切换目录会卸载上一个。只读取目录根部的普通文件 `package.json`，上限 1 MiB。无法解析、请求宿主权限或同名冲突时停止加载。未签名插件只能使用内联声明，不能加载字体文件、网页编辑器、插件网页、边车、MCP 服务、运行时包、技能目录或宿主能力。窗口底部常驻提示，开发日志保存本次会话最近 60 条记录。已安装边车的错误和标准错误输出见插件详情。

## 创建、检查和打包

在 Alcove 源码根目录运行下列命令。需要可用的 Go 工具链。也可用 `go build ./cmd/alcove-plugin` 编译独立工具。创建目录和输出文件必须尚不存在，输出放在源目录之外。

```sh
go run ./cmd/alcove-plugin create ./my-notes my-notes
go run ./cmd/alcove-plugin validate ./my-notes
go run ./cmd/alcove-plugin pack ./my-notes ./my-notes.tgz
go run ./cmd/alcove-plugin validate ./my-notes.tgz
```

工具按本机平台检查，并核对清单里声明的全部平台的边车、MCP 服务入口和头像文件是否在包内，缺少时报错并列出文件名。用环境变量 `ALCOVE_PLUGIN_HOST_VERSION` 指定目标 Alcove 版本，默认使用开发版本基线 `0.1.0`。安装时会针对实际宿主版本、依赖、已有版本和签名再检查。

只打包专用发布目录。工具跳过 Git 元数据、常见系统杂项与根目录的 `alcove.sig`，拒绝链接、特殊文件、Windows 保留名、路径大小写冲突和常见密钥文件。目录最多 4096 个文件、8192 个条目和 128 MiB 普通文件。不要把令牌或个人配置放进包内。有凭据需求的签名边车请使用已有的 `secretRef` 和 `keychain.ref` 流程。

## 贡献清单

在 `package.json` 里给 `alcove` 设置 `protocol: 1`、兼容的 `host` 版本范围和 `contributes` 对象。对象的每个字段都是数组。清单中的命令引用只在本插件内解析。标识以英文字母开头，后续可用字母、数字、点、下划线和短横线，最长 64 个字符。同类标识忽略大小写检查重复，引用须使用原拼写。

| 字段 | 入口与写法 |
| --- | --- |
| `commands` | 命令面板显示 `id`、`title` 对应的命令。指定 `action`，`when` 为 `global` 或 `workspace`，默认全局。 |
| `keybindings` | `command` 引用命令，`when` 与命令一致。用 `key` 指定 `Mod+Shift+L`、`Mod+Alt+L` 或 `Mod+Alt+Shift+L` 形式的大写字母组合。Mod 在 macOS 是 Command，在 Windows 是 Ctrl。宿主快捷键优先，同一插件内不可重绑。 |
| `panels` | `id`、`title` 和 1 至 64 项 `items`。每项的 `text` 是可选中文本，带 `command` 时显示按钮。「更多页面」菜单最多列出四个插件面板，其余可从命令面板或详情打开。 |
| `pages` | 插件自己的网页，最多 8 个。填 `id`、`title` 和包内 `.html` 的路径 `entry`，可加 `icon`（`puzzle`、`chat`、`inbox`、`cloud`、`folder`、`file`、`terminal`、`gear`，用在命令面板里）。见「插件网页」。 |
| `statusBarItems` | 最多八个。填 `id`、`text`，可加 `tooltip` 与点击时运行的 `command`。 |
| `hooks` | 两种写法，同一事件每插件限一个。带 `command` 的只在事后运行一条全局消息、状态更新或边车动作，`event` 可选 `workspace.changed`（切换工作区）、`workspace.created`、`workspace.create.after`、`workspace.removed`、`agent.status.changed`、`editor.typography.changed`（代码字体）、`editor.open` 和 `editor.save.after`（成功写盘）。打开窗口、安装插件、打开已有任务和切换设备时已有的状态不算变化。移除工作区在撤销时限过后才通知。同一次界面刷新里的变化合并成一次。不带 `command` 的交给边车处理，可以改写或拒绝，见「边车钩子」。 |
| `themes` | `id`、`title`、`accent`（六位十六进制色值，带 #），`mode` 可选 `dark`、`light`，省略跟随系统。 |
| `iconThemes` | `id`、`title`、`icons`。小写扩展名映射到 `code`、`text`、`data`、`config`、`web`、`style`、`archive`、`media` 或 `pdf` 原生图标。 |
| `fonts` | `family` 指定本机代码字体。正式包可用包内相对 `path` 附带不超过 8 MiB 的 TTF 或 OTF，按包和版本隔离注册。 |
| `languagePacks` | `locale` 用 BCP 47，另填 `displayName` 和 `strings`。支持 `plugins`、`settings`、`newTask`、`tasks`、`waiting`、`skills`、`automations`、`edit`、`done`。覆盖命令面板、部分侧栏和编辑器标签。缺失项保留中文，审批和安全提示不可覆盖。 |
| `syntaxes` | `id`、`title`、匹配规则、`keywords` 和可选的 `lineComment`。进入编辑时加载，识别标识符关键字、数字及行注释。修改后重新进入编辑器。 |
| `customEditors` | `id`、`title`、匹配规则，`preview` 选 `lines`（行号）、`json`（格式化）或 `checklist`（完成计数）。可用 `snippets` 声明至多 16 个含 `title` 和 `text` 的插入按钮。预览支持 256 KiB 以内的 UTF-8 文本，编辑沿用宿主的只读、大小和保存冲突检查。缩进后过大的 JSON 显示原文。要用自己的界面，改填 `entry` 和 `contentKind`，见「网页编辑器」。 |

匹配规则至少包含一组 `filenames` 或 `extensions`。精确文件名优先于扩展名，长后缀优先于短后缀，匹配忽略大小写。除了边车钩子和网页编辑器，插件不会收到文件路径和内容。外观和语言仅在用户选择后生效。正式安装的选择保存在本机数据目录的 `plugin-appearance.json`，更新前备份到同名 `.bak` 文件并保留未知字段。

### 启用范围

`alcove.profiles` 写明插件参与哪些工作区：`personal` 是个人工作区，组织工作区写挂载它的插件名。命令、快捷键、面板、状态栏项、预览、语法和事件只在范围内的工作区出现。不写 `profiles` 的纯声明插件对所有工作区生效。有边车钩子或网页编辑器的插件会读到用户内容，必须写。主题、图标、字体和语言由用户为整个窗口选择，不受范围限制。

### 命令动作

- `panel.open` 的 `target` 是面板 ID。`status.update` 的 `target` 是状态项 ID，`text` 是新文案。
- `page.open` 的 `target` 是 `pages` 里的网页 ID。
- `message` 显示带插件名的 `text`。`settings.open`、`plugins.open`、`tasks.open` 和 `task.new` 分别进入设置、插件、任务看板和新任务页。
- `ui.action` 仅供已签名的边车插件使用。`target` 必须是该边车通过 `ui.register` 注册的贡献 ID。宿主调用 `onUiAction`，其中 `action` 是命令 ID，`payload.event` 是事件名，手动调用时为空。不会解释成终端命令。

## 边车钩子

`hooks` 中不带 `command` 的事件发给本插件的边车，方法是 `onHook`，参数为 `{ event, payload }`。`before` 类和 `terminal.send` 会等待回答：

```json
{ "decision": "continue", "payload": { "text": "改写后的内容" } }
{ "decision": "deny", "reason": "给用户看的原因，500 字节以内" }
```

| 事件 | 内容 | 可改写 |
| --- | --- | --- |
| `workspace.create.before` | `kind`、`path`、`name` | `name` |
| `workspace.create.after` | `workspaceId`、`kind`、`path`、`name`、`branch`（只通知） | |
| `agent.launch.before` | `agent`、`workspaceId`、`workspaceKind`、`terminalId`、`command`、`env` | `command`、`env` |
| `agent.prompt.before` | `agent`、`workspaceId`、`terminalId`、`prompt`、`inputKind`（`launch` 或 `orchestration`） | `prompt` |
| `agent.tool.before` | `agent`、`workspaceId`、`terminalId`、`tool`、`callId`、`input` | `input` |
| `agent.tool.after` | 同上，加 `output`（只通知） | |
| `terminal.send` | `workspaceId`、`terminalId`、`text`、`enter`、`inputKind`（`launch` 或 `driving`） | `text`、`enter` |
| `editor.save.before` | `workspaceId`、`path`（工作区内的相对路径）、`text` | `text` |

- 多个插件按包名顺序依次处理，后一个看到前一个改写的结果。任何一个拒绝，操作就不会进行，用户能看到插件名和原因。
- 边车正在启动时最多等 10 秒，之后每次最多等 2 秒。超时、出错、没有给出拒绝原因时默认放行并写入插件日志。守卫类插件加 `"onError": "deny"`，这些情况改为拒绝。只通知的事件不能写 `onError`。
- 只有「可改写」列出的字段会被采用。类型不对或内容无效时整次改写作废，操作按改写前的内容继续。`env` 不能设置 `ALCOVE_` 开头的变量和 `DSH_HOME`。
- 工具事件只覆盖在终端里运行的 Claude Code。会话启动之后才安装的插件，到下次启动该终端时才收到。改写 `input` 后仍按用户的权限设置询问。恢复会话不触发 `agent.launch.before`。原生对话（ACP）启动时同样触发它，`command` 是对话进程的命令行，改写后的命令仍须在标准输入输出上说 ACP。
- 终端按键和用户发给 Agent 的后续消息不经过钩子。`agent.prompt.before` 处理终端启动时带上的第一句话和派发任务的提示，没有工作区的后台任务除外。`terminal.send` 处理常驻宿主里经任务接口整段送入普通终端的文字。
- Alcove 自己的默认文件夹（项目外任务用）不触发 `workspace.create.before`。

## 网页编辑器

`customEditors` 的 `entry` 指向包内的 `.html`，`contentKind` 为 `text`（默认，UTF-8）或 `bytes`。用户在文件预览里点「用「标题」编辑」后打开。页面只能加载本包的文件，不能联网、嵌入其他页面或跳转到别处，也不会得到文件路径。文档上限 64 MiB。开发目录不能加载网页编辑器，需要打包签名后安装。组织工作区的文件以只读方式打开。

宿主在页面脚本之前注入 `window.alcove`，并在 `<html>` 上维护 `dark` 或 `light` 类名：

- `alcove.document.get()` 返回 `{ version, readOnly, fileType, content }`，`content` 为 `{ kind: "text", text }` 或 `{ kind: "bytes", bytes }`。
- `alcove.document.onDidChange(fn)` 在打开时和文件被其他程序改动后调用，返回取消函数。
- `alcove.document.applyEdit({ baseVersion, content })` 交出整份新内容。失败时错误的 `code` 为 `conflict`（版本过期）、`not_permitted`（只读）、`invalid_text` 或 `too_large`。
- `alcove.document.session({ decode, encode, merge, debounceMs })` 处理合并发送与冲突，提供 `value`、`readOnly`、`change(value)`、`onReplace(fn)` 和 `flush()`。省略 `merge(原内容, 外部新内容, 本页内容)` 时外部改动优先。
- `alcove.on("editor.flush", fn)` 在保存前触发，用来交出还没发送的修改。`alcove.on("theme", fn)` 收到 `{ dark }`。

交出修改不会写盘。未保存标记、保存（⌘S 或 Ctrl+S）、关闭时的询问和磁盘冲突都由宿主处理。保存文本时同样经过 `editor.save.before`，内容被改写后页面会收到新文档。内置编辑器若开了保存时格式化，钩子收到的是格式化之后的文本；自动保存也经过钩子。

## 插件网页

`pages` 的每一项是窗口里的一整页，内容是包内的 HTML。入口在侧栏顶上的「更多页面」菜单、命令面板和插件详情里，也可以用 `page.open` 命令配快捷键。可以照着 [网页示例](examples/web-page-plugin/package.json)（一个番茄钟）改。

隔离方式和网页编辑器相同：页面只能加载本包的文件，不能联网、嵌入其他页面、弹窗或跳转到别处，拿不到摄像头等权限。需要联网或读写数据时交给边车。开发目录不能加载，需要打包签名后安装。打开过的网页切走后继续运行，回来时保持原样，停用、卸载或更新插件时关闭。宿主同样维护 `<html>` 上的 `dark` 或 `light` 类名。

有边车的插件声明能力 `web_page`，再用 `ui.register({ id, type: "web_page", data })` 给同名 `id` 的网页提供数据，用 `ui.update` 更新。页面里：

- `alcove.page.data()` 返回边车给的 `data`，没有时为 `null`。
- `alcove.page.onDidChange(fn)` 在打开时和数据变化后调用，返回取消函数。
- `alcove.page.action(name, payload)` 把操作交给边车的 `onUiAction`，其中 `contributionId` 是网页 ID。边车返回错误时抛出，`message` 是错误内容。`name` 只能用字母、数字、点、下划线和短横线，`payload` 是不超过 1 MiB 的 JSON。

## 正式安装与来源核对

让受信任的发布方对压缩包的 SHA-256 摘要字节做 Ed25519 签名，签名按标准 Base64 编码。开发工具不会生成信任密钥，也不会修改客户端的信任列表。

- 「插件 → 从文件安装」接受同目录带有 `.tgz.sig` 的 `.tgz`。
- 「插件 → 来源与开发」接受本机文件夹或公开 HTTPS Git 仓库的默认分支。根目录优先找 `plugin.tgz` 和 `plugin.tgz.sig`。也可提供源码和 `alcove.sig`，宿主按上述 pack 方式重打包验签。跨平台建议分发压缩包，避免换行符或执行权限变化导致摘要不符。
- Git 需要本机安装 Git，不接受 URL 凭据、查询参数、子模块拉取和重定向。确认框中可核对仓库地址、提交、包摘要、权限与贡献。常驻宿主窗口也有这两个入口，文件夹和仓库由宿主读取、检查并安装。远程设备不加载本窗口的开发插件。
- 安装确认只应用于已检查的快照。随包更新改变能力、启用范围、技能、预览、命令、快捷键、事件、面板、状态栏项、编辑器等授权信息，或安装来源与原来不同时，需要重新同意。随包插件与插件市场算同一来源，同一仓库的新提交也算同一来源。拒绝或没有确认界面时保留当前版本。
