# Alcove 手机端（iOS）

手机端只做遥控：任务、对话、文件和凭据都留在电脑上。手机通过 Alcove 已有的多设备通道连到电脑，看工作区和任务，新建任务，跟着看对话实时进展，在手机上批准命令、回答提问，也可以停止这一轮或停掉运行时。手机还能在电脑上新建、改名、移除项目，选运行任务的模型、思考强度和上下文大小，改自动压缩等电脑设置。

## 组成

- `AlcoveKit/`：Swift 包，只依赖系统框架（CryptoKit、Network）。
  - 实现电脑端的 `alcove-e2ee/1` 握手和加密帧：X25519 临时密钥、Ed25519 双向签名、AES-256-GCM。
  - 实现 `alcove-remote/1` 的调用和推送。
  - 移植了电脑端的对话折叠（`internal/runtime/events`），所以手机看到的对话与电脑保存的转录一致。
  - 附带命令行探针 `alcove-mobile-probe`，供 e2e 使用。
- `ios/`：SwiftUI 应用（iOS 17+），界面按 Precinct 设计系统。配对后每次打开都是和 Index 的对话页：
  - 配对：页面顶部标出电脑上生成配对码的位置（设置 › 设备 › 生成配对码），下面扫码或粘贴配对码、填手机名字；配对后核对分组显示的安全码，一致就开始使用，不一致可以当场取消配对（手机忘掉这台电脑）。
  - 首页（新会话）：顶栏是所在电脑和连接状态（点开切换或添加电脑）。中间是 Index 的粒子标记、按时段的问候和一句当前状态（有几件事等你、她在忙或今天要做什么）；下面是「等你处理」的审批和提问，「接着做」横排最近的会话卡片（项目、标题、状态、时间、分支）。底部是浮起的输入卡片，下排选在哪个项目做、由谁来做，以及运行方式（模型短名和表示思考强度的格子，点开是运行方式面板）；没有待处理时输入卡片上方有几个起手提示，点一下填进输入框。电脑没有默认文件夹时，新会话默认放进第一个项目。
  - 会话页：顶栏是会话标题和「Index · 项目」，点开可以重新读取或停止这一轮。正文开头是项目、标题和开始时间；回复按 Markdown 排版（标题、列表、引用、行内代码、可复制的代码块），结束的回复下面有复制按钮，长按自己的消息也能复制。工具调用按时间线排在一块里，点开看参数和结果，超过三步且已结束时收成「做了 N 步」。这一轮在跑时末尾一行写 Index 正在做什么；往上翻后右下出现「回到最新」。审批卡片的「拒绝」「允许一次」并排；输入框收成一行，左侧是运行方式按钮，这一轮在跑且没写字时右侧按钮是停止。
  - 运行方式面板：按凭据列出模型（勾选当前的，右侧是它的上下文大小），思考强度是一排分段按钮（模型不支持时显示「不可调」），上下文大小是菜单，选项和电脑模型菜单里的一样（自动、常用档位、最大）。改动直接写到电脑上，对之后的任务生效。
  - 侧栏（左上角按钮或从屏幕左缘拖出，页面被推到右边；点页面或往回拖收起）：搜索会话（按标题或项目名），新会话，默认文件夹里的会话按今天、昨天、前 7 天、更早分组，项目和各自的会话；「项目」旁的「+」新建项目，长按项目可以在这里新会话、改名或移除。底部是所在电脑（点开切换或添加）和设置。
  - 新建项目：从常用位置（电脑上已有项目所在的文件夹）或主目录开始逐层浏览电脑上的文件夹，已是项目的会标出来；可以就地新建文件夹，或把当前文件夹设为项目。
  - 设置：顶部是 Index 和当前连接；电脑上的设置（模型、思考强度、上下文、有多个运行时时新会话由谁来做、自动压缩和压缩时机），项目列表（改名、移除、新建），手机名字和指纹，正在运行的运行时（可停止），已配对的电脑，加密方式和版本。移除项目会删掉它的会话记录，文件夹保留。

电脑端的配合改动：
- 握手里多一个 `controller` 标记。电脑把这样的设备记为「手机」，不放进切换列表，也不回拨它。
- 设置 › 设备 › 快速配对除了文字配对码，还显示二维码。

## 安全

- 手机的 Ed25519 设备密钥只存在本机钥匙串（首次解锁后可用，不随 iCloud 同步）。已配对电脑的公钥存在应用目录。
- 配对码 10 分钟内有效，只能用一次。配对后两端显示同一个安全码，用来核对没有人在中间截获。
- 先试电脑的局域网地址，连不上再走电脑设置的中继。中继只转发密文。
- 电脑可以把手机改为只读（只能看，不能发起任务或回答审批），也可以随时撤销信任。手机上「忘记这台电脑」只删手机这一侧的记录。

## 构建

需要 Xcode 27（iOS 27 SDK，部署目标 iOS 17）。打开 `ios/AlcoveMobile.xcodeproj` 运行 `AlcoveMobile` scheme。装到真机前，在 Signing & Capabilities 里选择自己的开发团队。

命令行构建模拟器版本：

```sh
cd mobile/ios
xcodebuild -project AlcoveMobile.xcodeproj -scheme AlcoveMobile \
  -destination 'platform=iOS Simulator,name=iPhone 17 Pro' build
```

Xcode 不在 `/Applications` 时，先设置 `DEVELOPER_DIR=/path/to/Xcode.app/Contents/Developer`，或者用 `sudo xcode-select -s` 指过去。

## 测试

