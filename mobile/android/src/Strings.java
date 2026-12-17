package cloud.precinct.alcovego;

import java.util.*;

// Pure-Java localization helper supporting Simplified Chinese (default) and English.
final class Strings {
  static final String LANG_SYSTEM = "system";
  static final String LANG_ZH = "zh";
  static final String LANG_EN = "en";

  private static final Map<String, String> EN = new HashMap<>();

  static {
    // Navigation & core labels
    EN.put("消息", "Messages");
    EN.put("项目", "Projects");
    EN.put("待办", "Inbox");
    EN.put("我", "Me");
    EN.put("设置", "Settings");
    EN.put("返回", "Back");
    EN.put("完成", "Done");
    EN.put("取消", "Cancel");
    EN.put("确认", "Confirm");
    EN.put("确定", "OK");
    EN.put("发送", "Send");
    EN.put("停止", "Stop");
    EN.put("停止本轮", "Stop turn");
    EN.put("保存", "Save");
    EN.put("刷新", "Refresh");
    EN.put("关闭", "Close");
    EN.put("复制", "Copy");
    EN.put("已复制", "Copied");
    EN.put("编辑", "Edit");
    EN.put("删除", "Delete");
    EN.put("添加", "Add");
    EN.put("粘贴", "Paste");
    EN.put("重试", "Retry");
    EN.put("搜索", "Search");
    EN.put("全部", "All");
    EN.put("错误", "Errors");
    EN.put("刚刚", "Just now");

    // Welcome & pairing
    EN.put("连接你的电脑", "Connect your computer");
    EN.put("正在建立加密连接…", "Establishing encrypted connection…");
    EN.put("已配对的电脑", "Paired computer");
    EN.put("取消连接", "Cancel connection");
    EN.put("重新连接", "Reconnect");
    EN.put("忘记这台电脑", "Forget this computer");
    EN.put("忘记这台电脑？", "Forget this computer?");
    EN.put("忘记", "Forget");
    EN.put("1 · 在电脑上打开 Alcove", "1 · Open Alcove on your computer");
    EN.put("设置 › 设备 › 生成配对码", "Settings › Devices › Generate pairing code");
    EN.put("2 · 用手机扫描二维码", "2 · Scan the QR code");
    EN.put("改用配对码", "Enter code");
    EN.put("扫描二维码", "Scan QR code");
    EN.put("没有可用的相机", "No camera available");
    EN.put("或者粘贴配对码", "Or paste pairing code");
    EN.put("剪贴板中没有配对码", "No pairing code in clipboard");
    EN.put("手机名字", "Phone name");
    EN.put("我的手机", "My phone");
    EN.put("本机演示 · 不连接电脑", "Local demo · No computer needed");
    EN.put("使用配对码连接", "Connect with pairing code");
    EN.put("正在连接", "Connecting");
    EN.put("正在核验电脑身份…", "Verifying computer identity…");
    EN.put("核对安全码", "Verify safety code");
    EN.put("一致，开始使用", "Matches, continue");
    EN.put("不一致，取消配对", "Doesn't match, cancel");
    EN.put("正在同步", "Syncing");
    EN.put("正在获取项目和会话…", "Loading projects and sessions…");
    EN.put("演示模式 · 本机模拟，没有连接真实电脑", "Demo mode · Local simulation, not connected to a real computer");

    // Tabs & lists
    EN.put("按助手", "By agent");
    EN.put("最近会话", "Recent");
    EN.put("新会话", "New chat");
    EN.put("新建会话", "New chat");
    EN.put("新建项目", "New project");
    EN.put("搜索会话", "Search chats");
    EN.put("搜索项目", "Search projects");
    EN.put("搜索会话、项目或助手", "Search chats, projects, or agents");
    EN.put("开始新会话", "Start a new chat");
    EN.put("全部会话", "All sessions");
    EN.put("未命名会话", "Untitled session");
    EN.put("默认文件夹", "Default folder");
    EN.put("当前连接只有查看权限", "This connection is read-only");
    EN.put("去待办", "View inbox");
    EN.put("待处理", "Pending");
    EN.put("进行中", "Running");
    EN.put("已结束", "Done");
    EN.put("未运行", "Idle");
    EN.put("通知", "Alerts");
    EN.put("暂无通知", "No alerts");
    EN.put("没有等你的事", "Nothing waiting for you");
    EN.put("审批、Index 交来的问题和等你按键的终端会出现在这里。", "Approvals, questions from Index, and terminals waiting for input appear here.");
    EN.put("查看更多", "Load more");
    EN.put("加载更多", "Load more");
    EN.put("加载更早的消息", "Load earlier messages");
    EN.put("今天", "Today");
    EN.put("昨天", "Yesterday");
    EN.put("近 7 天", "Last 7 days");
    EN.put("更早", "Earlier");
    EN.put("项目概览", "Project overview");
    EN.put("项目操作", "Project actions");
    EN.put("在这里新会话", "New chat here");
    EN.put("改名", "Rename");
    EN.put("移除项目", "Remove project");
    EN.put("还没有项目", "No projects yet");
    EN.put("没有匹配的项目", "No matching projects");
    EN.put("终端", "Terminal");
    EN.put("正在执行…", "Running…");
    EN.put("等你处理", "Needs attention");
    EN.put("等你回答", "Waiting for answer");
    EN.put("待回答", "Question");
    EN.put("待确认", "Approval");
    EN.put("拒绝", "Reject");
    EN.put("允许一次", "Allow once");
    EN.put("其他回答…", "Other answer…");
    EN.put("回答问题", "Answer question");
    EN.put("填写回答", "Type your answer");
    EN.put("提交", "Submit");
    EN.put("查看改动", "View changes");
    EN.put("查看改动并评论", "Review changes & comment");
    EN.put("改动与评论", "Changes & comments");
    EN.put("没有文件改动", "No file changes");
    EN.put("选择改动行添加评论", "Select changed lines to comment");
    EN.put("发送待提交评论", "Send pending comments");
    EN.put("评论已发送", "Comments sent");
    EN.put("已发送", "Sent");
    EN.put("已停止", "Stopped");
    EN.put("已提交", "Submitted");
    EN.put("已提交回答", "Answer submitted");
    EN.put("已提交审批结果", "Approval submitted");
    EN.put("已同步到电脑", "Synced to computer");
    EN.put("已切换模型", "Model switched");
    EN.put("已更新上下文", "Context updated");
    EN.put("已切换权限", "Permission updated");
    EN.put("项目已创建", "Project created");
    EN.put("已改名", "Renamed");

    // Chat & composer
    EN.put("继续说…", "Message…");
    EN.put("给 Index 发消息…", "Message Index…");
    EN.put("正在读取会话…", "Loading conversation…");
    EN.put("回到最新", "Jump to latest");
    EN.put("当前会话仅供查看", "This session is read-only");
    EN.put("这次怎么做", "Session options");
    EN.put("会话信息", "Session info");
    EN.put("运行方式", "Run settings");
    EN.put("怎么做", "Options");
    EN.put("这个会话", "This session");
    EN.put("切换执行者", "Switch agent");
    EN.put("选择执行者", "Select agent");
    EN.put("选择项目", "Select project");
    EN.put("权限", "Permission");
    EN.put("选择权限", "Select permission");
    EN.put("确认每一步", "Ask every step");
    EN.put("自动接受编辑", "Accept edits");
    EN.put("计划模式", "Plan mode");
    EN.put("工作区内放行", "Allow in workspace");
    EN.put("完全放行", "Full access");
    EN.put("只读", "Read-only");
    EN.put("可视化回复", "Visual reply");
    EN.put("打开项目", "Open project");
    EN.put("重新读取", "Reload");
    EN.put("复制回复", "Copy reply");
    EN.put("排版阅读", "Formatted view");
    EN.put("复制代码", "Copy code");
    EN.put("复制源码", "Copy source");
    EN.put("查看源码", "View source");
    EN.put("查看图形", "View graphic");
    EN.put("全屏查看", "Full screen");
    EN.put("追问", "Follow up");
    EN.put("代码", "Code");
    EN.put("参数", "Arguments");
    EN.put("结果", "Result");
    EN.put("图表", "Chart");
    EN.put("流程图", "Diagram");
    EN.put("交互界面", "Interactive UI");
    EN.put("执行步骤", "Execution steps");
    EN.put("成功", "Success");
    EN.put("出错", "Error");
    EN.put("完成", "Done");
    EN.put("未完成", "Pending");
    EN.put("停止当前任务？", "Stop current task?");
    EN.put("请输入消息", "Enter a message");

    // Me & Settings
    EN.put("电脑", "Computers");
    EN.put("正在使用", "Active");
    EN.put("添加电脑", "Add computer");
    EN.put("在电脑的设置 › 设备里生成配对码", "Generate a pairing code in desktop Settings › Devices");
    EN.put("正在运行", "Running");
    EN.put("运行时", "Runtimes");
    EN.put("更多", "More");
    EN.put("模型、自动压缩、项目、手机名字和加密", "Models, compaction, projects, device & language");
    EN.put("退出演示", "Exit demo");
    EN.put("远程桌面", "Remote desktop");
    EN.put("断开连接", "Disconnect");
    EN.put("安全码", "Safety code");
    EN.put("直连", "Direct");
    EN.put("跨网直连", "P2P Direct");
    EN.put("中继", "Relay");
    EN.put("后台提醒", "Background alerts");
    EN.put("电脑上的设置", "Desktop settings");
    EN.put("改动同步到电脑，对后续任务生效。", "Changes sync to your computer for future tasks.");
    EN.put("模型", "Model");
    EN.put("自动", "Auto");
    EN.put("思考强度", "Reasoning effort");
    EN.put("默认", "Default");
    EN.put("不可调", "Unavailable");
    EN.put("上下文", "Context window");
    EN.put("上下文大小", "Context size");
    EN.put("自动压缩", "Auto compaction");
    EN.put("压缩时机", "Compaction threshold");
    EN.put("上下文使用比例", "Context usage threshold");
    EN.put("新会话由谁来做", "Default agent");
    EN.put("设备与账号", "Device & account");
    EN.put("移除本机账号", "Remove local account");
    EN.put("从电脑接收账号", "Receive account from computer");
    EN.put("查找同账号电脑", "Find computers on same account");
    EN.put("同账号电脑", "Same-account computers");
    EN.put("这部手机", "This phone");
    EN.put("手机名称", "Phone name");
    EN.put("下次连接时生效", "Takes effect on next connection");
    EN.put("暂无可用选项", "No options available");
    EN.put("终端画面", "Terminal screen");
    EN.put("继续运行", "Resume");
    EN.put("回车", "Enter");
    EN.put("退格", "Bksp");
    EN.put("输入内容，回车单独发送", "Type input; tap Enter separately");
    EN.put("已请求继续", "Resume requested");
    EN.put("空闲", "Idle");
    EN.put("运行中", "Busy");
    EN.put("运行时已停止", "Runtime stopped");
    EN.put("你", "You");
    EN.put("助手", "Bot");
    EN.put("发送消息", "Send message");
    EN.put("请等待操作完成", "Please wait for the current operation");
    EN.put("将当前文件夹添加为项目", "Add this folder as project");
    EN.put("在此新建文件夹和项目", "Create new folder & project here");
    EN.put("↑ 上一级", "↑ Parent folder");
    EN.put("项目名称", "Project name");
    EN.put("输入名称", "Enter name");
    EN.put("新建文件夹", "New folder");
    EN.put("输入文件夹名称", "Enter folder name");
    EN.put("项目改名", "Rename project");
  }

