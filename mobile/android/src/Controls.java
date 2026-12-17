package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.app.*;
import android.content.*;
import android.os.Build;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

final class Controls {
  final MainActivity a;
  final Set<Dialog> dialogs = new HashSet<>();

  Controls(MainActivity a) {
    this.a = a;
  }

  void close() {
    for (Dialog d : new ArrayList<>(dialogs)) d.dismiss();
    dialogs.clear();
  }

  AlertDialog show(AlertDialog.Builder b) {
    AlertDialog d = b.show();
    dialogs.add(d);
    d.setOnDismissListener(v -> dialogs.remove(d));
    return d;
  }

  Dialog sheet(String title, LinearLayout v) {
    Dialog d = new Dialog(a);
    d.requestWindowFeature(Window.FEATURE_NO_TITLE);
    boolean isMe = title.equals("我") || title.equals("Me");
    boolean isSettings = title.equals("设置") || title.equals("Settings");
    boolean isSessionInfo = title.equals("会话信息") || title.equals("Session info");
    boolean full = isMe || isSettings;
    LinearLayout root = a.column();
    root.setBackground(a.shape(isSettings ? a.BG : a.WHITE, 30));
    root.setPadding(0, a.dp(7), 0, a.dp(15));
    root.setGravity(Gravity.CENTER_HORIZONTAL);
    if (!full) {
      View handle = new View(a);
      handle.setBackground(a.shape(a.subtle, 4));
      root.addView(handle, a.dp(38), a.dp(4));
    }
    LinearLayout bar = a.row();
    a.pad(bar, 15, 7);
    View start = isSettings ? a.pc.circle(R.drawable.ic_back, a.tr("返回"), d::dismiss) : new Space(a);
    bar.addView(start, a.dp(isSettings ? 44 : 64), a.dp(44));
    a.grow(bar, a.pc.center(title, 17, a.INK, true));
    if (isSettings) bar.addView(new Space(a), a.dp(44), 1);
    else {
      TextView done = a.button(a.tr("完成"), a.WHITE, a.BLUE, d::dismiss);
      a.pc.pill(done, d::dismiss);
      bar.addView(done, a.dp(64), a.dp(44));
    }
    a.fill(root, bar);
    ScrollView sc = new ScrollView(a);
    a.pad(v, 18, 8);
    sc.addView(v, -1, -2);
    root.addView(sc, new LinearLayout.LayoutParams(-1, full ? 0 : -2, 1));
    d.setContentView(root);
    d.setCanceledOnTouchOutside(true);
    Window window = d.getWindow();
    window.setBackgroundDrawable(
        new android.graphics.drawable.ColorDrawable(android.graphics.Color.TRANSPARENT));
    window.setGravity(Gravity.BOTTOM);
    window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
    int height = a.getResources().getDisplayMetrics().heightPixels;
    int max = height * (full ? 91 : isSessionInfo ? 64 : 84) / 100;
    int width = Math.min(a.dp(700), a.getResources().getDisplayMetrics().widthPixels);
    if (!full) {
      root.measure(
          View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
          View.MeasureSpec.makeMeasureSpec(max, View.MeasureSpec.AT_MOST));
      max = Math.min(max, root.getMeasuredHeight() + a.dp(12));
    }
    window.setLayout(width, max);
    dialogs.add(d);
    d.setOnDismissListener(x -> dialogs.remove(d));
    d.show();
    return d;
  }

  void select(String title, List<String> options, Consumer<Integer> action) {
    if (options.isEmpty()) {
      a.toast(a.tr("暂无可用选项"));
      return;
    }
    show(
        new AlertDialog.Builder(a)
            .setTitle(title)
            .setItems(options.toArray(new String[0]), (d, i) -> action.accept(i))
            .setNegativeButton(a.tr("取消"), null));
  }

  void ask(String title, String hint, String prefill, Consumer<String> save) {
    EditText value = a.editor(hint);
    value.setText(prefill);
    value.setSelection(prefill.length());
    AlertDialog d =
        show(
            new AlertDialog.Builder(a)
                .setTitle(title)
                .setView(value)
                .setNegativeButton(a.tr("取消"), null)
                .setPositiveButton(a.tr("确定"), null));
    d.getButton(-1)
        .setOnClickListener(
            v -> {
              String text = value.getText().toString().trim();
              if (text.isEmpty()) {
                value.setError(hint);
                return;
              }
              d.dismiss();
              save.accept(text);
            });
  }

  void confirm(String title, String detail, Runnable act) {
    show(
        new AlertDialog.Builder(a)
            .setTitle(title)
            .setMessage(detail)
            .setNegativeButton(a.tr("取消"), null)
            .setPositiveButton(a.tr("确认"), (d, w) -> act.run()));
  }

  void option(LinearLayout box, String label, Runnable action) {
    int split = label.indexOf(" · ");
    String title = split < 0 ? label : label.substring(0, split);
    String value = split < 0 ? "" : label.substring(split + 3);
    row(box, title, "", value, action);
  }

