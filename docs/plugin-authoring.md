# 编写 Alcove 原生界面插件

示例 [清单助手](examples/notes-plugin/package.json) 展示了全部 11 类贡献。它使用 Alcove 协议 1，界面由 MyGo 渲染。宿主、签名和边车协议见 [SPEC 第 3.2 节](SPEC.md#32-插件包与宿主扩展协议-v1)。Orca 的 JavaScript、HTML 和 TextMate 文件不能直接加载。

## 先试示例

1. 在本机窗口打开「插件 → 来源与开发 → 开启开发者模式 → 加载开发目录」，选择 `docs/examples/notes-plugin`。核对目录、包名、命令、快捷键和事件后点「同意并加载」。
2. 按 macOS 的 ⌘⇧L 或 Windows 的 Ctrl+Shift+L 打开帮助。还可以按 ⌘K 或 Ctrl+K 搜索「查看清单帮助」，或点窗口底部的「清单助手」。
3. 将 [sample.notes](examples/notes-plugin/sample.notes) 复制到个人工作区，在「文件」里打开副本。检查进度，点「编辑 → 插入待办」，确认内容后保存。状态栏会显示「已保存文件」。用「原预览」切回内置视图。
4. 返回底部「开发工具」，点「主题 · 松林」试用配色，再点一次恢复。修改清单中面板的说明文字，保存后约一秒自动刷新。修改命令或快捷键会暂停插件，请在开发工具中重新检查并同意。
5. 点「关闭并卸载开发插件」。源文件保留，临时选择失效。开发模式只在当前窗口生效，重启默认关闭。

开发工具一次跟踪一个本机目录。切换目录会卸载上一个。只读取目录根部的普通文件 `package.json`，上限 1 MiB。无法解析、请求宿主权限或同名冲突时停止加载。未签名插件只能使用内联声明，不能加载字体文件、边车、MCP 服务、运行时包、技能目录或宿主能力。窗口底部常驻提示，开发日志保存本次会话最近 60 条记录。已安装边车的错误和标准错误输出见插件详情。

## 创建、检查和打包

在 Alcove 源码根目录运行下列命令。需要可用的 Go 工具链。也可用 `go build ./cmd/alcove-plugin` 编译独立工具。创建目录和输出文件必须尚不存在，输出放在源目录之外。

```sh
go run ./cmd/alcove-plugin create ./my-notes my-notes
go run ./cmd/alcove-plugin validate ./my-notes
go run ./cmd/alcove-plugin pack ./my-notes ./my-notes.tgz
go run ./cmd/alcove-plugin validate ./my-notes.tgz
```

工具按本机平台检查。用环境变量 `ALCOVE_PLUGIN_HOST_VERSION` 指定目标 Alcove 版本，默认使用开发版本基线 `0.1.0`。安装时会针对实际宿主版本、依赖、已有版本和签名再检查。

只打包专用发布目录。工具跳过 Git 元数据、常见系统杂项与根目录的 `alcove.sig`，拒绝链接、特殊文件、Windows 保留名、路径大小写冲突和常见密钥文件。目录最多 4096 个文件、8192 个条目和 128 MiB 普通文件。不要把令牌或个人配置放进包内。有凭据需求的签名边车请使用已有的 `secretRef` 和 `keychain.ref` 流程。

## 贡献清单

在 `package.json` 里给 `alcove` 设置 `protocol: 1`、兼容的 `host` 版本范围和 `contributes` 对象。对象的每个字段都是数组。清单中的命令引用只在本插件内解析。标识以英文字母开头，后续可用字母、数字、点、下划线和短横线，最长 64 个字符。同类标识忽略大小写检查重复，引用须使用原拼写。

| 字段 | 入口与写法 |
| --- | --- |
| `commands` | 命令面板显示 `id`、`title` 对应的命令。指定 `action`，`when` 为 `global` 或 `workspace`，默认全局。 |
| `keybindings` | `command` 引用命令，`when` 与命令一致。用 `key` 指定 `Mod+Shift+L`、`Mod+Alt+L` 或 `Mod+Alt+Shift+L` 形式的大写字母组合。Mod 在 macOS 是 Command，在 Windows 是 Ctrl。宿主快捷键优先，同一插件内不可重绑。 |
| `panels` | `id`、`title` 和 1 至 64 项 `items`。每项的 `text` 是可选中文本，带 `command` 时显示按钮。侧栏最多显示四个插件面板，其余可从命令面板或详情打开。 |
| `statusBarItems` | 最多八个。填 `id`、`text`，可加 `tooltip` 与点击时运行的 `command`。 |
| `hooks` | `event` 支持 `workspace.changed`（首次订阅与焦点切换）、`workspace.created`、`workspace.create.after`、`workspace.removed`、`agent.status.changed`、`editor.typography.changed`（代码字体）、`editor.open`、`editor.save.before`（写盘前）和 `editor.save.after`（成功写盘）。均为观察通知，不能阻止或改写操作。工作区和内置任务状态的变化按界面刷新合并。`command` 只能引用全局消息、状态更新或边车动作。同一事件每插件限一个处理程序。 |
| `themes` | `id`、`title`、`accent`（六位十六进制色值，带 #），`mode` 可选 `dark`、`light`，省略跟随系统。 |
| `iconThemes` | `id`、`title`、`icons`。小写扩展名映射到 `code`、`text`、`data`、`config`、`web`、`style`、`archive`、`media` 或 `pdf` 原生图标。 |
| `fonts` | `family` 指定本机代码字体。正式包可用包内相对 `path` 附带不超过 8 MiB 的 TTF 或 OTF，按包和版本隔离注册。 |
| `languagePacks` | `locale` 用 BCP 47，另填 `displayName` 和 `strings`。支持 `plugins`、`settings`、`newTask`、`tasks`、`waiting`、`skills`、`automations`、`edit`、`done`。覆盖命令面板、部分侧栏和编辑器标签。缺失项保留中文，审批和安全提示不可覆盖。 |
| `syntaxes` | `id`、`title`、匹配规则、`keywords` 和可选的 `lineComment`。进入编辑时加载，识别标识符关键字、数字及行注释。修改后重新进入编辑器。 |
| `customEditors` | `id`、`title`、匹配规则，`preview` 选 `lines`（行号）、`json`（格式化）或 `checklist`（完成计数）。可用 `snippets` 声明至多 16 个含 `title` 和 `text` 的插入按钮。预览支持 256 KiB 以内的 UTF-8 文本，编辑沿用宿主的只读、大小和保存冲突检查。 |

匹配规则至少包含一组 `filenames` 或 `extensions`。精确文件名优先于扩展名，长后缀优先于短后缀，匹配忽略大小写。插件不会收到文件路径和内容。外观和语言仅在用户选择后生效。正式安装的选择保存在本机数据目录的 `plugin-appearance.json`，更新前备份到同名 `.bak` 文件并保留未知字段。

### 命令动作

- `panel.open` 的 `target` 是面板 ID。`status.update` 的 `target` 是状态项 ID，`text` 是新文案。
- `message` 显示带插件名的 `text`。`settings.open`、`plugins.open`、`tasks.open` 和 `task.new` 分别进入设置、插件、任务看板和新任务页。
- `ui.action` 仅供已签名的边车插件使用。`target` 必须是该边车通过 `ui.register` 注册的贡献 ID。宿主调用 `onUiAction`，其中 `action` 是命令 ID，`payload.event` 是事件名，手动调用时为空。不会解释成终端命令。

## 正式安装与来源核对

让受信任的发布方对压缩包的 SHA-256 摘要字节做 Ed25519 签名，签名按标准 Base64 编码。开发工具不会生成信任密钥，也不会修改客户端的信任列表。

- 「插件 → 从文件安装」接受同目录带有 `.tgz.sig` 的 `.tgz`。
- 「插件 → 来源与开发」接受本机文件夹或公开 HTTPS Git 仓库的默认分支。根目录优先找 `plugin.tgz` 和 `plugin.tgz.sig`。也可提供源码和 `alcove.sig`，宿主按上述 pack 方式重打包验签。跨平台建议分发压缩包，避免换行符或执行权限变化导致摘要不符。
- Git 需要本机安装 Git，不接受 URL 凭据、查询参数、子模块拉取和重定向。确认框中可核对仓库地址、提交、包摘要、权限与贡献。常驻宿主窗口使用已有的签名文件入口。远程设备不加载本窗口的开发插件。
- 安装确认只应用于已检查的快照。随包更新改变能力、启用范围、技能、预览、命令、快捷键、事件等授权信息时，需要重新同意。拒绝或没有确认界面时保留当前版本。