  static String normalizePreference(String pref) {
    if (LANG_EN.equals(pref) || LANG_ZH.equals(pref)) return pref;
    return LANG_SYSTEM;
  }

  static boolean isEnglish(String pref, Locale locale) {
    String norm = normalizePreference(pref);
    if (LANG_EN.equals(norm)) return true;
    if (LANG_ZH.equals(norm)) return false;
    Locale effective = locale != null ? locale : Locale.getDefault();
    if (effective == null) return false;
    String lang = effective.getLanguage();
    return lang != null && !lang.isEmpty() && !lang.toLowerCase(Locale.ROOT).startsWith("zh");
  }

  static String tr(boolean en, String zh) {
    if (!en || zh == null) return zh == null ? "" : zh;
    String mapped = EN.get(zh);
    return mapped != null ? mapped : zh;
  }

  static String tr(boolean en, String zh, String enText) {
    return en ? enText : zh;
  }

  static String languageLabel(boolean en, String pref) {
    String norm = normalizePreference(pref);
    if (LANG_ZH.equals(norm)) return "简体中文";
    if (LANG_EN.equals(norm)) return "English";
    return en ? "Follow system" : "跟随系统";
  }

  static String relativeTime(boolean en, long minutes) {
    long min = Math.max(0, minutes);
    if (min == 0) return en ? "Just now" : "刚刚";
    if (min < 60) return en ? min + "m ago" : min + "分钟前";
    if (min < 1440) return en ? (min / 60) + "h ago" : (min / 60) + "小时前";
    return en ? (min / 1440) + "d ago" : (min / 1440) + "天前";
  }
}