  void row(LinearLayout box, String title, String detail, String value, Runnable action) {
    boolean destructive =
        title.startsWith("移除") || title.startsWith("忘记") || title.startsWith("停止");
    LinearLayout r = a.row(), text = a.column();
    r.setMinimumHeight(a.dp(detail.isEmpty() ? 53 : 64));
    a.pad(r, 6, 7);
    int icon = 0;
    switch (title) {
      case "模型":
      case "运行方式":
        icon = R.drawable.ic_mode;
        break;
      case "上下文":
      case "查看改动并评论":
        icon = R.drawable.ic_file;
        break;
      case "新会话由谁来做":
        icon = R.drawable.ic_person;
        break;
      case "思考强度":
      case "压缩时机":
        icon = R.drawable.ic_options;
        break;
      case "终端画面":
        icon = R.drawable.ic_terminal;
        break;
      case "打开项目":
        icon = R.drawable.ic_folder;
        break;
      case "新建项目":
        icon = R.drawable.ic_plus;
        break;
      default:
        if (title.endsWith("的其他会话")) icon = R.drawable.ic_clock;
    }
    if (icon != 0) {
      ImageView mark = a.pc.icon(icon, 26, a.MUTED);
      a.pad(mark, 4, 4);
      mark.setBackground(a.shape(a.well, 7));
      r.addView(mark);
      a.pc.gap(r, 9);
    }
    a.fill(text, a.pc.line(title, 16, destructive ? a.RED : a.INK, true));
    if (!detail.isEmpty()) {
      a.gap(text, 2);
      a.fill(text, a.pc.line(detail, 13, a.subtle, false));
    }
    a.grow(r, text);
    if (!value.isEmpty()) {
      TextView val = a.pc.line(value, 14, a.MUTED, false);
      if (title.equals("权限")) {
        val.setBackground(a.shape(a.well, 18));
        a.pad(val, 9, 6);
      }
      val.setMaxWidth(a.dp(132));
      r.addView(val);
      a.pc.gap(r, 6);
    }
    r.addView(a.pc.icon(R.drawable.ic_chevron, 15, a.subtle));
    a.action(r, android.graphics.Color.TRANSPARENT, action);
    a.fill(box, r);
    a.pc.rule(box, 6);
  }

  String transport() {
    switch (a.remote.transport) {
      case "direct":
        return a.tr("直连");
      case "punched":
        return a.tr("跨网直连");
      default:
        return a.tr("中继");
    }
  }

  void computers(LinearLayout v) {
    for (Iterator<String> it = a.computers.keys(); it.hasNext(); ) {
      JSONObject desk = a.computers.optJSONObject(it.next());
      if (desk == null
          || (a.desktop != null && desk.optString("id").equals(a.desktop.optString("id"))))
        continue;
      option(v, "连接 " + desk.optString("name"), () -> a.selectComputer(desk));
    }
    if (a.account != null) option(v, "查找同账号电脑", this::group);
  }

  void updateSignal() {
    if (a.demo()) return;
    JSONObject settings = a.state.optJSONObject("settings");
    JSONObject net = settings == null ? null : settings.optJSONObject("remote");
    if (net == null || !net.has("punch")) return;
    String signal = net.optString("signalUrl");
    if (signal.isEmpty()) signal = "wss://signal.precinct.cloud";
    if (!net.optBoolean("punch")) signal = "";
    if (!signal.equals(a.desktop.optString("sig"))) {
      try {
        a.desktop.put("sig", signal);
        a.saveDevice(a.phone, a.desktop, a.computers, a.account);
      } catch (Exception e) {
        a.toast(a.error(e));
      }
    }
  }

  Switch notification;

  void updateNotifications() {
    if (notification != null) notification.setChecked(LinkService.enabled(a));
  }

  void toggleAlerts() {
    if (a.demo()) {
      a.toast("请连接真实电脑后开启提醒");
      return;
    }
    if (LinkService.enabled(a)) {
      a.notifications(false);
      return;
    }
    confirm(
        "接收任务提醒",
        "保持与电脑的加密连接，并在后台显示通知。断开连接或强制退出应用后停止提醒。",
        () -> {
          if (Build.VERSION.SDK_INT >= 33)
            a.requestPermissions(new String[] {android.Manifest.permission.POST_NOTIFICATIONS}, 2);
          else a.notifications(true);
        });
  }

