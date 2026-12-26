package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.content.*;
import android.os.Build;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.json.*;

final class Controls {
  final MainActivity a;
  final Set<Dialog> dialogs = new HashSet<>();
  private final Map<Dialog, BooleanSupplier> changes = new HashMap<>();

  Controls(MainActivity a) {
    this.a = a;
  }

  void close() {
    closeThen(null);
  }

  private void closeThen(Runnable action) {
    for (Dialog d : new ArrayList<>(dialogs)) {
      BooleanSupplier changed = changes.get(d);
      if (changed != null && changed.getAsBoolean()) {
        confirm(tr("放弃未保存的修改？"), "", () -> discardAll(action));
        return;
      }
    }
    discardAll(action);
  }

  // The activity is going away, so there is nothing left to ask on.
  void discard() {
    discardAll(null);
  }

  private void discardAll(Runnable action) {
    for (Dialog d : new ArrayList<>(dialogs)) d.dismiss();
    dialogs.clear();
    changes.clear();
    if (action != null) action.run();
  }

  // True when a sheet with unsaved edits asked first; action runs after discard.
  boolean leave(Runnable action) {
    for (Dialog d : new ArrayList<>(dialogs)) {
      BooleanSupplier changed = changes.get(d);
      if (changed != null && changed.getAsBoolean()) {
        confirm(tr("放弃未保存的修改？"), "", () -> discardAll(action));
        return true;
      }
    }
    return false;
  }

  AlertDialog show(AlertDialog.Builder b) {
    AlertDialog d = b.show();
    dialogs.add(d);
    d.setOnDismissListener(v -> dialogs.remove(d));
    return d;
  }

  Dialog sheet(String title, LinearLayout v) {
    return sheet(title, v, false, null);
  }

  // A tall sheet whose content may arrive later. leave decides whether it may
  // close, for example while an edit is unsaved.
  Dialog page(String title, LinearLayout v, Runnable leave) {
    return page(title, v, leave, null);
  }

  Dialog page(String title, LinearLayout v, Runnable leave, BooleanSupplier changed) {
    return sheet(title, v, true, leave, changed, null);
  }

  // A page of the settings: full height, with a way back at the top left.
  Dialog screen(String title, LinearLayout v, Runnable closed) {
    return sheet(title, v, true, null, null, closed == null ? () -> {} : closed);
  }

  private Dialog sheet(String title, LinearLayout v, boolean tall, Runnable leave) {
    return sheet(title, v, tall, leave, null, null);
  }

  // Both chats scroll only the messages. The input and the desktop
  // preview remain reachable throughout the conversation.
  Dialog chatSheet(String title, LinearLayout content, View portrait) {
    return sheet(title, null, true, null, null, null, content, portrait);
  }

  private Dialog sheet(
      String title,
      LinearLayout v,
      boolean tall,
      Runnable leave,
      BooleanSupplier changed,
      Runnable closed) {
    return sheet(title, v, tall, leave, changed, closed, null, null);
  }