两条 e2e 都启动一个真实的 Alcove 核心（Index 运行时和假模型），需要先设置好 `README.dev.md` 里的 Index 变量。

协议层（AlcoveKit 对真实核心）：

```sh
(cd mobile/AlcoveKit && swift build)
ALCOVE_E2E_MOBILE_PROBE=$PWD/mobile/AlcoveKit/.build/debug/alcove-mobile-probe \
  go test -tags e2e ./e2e -run TestMobileClient -count=1 -v
```

这条覆盖以下场景，报告写在 `e2e/report/mobile.md`：
- 配对后两端安全码一致，配对码不能重放。
- 电脑把手机记为只做控制端。
- 读取快照。
- 在手机上批准或拒绝审批；晚到的快照不会吞掉刚来的审批，也不会带回已经回答的。
- 手机实时折叠的对话和电脑保存的一致；对话结束后才打开（保存的转录加上期间收到的通知）也不重复、不停在输出中。
- 快照列出各运行时正在运行的会话，手机据此认出没听到结束的对话（从后台回来前结束的、运行时中途退出的），标为已停止。
- 浏览电脑上的文件夹（路径导航和常用位置由电脑按自己的路径格式给出），新建文件夹作为项目，把已有文件夹加为项目，给项目改名、移除项目；非法名字和重复项目被拒。
- 改电脑设置（思考强度、新会话默认运行时、自动压缩），手机看不到的设置保持不变；连着改两项，两项都保留。
- 手机认出电脑实际运行的模型（凭据没指定时是服务商默认）；切换运行任务的模型；给模型选上下文大小，选项与电脑的菜单一致，菜单外的大小被拒。
- 只能经中继时仍能连上，中继看不到明文。
- 改为只读后只能看，不能发起任务、浏览文件夹、改项目、设置或上下文大小；撤销后连不上。

应用界面（XCUITest 在模拟器里操作应用，Go 测试扮演电脑）。这条有三个前提，缺一个测试运行器都会卡在「hung before establishing connection」：
- `xcode-select -p` 指向完整的 Xcode。只设 `DEVELOPER_DIR` 不够，xcodebuild 的部分子进程按 `xcode-select` 找工具。
- Xcode 的首次启动组件已经装好（`xcodebuild -checkFirstLaunchStatus` 返回 0）。没装时运行 `sudo xcodebuild -runFirstLaunch`，否则测试服务起不来，运行器会一直停在等调试器那一步。
- Xcode 版本不能比 macOS 旧太多。比 macOS 旧的 Xcode beta 里，系统会拒绝启动 `DTServiceHub`，运行器同样卡住。这时内核日志有 `com.apple.DTServiceHub disallowed without correct com.apple.private.amfi.version-restriction entitlement version`，可以这样查：`/usr/bin/log show --last 10m --predicate 'eventMessage CONTAINS "DTServiceHub"'`。解决办法只有装与系统匹配的 Xcode。

```sh
ALCOVE_E2E_IOS_DEVICE="iPhone 17 Pro" \
  go test -tags e2e ./e2e -run TestMobileAppUI -count=1 -v -timeout 30m
```

XCUITest 在模拟器里依次完成：粘贴配对码、核对安全码、进入 Index 的对话页、在侧栏里看到电脑上的工作区、在输入框下方选这个项目并发出任务、点「允许一次」、看到回复、再追问一句；然后从侧栏新建文件夹作为项目、给项目改名，在运行方式面板里换模型、把思考强度改为「高」、上下文选 128K，在设置里关掉自动压缩、移除一个项目。假模型的回复是一段 Markdown（标题、列表、行内代码、代码块、引用），截图里能看到应用的排版。Go 测试随后在电脑一侧核对：
- 安全码与电脑记录一致。
- 命令确实在电脑上执行了。
- 任务和追问都记在电脑的转录里。
- 新建、改名、移除的项目和电脑一致，文件夹里的文件留着。
- 模型、思考强度、上下文大小和自动压缩都已写到电脑上。

报告写在 `e2e/report/mobile-ui.md`；截图、`observed.json`、xcodebuild 日志和 `.xcresult` 在 `e2e/report/mobile-ui/`。

XCUITest 跑不起来时（比如上面的 Xcode 版本问题），可以加 `ALCOVE_E2E_IOS_DRIVER=manual`，由人或模拟器操作工具来点应用：
- Go 测试照样启动电脑核心，把配对码写进 `e2e/report/mobile-ui/pair-code.txt`，然后最多等 30 分钟。
- 操作的人按上面的步骤走一遍，截图放进同一目录。电脑上只能有这一个任务，中途误发的任务会让「任务和追问都记在电脑上」这一步失败。
- 最后写 `observed.json`，字段与 XCUITest 写的一样：`safetyNumber`、`homeShowsWorkspace`、`approvalShown`、`replyShown`、`followUpReplies`、`projectCreated`、`projectRenamed`、`projectRemoved`、`effort`、`compactionOff`、`model`、`context`。
- Go 测试读到 `observed.json` 后核对电脑一侧，写出同样的报告。

模拟器里逐键输入只适合 ASCII，中文要粘贴。先用 `xcrun simctl pbcopy <udid>` 放到模拟器剪贴板，中文要加 `LC_ALL=en_US.UTF-8`，否则 pbcopy 报编码错误。配对码用页面上的「粘贴」按钮；中文用输入框的编辑菜单粘贴。跑完删掉 `pair-code.txt`。

## 还没做

- 后台推送（APNs）：应用退到后台就断开连接，回到前台自动重连。审批要打开应用才能看到。
- Android 客户端。
- 在手机上管理凭据和插件，这些仍在电脑上做。
