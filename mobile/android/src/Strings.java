package cloud.precinct.alcovego;

import java.util.*;

// The interface is written in Chinese where it is used, and tr() looks up its
// English. test/strings_test.go keeps the table complete. Text from the computer
// and from the user is never translated.
final class Strings {
  static final String SYSTEM = "system", ZH = "zh", EN = "en";
  static volatile boolean en;

  static void use(String choice) {
    en = choice.equals(EN) || !choice.equals(ZH) && !Locale.getDefault().getLanguage().equals("zh");
  }

  static Locale locale() {
    return en ? Locale.ENGLISH : Locale.SIMPLIFIED_CHINESE;
  }

  static String tr(String zh, Object... args) {
    String s = en ? ENGLISH.getOrDefault(zh, zh) : zh;
    return args.length == 0 ? s : String.format(Locale.ROOT, s, args);
  }

  // The Chinese a label was written as, for code that tells rows apart by name.
  static String source(String shown) {
    if (en)
      for (Map.Entry<String, String> e : ENGLISH.entrySet())
        if (e.getValue().equals(shown)) return e.getKey();
    return shown;
  }

  static String ago(long minutes) {
    if (minutes == 0) return tr("刚刚");
    if (minutes < 60) return tr("%d分钟前", minutes);
    return minutes < 1440 ? tr("%d小时前", minutes / 60) : tr("%d天前", minutes / 1440);
  }

  // Match desktop token units without rounding the value sent to the computer.
  static String tokens(int n) {
    if (n >= 1_000_000) {
      if (n % (1 << 20) == 0) return (n >> 20) + "M";
      String s = String.format(Locale.ROOT, "%.2f", n / 1_000_000.0);
      return s.replaceFirst("\\.?0+$", "") + "M";
    }
    return n >= 1000 ? (n + 500) / 1000 + "K" : Integer.toString(n);
  }

  static String contextSize(int n, int window, int max) {
    if (n == 0) return window > 0 ? tr("自动（%s）", tokens(window)) : tr("自动");
    if (max > 0 && n > max) return tr("%s（大于窗口）", tokens(n));
    if (n == max) return tr("%s（最大）", tokens(n));
    return tokens(n);
  }

  private static final Map<String, String> ENGLISH = new LinkedHashMap<>();

  private static void put(String zh, String english) {
    ENGLISH.put(zh, english);
  }