  private Dialog sheet(
      String title,
      LinearLayout v,
      boolean tall,
      Runnable leave,
      BooleanSupplier changed,
      Runnable closed,
      View body,
      View portrait) {
    boolean viewer = portrait != null && a.pc.offersDesktop();
    Dialog d =
        new Dialog(a) {
          @Override
          public void onBackPressed() {
            if (leave == null) super.onBackPressed();
            else leave.run();
          }
        };
    Runnable close = leave == null ? d::dismiss : leave;
    d.requestWindowFeature(Window.FEATURE_NO_TITLE);
    boolean isMe = title.equals(tr("我"));
    boolean isSettings = closed != null;
    boolean isSessionInfo = title.equals(tr("会话信息"));
    boolean full = tall || isMe;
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
    if (viewer) {
      bar.addView(a.pc.desktopAction(true, () -> a.remoteDesktop.open(d.getWindow(), bar)), -2, a.dp(48));
    } else {
      View start = isSettings ? a.pc.circle(R.drawable.ic_back, tr("返回"), d::dismiss) : new Space(a);
      bar.addView(start, a.dp(isSettings ? 48 : 64), a.dp(48));
    }
    TextView heading = a.pc.center(title, 17, a.INK, true);
    a.pc.heading(heading);
    if (portrait == null) a.grow(bar, heading);
    else {
      LinearLayout contact = a.row();
      contact.setGravity(Gravity.CENTER);
      contact.addView(portrait);
      a.pc.gap(contact, 7);
      contact.addView(heading, -2, -2);
      a.grow(bar, contact);
    }
    if (isSettings) bar.addView(new Space(a), a.dp(48), 1);
    else {
      TextView done = a.button(tr("完成"), a.WHITE, a.BLUE, close);
      a.pc.pill(done, close);
      done.setMinWidth(a.dp(64));
      bar.addView(done, -2, a.dp(48));
    }
    a.fill(root, bar);
    if (body != null) root.addView(body, new LinearLayout.LayoutParams(-1, full ? 0 : -2, 1));
    else {
      ScrollView sc = new ScrollView(a);
      a.pad(v, 18, 8);
      sc.addView(v, -1, -2);
      root.addView(sc, new LinearLayout.LayoutParams(-1, full ? 0 : -2, 1));
    }
    d.setContentView(root);
    d.setCanceledOnTouchOutside(leave == null);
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
    // A fixed-height floating window keeps measuring at that height when
    // the keyboard opens, even though Android clips its visible frame.
    // A chat must measure its pinned composer against the available height.
    window.setLayout(width, body == null ? max : ViewGroup.LayoutParams.MATCH_PARENT);
    dialogs.add(d);
    if (changed != null) changes.put(d, changed);
    d.setOnDismissListener(
        x -> {
          dialogs.remove(d);
          changes.remove(d);
          if (closed != null) closed.run();
        });
    d.show();
    return d;
  }