  void me() {
    LinearLayout v = a.column();
    Design pc = a.pc;
    LinearLayout hero = a.column();
    hero.setGravity(Gravity.CENTER);
    ImageView phone = pc.icon(R.drawable.ic_phone, 72, a.MUTED);
    a.pad(phone, 20, 20);
    phone.setBackground(a.shape(a.well, 40));
    hero.addView(phone);
    a.gap(hero, 8);
    TextView phoneTitle = pc.center(a.phoneName(), 22, a.INK, true);
    phoneTitle.setAutoSizeTextTypeUniformWithConfiguration(
        14, 22, 1, android.util.TypedValue.COMPLEX_UNIT_SP);
    hero.addView(phoneTitle, -1, a.dp(34));
    a.gap(hero, 6);
    hero.addView(pc.center("●  " + connection(), 14, a.MUTED, false));
    a.fill(v, hero);
    pc.section(v, a.tr("电脑"));
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_desktop, 28, a.MUTED),
        a.desktop.optString("name"),
        a.tr("正在使用"),
        "✓  〉",
        "",
        false,
        () -> {
          if (a.demo()) a.toast(a.tr("演示电脑仅使用本机数据", "Demo computer runs locally"));
          else
            confirm(
                a.tr("安全码"),
                a.remote.safety + "\n" + transport() + " · " + a.tr("端到端加密", "E2EE"),
                () -> {});
        });
    pc.rule(v, 40);
    if (!a.demo()) computers(v);
    if (a.computers.length() > 0) {
      pc.listRow(
          v,
          pc.icon(R.drawable.ic_desktop, 28, a.BLUE),
          a.tr("所有电脑汇总", "All Computers"),
          a.tr("查看所有已配对电脑的在线状态与待办汇总", "Overview & status across paired computers"),
          "〉",
          "",
          false,
          a.diagnostics::openAllComputers);
      pc.rule(v, 40);
    }
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_plus, 28, a.BLUE),
        a.tr("添加电脑"),
        a.tr("在电脑的设置 › 设备里生成配对码"),
        "〉",
        "",
        false,
        () -> {
          close();
          a.addComputer();
        });
    runtimeRows(v, a.tr("正在运行"));
    pc.section(v, a.tr("更多"));
    if (a.capabilities.supports(Capabilities.AUTOMATIONS_LIST)) {
      option(v, a.tr("自动化", "Automations"), a.opsSheet::openAutomations);
    }
    if (a.capabilities.supports(Capabilities.USAGE_GET)) {
      option(v, a.tr("用量", "Usage"), a.opsSheet::openUsage);
    }
    option(v, a.tr("Bot 设置", "Bot Settings"), () -> a.opsSheet.openBotSettings(null));
    if (a.outbox.count(null) > 0) {
      option(
          v,
          a.tr("待发送队列 · " + a.outbox.count(null), "Queued messages · " + a.outbox.count(null)),
          a.diagnostics::openOutboxSheet);
    }
    option(v, a.tr("连接日志", "Connection Logs"), a.diagnostics::openConnectionLogs);
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_options, 28, a.MUTED),
        a.tr("设置"),
        a.tr("模型、自动压缩、项目、手机名字和加密"),
        "〉",
        "",
        false,
        () -> settings(true));
    if (a.demo()) option(v, a.tr("退出演示"), () -> a.disconnect(""));
    else {
      option(
          v,
          a.tr("远程桌面"),
          () -> {
            close();
            a.mirror.screen();
          });
      option(v, a.tr("断开连接"), () -> a.disconnect(""));
      option(v, a.tr("忘记这台电脑"), a::forget);
    }
    sheet(a.tr("我"), v);
  }

  String connection() {
    return a.desktop.optString("name")
        + " · "
        + (a.demo()
            ? a.tr("演示模式（本机模拟，没有连接真实电脑）", "Demo mode (local simulation)")
            : transport() + " · " + a.tr("端到端加密", "E2EE"));
  }

  void device(LinearLayout v) {
    if (a.account != null)
      option(
          v,
          "移除本机账号",
          () ->
              confirm(
                  "移除账号？",
                  "已配对的电脑仍然保留。",
                  () -> {
                    if (a.saveDevice(a.phone, a.desktop, a.computers, null)) a.home(false);
                  }));
    option(
        v,
        "从电脑接收账号",
        () ->
            a.query(
                "mesh.accountGrant",
                obj(),
                grant -> {
                  try {
                    if (!Remote.grantValid(grant, a.phone, a.desktop)) {
                      a.toast(grant.optString("reason", "请先在电脑设备列表将账号交给本机"));
                      return;
                    }
                    grant.put("by", a.desktop.getString("id"));
                    grant.put("signal", a.desktop.optString("sig"));
                    confirm(
                        "接收账号",
                        grant.optString("display", grant.optString("subject")),
                        () -> {
                          if (a.saveDevice(a.phone, a.desktop, a.computers, grant)) a.home(false);
                        });
                  } catch (Exception e) {
                    a.toast("电脑授权信息无效");
                  }
                }));
    a.label(v, "这部手机");
    option(
        v,
        a.phoneName() + " · 改名",
        () ->
            ask(
                "手机名称",
                "手机名称",
                a.phoneName(),
                s -> {
                  a.getSharedPreferences("options", 0).edit().putString("name", s).apply();
                  close();
                  a.home(false);
                  a.toast("下次连接时生效");
                }));
    try {
      a.label(
          v,
          "指纹 "
              + Remote.fingerprint(a.phone)
              + "\nAlcoveGO "
              + a.getPackageManager().getPackageInfo(a.getPackageName(), 0).versionName
              + " · alcove-e2ee/1");
    } catch (Exception ignored) {
    }
  }

  void group() {
    int gen = a.generation;
    JSONObject g = a.account, identity = a.phone;
    a.toast("正在查找在线电脑");
    a.io.execute(
        () -> {
          try {
            JSONArray secrets = g.optJSONArray("groupSecrets");
            if (secrets == null || secrets.length() == 0)
              secrets = new JSONArray().put(g.getString("secret"));
            String signal = g.optString("signal");
            final String url = signal.isEmpty() ? "wss://signal.precinct.cloud" : signal;
            JSONObject devices =
                Mesh.call(
                        obj(
                            "id",
                            identity.getString("id"),
                            "signal",
                            url,
                            "seed",
                            identity.getString("seed"),
                            "secrets",
                            secrets))
                    .getJSONObject("devices");
            a.ui.post(
                () -> {
                  if (gen != a.generation || g != a.account) return;
                  List<String> labels = new ArrayList<>();
                  List<JSONObject> targets = new ArrayList<>();
                  for (Iterator<String> it = devices.keys(); it.hasNext(); ) {
                    String id = it.next();
                    JSONObject d = devices.optJSONObject(id);
                    if (d == null) continue;
                    JSONObject known = a.computers.optJSONObject(id);
                    if (known != null && !known.optString("pub").equals(d.optString("PublicKey")))
                      continue;
                    labels.add(d.optString("Name", id));
                    targets.add(
                        known != null
                            ? known
                            : obj(
                                "id",
                                id,
                                "name",
                                d.optString("Name"),
                                "pub",
                                d.optString("PublicKey"),
                                "sig",
                                url,
                                "grant",
                                g));
                  }
                  select("同账号电脑", labels, i -> a.selectComputer(targets.get(i)));
                });
          } catch (Exception e) {
            a.ui.post(
                () -> {
                  if (gen == a.generation) a.toast(a.error(e));
                });
          }
        });
  }

  void dirs(String path) {
    if (!a.full()) return;
    a.query(
        "fs.dirs",
        obj("path", path),
        r -> {
          String here = r.optString("path");
          List<String> labels = new ArrayList<>();
          List<Runnable> acts = new ArrayList<>();
          labels.add("将当前文件夹添加为项目");
          acts.add(() -> ask("项目名称", "输入名称", "", s -> create(s, here, null)));
          labels.add("在此新建文件夹和项目");
          acts.add(() -> ask("新建文件夹", "输入文件夹名称", "", s -> create(s, here, s)));
          if (!r.optString("parent").isEmpty()) {
            labels.add("↑ 上一级");
            acts.add(() -> dirs(r.optString("parent")));
          }
          for (String field : new String[] {"places", "dirs"})
            for (JSONObject item : rows(r, field)) {
              String used = item.optString("workspace");
              labels.add(
                  (field.equals("places") ? "常用 · " : "")
                      + item.optString("name")
                      + (used.isEmpty() ? "" : " · " + used));
              acts.add(() -> dirs(item.optString("path")));
            }
          select(here, labels, i -> acts.get(i).run());
        });
  }

  void create(String name, String dir, String folder) {
    a.write(
        "workspace.create",
        obj("name", name, "dir", dir, "newFolder", folder),
        res -> {
          a.switchTab(1);
          a.toast("项目已创建");
        });
  }

  void projectMenu(String wid) {
    List<String> opts = new ArrayList<>();
    List<Runnable> acts = new ArrayList<>();
    opts.add(a.tr("项目概览"));
    acts.add(() -> a.workspace.overview(wid));
    if (a.full()) {
      opts.add(a.tr("在这里新会话"));
      acts.add(
          () -> {
            a.workspace.runtime = a.workspace.permission = null;
            a.chat(wid, "", a.tr("新建会话"));
          });
    }
    if (a.capabilities.supports(Capabilities.FILES_LIST)) {
      opts.add(a.tr("浏览文件", "Browse files"));
      acts.add(() -> a.filesSheet.open(wid, ""));
    }
    if (a.capabilities.supports(Capabilities.GIT_STATUS)) {
      opts.add(a.tr("Git 提交与推送", "Git Source Control"));
      acts.add(() -> a.gitSheet.openGit(wid));
    }
    if (a.capabilities.supports(Capabilities.PR_GET)) {
      opts.add(a.tr("查看 PR", "Pull Request"));
      acts.add(() -> a.gitSheet.openPr(wid));
    }
    if (a.full() && a.capabilities.supports(Capabilities.TERMINAL_OPEN)) {
      opts.add(a.tr("新开终端", "New Terminal"));
      acts.add(() -> a.mirror.openNewTerminal(wid));
    }
    if (a.full() && !wid.equals(a.state.optString("scratchId"))) {
      opts.add(a.tr("改名"));
      acts.add(
          () ->
              ask(
                  a.tr("项目改名"),
                  a.tr("输入名称"),
                  a.name(wid),
                  s ->
                      a.write(
                          "workspace.rename", obj("id", wid, "name", s), r -> a.toast(a.tr("已改名")))));
      opts.add(a.tr("移除项目"));
      acts.add(
          () ->
              confirm(
                  a.tr("移除「" + a.name(wid) + "」？", "Remove " + a.name(wid) + "?"),
                  a.tr("将停止相关运行时并删除项目的会话记录。文件夹和文件保留。",
                      "Stops active runtimes and removes session history. Files remain on disk."),
                  () -> a.write("workspace.remove", obj("id", wid), r -> a.switchTab(1))));
    }
    select(a.name(wid), opts, i -> acts.get(i).run());
  }

  // The desktop sends the working directory as part of the runtime key.
  String runtimeProject(JSONObject runtime) {
    String cwd = runtime.optString("Cwd");
    String best = "";
    String label = cwd;
    for (JSONObject w : rows(a.state, "workspaces")) {
      String dir = w.optString("dir");
      if (!dir.isEmpty()
          && (cwd.equals(dir) || cwd.startsWith(dir + "/"))
          && dir.length() > best.length()) {
        best = dir;
        label = a.name(w.optString("id"));
      }
    }
    return label;
  }

  void runtimeRows(LinearLayout box, String title) {
    List<JSONObject> running = rows(a.state, "runningRuntimes");
    if (running.isEmpty()) return;
    Design pc = a.pc;
    pc.section(box, title + "  " + running.size());
    for (JSONObject r : running) {
      String kind = r.optString("Kind");
      if (kind.isEmpty()) kind = "index";
      String agent = pc.agentName(kind), project = runtimeProject(r);
      LinearLayout row = a.row(), info = a.column();
      a.pad(row, 0, 8);
      row.addView(pc.avatar(kind, 36));
      pc.gap(row, 12);
      info.addView(pc.line(agent, 17, a.INK, true));
      a.gap(info, 3);
      info.addView(
          pc.line(project + " · " + (r.optBoolean("Busy") ? "运行中" : "空闲"), 14, a.subtle, false));
      a.grow(row, info);
      if (r.optBoolean("Busy")) {
        ProgressBar busy = new ProgressBar(a, null, android.R.attr.progressBarStyleSmall);
        busy.setIndeterminateTintList(android.content.res.ColorStateList.valueOf(a.BLUE));
        row.addView(busy, a.dp(15), a.dp(15));
      }
      if (a.full()) {
        TextView stop =
            a.button(
                "停止",
                android.graphics.Color.TRANSPARENT,
                a.RED,
                () ->
                    confirm(
                        "停止 " + agent + "？",
                        project + " · 该运行时上的所有进行中任务将停止。",
                        () ->
                            a.write(
                                "runtime.stop",
                                obj("key", r),
                                x -> {
                                  close();
                                  a.toast("运行时已停止");
                                })));
        stop.setContentDescription("停止 " + project + " 的 " + agent);
        row.addView(stop);
      }
      a.fill(box, row);
    }
  }

  void patch(String k, Object val) {
    a.write(
        "settings.save",
        obj("key", k, "value", val),
        r -> {
          close();
          a.toast("已同步到电脑");
        });
  }

  void settings() {
    settings(false);
  }

  void settings(boolean phoneSettings) {
    LinearLayout v = a.column();
    JSONObject s = a.state.optJSONObject("settings");
    if (s == null) s = obj();
    LinearLayout page = v;
    if (phoneSettings) {
      LinearLayout hero = a.card(page);
      hero.setGravity(Gravity.CENTER);
      hero.addView(a.pc.avatar("index", 64));
      a.gap(hero, 9);
      hero.addView(a.pc.center("Index", 24, a.INK, true));
      a.gap(hero, 6);
      hero.addView(a.pc.center("●  已连接 " + connection(), 13, a.MUTED, false));
      if (!rows(a.state, "runningRuntimes").isEmpty()) {
        a.gap(hero, 7);
        TextView count =
            a.pc.center(rows(a.state, "runningRuntimes").size() + " 个在运行", 12, a.MUTED, true);
        count.setBackground(a.shape(a.well, 15));
        a.pad(count, 8, 4);
        hero.addView(count, -2, -2);
      }
      a.pc.section(page, "通知");
      LinearLayout box = a.card(page), line = a.row();
      a.grow(line, a.pc.line("后台提醒", 16, a.INK, true));
      notification = new Switch(a);
      notification.setContentDescription("后台提醒");
      updateNotifications();
      notification.setOnClickListener(
          view -> {
            updateNotifications();
            toggleAlerts();
          });
      line.addView(notification);
      a.fill(box, line);
      a.label(page, "保持与电脑的连接以接收提醒。断开连接或结束应用进程后停止提醒。");
      a.pc.section(page, "电脑上的设置");
      v = a.card(page);
    } else a.label(v, "改动同步到电脑，对后续任务生效。");
    List<JSONObject> models = rows(a.state, "models");
    JSONObject current = null;
    for (JSONObject m : models)
      if (m.optBoolean("current")
          && (s.optString("defaultCredential").isEmpty()
              || s.optString("defaultCredential").equals(m.optString("credential")))) {
        current = m;
        break;
      }
    String currentName = current == null ? "自动" : current.optString("model", "自动");
    if (phoneSettings) {
      if (a.full()) row(v, "模型", "", currentName, () -> modelPicker(models));
      else a.label(v, "模型 · " + currentName);
    } else modelRows(v, models);
    if (current != null) {
      JSONObject selected = current;
      List<String> efforts = new ArrayList<>();
      JSONArray e = selected.optJSONArray("efforts");
      if (e != null) for (int j = 0; j < e.length(); j++) efforts.add(e.optString(j));
      if (a.full() && !efforts.isEmpty()) {
        if (phoneSettings)
          row(
              v,
              "思考强度",
              "",
              s.optString("reasoningEffort", "默认"),
              () -> select("思考强度", efforts, j -> patch("reasoningEffort", efforts.get(j))));
        else {
          a.pc.section(v, "思考强度");
          a.pc.segment(
              v,
              efforts.toArray(new String[0]),
              efforts.indexOf(s.optString("reasoningEffort")),
              j -> patch("reasoningEffort", efforts.get(j)));
          a.gap(v, 10);
        }
      } else a.label(v, "思考强度 · " + s.optString("reasoningEffort", "不可调"));
      if (a.full()) row(v, "上下文", "", window(selected), () -> context(selected));
    }
    if (phoneSettings && a.full()) {
      option(
          v,
          "新会话由谁来做 · " + a.pc.agentName(s.optString("defaultRuntime", "index")),
          () -> agents(k -> patch("defaultRuntime", k)));
      JSONObject comp = s.optJSONObject("compaction");
      boolean off = comp != null && comp.optBoolean("off");
      LinearLayout toggle = a.row();
      toggle.setMinimumHeight(a.dp(53));
      a.pad(toggle, 6, 7);
      a.grow(toggle, a.pc.line("自动压缩", 16, a.INK, true));
      Switch compaction = new Switch(a);
      compaction.setContentDescription("自动压缩");
      compaction.setChecked(!off);
      compaction.setOnClickListener(
          x -> {
            compaction.setChecked(!off);
            patch("compaction.off", !off);
          });
      toggle.addView(compaction);
      a.fill(v, toggle);
      a.pc.rule(v, 6);
      option(
          v,
          "压缩时机 · " + (comp == null ? 80 : comp.optInt("threshold", 80)) + "%",
          () ->
              select(
                  "上下文使用比例",
                  Arrays.asList("50%", "60%", "70%", "80%", "90%"),
                  i -> patch("compaction.threshold", 50 + i * 10)));
    }
    if (phoneSettings) {
      a.pc.section(page, a.tr("应用偏好", "App Preferences"));
      LinearLayout appPrefs = a.card(page);
      row(
          appPrefs,
          a.tr("界面语言", "Language"),
          "",
          Strings.languageLabel(a.en, a.languagePref()),
          () ->
              select(
                  a.tr("界面语言", "Language"),
                  Arrays.asList(a.tr("跟随系统", "Follow system"), "简体中文", "English"),
                  idx ->
                      a.setLanguagePref(
                          idx == 1 ? Strings.LANG_ZH : idx == 2 ? Strings.LANG_EN : Strings.LANG_SYSTEM)));
      row(
          appPrefs,
          a.tr("终端设置", "Terminal Settings"),
          a.tr("字号与自定义按键", "Font size & custom keys"),
          a.diagnostics.terminalFontPx() + " pt",
          () -> a.diagnostics.openTerminalPrefs(null));
      option(appPrefs, a.tr("Bot 设置", "Bot Settings"), () -> a.opsSheet.openBotSettings(null));
      if (a.capabilities.supports(Capabilities.USAGE_GET)) {
        option(appPrefs, a.tr("用量", "Usage"), a.opsSheet::openUsage);
      }
      option(appPrefs, a.tr("连接日志", "Connection Logs"), a.diagnostics::openConnectionLogs);
      row(
          appPrefs,
          a.tr("检查更新", "Check for Updates"),
          "",
          "v" + a.diagnostics.appVersion(),
          () -> a.diagnostics.checkUpdates(true));

      a.pc.section(page, a.tr("项目"));
      LinearLayout projects = a.card(page);
      for (JSONObject ws : rows(a.state, "workspaces")) {
        String id = ws.optString("id");
        option(
            projects,
            a.name(id),
            () -> {
              close();
              a.workspace.openProject(id);
            });
      }
      if (a.full())
        option(
            projects,
            a.tr("新建项目"),
            () -> {
              close();
              dirs(null);
            });
      runtimeRows(page, a.tr("正在运行"));
      if (!a.demo()) {
        a.pc.section(page, a.tr("设备与账号"));
        device(a.card(page));
      }
    }
    sheet(phoneSettings ? a.tr("设置") : a.tr("运行方式"), page);
  }

  void agents(Consumer<String> cb) {
    List<String> labels = new ArrayList<>(), kinds = new ArrayList<>();
    for (JSONObject p : rows(a.state, "availableRuntimes"))
      if (p.optBoolean("ready") && !p.optBoolean("readOnly")) {
        labels.add(p.optString("title", p.optString("kind")));
        kinds.add(p.optString("kind"));
      }
    select("选择执行者", labels, i -> cb.accept(kinds.get(i)));
  }

  void chatOptions() {
    String sid = a.session, wid = a.project;
    JSONObject settings = a.state.optJSONObject("settings");
    String selected = a.workspace.runtime;
    if (selected == null)
      selected = settings == null ? "index" : settings.optString("defaultRuntime", "index");
    String permission = a.workspace.permission;
    if (permission == null)
      permission =
          settings == null ? "workspace" : settings.optString("defaultPermission", "workspace");
    for (JSONObject t : a.tasks(wid))
      if (sid.equals(t.optString("id"))) {
        selected = t.optString("runtime", "dsh");
        permission = t.optString("permission", "workspace");
      }
    final String kind = selected.isEmpty() ? "index" : selected;
    LinearLayout v = a.column();
    Design pc = a.pc;
    LinearLayout heading = a.row(), metadata = a.column();
    heading.addView(pc.project(wid, pc.agent(wid, sid)));
    pc.gap(heading, 11);
    a.grow(heading, metadata);
    a.fill(v, heading);
    a.fill(metadata, pc.line(a.chatTitle, 16, a.INK, true));
    a.fill(
        metadata,
        pc.line(pc.agentName(pc.agent(wid, sid)) + " · " + a.name(wid), 14, a.subtle, false));
    for (JSONObject w : rows(a.state, "workspaces"))
      if (wid.equals(w.optString("id"))) {
        TextView dir = pc.line(w.optString("dir"), 12, a.subtle, false);
        dir.setTypeface(android.graphics.Typeface.MONOSPACE);
        dir.setEllipsize(android.text.TextUtils.TruncateAt.MIDDLE);
        a.fill(metadata, dir);
      }
    pc.section(v, "怎么做");
    if (sid.isEmpty())
      option(
          v,
          "在哪里 · " + a.name(wid),
          () -> {
            List<JSONObject> spaces = rows(a.state, "workspaces");
            List<String> names = new ArrayList<>();
            for (JSONObject w : spaces) names.add(a.name(w.optString("id")));
            select(
                "选择项目",
                names,
                i -> {
                  String draft = a.input.getText().toString();
                  close();
                  a.chat(spaces.get(i).optString("id"), "", "新建会话");
                  a.input.setText(draft);
                });
          });
    if (sid.isEmpty() && a.full())
      option(
          v,
          "切换执行者",
          () ->
              agents(
                  k -> {
                    String draft = a.input.getText().toString();
                    a.workspace.runtime = k;
                    a.workspace.permission = null;
                    close();
                    a.chat(wid, "", "新建会话");
                    a.input.setText(draft);
                    chatOptions();
                  }));
    boolean index = Design.key(kind).equals("index");
    List<String> labels =
        index
            ? Arrays.asList("确认每一步", "自动接受编辑", "计划模式", "工作区内放行", "完全放行")
            : Arrays.asList("只读", "确认每一步", "工作区内放行", "完全放行");
    List<String> modes =
        index
            ? Arrays.asList("ask", "accept-edits", "plan", "workspace", "full")
            : Arrays.asList("read-only", "ask", "workspace", "full");
    if (a.full() && !a.workspace.terminal(sid))
      row(
          v,
          "权限",
          sid.isEmpty() ? "" : index ? "正在跑的这一轮从下一步起生效" : "下一轮生效",
          modes.contains(permission) ? labels.get(modes.indexOf(permission)) : "工作区内放行",
          () ->
              select(
                  "选择权限",
                  labels,
                  i -> {
                    String mode = modes.get(i);
                    Runnable apply =
                        () -> {
                          if (sid.isEmpty()) {
                            a.workspace.permission = mode;
                            close();
                            chatOptions();
                          } else
                            a.write(
                                "task.permission.set",
                                obj("workspaceId", wid, "taskId", sid, "permission", mode),
                                r -> {
                                  close();
                                  a.toast("已切换权限");
                                });
                        };
                    if (mode.equals("full")) confirm("完全放行？", "执行者可以在工作区之外操作，不再逐步确认。", apply);
                    else apply.run();
                  }));
    row(v, "运行方式", "模型、思考强度和上下文", "", this::settings);
    pc.section(v, "这个会话");
    if (!sid.isEmpty()) {
      if (a.workspace.terminal(sid))
        option(
            v,
            "终端画面",
            () -> {
              close();
              a.mirror.terminal();
            });
      option(v, a.tr("查看改动并评论"), () -> diff(obj("workspaceId", wid, "taskId", sid)));
      String key = pc.agent(wid, sid);
      List<JSONObject> chats = a.workspace.list(null);
      chats.removeIf(t -> !key.equals(t.optString("agent")) || sid.equals(t.optString("id")));
      if (!chats.isEmpty())
        option(
            v,
            pc.agentName(key) + a.tr(" 的其他会话", " other chats"),
            () -> a.workspace.choose(a.tr("其他会话", "Other sessions"), chats));
    }
    if (a.capabilities.supports(Capabilities.FILES_LIST)) {
      option(v, a.tr("浏览文件", "Browse files"), () -> a.filesSheet.open(wid, ""));
    }
    if (a.capabilities.supports(Capabilities.GIT_STATUS)) {
      option(v, a.tr("Git 提交与推送", "Git Source Control"), () -> a.gitSheet.openGit(wid));
    }
    if (a.capabilities.supports(Capabilities.PR_GET)) {
      option(v, a.tr("查看 PR", "Pull Request"), () -> a.gitSheet.openPr(wid));
    }
    if (a.full() && a.capabilities.supports(Capabilities.TERMINAL_OPEN)) {
      option(v, a.tr("新开终端", "New Terminal"), () -> a.mirror.openNewTerminal(wid));
    }
    if (a.full() && !a.workspace.terminal(sid))
      option(
          v,
          a.tr("可视化回复"),
          () -> {
            close();
            a.reader.prompt();
          });
    if (a.full() && a.running(sid)) option(v, a.tr("停止本轮"), a::cancelTurn);
    option(
        v,
        a.tr("打开项目"),
        () -> {
          close();
          a.switchTab(1);
          a.project = wid;
          a.home(true);
        });
    option(
        v,
        a.tr("重新读取"),
        () -> {
          close();
          a.refresh(true);
        });
    sheet(sid.isEmpty() ? a.tr("这次怎么做") : a.tr("会话信息"), v);
  }

  void diff(JSONObject target) {
    new Review(a, this, target).load();
  }

  void modelPicker(List<JSONObject> models) {
    LinearLayout box = a.column();
    modelRows(box, models);
    sheet("模型", box);
  }

  void modelRows(LinearLayout box, List<JSONObject> models) {
    if (models.isEmpty()) {
      a.label(box, "电脑尚未提供可选模型");
      return;
    }
    for (JSONObject cr : rows(a.state, "credentials")) {
      String id = cr.optString("id");
      boolean first = true;
      for (JSONObject model : models) {
        if (!id.equals(model.optString("credential"))) continue;
        if (first) {
          a.pc.section(box, cr.optString("label"));
          first = false;
        }
        String name = model.optString("model");
        String title = (model.optBoolean("current") ? "✓  " : "") + name;
        if (!a.full()) {
          a.label(box, title + " · " + window(model));
          continue;
        }
        row(
            box,
            title,
            "",
            window(model),
            () ->
                a.write(
                    "credential.setModel",
                    obj("id", id, "model", name),
                    r -> {
                      close();
                      a.toast("已切换模型");
                    }));
      }
    }
  }

  String window(JSONObject m) {
    int n = m.optInt("context");
    if (n > 0) return size(n);
    return m.optInt("window") > 0 ? "自动 (" + size(m.optInt("window")) + ")" : "自动";
  }

  String size(int n) {
    return n % 1024 == 0 ? n / 1024 + "K" : String.valueOf(n);
  }

  void context(JSONObject m) {
    List<Integer> sizes = new ArrayList<>();
    sizes.add(0);
    JSONArray options = m.optJSONArray("sizes");
    if (options != null)
      for (int i = 0; i < options.length(); i++)
        if (options.optInt(i) > 0) sizes.add(options.optInt(i));
    List<String> labels = new ArrayList<>();
    for (int n : sizes) labels.add(n == 0 ? "自动" : size(n));
    select(
        "上下文大小",
        labels,
        i ->
            a.write(
                "credential.setContext",
                obj(
                    "id",
                    m.optString("credential"),
                    "model",
                    m.optString("model"),
                    "context",
                    sizes.get(i)),
                r -> {
                  close();
                  a.toast("已更新上下文");
                }));
  }
}