  static {
    put("全屏连接可能中断其他设备的画面", "Opening the desktop may interrupt another viewer.");
    put("全屏连接", "Open desktop");
    put("更新电脑端可预览", "Update to preview");
    put("还没有画面", "No picture yet");
    put("窗口列表暂不可用，重新打开「显示与窗口」再试", "Window list unavailable. Reopen Display & windows to try again.");
    put("未连接", "Disconnected");
    put("首帧就绪", "First frame ready");
    put("输入确认", "Input receipt");
    put("画面连接", "Screen connection");
    put("会话连接", "Chat connection");
    put("尚未操作", "No input yet");
    put("电脑端已收到", "Received by computer");
    put("等待电脑确认", "Awaiting receipt");
    put("电脑未提供回执", "No receipts from this computer");
    put("收起键盘", "Hide keyboard");
    put("自动 · 暂时省流量", "Auto · Reduced for now");
    put("恢复自动画质", "Restore automatic quality");
    put("网络已稳定，已恢复画质", "Connection is stable. Quality restored.");
    put("网络较慢，已临时降低画质", "Network is slow. Temporarily using less data.");
    put("在 Mac 上调整所选窗口的大小。记住这台电脑的选择，断开后尝试还原。", "Resizes the selected Mac window. This choice is remembered for this Mac. Alcove tries to restore the window after disconnecting.");
    put("在 Mac 上创建临时显示器，移动可调整的窗口。记住这台电脑的选择，断开后尝试还原。", "Creates a temporary Mac display and moves resizable windows to it. This choice is remembered for this Mac. Alcove tries to restore windows after disconnecting.");
    put("显示与窗口", "Display & windows");
    put("上个应用", "Previous app");
    put("全部窗口", "All windows");
    put("窗口列表暂不可用，请重新打开", "Window list unavailable. Reopen to try again.");
    put("无法切换到这个窗口，请重新选择", "Couldn’t switch to this window. Choose another window.");
    put("显示", "View");
    put("触控板", "Trackpad");
    put("收起触控板", "Hide trackpad");
    put("新标签页", "New tab");
    put("展开触控板", "Show trackpad");
    put("单指移动指针 · 轻点单击 · 右侧滚动", "Move · Tap to click · Scroll on right");
    put("地址栏", "Address bar");
    put("前进", "Forward");
    put("后退", "Back");
    put("画面传输往返", "Frame round trip");
    put("输入尚未确认，请先检查画面。重连不会重发点击或文字。", "Check the screen first. Reconnecting will not repeat clicks or text.");
    put("电脑还没确认操作，已暂停输入", "No input confirmation yet. Input paused.");
    put("输入待确认", "Input unconfirmed");
    put("切换网络后重试", "Try again on a different network");
    put("在电脑「设置 › 设备」检查高速中继", "Check the fast relay in Settings › Devices on the computer");
    put("聊天和桌面使用的线路不同。当前直连失败，也没有可用的高速中继。", "Chat and desktop use different routes. Direct connection failed and no fast relay is available.");
    put("暂时无法显示桌面", "Desktop unavailable");
    put("连接中…", "Connecting…");
    put("查看原因", "See why");
    put("只看画面", "View only");
    put("关闭预览", "Close preview");
    put("预览电脑桌面", "Preview desktop");
    put("预览暂不可用", "Preview unavailable");
    put("接管", "Take control");
    put("桌面", "Desktop");
    put("无法保存配对，请检查手机存储空间和密钥库", "Cannot save the pairing. Check the phone's storage and keystore.");
    put("电脑离线，连上后再试", "The computer is offline. Try again once connected.");
    put(
        "连接已断开或超时，请重连后确认操作结果",
        "The connection was lost or timed out. Reconnect and check the result.");
    put("这台电脑的 Alcove 版本较旧，还不支持这项操作", "This computer's Alcove is too old for this");
    put("有新的待处理事项", "Something needs your attention");
    put("无法读取本机配对记录，请重新配对", "Cannot read the pairing on this phone. Pair again.");
    put("无法完成操作，请确认电脑在线后重试", "That did not work. Check that the computer is online and try again.");
    put("连接你的电脑", "Connect your computer");
    put("正在建立加密连接…", "Establishing encrypted connection…");
    put("已配对的电脑", "Paired computer");
    put("取消连接", "Cancel connection");
    put("重新连接", "Reconnect");
    put("忘记这台电脑", "Forget this computer");
    put("待发送消息", "Waiting messages");
    put("连接日志", "Connection log");
    put("1 · 在电脑上打开 Alcove", "1 · Open Alcove on your computer");
    put("设置 › 设备 › 生成配对码", "Settings › Devices › Generate pairing code");
    put("2 · 用手机扫描二维码", "2 · Scan the QR code");
    put("改用配对码", "Enter code");
    put("扫描二维码", "Scan QR code");
    put("没有可用的相机", "No camera available");
    put("或者粘贴配对码", "Or paste pairing code");
    put("粘贴", "Paste");
    put("剪贴板中没有配对码", "No pairing code in clipboard");
    put("手机名字", "Phone name");
    put("我的手机", "My phone");
    put("本机演示 · 不连接电脑", "Local demo · No computer needed");
    put("使用配对码连接", "Connect with pairing code");
    put("相机权限未开启，仍可粘贴配对码", "Camera access is off. You can still paste the pairing code.");
    put("忘记这台电脑？", "Forget this computer?");
    put(
        "将删除手机上的配对记录。要撤销授权，请同时在电脑的设备列表中移除本机。",
        "This removes the pairing from this phone. To revoke access, also remove this phone in the"
            + " computer's device list.");
    put("取消", "Cancel");
    put("忘记", "Forget");
    put("正在连接", "Connecting");
    put("正在核验电脑身份…", "Verifying computer identity…");
    put("核对安全码", "Verify safety code");
    put(
        "在电脑「设置 › 设备」中找到这部手机，确认两端显示的安全码完全一致。",
        "Find this phone in Settings › Devices on the computer and check that both safety codes"
            + " match exactly.");
    put("一致，开始使用", "Matches, continue");
    put("不一致，取消配对", "Doesn't match, cancel");
    put("已断开，请在电脑的设备列表移除本次配对。", "Disconnected. Remove this pairing in the computer's device list.");
    put("无法保存配对", "Cannot save the pairing");
    put("正在同步", "Syncing");
    put("正在获取项目和会话…", "Loading projects and chats…");
    put("与电脑的连接已断开，请重连后确认任务状态。", "The connection was lost. Reconnect to check your tasks.");
    put(
        "连接中断，重连后请确认刚才的操作是否完成",
        "Connection lost. Once reconnected, check whether your last action went through.");
    put("与电脑的连接已断开，正在重连", "Connection lost. Reconnecting.");
    put("正在重新连接…", "Reconnecting…");
    put("电脑离线 · 消息会留在手机，连上后发送", "Computer offline · Messages wait on this phone");
    put("重连", "Reconnect");
    put("电脑上已没有这个项目", "This project is no longer on the computer");
    put("会话已交给别处，不能再发送", "This chat was handed elsewhere and takes no more messages");
    put("电脑上已没有这个会话", "This chat is no longer on the computer");
    put("请等待操作完成", "Please wait for the current operation");
    put("请输入消息", "Enter a message");
    put("已留在手机，连上电脑后发送", "Kept on this phone. It sends when the computer is back.");
    put("已排在前面的消息之后", "Queued behind the earlier messages");
    put("电脑没有返回会话，请刷新确认", "The computer did not return a chat. Refresh to check.");
    put("默认文件夹", "Default folder");
    put("返回", "Back");
    put("项目操作", "Project actions");
    put("我", "Me");
    put("搜索项目", "Search projects");
    put("搜索会话", "Search chats");
    put("新会话", "New chat");
    put("新建项目", "New project");
    put("当前连接只有查看权限", "This connection is read-only");
    put("新建会话", "New chat");
    put("请先在电脑上创建项目", "Create a project on the computer first");
    put("正在读取会话…", "Loading conversation…");
    put("给 %s 发消息…", "Message %s…");
    put("继续说…", "Message…");
    put("回到最新", "Jump to latest");
    put("附件", "Attachment");
    put("已发送", "Sent");
    put("停止当前任务？", "Stop current task?");
    put("已停止", "Stopped");
    put("当前没有运行中的任务", "Nothing is running");
    put("暂无已保存的对话，稍后刷新查看。", "No saved messages yet. Refresh in a moment.");
    put("查看历史消息", "Show history");
    put("收起历史消息", "Hide history");
    put("发一条消息开始吧", "Send a message to get started");
    put("加载更早的消息", "Load earlier messages");
    put("当前会话仅供查看", "This chat is read-only");
    put("审批  ", "Approvals  ");
    put("要你回答  ", "Questions for you  ");
    put("操作", "an action");
    put("运行命令", "run a command");
    put("执行 ", "use ");
    put("等你确认 · %s 想%s", "Needs approval · %s wants to %s");
    put("等你回答", "Waiting for answer");
    put("拒绝", "Reject");
    put("允许一次", "Allow once");
    put("允许一次 · ", "Allow once · ");
    put("已提交回答", "Answer submitted");
    put("其他回答…", "Other answer…");
    put("回答问题", "Answer question");
    put("已提交审批结果", "Approval submitted");
    put("填写回答", "Type your answer");
    put("提交", "Submit");
    put("请回答每个问题", "Answer every question");
    put("添加附件", "Add attachment");
    put("图片", "Images");
    put("文件", "Files");
    put("手机上没有可用的文件选择器", "No file picker on this phone");
    put("一条消息最多 10 个附件，合计 8 MB", "Up to 10 attachments per message, 8 MB in total");
    put("无法读取所选文件", "Cannot read the selected file");
    put("移除附件", "Remove attachment");
    put("对准电脑上的二维码", "Point at the QR code on your computer");
    put("无法打开相机，请粘贴配对码", "Cannot open the camera. Paste the pairing code instead.");
    put("已连接", "Connected");
    put("直连地址不通", "Direct address unreachable");
    put("加密握手失败", "Encrypted handshake failed");
    put("尝试跨网连接", "Trying a connection across networks");
    put("电脑拒绝了连接", "The computer refused the connection");
    put("连接中断", "Connection lost");
    put("连接失败", "Connection failed");
    put("设置", "Settings");
    put("会话信息", "Chat info");
    put("完成", "Done");
    put("暂无可用选项", "No options available");
    put("确定", "OK");
    put("确认", "Confirm");
    put("移除", "Remove");
    put("停止", "Stop");
    put("%s 的其他会话", "Other chats with %s");
    put("权限", "Permission");
    put("离线", "Offline");
    put("直连", "Direct");
    put("跨网直连", "P2P Direct");
    put("中继", "Relay");
    put("连接 ", "Connect to ");
    put("查找同账号电脑", "Find computers on same account");
    put("请连接真实电脑后开启提醒", "Connect to a real computer to turn on alerts");
    put("接收任务提醒", "Receive task alerts");
    put("电脑", "Computers");
    put("正在使用", "Active");
    put("演示电脑仅使用本机数据", "The demo computer only uses data on this phone");
    put("安全码", "Safety code");
    put("端到端加密", "End-to-end encrypted");
    put("所有电脑", "All computers");
    put("在线状态、进行中和待处理的汇总", "Online status, running and waiting work");
    put("添加电脑", "Add computer");
    put("在电脑的设置 › 设备里生成配对码", "Generate a pairing code in desktop Settings › Devices");
    put("正在运行", "Running");
    put("更多", "More");
    put("自动化", "Automations");
    put("助手设置", "Assistant settings");
    put("管理技能", "Manage skills");
    put("搜索技能", "Search skills");
    put("选中的技能说明会随对话发给此助手。返回助手设置后点保存。", "Selected instructions are included in this assistant's conversations. Go back to Assistant settings and tap Save.");
    put("插件", "Plugin");
    put("助手自带", "Bundled with assistant");
    put("个人", "Personal");
    put("技能不可用，可取消选择", "Unavailable. You can deselect this skill.");
    put("没有匹配的技能", "No matching skills");
    put("用量", "Usage");
    put("退出演示", "Exit demo");
    put("远程桌面", "Remote desktop");
    put("断开连接", "Disconnect");
    put("演示模式（本机模拟，没有连接真实电脑）", "Demo mode (simulated on this phone, no real computer)");
    put("移除本机账号", "Remove local account");
    put("移除账号？", "Remove account?");
    put("已配对的电脑仍然保留。", "Paired computers are kept.");
    put("从电脑接收账号", "Receive account from computer");
    put("请先在电脑设备列表将账号交给本机", "First grant the account to this phone in the computer's device list");
    put("接收账号", "Receive account");
    put("电脑授权信息无效", "The computer's grant is invalid");
    put("这部手机", "This phone");
    put(" · 改名", " · Rename");
    put("手机名称", "Phone name");
    put("下次连接时生效", "Takes effect on next connection");
    put("指纹 ", "Fingerprint ");
    put("正在查找在线电脑", "Looking for online computers");
    put("同账号电脑", "Same-account computers");
    put("将当前文件夹添加为项目", "Add this folder as project");
    put("项目名称", "Project name");
    put("输入名称", "Enter name");
    put("在此新建文件夹和项目", "Create new folder & project here");
    put("新建文件夹", "New folder");
    put("输入文件夹名称", "Enter folder name");
    put("↑ 上一级", "↑ Parent folder");
    put("常用 · ", "Places · ");
    put("项目已创建", "Project created");
    put("新开终端", "New terminal");
    put("项目概览", "Project overview");
    put("在这里新会话", "New chat here");
    put("改名", "Rename");
    put("项目改名", "Rename project");
    put("已改名", "Renamed");
    put("移除项目", "Remove project");
    put("移除「%s」？", "Remove “%s”?");
    put(
        "将停止相关运行时并删除项目的会话记录。文件夹和文件保留。",
        "This stops its runtimes and deletes the project's chats. The folder and files are kept.");
    put("运行中", "Busy");
    put("空闲", "Idle");
    put("停止 %s？", "Stop %s?");
    put(" · 该运行时上的所有进行中任务将停止。", " · All running tasks on this runtime will stop.");
    put("运行时已停止", "Runtime stopped");
    put("停止 %s 的 %s", "Stop %s: %s");
    put("已同步到电脑", "Synced to computer");
    put(" 个在运行", " running");
    put("通知", "Alerts");
    put("后台提醒", "Background alerts");
    put("电脑上的设置", "Desktop settings");
    put("改动同步到电脑，对后续任务生效。", "Changes sync to your computer for future tasks.");
    put("自动", "Auto");
    put("模型", "Model");
    put("模型 · ", "Model · ");
    put("思考强度", "Reasoning effort");
    put("默认", "Default");
    put("思考强度 · ", "Reasoning effort · ");
    put("不可调", "Unavailable");
    put("上下文", "Context window");
    put("新会话由谁来做 · ", "Default agent · ");
    put("自动压缩", "Auto compaction");
    put("压缩时机 · ", "Compaction threshold · ");
    put("上下文使用比例", "Context usage threshold");
    put("跟随系统", "Follow system");
    put("简体中文", "简体中文");
    put("界面语言", "Language");
    put("终端设置", "Terminal settings");
    put("检查更新", "Check for updates");
    put("项目", "Projects");
    put("设备与账号", "Device & account");
    put("运行方式", "Run settings");
    put("选择执行者", "Select agent");
    put("内置执行者", "Built-in");
    put("怎么做", "Options");
    put("在哪里 · ", "Project · ");
    put("选择项目", "Select project");
    put("切换执行者", "Switch agent");
    put("确认每一步", "Ask every step");
    put("自动接受编辑", "Accept edits");
    put("计划模式", "Plan mode");
    put("工作区内放行", "Allow in workspace");
    put("完全放行", "Full access");
    put("只读", "Read-only");
    put("正在跑的这一轮从下一步起生效", "Applies from the next step of the current turn");
    put("下一轮生效", "Applies from the next turn");
    put("选择权限", "Select permission");
    put("已切换权限", "Permission updated");
    put("完全放行？", "Allow full access?");
    put(
        "执行者可以在项目之外操作，不再逐步确认。",
        "The agent can act outside the project without asking at each step.");
    put("模型、思考强度和上下文", "Model, reasoning effort and context");
    put("这个会话", "This chat");
    put("终端画面", "Terminal screen");
    put("查看改动并评论", "Review changes & comment");
    put("其他会话", "Other chats");
    put("可视化回复", "Visual reply");
    put("停止本轮", "Stop turn");
    put("打开项目", "Open project");
    put("重新读取", "Reload");
    put("这次怎么做", "Chat options");
    put("「%s」里已有一份草稿", "“%s” already has a draft");
    put("打开那份草稿，这份留在原项目", "Open that draft and keep this one here");
    put("用现在写的替换它", "Replace it with this one");
    put("电脑尚未提供可选模型", "The computer has not offered any models");
    put("已切换模型", "Model switched");
    put("自动（%s）", "Auto (%s)");
    put("%s（最大）", "%s (max)");
    put("%s（大于窗口）", "%s (exceeds window)");
    put("上下文大小", "Context size");
    put("已更新上下文", "Context updated");
    put("示例项目", "Sample project");
    put("个人网站", "Personal site");
    put("查看访问量和发布流程", "Check traffic and the release flow");
    put("近四周访问量逐周增加。\n\n", "Traffic grew every week over the last four weeks.\n\n");
    put(
        "{\"type\":\"line\",\"title\":\"每周访问量\",\"labels\":[\"第一周\",\"第二周\",\"第三周\",\"第四周\"],\"values\":[120,145,160,215]}\n",
        "{\"type\":\"line\",\"title\":\"Weekly visits\",\"labels\":[\"Week 1\",\"Week 2\",\"Week"
            + " 3\",\"Week 4\"],\"values\":[120,145,160,215]}\n");
    put("A[提交] --> B[测试] --> C[发布]\n", "A[Commit] --> B[Test] --> C[Release]\n");
    put("每周访问量交互报告", "Interactive report on weekly visits");
    put(
        "const weeks = [\"第一周\", \"第二周\", \"第三周\", \"第四周\"]",
        "const weeks = [\"Week 1\", \"Week 2\", \"Week 3\", \"Week 4\"]");
    put(
        "## 每周访问量",
        "## Weekly visits");
    put(
        "第四周 **215 次**，比第三周多 {215 - 160} 次。",
        "**215 visits** in week 4, {215 - 160} more than in week 3.");
    put(
        "  <Tab label=\"趋势\"><Chart type=\"bar\" labels={weeks} values={visits} unit=\" 次\" height={180} /></Tab>",
        "  <Tab label=\"Trend\"><Chart type=\"bar\" labels={weeks} values={visits} unit=\" visits\" height={180} /></Tab>");
    put(
        "  <Tab label=\"数据表\"><Table columns={[\"周次\", \"访问量\"]} rows={weeks.map((w, i) => [w, visits[i]])} /></Tab>",
        "  <Tab label=\"Table\"><Table columns={[\"Week\", \"Visits\"]} rows={weeks.map((w, i) => [w, visits[i]])} /></Tab>");
    put(
        "<Input label=\"分析重点\" placeholder=\"例如，第四周的增长原因\" value={focus} onChange={setFocus} />",
        "<Input label=\"Focus\" placeholder=\"For example, why week 4 grew\" value={focus} onChange={setFocus} />");
    put(
        "<Button tone=\"primary\" onClick={() => ask(\u0060请继续分析每周访问量，重点是：${focus || \"增长原因\"}\u0060)}>继续分析</Button>",
        "<Button tone=\"primary\" onClick={() => ask(\u0060Keep analyzing the weekly visits, focusing on: ${focus || \"why they grew\"}\u0060)}>Continue</Button>");
    put("这台演示电脑能做什么", "What this demo computer can do");
    put(
        "在这里可以体验**会话、审批、待办、终端和图表**。所有操作都在手机本地完成。",
        "Try **chats, approvals, the inbox, terminals and charts** here. Everything runs on this"
            + " phone.");
    put("写一篇周末徒步的博客草稿", "Draft a blog post about a weekend hike");
    put(
        "**周末，去山里走走**\n\n周六早上七点，闹钟还没响我就醒了。",
        "**A weekend walk in the hills**\n\nAt seven on Saturday I was awake before the alarm.");
    put("给个人网站换一套配色", "Give my personal site a new palette");
    put(
        "现在是很基础的蓝白配色。动手之前想先确认一下你的偏好。",
        "It is a plain blue and white palette now. I would like to check your preference before"
            + " starting.");
    put("整理 README 的安装步骤", "Tidy up the README install steps");
    put(
        "## 安装步骤\n\n- 准备环境\n- 安装依赖\n- 配置\n- 启动",
        "## Installation\n\n"
            + "- Prepare the environment\n"
            + "- Install dependencies\n"
            + "- Configure\n"
            + "- Start");
    put("终端", "Terminal");
    put(
        "选择会话信息中的终端画面，输入 help 体验演示终端。",
        "Open Terminal screen in the chat info and type help to try the demo terminal.");
    put("修复登录页的邮箱校验", "Fix email validation on the login page");
    put("我先看看现在的校验逻辑。", "Let me look at the current validation first.");
    put("登录页输入 a@b 这种邮箱也能通过校验，帮我修一下。", "The login page accepts emails like a@b. Please fix it.");
    put("读取文件", "Read file");
    put("写入文件", "Write file");
    put("查看目录", "List folder");
    put("搜索", "Search");
    put("子代理", "Subagent");
    put("访问网页", "Visit page");
    put("操作网页", "Interact with page");
    put("提交计划", "Submit plan");
    put("修改文件", "Edit file");
    put("已修改 src/login.ts（+4 −1）", "Edited src/login.ts (+4 −1)");
    put(
        "改好了：现在要求 @ 前后都有内容，并且域名里有点号。我想运行一下测试，确认没有影响别的功能。",
        "Done: there must be text on both sides of @ and a dot in the domain. I would like to run"
            + " the tests to check nothing else broke.");
    put("运行测试，确认修改没有影响别的功能：npm test", "Run the tests to check nothing else broke：npm test");
    put("深色", "Dark");
    put("深灰背景，亮色文字，适合夜间阅读", "Dark gray background with light text, good at night");
    put("浅色", "Light");
    put("米白背景，柔和的强调色", "Off-white background with soft accents");
    put("两套都做，按系统设置切换", "Both, following the system setting");
    put("你想要哪种配色？", "Which palette would you like?");
    put("演示模型", "Demo model");
    put("演示电脑已收到消息。", "The demo computer received your message.");
    put("演示电脑已收到追问。", "The demo computer received your follow-up.");
    put("好的，已按你选择的配色更新示例。", "Done, the sample now uses the palette you chose.");
    put("测试通过。", "Tests passed.");
    put("好的，这次先不运行测试。", "OK, I will not run the tests this time.");
    put("请连接真实电脑使用此功能", "Connect to a real computer to use this");
    put("演示模式 · 本机模拟，没有连接真实电脑", "Demo mode · Local simulation, not connected to a real computer");
    put("%d 件事等你处理", "%d waiting for you");
    put("去待办", "View inbox");
    put("进行中", "Running");
    put("和 %s 开始新会话", "New chat with %s");
    put("在「%s」里做", "In “%s”");
    put("语音输入", "Voice input");
    put("发送", "Send");
    put("%d / %d 台在线", "%d of %d online");
    put("刷新", "Refresh");
    put("%d 个项目 · %d 个会话", "%d projects · %d chats");
    put("%d 进行中 · %d 待处理", "%d running · %d waiting");
    put("连接", "Connect");
    put("%d 条消息待发送", "%d messages waiting");
    put("全部", "All");
    put("只看失败", "Failures only");
    put("暂无记录", "Nothing recorded yet");
    put(
        "只保存在内存里，关闭应用后清空。复制的内容含电脑地址，分享前请留意。",
        "Kept in memory only and cleared when the app closes. A copy includes your computers'"
            + " addresses, so check before sharing it.");
    put("复制", "Copy");
    put("清空", "Clear");
    put("清空连接日志？", "Clear the connection log?");
    put("正在检查更新…", "Checking for updates…");
    put("无法检查更新，请稍后再试", "Cannot check for updates. Try again later.");
    put("已是最新版本", "You have the latest version");
    put("有新版本 %s", "Version %s is available");
    put(
        "在浏览器中打开下载页。下载后直接覆盖安装，配对记录会保留。",
        "Opens the download page in your browser. Install over this version to keep your paired"
            + " computers.");
    put("下载", "Download");
    put("忽略", "Dismiss");
    put("链接无效", "Invalid link");
    put("手机上没有可用的浏览器", "No browser on this phone");
    put(
        "网页没有打开。检查网络，或改用手机浏览器打开。",
        "The page did not open. Check the network, or use the phone's browser.");
    put("搜索文件名和内容", "Search names and contents");
    put("正在读取…", "Loading…");
    put("正在搜索…", "Searching…");
    put("重试", "Retry");
    put("只显示部分结果，请缩小搜索范围", "Only some results are shown. Narrow the search.");
    put("没有匹配的文件", "No matching files");
    put("没有文件", "No files");
    put("第 %d 行", "Line %d");
    put("文件夹", "Folder");
    put("正在打开 %s", "Opening %s");
    put("无法预览这个文件", "Cannot preview this file");
    put("手机不支持这种图片格式", "This phone cannot show this image format");
    put("无法预览这个 PDF", "Cannot preview this PDF");
    put("上一页", "Previous");
    put("下一页", "Next");
    put("放弃未保存的修改？", "Discard unsaved changes?");
    put("保存", "Save");
    put("编辑", "Edit");
    put("排版阅读", "Formatted view");
    put("在会话里提到", "Mention in chat");
    put("空文件", "Empty file");
    put("从第 %d 行开始显示，编辑时会打开整个文件", "Shown from line %d. Editing opens the whole file.");
    put(
        "从第 %d 行开始显示，文件较大，暂时不能在手机上编辑",
        "Shown from line %d. The file is large, so it cannot be edited on the phone yet.");
    put("从头查看", "View from the start");
    put("已保存到电脑", "Saved to the computer");
    put("未在分支上", "Not on a branch");
    put("推送到 origin", "Push to origin");
    put("推送到 origin/%s？", "Push to origin/%s?");
    put("普通推送，不会强制覆盖远端。", "A normal push. It never overwrites the remote.");
    put("已推送", "Pushed");
    put("未暂存", "Not staged");
    put("没有未暂存的改动", "No unstaged changes");
    put("暂存", "Stage");
    put("暂存前 %d 个", "Stage the first %d");
    put("全部暂存", "Stage all");
    put("已暂存", "Staged");
    put("没有已暂存的改动", "No staged changes");
    put("取消暂存", "Unstage");
    put("提交说明", "Commit message");
    put("提交已暂存的 %d 个文件", "Commit %d staged files");
    put("请填写提交说明", "Write a commit message");
    put(
        "电脑上的暂存内容或分支变了，请看过再提交",
        "The staged changes or branch changed on the computer. Review them before committing.");
    put("已提交", "Submitted");
    put("有冲突", "Conflict");
    put("新文件", "New file");
    put("删除", "Delete");
    put("新增", "Added");
    put("修改", "Modified");
    put("已取消暂存", "Unstaged");
    put("没有打开的 PR", "No open pull requests");
    put("草稿", "Draft");
    put("审查已通过", "Approved");
    put("审查要求修改", "Changes requested");
    put("等待审查", "Review required");
    put("与目标分支有冲突", "Conflicts with the target branch");
    put("没有冲突", "No conflicts");
    put("在浏览器中查看", "View in browser");
    put("合并…", "Merge…");
    put("没有说明", "No description");
    put("合并提交", "Merge commit");
    put("压缩合并", "Squash and merge");
    put("变基合并", "Rebase and merge");
    put("合并方式", "Merge method");
    put("合并 #%d？", "Merge #%d?");
    put("合并后无法在手机上撤销。", "This cannot be undone from the phone.");
    put(
        "PR 有新变化，没有合并。请重新打开查看",
        "The pull request changed, so it was not merged. Open it again to review.");
    put("已合并 #%d", "Merged #%d");
    put("任务提醒", "Task alerts");
    put("电脑连接", "Computer connection");
    put("AlcoveGO 已连接", "AlcoveGO connected");
    put(
        "正在接收电脑上的任务提醒，点按返回应用",
        "Receiving task alerts from your computer. Tap to return to the app.");
    put(
        "无法读取手机上的草稿和待发送消息，本次不会保存新的草稿",
        "Cannot read the drafts and waiting messages on this phone. New drafts will not be saved"
            + " this time.");
    put(
        "草稿和待发送消息无法读取，可以清除后重新保存",
        "Drafts and waiting messages cannot be read. Clear them to save new ones again.");
    put("清除无法读取的内容", "Clear unreadable content");
    put("清除草稿和待发送消息？", "Clear drafts and waiting messages?");
    put("无法读取的内容会被删除，无法恢复。", "The unreadable content will be deleted and cannot be recovered.");
    put("草稿没有保存，请检查手机存储空间", "The draft was not saved. Check the phone's storage.");
    put("手机存储不可用，消息没有加入待发送", "The phone's storage is unavailable, so the message was not queued");
    put("消息没有保存，请检查手机存储空间", "The message was not saved. Check the phone's storage.");
    put("这台电脑的 Alcove 版本较旧，收不了附件", "This computer's Alcove is too old to receive attachments");
    put("查看", "View");
    put(
        "配对的电脑已变，不会发送。可复制内容后移除。",
        "The paired computer has changed, so this will not be sent. Copy it if needed, then remove"
            + " it.");
    put("正在发送…", "Sending…");
    put("正在保存…", "Saving…");
    put("连上电脑后自动发送", "Sends when the computer is back");
    put("应用重启过，点「发送」后才会发出", "The app restarted. Tap Send to send it.");
    put(
        "发送时连接断了，电脑可能已经收到。请先看一眼会话",
        "The connection dropped while sending, so the computer may already have it. Check the chat"
            + " first.");
    put("没有待发送的消息", "No waiting messages");
    put("已移除的电脑", "Removed computer");
    put("再发一次？", "Send again?");
    put(
        "电脑可能已经收到这条消息，再发会重复。",
        "The computer may already have this message. Sending again would repeat it.");
    put("移除这条待发送消息？", "Remove this waiting message?");
    put("内容和附件不会保留。", "Its text and attachments will not be kept.");
    put(
        "手机上还有 %d 条待发送消息和 %d 份草稿，会一并删除。",
        "%d waiting messages and %d drafts on this phone will be deleted too.");
    put("在当前终端执行？", "Run in this terminal?");
    put("缩小字号", "Smaller text");
    put("放大字号", "Larger text");
    put("回车", "Enter");
    put("退格", "Bksp");
    put("继续运行", "Resume");
    put("已请求继续", "Resume requested");
    put("输入内容，回车单独发送", "Type input; tap Enter separately");
    put("键盘", "Keyboard");
    put("文字", "Text");
    put("右键", "Right click");
    put("触控板模式", "Trackpad mode");
    put("直触模式", "Direct touch mode");
    put("还没有自动化，可在电脑上新建", "No automations yet. Create one on the computer.");
    put("已启用", "Turned on");
    put("已暂停", "Paused");
    put("下次运行 %s", "Next run %s");
    put("上次运行 %s", "Last run %s");
    put("上次没有成功：%s", "The last run failed: %s");
    put("回复", "Replies");
    put("输入", "Input");
    put("输出", "Output");
    put("读取缓存", "Cache reads");
    put("写入缓存", "Cache writes");
    put("本月", "This month");
    put("累计", "All time");
    put("按项目", "By project");
    put("每日用量", "Daily usage");
    put("由电脑按保存的会话统计", "Counted by the computer from saved chats");
    put("新建助手", "New assistant");
    put("自建助手", "Your assistants");
    put("还没有自建助手", "No assistants of your own yet");
    put("这不是自建助手，请在电脑上设置", "This assistant was not made by you. Change it on the computer.");
    put("名字", "Name");
    put("简介", "Description");
    put("助手指令", "Instructions");
    put(
        "使用电脑的默认模型，仅在本机运行，不授予项目访问权限。",
        "Uses the computer's default model, runs only there and gets no access to your projects.");
    put("请填写名字和助手指令", "Enter a name and instructions");
    put("待发送消息已满，请先处理已有的消息", "Too many waiting messages. Deal with those first.");
    put("智能界面", "Intelligent UI");
    put(
        "/intelligent-ui 请用 Intelligent UI 直接画在回复里。",
        "/intelligent-ui Draw the answer in the reply with Intelligent UI.");
    put("柱状图", "Bar chart");
    put("折线图", "Line chart");
    put("饼图", "Pie chart");
    put("流程图", "Diagram");
    put("交互页面", "Interactive page");
    put(
        "使用 chart 代码块，JSON 包含 type、title、labels、values，type 为 ",
        "Use a chart code block with JSON fields type, title, labels and values, where type is ");
    put(
        "请使用 mermaid 代码块和 flowchart 语法绘制流程。",
        "Draw the flow in a mermaid code block with flowchart syntax.");
    put(
        "请使用 html 代码块给出自包含交互页面，内联样式和脚本，不依赖网络。",
        "Give a self-contained interactive page in an html code block, with inline styles and"
            + " scripts and no network access.");
    put("已复制", "Copied");
    put("等你处理", "Needs attention");
    put("做了 ", "Took ");
    put(" 步", " steps");
    put("复制回复", "Copy reply");
    put("工具", "Tool");
    put("参数", "Arguments");
    put("结果", "Result");
    put("预览 HTML · 隔离运行页面脚本", "Preview HTML · Scripts run isolated");
    put("代码", "Code");
    put("复制代码", "Copy code");
    put("交互界面", "Interactive UI");
    put("图表", "Chart");
    put("追问", "Follow up");
    put("请进一步解释上面的", "Please explain further: ");
    put("查看源码", "View source");
    put("查看图形", "View graphic");
    put("全屏查看", "Full screen");
    put("内容过长，请查看源码", "Too long to render. View the source instead.");
    put("复制源码", "Copy source");
    put("打开链接？", "Open link?");
    put("本机模拟", "Simulated on this phone");
    put("演示电脑", "Demo computer");
    put("请使用电脑生成的完整配对码", "Use the full pairing code from your computer");
    put("配对码已过期，请在电脑上重新生成", "The pairing code has expired. Generate a new one on the computer.");
    put("配对码无效，请重新扫码或完整粘贴", "Invalid pairing code. Scan again or paste all of it.");
    put(
        "无法直连电脑，请确认电脑在线，或在电脑上开启跨网连接后重新配对",
        "Cannot reach the computer. Check that it is online, or turn on connections across networks"
            + " there and pair again.");
    put("加密协议不兼容", "Incompatible encryption protocol");
    put("电脑身份校验失败，已断开", "The computer's identity does not match. Disconnected.");
    put("电脑未接受连接，请重新配对。", "The computer did not accept the connection. Pair again. ");
    put("账号验证失败", "Account verification failed");
    put("消息过长", "Message too long");
    put("请求失败", "Request failed");
    put("帧长度无效", "Invalid frame length");
    put("选择改动行添加评论", "Select changed lines to comment");
    put("发送待提交评论", "Send pending comments");
    put("没有文件改动", "No file changes");
    put("改动与评论", "Changes & comments");
    put("请先打开文件，选择要评论的行", "Open a file and choose a line to comment on");
    put("评论已发送", "Comments sent");
    put("二进制文件", "Binary file");
    put("文件过大或无可显示文本", "File too large or has no text to show");
    put("给助手的评论", "Comment for the agent");
    put(" · 选择结束行", " · Choose the last line");
    put("加入评论", "Add comment");
    put("发送评论 (", "Send comments (");
    put("已加入，返回文件列表后统一发送", "Added. Send them all from the file list.");
    put("加载更多", "Load more");
    put("字号", "Text size");
    put("自定义键和快捷命令", "Custom keys and quick commands");
    put("还没有自定义键", "No custom keys yet");
    put("新建", "New");
    put("添加常用键", "Add a common key");
    put(
        "带回车的快捷命令点按后会先确认。请勿在这里保存密码或密钥。",
        "Quick commands that press Enter ask first. Do not store passwords or keys here.");
    put("按钮名称", "Button name");
    put("输入内容，如 git status 或 ^D", "Input, such as git status or ^D");
    put("快捷命令，发送后自动回车", "Quick command, press Enter after sending");
    put("控制键写作 ^C，其他可用 \\e、\\t、\\x1b。", "Write control keys as ^C. \\e, \\t and \\x1b also work.");
    put("新建自定义键", "New custom key");
    put("修改自定义键", "Edit custom key");
    put("请填写按钮名称和输入内容", "Enter a button name and input");
    put("无法保存配对信息", "Cannot save the pairing");
    put("麦克风权限未开启，无法语音输入", "Microphone access is off, so voice input is unavailable");
    put("正在听…", "Listening…");
    put("正在识别…", "Recognizing…");
    put("正在打开麦克风…", "Opening the microphone…");
    put("说完了", "Done");
    put("没有听清，请再试一次", "Did not catch that. Try again.");
    put(
        "手机的语音识别服务需要联网，请检查网络",
        "The phone's speech service needs a network. Check your connection.");
    put("语音识别没有成功（%d）", "Speech recognition failed (%d)");
    put("随时吩咐，在电脑上替你做事", "Ready to help on your computer");
    put("在电脑上替你做事", "Working for you on the computer");
    put("这台电脑还没有 Index 的对话", "This computer does not have Index’s conversation yet");
    put("演示电脑的 Index 不处理消息", "The demo computer’s Index does not take messages");
    put("（卡片消息）", "(card)");
    put("你：%s", "You: %s");
    put("图片：%s", "Image: %s");
    put("文件：%s", "File: %s");
    put("我是 Index。在演示电脑上，把要做的事告诉我就行。", "I’m Index. On the demo computer, just tell me what needs doing.");
    put("%d 个会话", "%d chats");
    put("待处理", "Pending");
    put("还没有项目", "No projects yet");
    put("没有匹配的项目", "No matching projects");
    put("未命名会话", "Untitled chat");
    put("已结束", "Done");
    put("搜索会话、项目或助手", "Search chats, projects or assistants");
    put("没有匹配的会话或助手", "No matching chats or assistants");
    put("通讯录", "Contacts");
    put("全部项目", "All projects");
    put("还没有会话", "No chats yet");
    put("待按键", "Input needed");
    put("有失败", "Some failed");
    put("收起工具", "Hide tools");
    put("消息工具", "Message tools");
    put("最近会话", "Recent");
    put("开始新会话", "Start a new chat");
    put("请先创建项目", "Create a project first");
    put("%s的会话", "%s chats");
    put("全部会话", "All chats");
    put("助手  ", "Assistants  ");
    put("成员正在回复", "Members are replying");
    put("还没有消息", "No messages yet");
    put("等你看过了", "Waiting for you");
    put("回复中", "Replying");
    put("给群成员发消息…", "Message the group…");
    put("关键节点「%s」等你看过", "Key point \"%s\" waits for you to look");
    put("群已暂停", "Group paused");
    put("看过了，继续", "Seen, continue");
    put("继续", "Continue");
    put("%d 张进行中", "%d in progress");
    put("%d 张完成", "%d done");
    put("%d 张排队", "%d queued");
    put("所有人", "Everyone");
    put("群", "Group");
    put("消息不能为空", "The message cannot be empty");
    put("消息不能为空或超过 16 KiB", "The message cannot be empty or over 16 KiB");
    put("放弃", "Drop");
    put("近 7 天", "Last 7 days");
    put("未运行", "Idle");
    put("会话  ", "Chats  ");
    put("查看更多", "Load more");
    put("待回答", "Question");
    put("待确认", "Approval");
    put(" · 项目概览", " · Overview");
    put("暂无通知", "No alerts");
    put("没有等你的事", "Nothing waiting for you");
    put(
        "审批、内置执行者交来的问题和等你按键的终端会出现在这里。",
        "Approvals, questions from the built-in executor, and terminals waiting for input appear here.");
    put("查看改动", "View changes");
    put("更早", "Earlier");
    put("今天", "Today");
    put("昨天", "Yesterday");
    put("运行时", "Runtimes");
    put("发送消息", "Send message");
    put("你", "You");
    put("助手", "Assistant");
    put("正在执行…", "Running…");
    put("出错", "Error");
    put("未完成", "Unfinished");
    put("执行步骤", "Execution steps");
    put("本轮执行 · ", "This turn · ");
    put("成功", "Success");
    put("消息", "Messages");
    put("待办", "Inbox");
    put("新会话由谁来做", "Default agent");
    put("压缩时机", "Compaction threshold");
    put("刚刚", "Just now");
    put("%d分钟前", "%dm ago");
    put("%d小时前", "%dh ago");
    put("%d天前", "%dd ago");
    put("手机没有联网", "The phone is offline");
    put("电脑没开或 Alcove 没在运行", "The computer is off or Alcove is not running");
    put("手机和电脑不在同一个网络", "The phone and computer are on different networks");
    put("手机开着 VPN", "A VPN is on");
    put("电脑的防火墙拦住了连接", "The computer's firewall blocks the connection");
    put("电脑不再认识这部手机", "The computer no longer knows this phone");
    put("收不到通知", "Alerts do not arrive");
    put("打开 Wi-Fi 或移动数据后再试。", "Turn on Wi-Fi or mobile data and try again.");
    put("确认电脑已开机、没有睡眠。", "Check that the computer is on and awake.");
    put("在电脑上打开 Alcove，保持运行。", "Open Alcove on the computer and keep it running.");
    put("电脑刚换过网络时，重启一次 Alcove。", "If the computer just changed networks, restart Alcove.");
    put(
        "让手机和电脑连上同一个 Wi-Fi 或路由器。访客网络通常互不相通。",
        "Connect both to the same Wi-Fi or router. Guest networks usually keep devices apart.");
    put(
        "不在一起时，在电脑的「设置 › 设备」里开启跨网连接，然后重新配对。",
        "When they are apart, turn on connections across networks in Settings › Devices on the"
            + " computer, then pair again.");
    put(
        "先关掉 VPN 再试，或在 VPN 里允许访问局域网。",
        "Turn the VPN off and try again, or let it reach the local network.");
    put(
        "macOS：在「系统设置 › 网络 › 防火墙」里允许 Alcove。",
        "macOS: allow Alcove in System Settings › Network › Firewall.");
    put(
        "Windows：在「允许应用通过防火墙」里勾选 Alcove 的专用网络。",
        "Windows: tick Alcove for private networks in Allow an app through firewall.");
    put(
        "公司或学校的网络可能禁止设备互连，可以换手机热点试试。",
        "Work and school networks may keep devices apart. Try a phone hotspot.");
    put("在电脑的「设置 › 设备」里查看这部手机还在不在。", "Look for this phone in Settings › Devices on the computer.");
    put("不在的话，重新生成配对码并配对。", "If it is gone, generate a new pairing code and pair again.");
    put(
        "在「设置 › 通知」里打开后台提醒，再发一条测试通知。",
        "Turn on background alerts in Settings › Alerts, then send a test.");
    put(
        "在系统设置里允许 AlcoveGO 发通知，并关闭勿扰模式。",
        "Allow AlcoveGO notifications in system settings and turn off Do Not Disturb.");
    put(
        "在系统的电池设置里允许 AlcoveGO 在后台运行。",
        "Let AlcoveGO run in the background in the system's battery settings.");
    put(
        "强制退出应用后收不到提醒，需要重新打开。",
        "After a force stop no alerts arrive until you open the app again.");
    put("外观、聊天、通知、语音、终端和电脑", "Appearance, chat, notifications, voice, terminal and computer");
    put("上次检查 %s", "Last checked %s");
    put("手机网络", "Phone network");
    put("没有联网", "Offline");
    put("移动数据", "Mobile data");
    put("还没有，先在电脑上生成配对码", "None yet. Generate a pairing code on the computer first.");
    put("正在排查…", "Checking…");
    put("重新排查", "Check again");
    put("没有发现问题。", "No problems found.");
    put("可以按顺序试试：", "Things to try, in order:");
    put("用浏览器打开", "Open in browser");
    put("连接与诊断", "Connection & help");
    put("离线数据 · 项目列表来自%s的连接", "Offline data · Project list from the connection %s");
    put("外观", "Appearance");
    put("聊天", "Chat");
    put("语音", "Voice");
    put("链接", "Links");
    put("应用内", "In the app");
    put("浏览器", "Browser");
    put("已开启", "On");
    put("已关闭", "Off");
    put("关于", "About");
    put("模型等电脑上的设置要连上后才能改。", "Connect to change the model and other settings on the computer.");
    put("模型、自动压缩和项目", "Model, auto compaction and projects");
    put("手机名字、账号和指纹", "Phone name, account and fingerprint");
    put("主题", "Theme");
    put("改好了，**两个测试**都已通过。\n接下来要提交吗？", "Fixed, and **both tests** pass.\nShall I commit it?");
    put("预览", "Preview");
    put("聊天字号", "Chat text size");
    put("代码字号", "Code text size");
    put("缩小代码字号", "Smaller code");
    put("放大代码字号", "Larger code");
    put("行距", "Line spacing");
    put("紧凑", "Compact");
    put("适中", "Normal");
    put("宽松", "Relaxed");
    put("使用方式", "Behavior");
    put("打开终端会话时先看", "Open terminal sessions in");
    put("回车键", "Return key");
    put("换行", "New line");
    put(
        "选「发送」时，外接键盘按 Shift+回车换行。",
        "With Send, press Shift+Return on a real keyboard for a new line.");
    put(
        "系统设置里关掉了 AlcoveGO 的通知，现在收不到提醒。",
        "AlcoveGO notifications are off in system settings, so no alerts can arrive.");
    put("提醒哪些事", "Alert me about");
    put("等你审批", "Approvals");
    put("向你提问", "Questions");
    put("任务完成", "Finished tasks");
    put("任务失败或停止", "Failed or stopped tasks");
    put("任务开始和补充", "Started and continued tasks");
    put("其他消息", "Other messages");
    put("发送测试通知", "Send a test notification");
    put("系统通知设置", "System notification settings");
    put("系统没有允许通知", "Notifications are not allowed");
    put(
        "在系统设置里允许 AlcoveGO 发通知后再试。",
        "Allow AlcoveGO notifications in system settings and try again.");
    put("这是一条测试通知。看到它就说明通知可用。", "This is a test. If you can see it, notifications work.");
    put("已发送，请下拉通知栏查看", "Sent. Pull down the notification shade to see it.");
    put(
        "手机上没有语音识别服务，聊天里不会显示麦克风按钮。",
        "This phone has no speech service, so chats show no microphone button.");
    put("跟随界面语言", "Same as the app");
    put("普通话", "Mandarin");
    put("国语（台湾）", "Mandarin (Taiwan)");
    put("粤语", "Cantonese");
    put("英语", "English");
    put("日语", "Japanese");
    put("韩语", "Korean");
    put("说话的语言", "Spoken language");
    put("麦克风按钮", "Microphone button");
    put("点一下开始", "Tap to talk");
    put("按住说话", "Hold to talk");
    put("没声音时停止", "Stop when quiet");
    put("关掉后会一直听，直到你点「说完了」。", "When off, it keeps listening until you tap Done.");
    put(
        "使用手机系统的语音识别，声音不会发给电脑。能识别哪些语言由手机决定。",
        "Uses the phone's speech service. Audio never goes to the computer. The phone decides which"
            + " languages work.");
    put("打开链接用", "Open links in");
    put("手机浏览器", "Phone browser");
    put("清除网页数据", "Clear website data");
    put("登录状态和缓存", "Sign-ins and cache");
    put("清除网页数据？", "Clear website data?");
    put("在应用内打开过的网站需要重新登录。", "Websites opened in the app will ask you to sign in again.");
    put("已清除", "Cleared");
    put(
        "对聊天、PR 里的链接生效。未加密的网页和下载总是用手机浏览器打开。",
        "Applies to links in chats and PRs. Unencrypted pages and downloads always use the phone's"
            + " browser.");
    put("没有连接电脑", "No computer connected");
    put("开始排查", "Run a check");
    put("常见问题", "Common issues");
    put("正式版", "Official");
    put("预览版", "Preview");
    put("本地构建", "Local build");
    put("官网", "Website");
    put("开源许可", "Open source licenses");
    put("字体", "Font");
    put("打字机", "Typewriter");
    put("等宽", "Monospace");
    put("光标", "Cursor");
    put("空心", "Outline");
    put("方块", "Block");
    put("竖线", "Bar");
    put("下划线", "Underline");
    put("光标闪烁", "Blinking cursor");
    put("往回看的行数", "Scrollback lines");
    put("已允许使用麦克风，按住麦克风按钮说话", "Microphone allowed. Hold the button to talk.");
    put(
        "会话要连上电脑后才会显示。现在可以先写新会话，连上后自动发送。",
        "Chats appear once the computer is connected. You can start a new one now and it sends"
            + " then.");
    put("连上电脑后才能看到待办。", "The inbox appears once the computer is connected.");
    put("回答", "Answer");
    put("没有发出：", "Not sent: ");
    put("没有完成，点按打开会话处理", "That did not work. Tap to open the chat.");
    put("后台提醒已停止", "Background alerts stopped");
    put(
        "保持与电脑的加密连接，关掉应用界面后也会显示通知，断线会自动重连。断开连接或强制停止应用后不再提醒。",
        "Keeps the encrypted connection and shows notifications after you close the app, reconnecting by itself. Alerts stop when you disconnect or force stop the app.");
    put(
        "关掉应用界面后仍保持与电脑的连接，断线会自动重连。断开连接、强制停止应用或手机重启后不再提醒，打开应用即恢复。",
        "Stays connected after you close the app and reconnects by itself. Alerts stop when you disconnect, force stop the app or restart the phone, until you open the app again.");
    put(
        "通知里会写会话名称和要批准的命令，锁屏时不显示内容。批准、拒绝和回复需要先解锁手机。",
        "Notifications name the chat and the command to approve, and hide both on the lock screen. Approving, declining and replying need the phone unlocked.");
    put(
        "这个会话没有保存在手机上，连上电脑后才会显示。",
        "This chat is not saved on the phone. It appears once the computer is connected.");
    put("离线数据 · %s保存在手机上，只有最近的内容", "Offline copy · saved on this phone %s, recent messages only");
    put(
        "这里只有保存在手机上的最近会话。现在也可以写新消息，连上后自动发送。",
        "Only recent chats saved on this phone are listed. You can write messages now and they send once connected.");
    put(
        "发送时连接断了，连上后自动重发，不会重复",
        "The connection dropped while sending. It is sent again once connected, never twice.");
    put("没有连上电脑", "The computer could not be reached");
    put(
        "连接断开，电脑可能已经收到，请打开会话确认",
        "The connection dropped. The computer may have received it. Open the chat to check.");
    put("AlcoveGO 正在重新连接", "AlcoveGO is reconnecting");
    put(
        "电脑暂时连不上，连上后继续接收提醒",
        "The computer cannot be reached right now. Alerts go on once it is back.");
    put(
        "带附件的草稿太多，这份的附件没有保存到手机",
        "Too many drafts have attachments. These were not saved on the phone.");
    put("这台电脑的配对已从手机移除", "This computer's pairing was removed from the phone");
    put("已展开", "Expanded");
    put("已收起", "Collapsed");
    put(
        "这里没有显示完整的命令，请先在电脑上核对。",
        "The full command is not shown here. Check it on the computer first.");
    put("离线时查看最近的会话", "Read recent chats offline");
    put(
        "在手机上加密保存最近 20 个会话的最新内容。关掉会删除已保存的内容。",
        "Keeps the newest messages of the last 20 chats encrypted on this phone. Turning it off deletes them.");
    put("电脑画面", "Computer screen");
    put("画面卡住", "Stuck");
    put("看哪个窗口", "Which window to show");
    put("整个屏幕", "Whole screen");
    put("电脑上现在没有打开的窗口", "No windows are open on the computer");
    put("看单个窗口…", "Show one window…");
    put("换个窗口或看整个屏幕…", "Another window or the whole screen…");
    put("适配手机屏幕", "Fit to phone screen");
    put("电脑的屏幕休眠了，轻点画面唤醒它", "The computer's display is asleep. Tap the picture to wake it");
    put("这个窗口已经关闭，正在显示整个屏幕", "That window was closed. Showing the whole screen");
    put("这个窗口已经收起，正在显示整个屏幕", "That window was hidden. Showing the whole screen");
    put("这个窗口不能改变大小", "This window can't be resized");
    put("电脑还没授予「辅助功能」权限，不能改变窗口大小", "Accessibility isn't granted on the computer, so the window can't be resized");
    put("电脑还没授予「辅助功能」权限，不能把窗口放到手机屏幕上", "Accessibility isn't granted on the computer, so windows can't be moved to the phone screen");
    put("这个显示器已经断开，正在显示主显示器", "That display was disconnected. Showing the main display");
    put("手机屏幕被 macOS 收回了，正在显示电脑的屏幕", "macOS took the phone display away. Showing the computer's own screen");
    put("没能适配手机屏幕：", "Couldn't fit to the phone screen: ");
    put("这个版本的 macOS 不支持虚拟显示器", "this version of macOS has no virtual displays");
    put("macOS 没有建出虚拟显示器", "macOS didn't create the virtual display");
    put("macOS 没有接受手机的屏幕尺寸", "macOS didn't accept the phone's screen size");
    put("macOS 没有换到手机的屏幕尺寸", "macOS didn't switch to the phone's screen size");
    put("macOS 总把手机屏幕设成主显示器，已撤掉", "macOS kept making it the main display, so it was removed");
    put("建立虚拟显示器超时", "creating the virtual display timed out");
    put("找不到屏幕共享组件", "the screen sharing component is missing");
    put("没有拿到电脑上的窗口：%s", "Couldn't list the computer's windows: %s");
    put("关闭远程桌面", "Close remote desktop");
    put("快捷键", "Shortcuts");
    put("左键", "Left click");
    put("双击", "Double click");
    put("剪切", "Cut");
    put("重做", "Redo");
    put("查找", "Find");
    put("正在重新连接", "Reconnecting");
    put("画面停在断开前", "The picture is from before the connection dropped");
    put("现在就试", "Try now");
    put("正在连接远程桌面…", "Connecting to remote desktop…");
    put("正在连接「%s」…", "Connecting to “%s”…");
    put(
        "还没有画面，请确认电脑已唤醒",
        "No picture yet. Make sure the computer is awake.");
    put(
        "电脑还没授予「辅助功能」权限，现在只能看，不能操作",
        "The computer has not granted Accessibility, so you can watch but not control it");
    put("这部手机只有查看权限", "This phone may only watch");
    put("关闭", "Close");
    put("换成省流量画质", "Switch to Data saver");
    put("较慢", "Slow");
    put("流畅", "Smooth");
    put("连接状态", "Connection status");
    put("显示工具", "Show tools");
    put("正在等待画面…", "Waiting for the picture…");
    put("重连中", "Reconnecting");
    put("关闭连接信息", "Close connection details");
    put("排查用的细节", "Troubleshooting details");
    put("放大铺满", "Fill the screen");
    put("显示整个屏幕", "Show the whole screen");
    put("F1 到 F12", "F1 to F12");
    put("左", "Left");
    put("上", "Up");
    put("下", "Down");
    put("右", "Right");
    put("向前删除", "Forward delete");
    put("已选", "Selected");
    put("显示器", "Display");
    put("声音", "Sound");
    put("声音正被通话或其他应用占用", "A call or another app is using the speaker");
    put("已打开", "On");
    put("画质", "Quality");
    put("复制电脑剪贴板", "Copy the computer's clipboard");
    put("粘贴到电脑", "Paste to the computer");
    put("连接信息", "Connection info");
    put("手势说明", "Gestures");
    put("网络跟不上画面，操作会有延迟。", "The network cannot keep up, so control will lag.");
    put("轻点", "Tap");
    put("在指针处单击，连点两下是双击", "Clicks at the pointer. Tap twice to double-click.");
    put("单击，连点两下是双击", "Clicks. Tap twice to double-click.");
    put("单指滑动", "One finger");
    put("移动指针", "Moves the pointer");
    put("滚动页面；画面放大后左右移动画面", "Scrolls the page. Moves an enlarged picture sideways.");
    put("双指滑动", "Two fingers");
    put("滚动页面", "Scrolls the page");
    put("双指捏合", "Pinch");
    put("放大、缩小画面", "Zooms the picture");
    put("长按", "Hold");
    put("右键，按住再移动是拖拽", "Right-click. Hold and move to drag.");
    put("双指轻点", "Two-finger tap");
    put("控制按钮", "Controls");
    put(
        "关闭按钮始终可见，轻点它返回原页面",
        "The close button stays visible. Tap it to go back.");
    put("知道了", "Got it");
    put(
        "演示里没有远程桌面，连上自己的电脑后可用",
        "The demo has no remote desktop. Connect your own computer to use it.");
    put("电脑没有可以显示的屏幕", "The computer has no display to show");
    put(
        "电脑没有回应。macOS 可能在问是否允许读取剪贴板，请在电脑上点允许后再试",
        "No answer. macOS may be asking whether the clipboard can be read. Allow it on the computer and try again.");
    put(
        "电脑剪贴板里是密码管理器标记的内容，没有复制",
        "The computer's clipboard holds something a password manager marked. It was not copied.");
    put("电脑剪贴板里没有文字", "The computer's clipboard has no text");
    put("手机没有接受这段文字", "The phone did not take this text");
    put("内容太长，只复制了前 256 KB", "The text is long. Only the first 256 KB were copied.");
    put("已复制到手机", "Copied to the phone");
    put("手机剪贴板里没有文字", "The phone's clipboard has no text");
    put("内容太长，一次最多 256 KB", "The text is too long. 256 KB at most.");
    put("已放进电脑剪贴板，按 ⌘V 粘贴", "On the computer's clipboard. Press ⌘V to paste.");
    put("连接方式", "Connection");
    put("往返延迟", "Round trip");
    put("%d 毫秒", "%d ms");
    put("流畅度", "Frame rate");
    put("画面静止", "Still picture");
    put("每秒 %d 帧", "%d fps");
    put("已用流量", "Data used");
    put("实时码率", "Bitrate");
    put("丢弃的帧", "Dropped frames");
    put("辅助功能", "Accessibility");
    put("已授权", "Granted");
    put("未授权", "Not granted");
    put("高速中继", "Fast relay");
    put("撤销", "Undo");
    put("全选", "Select all");
    put("切换应用", "Switch apps");
    put("聚焦搜索", "Spotlight");
    put("关闭窗口", "Close window");
    put("截图", "Screenshot");
    put("清晰", "Sharp");
    put("省流量", "Data saver");
    put("按显示器原本的清晰度，每秒 30 帧", "The display's own resolution, 30 fps");
    put("画面较小，每秒 20 帧，最多约 0.7 GB/小时", "Smaller picture, 20 fps, about 0.7 GB an hour at most");
    put("跟着网络调整，最高每秒 60 帧", "Follows the network, up to 60 fps");
    put("回到手机，点重试", "Come back to the phone and tap Retry");
    put("手机没有网络", "The phone is offline");
    put("网络恢复后会自动重新连接。", "It reconnects by itself once the network is back.");
    put("检查 Wi-Fi 或蜂窝数据", "Check Wi-Fi or mobile data");
    put("连不上电脑", "Cannot reach the computer");
    put("电脑可能在睡眠、关机，或者没有联网。", "It may be asleep, off or without a network.");
    put("唤醒电脑，确认它能上网", "Wake the computer and check that it is online");
    put("确认电脑上的 Alcove 开着", "Check that Alcove is open on the computer");
    put("手机和电脑连不成直连", "No direct connection to the computer");
    put(
        "聊天可以走中继，远程桌面的画面需要两边直接互连。",
        "Chats can go over a relay. The remote desktop picture needs a direct connection.");
    put("让手机和电脑连同一个 Wi-Fi", "Put the phone and the computer on the same Wi-Fi");
    put("手机开着 VPN 的话，先关掉", "Turn off a VPN on the phone");
    put("常在外面用，可以在电脑上配置高速中继", "If you are often away, set up the fast relay on the computer");
    put("电脑没有允许录屏", "The computer does not allow screen recording");
    put(
        "macOS 需要你允许 Alcove 录制屏幕，手机才看得到画面。",
        "macOS has to allow Alcove to record the screen before the phone can show it.");
    put("在电脑上打开 Alcove 的「设置 › 设备」", "On the computer, open Settings › Devices in Alcove");
    put("在「远程桌面权限」里给「屏幕录制」添加权限", "Under remote desktop permissions, grant Screen Recording");
    put("电脑上的 Alcove 需要更新", "Alcove on the computer needs an update");
    put("这个版本还没有远程桌面要用的功能。", "This version lacks what remote desktop needs.");
    put("在电脑上把 Alcove 更新到最新版", "Update Alcove on the computer");
    put("这台电脑不支持远程桌面", "This computer does not support remote desktop");
    put("远程桌面需要 macOS 13 或更新版本的 Mac。", "Remote desktop needs a Mac with macOS 13 or later.");
    put("电脑不允许这部手机操作", "The computer does not let this phone take control");
    put(
        "可以在电脑上 Alcove 的「设置 › 设备」里修改。",
        "Change it on the computer in Alcove, under Settings › Devices.");
    put("手机解不开这路画面", "This phone cannot decode the picture");
    put("画面对这部手机来说可能太大了。", "It may be too large for this phone.");
    put("把画质换成「省流量」再试", "Switch the quality to Data saver and try again");
    put("无法建立远程桌面连接", "Cannot start remote desktop");
    put("电脑上的屏幕共享没有启动起来。", "Screen sharing did not start on the computer.");
    put("点重试", "Tap Retry");
    put("还是不行，就在电脑上重新打开 Alcove", "If that does not help, reopen Alcove on the computer");
    put("正常", "OK");
    put("有问题", "Problem");
  }
}