  void select(String title, List<String> options, Consumer<Integer> action) {
    if (options.isEmpty()) {
      a.toast(tr("暂无可用选项"));
      return;
    }
    show(
        new AlertDialog.Builder(a)
            .setTitle(title)
            .setItems(options.toArray(new String[0]), (d, i) -> action.accept(i))
            .setNegativeButton(tr("取消"), null));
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
                .setNegativeButton(tr("取消"), null)
                .setPositiveButton(tr("确定"), null));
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
            .setNegativeButton(tr("取消"), null)
            .setPositiveButton(tr("确认"), (d, w) -> act.run()));
  }

  void option(LinearLayout box, String label, Runnable action) {
    int split = label.indexOf(" · ");
    String title = split < 0 ? label : label.substring(0, split);
    String value = split < 0 ? "" : label.substring(split + 3);
    row(box, title, "", value, action);
  }

  void row(LinearLayout box, String title, String detail, String value, Runnable action) {
    boolean destructive =
        title.startsWith(tr("移除")) || title.startsWith(tr("忘记")) || title.startsWith(tr("停止"));
    LinearLayout r = a.row(), text = a.column();
    r.setMinimumHeight(a.dp(detail.isEmpty() ? 53 : 64));
    a.pad(r, 6, 7);
    int icon = 0;
    switch (Strings.source(title)) {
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
        if (title.contains(tr("%s 的其他会话", "").trim())) icon = R.drawable.ic_clock;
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
      if (title.equals(tr("权限"))) {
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
    return a.remote == null ? tr("离线") : transport(a.remote.transport);
  }

  static String transport(String kind) {
    switch (kind) {
      case "direct":
        return tr("直连");
      case "punched":
        return tr("跨网直连");
      default:
        return tr("中继");
    }
  }

  void computers(LinearLayout v) {
    for (Iterator<String> it = a.computers.keys(); it.hasNext(); ) {
      JSONObject desk = a.computers.optJSONObject(it.next());
      if (desk == null
          || (a.desktop != null && desk.optString("id").equals(a.desktop.optString("id"))))
        continue;
      option(v, tr("连接 ") + desk.optString("name"), () -> a.selectComputer(desk));
    }
    if (a.account != null) option(v, tr("查找同账号电脑"), this::group);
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

  // Redraws the notification page after the system's question is answered.
  Runnable notification;

  void updateNotifications() {
    if (notification != null) notification.run();
  }

  void toggleAlerts() {
    if (a.demo()) {
      a.toast(tr("请连接真实电脑后开启提醒"));
      return;
    }
    if (LinkService.enabled(a)) {
      a.notifications(false);
      return;
    }
    confirm(
        tr("接收任务提醒"),
        tr("保持与电脑的加密连接，关掉应用界面后也会显示通知，断线会自动重连。断开连接或强制停止应用后不再提醒。"),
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
    hero.addView(
        phoneTitle, -1, Math.round(a.dp(34) * Math.max(1, a.getResources().getConfiguration().fontScale)));
    a.gap(hero, 6);
    TextView connected = pc.center("●  " + connection(), 14, a.MUTED, false);
    connected.setContentDescription(connection());
    hero.addView(connected);
    a.fill(v, hero);
    pc.section(v, tr("电脑"));
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_desktop, 28, a.MUTED),
        a.desktop.optString("name"),
        tr("正在使用"),
        "✓  〉",
        "",
        false,
        () -> {
          if (a.demo()) a.toast(tr("演示电脑仅使用本机数据"));
          else
            confirm(
                tr("安全码"),
                (a.remote == null ? "" : a.remote.safety + "\n" + tr("端到端加密") + " · ")
                    + transport(),
                () -> {});
        });
    pc.rule(v, 40);
    if (!a.demo()) computers(v);
    if (!a.demo()) {
      pc.listRow(
          v,
          pc.icon(R.drawable.ic_tray, 28, a.MUTED),
          tr("所有电脑"),
          tr("在线状态、进行中和待处理的汇总"),
          "〉",
          "",
          false,
          a.diagnostics::computers);
      pc.rule(v, 40);
    }
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_plus, 28, a.BLUE),
        tr("添加电脑"),
        tr("在电脑的设置 › 设备里生成配对码"),
        "〉",
        "",
        false,
        () -> {
          close();
          a.addComputer();
        });
    runtimeRows(v, tr("正在运行"));
    pc.section(v, tr("更多"));
    if (a.offers(Capabilities.AUTOMATIONS))
      option(v, tr("自动化"), () -> new OpsSheet(a).automations());
    if (a.full() && a.offers(Capabilities.BOTS))
      option(v, tr("助手设置"), () -> new OpsSheet(a).bots());
    if (a.offers(Capabilities.USAGE)) option(v, tr("用量"), () -> new OpsSheet(a).usage());
    if (!a.demo()) {
      int queued = a.mail.box.queue.size();
      option(v, tr("待发送消息") + (queued > 0 ? " · " + queued : ""), a.mail::open);
    }
    pc.listRow(
        v,
        pc.icon(R.drawable.ic_options, 28, a.MUTED),
        tr("设置"),
        tr("外观、聊天、通知、语音、终端和电脑"),
        "〉",
        "",
        false,
        a.settings::open);
    if (a.demo()) option(v, tr("退出演示"), () -> a.disconnect(""));
    else {
      option(
          v,
          tr("远程桌面"),
          () -> {
            close();
            a.remoteDesktop.open();
          });
      option(v, tr("断开连接"), () -> a.disconnect(""));
      option(v, tr("忘记这台电脑"), a::forget);
    }
    sheet(tr("我"), v);
  }

  String connection() {
    return a.desktop.optString("name")
        + " · "
        + (a.demo()
            ? tr("演示模式（本机模拟，没有连接真实电脑）")
            : a.remote == null ? transport() : transport() + " · " + tr("端到端加密"));
  }

  void device(LinearLayout v) {
    if (a.account != null)
      option(
          v,
          tr("移除本机账号"),
          () ->
              confirm(
                  tr("移除账号？"),
                  tr("已配对的电脑仍然保留。"),
                  () -> {
                    if (a.saveDevice(a.phone, a.desktop, a.computers, null)) a.home(false);
                  }));
    option(
        v,
        tr("从电脑接收账号"),
        () ->
            a.query(
                "mesh.accountGrant",
                obj(),
                grant -> {
                  try {
                    if (!Remote.grantValid(grant, a.phone, a.desktop)) {
                      a.toast(grant.optString("reason", tr("请先在电脑设备列表将账号交给本机")));
                      return;
                    }
                    grant.put("by", a.desktop.getString("id"));
                    grant.put("signal", a.desktop.optString("sig"));
                    confirm(
                        tr("接收账号"),
                        grant.optString("display", grant.optString("subject")),
                        () -> {
                          if (a.saveDevice(a.phone, a.desktop, a.computers, grant)) a.home(false);
                        });
                  } catch (Exception e) {
                    a.toast(tr("电脑授权信息无效"));
                  }
                }));
    a.label(v, tr("这部手机"));
    option(
        v,
        a.phoneName() + tr(" · 改名"),
        () ->
            ask(
                tr("手机名称"),
                tr("手机名称"),
                a.phoneName(),
                s -> {
                  a.getSharedPreferences("options", 0).edit().putString("name", s).apply();
                  close();
                  a.home(false);
                  a.toast(tr("下次连接时生效"));
                }));
    try {
      a.label(
          v,
          tr("指纹 ")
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
    a.toast(tr("正在查找在线电脑"));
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
                  select(tr("同账号电脑"), labels, i -> a.selectComputer(targets.get(i)));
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
          labels.add(tr("将当前文件夹添加为项目"));
          acts.add(() -> ask(tr("项目名称"), tr("输入名称"), "", s -> create(s, here, null)));
          labels.add(tr("在此新建文件夹和项目"));
          acts.add(() -> ask(tr("新建文件夹"), tr("输入文件夹名称"), "", s -> create(s, here, s)));
          if (!r.optString("parent").isEmpty()) {
            labels.add(tr("↑ 上一级"));
            acts.add(() -> dirs(r.optString("parent")));
          }
          for (String field : new String[] {"places", "dirs"})
            for (JSONObject item : rows(r, field)) {
              String used = item.optString("workspace");
              labels.add(
                  (field.equals("places") ? tr("常用 · ") : "")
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
          a.toast(tr("项目已创建"));
        });
  }

  static final class Tool {
    final String label;
    final Runnable open;

    Tool(String label, Runnable open) {
      this.label = label;
      this.open = open;
    }
  }

  // What this computer can do in a project, beyond conversations.
  List<Tool> tools(String wid) {
    List<Tool> list = new ArrayList<>();
    if (a.offers(Capabilities.FILES_LIST, wid))
      list.add(new Tool(tr("文件"), () -> new FilesSheet(a, wid).open()));
    if (a.offers(Capabilities.GIT_STATUS, wid))
      list.add(new Tool("Git", () -> new GitSheet(a, wid).openGit()));
    if (a.offers(Capabilities.PR_LIST, wid))
      list.add(new Tool("PR", () -> new GitSheet(a, wid).openPRs()));
    if (a.full() && a.offers(Capabilities.TERMINAL, wid))
      list.add(new Tool(tr("新开终端"), () -> a.mirror.start(wid)));
    return list;
  }

  void projectMenu(String wid) {
    List<String> opts = new ArrayList<>();
    List<Runnable> acts = new ArrayList<>();
    opts.add(tr("项目概览"));
    acts.add(() -> a.workspace.overview(wid));
    if (a.full()) {
      opts.add(tr("在这里新会话"));
      acts.add(
          () -> {
            a.workspace.runtime = a.workspace.permission = null;
            a.chat(wid, "", tr("新建会话"));
          });
    }
    for (Tool t : tools(wid)) {
      opts.add(t.label);
      acts.add(t.open);
    }
    if (a.full() && !wid.equals(a.state.optString("scratchId"))) {
      opts.add(tr("改名"));
      acts.add(
          () ->
              ask(
                  tr("项目改名"),
                  tr("输入名称"),
                  a.name(wid),
                  s ->
                      a.write(
                          "workspace.rename", obj("id", wid, "name", s), r -> a.toast(tr("已改名")))));
      opts.add(tr("移除项目"));
      acts.add(
          () ->
              confirm(
                  tr("移除「%s」？", a.name(wid)),
                  tr("将停止相关运行时并删除项目的会话记录。文件夹和文件保留。"),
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
          pc.line(
              project + " · " + (r.optBoolean("Busy") ? tr("运行中") : tr("空闲")),
              14,
              a.subtle,
              false));
      a.grow(row, info);
      if (r.optBoolean("Busy")) {
        ProgressBar busy = new ProgressBar(a, null, android.R.attr.progressBarStyleSmall);
        busy.setIndeterminateTintList(android.content.res.ColorStateList.valueOf(a.BLUE));
        row.addView(busy, a.dp(15), a.dp(15));
      }
      if (a.full()) {
        TextView stop =
            a.button(
                tr("停止"),
                android.graphics.Color.TRANSPARENT,
                a.RED,
                () ->
                    confirm(
                        tr("停止 %s？", agent),
                        project + tr(" · 该运行时上的所有进行中任务将停止。"),
                        () ->
                            a.write(
                                "runtime.stop",
                                obj("key", r),
                                x -> {
                                  close();
                                  a.toast(tr("运行时已停止"));
                                })));
        stop.setContentDescription(tr("停止 %s 的 %s", project, agent));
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
          a.toast(tr("已同步到电脑"));
        });
  }

  void settings() {
    settings(false);
  }

  // For this conversation's sheet, or all of it as a page of the settings.
  void settings(boolean phoneSettings) {
    LinearLayout v = a.column();
    JSONObject s = a.state.optJSONObject("settings");
    if (s == null) s = obj();
    LinearLayout page = v;
    if (phoneSettings) {
      LinearLayout hero = a.card(page);
      hero.setGravity(Gravity.CENTER);
      hero.addView(a.pc.indexAvatar(64));
      a.gap(hero, 9);
      hero.addView(a.pc.center(a.pc.indexName(), 24, a.INK, true));
      a.gap(hero, 6);
      hero.addView(a.pc.center("●  " + connection(), 13, a.MUTED, false));
      if (!rows(a.state, "runningRuntimes").isEmpty()) {
        a.gap(hero, 7);
        TextView count =
            a.pc.center(rows(a.state, "runningRuntimes").size() + tr(" 个在运行"), 12, a.MUTED, true);
        count.setBackground(a.shape(a.well, 15));
        a.pad(count, 8, 4);
        hero.addView(count, -2, -2);
      }
      a.pc.section(page, tr("电脑上的设置"));
      v = a.card(page);
    } else a.label(v, tr("改动同步到电脑，对后续任务生效。"));
    List<JSONObject> models = rows(a.state, "models");
    JSONObject current = null;
    for (JSONObject m : models)
      if (m.optBoolean("current")
          && (s.optString("defaultCredential").isEmpty()
              || s.optString("defaultCredential").equals(m.optString("credential")))) {
        current = m;
        break;
      }
    String currentName = current == null ? tr("自动") : current.optString("model", tr("自动"));
    if (phoneSettings) {
      if (a.full()) row(v, tr("模型"), "", currentName, () -> modelPicker(models));
      else a.label(v, tr("模型 · ") + currentName);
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
              tr("思考强度"),
              "",
              s.optString("reasoningEffort", tr("默认")),
              () -> select(tr("思考强度"), efforts, j -> patch("reasoningEffort", efforts.get(j))));
        else {
          a.pc.section(v, tr("思考强度"));
          a.pc.segment(
              v,
              efforts.toArray(new String[0]),
              efforts.indexOf(s.optString("reasoningEffort")),
              j -> patch("reasoningEffort", efforts.get(j)));
          a.gap(v, 10);
        }
      } else a.label(v, tr("思考强度 · ") + s.optString("reasoningEffort", tr("不可调")));
      if (a.full()) row(v, tr("上下文"), "", window(selected), () -> context(selected));
    }
    if (phoneSettings && a.full()) {
      option(
          v,
          tr("新会话由谁来做 · ") + a.pc.agentName(s.optString("defaultRuntime", "index")),
          () -> agents(k -> patch("defaultRuntime", k)));
      JSONObject comp = s.optJSONObject("compaction");
      boolean off = comp != null && comp.optBoolean("off");
      LinearLayout toggle = a.row();
      toggle.setMinimumHeight(a.dp(53));
      a.pad(toggle, 6, 7);
      a.grow(toggle, a.pc.line(tr("自动压缩"), 16, a.INK, true));
      Switch compaction = new Switch(a);
      compaction.setContentDescription(tr("自动压缩"));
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
          tr("压缩时机 · ") + (comp == null ? 80 : comp.optInt("threshold", 80)) + "%",
          () ->
              select(
                  tr("上下文使用比例"),
                  Arrays.asList("50%", "60%", "70%", "80%", "90%"),
                  i -> patch("compaction.threshold", 50 + i * 10)));
    }
    if (phoneSettings) {
      a.pc.section(page, tr("项目"));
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
            tr("新建项目"),
            () -> {
              close();
              dirs(null);
            });
      runtimeRows(page, tr("正在运行"));
      screen(tr("电脑上的设置"), page, null);
      return;
    }
    sheet(tr("运行方式"), page);
  }

  void agents(Consumer<String> cb) {
    List<String> labels = new ArrayList<>(), kinds = new ArrayList<>();
    for (JSONObject p : rows(a.state, "availableRuntimes"))
      if (p.optBoolean("ready") && !p.optBoolean("readOnly")) {
        String kind = p.optString("kind");
        labels.add(a.pc.agentName(kind));
        kinds.add(kind);
      }
    select(tr("选择执行者"), labels, i -> cb.accept(kinds.get(i)));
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
    pc.section(v, tr("怎么做"));
    if (sid.isEmpty())
      option(
          v,
          tr("在哪里 · ") + a.name(wid),
          () -> {
            List<JSONObject> spaces = rows(a.state, "workspaces");
            List<String> names = new ArrayList<>();
            for (JSONObject w : spaces) names.add(a.name(w.optString("id")));
            select(
                tr("选择项目"),
                names,
                i -> {
                  String to = spaces.get(i).optString("id");
                  if (!to.equals(wid)) moveDraft(wid, to);
                });
          });
    if (sid.isEmpty() && a.full())
      option(
          v,
          tr("切换执行者"),
          () ->
              agents(
                  k -> {
                    a.workspace.runtime = k;
                    a.workspace.permission = null;
                    close();
                    a.chat(wid, "", tr("新建会话"));
                    chatOptions();
                  }));
    boolean index = Design.key(kind).equals("index");
    List<String> labels =
        index
            ? Arrays.asList(tr("确认每一步"), tr("自动接受编辑"), tr("计划模式"), tr("工作区内放行"), tr("完全放行"))
            : Arrays.asList(tr("只读"), tr("确认每一步"), tr("工作区内放行"), tr("完全放行"));
    List<String> modes =
        index
            ? Arrays.asList("ask", "accept-edits", "plan", "workspace", "full")
            : Arrays.asList("read-only", "ask", "workspace", "full");
    if (a.full() && !a.workspace.terminal(sid))
      row(
          v,
          tr("权限"),
          sid.isEmpty() ? "" : index ? tr("正在跑的这一轮从下一步起生效") : tr("下一轮生效"),
          modes.contains(permission) ? labels.get(modes.indexOf(permission)) : tr("工作区内放行"),
          () ->
              select(
                  tr("选择权限"),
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
                                  a.toast(tr("已切换权限"));
                                });
                        };
                    if (mode.equals("full"))
                      confirm(tr("完全放行？"), tr("执行者可以在项目之外操作，不再逐步确认。"), apply);
                    else apply.run();
                  }));
    row(v, tr("运行方式"), tr("模型、思考强度和上下文"), "", this::settings);
    pc.section(v, tr("这个会话"));
    if (!sid.isEmpty()) {
      if (a.workspace.terminal(sid))
        option(
            v,
            tr("终端画面"),
            () -> {
              close();
              a.mirror.terminal();
            });
      option(v, tr("查看改动并评论"), () -> diff(obj("workspaceId", wid, "taskId", sid)));
      String key = pc.agent(wid, sid);
      List<JSONObject> chats = a.workspace.list(null);
      chats.removeIf(t -> !key.equals(t.optString("agent")) || sid.equals(t.optString("id")));
      if (!chats.isEmpty())
        option(v, tr("%s 的其他会话", pc.agentName(key)), () -> a.workspace.choose(tr("其他会话"), chats));
    }
    for (Tool t : tools(wid)) option(v, t.label, t.open);
    if (a.full() && !a.workspace.terminal(sid))
      option(
          v,
          tr("可视化回复"),
          () -> {
            close();
            a.reader.prompt();
          });
    if (a.full() && a.running(sid)) option(v, tr("停止本轮"), a.conversation::cancelTurn);
    option(
        v,
        tr("打开项目"),
        () -> {
          close();
          a.switchTab(1);
          a.project = wid;
          a.home(true);
        });
    option(
        v,
        tr("重新读取"),
        () -> {
          close();
          a.refresh(true);
        });
    sheet(sid.isEmpty() ? tr("这次怎么做") : tr("会话信息"), v);
  }

  // The other project may have an unfinished message of its own.
  private void moveDraft(String from, String to) {
    String old = Outbox.key(a.computer(), from, ""), next = Outbox.key(a.computer(), to, "");
    String text = a.input.getText().toString(), there = a.mail.draft(next);
    Runnable show =
        () -> {
          close();
          a.chat(to, "", tr("新建会话"));
        };
    Runnable move =
        () -> {
          a.mail.draft(old, "");
          a.mail.draft(next, text);
          a.attachments.move(old, next);
          show.run();
        };
    boolean here = !text.trim().isEmpty() || a.attachments.any(old);
    if (!here || there.isEmpty() && !a.attachments.any(next)) {
      (here ? move : show).run();
      return;
    }
    select(
        tr("「%s」里已有一份草稿", a.name(to)),
        Arrays.asList(tr("打开那份草稿，这份留在原项目"), tr("用现在写的替换它")),
        i -> (i == 0 ? show : move).run());
  }

  void diff(JSONObject target) {
    new Review(a, this, target).load();
  }

  void modelPicker(List<JSONObject> models) {
    LinearLayout box = a.column();
    modelRows(box, models);
    sheet(tr("模型"), box);
  }

  void modelRows(LinearLayout box, List<JSONObject> models) {
    if (models.isEmpty()) {
      a.label(box, tr("电脑尚未提供可选模型"));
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
                      a.toast(tr("已切换模型"));
                    }));
      }
    }
  }

  String window(JSONObject m) {
    int n = m.optInt("context");
    if (n > 0) return size(n);
    return m.optInt("window") > 0 ? tr("自动 (") + size(m.optInt("window")) + ")" : tr("自动");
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
    for (int n : sizes) labels.add(n == 0 ? tr("自动") : size(n));
    select(
        tr("上下文大小"),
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
                  a.toast(tr("已更新上下文"));
                }));
  }
}
