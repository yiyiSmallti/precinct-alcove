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

  AlertDialog sheet(String title, LinearLayout v) {
    ScrollView sc = new ScrollView(a);
    a.pad(v, 16, 12);
    sc.addView(v);
    return show(
        new AlertDialog.Builder(a).setTitle(title).setView(sc).setNegativeButton("关闭", null));
  }

  void select(String title, List<String> options, Consumer<Integer> action) {
    if (options.isEmpty()) {
      a.toast("暂无可用选项");
      return;
    }
    show(
        new AlertDialog.Builder(a)
            .setTitle(title)
            .setItems(options.toArray(new String[0]), (d, i) -> action.accept(i))
            .setNegativeButton("取消", null));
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
                .setNegativeButton("取消", null)
                .setPositiveButton("确定", null));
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
            .setNegativeButton("取消", null)
            .setPositiveButton("确认", (d, w) -> act.run()));
  }

  void option(LinearLayout box, String label, Runnable action) {
    a.fill(box, a.button(label, WHITE, BLUE, action));
    a.gap(box, 6);
  }

  String transport() {
    switch (a.remote.transport) {
      case "direct":
        return "直连";
      case "punched":
        return "跨网直连";
      default:
        return "中继";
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

  void device() {
    LinearLayout v = a.body;
    option(v, "远程桌面", a.mirror::screen);
    option(v, "模型与电脑设置", this::settings);
    option(v, "运行中的执行者", this::runtimes);
    option(
        v,
        "任务提醒 · " + (LinkService.enabled(a) ? "已开启" : "已关闭"),
        () -> {
          if (LinkService.enabled(a)) {
            a.notifications(false);
            return;
          }
          confirm(
              "接收任务提醒",
              "保持与电脑的加密连接，并在后台显示通知。断开连接或强制退出应用后停止提醒。",
              () -> {
                if (Build.VERSION.SDK_INT >= 33)
                  a.requestPermissions(
                      new String[] {android.Manifest.permission.POST_NOTIFICATIONS}, 2);
                else a.notifications(true);
              });
        });
    a.label(v, "已配对的电脑");
    computers(v);
    option(v, "添加电脑", a::addComputer);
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
    List<String> opts = new ArrayList<>(Arrays.asList("项目概览", "新建会话", "改名", "移除项目"));
    if (!a.full() || wid.equals(a.state.optString("scratchId")))
      opts = opts.subList(0, a.full() ? 2 : 1);
    select(
        a.name(wid),
        opts,
        i -> {
          if (i == 0) a.workspace.overview(wid);
          if (i == 1) {
            a.workspace.runtime = a.workspace.permission = null;
            a.chat(wid, "", "新建会话");
          }
          if (i == 2)
            ask(
                "项目改名",
                "输入名称",
                a.name(wid),
                s -> a.write("workspace.rename", obj("id", wid, "name", s), r -> a.toast("已改名")));
          if (i == 3)
            confirm(
                "移除「" + a.name(wid) + "」？",
                "将停止相关运行时并删除项目的会话记录。文件夹和文件保留。",
                () -> a.write("workspace.remove", obj("id", wid), r -> a.switchTab(1)));
        });
  }

  void runtimes() {
    LinearLayout v = a.column();
    for (JSONObject r : rows(a.state, "runningRuntimes")) {
      LinearLayout c = a.card(v);
      a.label(
          c,
          r.optString("Kind")
              + " · "
              + r.optString("ID")
              + " · "
              + (r.optBoolean("Busy") ? "忙碌" : "空闲"));
      if (a.full())
        option(
            c,
            "停止运行时",
            () ->
                confirm(
                    "停止运行时？",
                    "该运行时上的所有进行中任务将停止。",
                    () ->
                        a.write(
                            "runtime.stop",
                            obj("key", r),
                            x -> {
                              close();
                              a.toast("运行时已停止");
                            })));
    }
    if (v.getChildCount() == 0) a.label(v, "没有运行中的执行者");
    sheet("运行中的执行者", v);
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
    LinearLayout v = a.column();
    JSONObject s = a.state.optJSONObject("settings");
    if (s == null) s = obj();
    a.label(v, "改动同步到电脑，对后续任务生效。");
    for (JSONObject cr : rows(a.state, "credentials")) {
      a.label(v, cr.optString("label") + " · " + cr.optString("provider"));
      for (JSONObject m : rows(a.state, "models")) {
        if (!cr.optString("id").equals(m.optString("credential"))) continue;
        String id = cr.optString("id"), model = m.optString("model");
        boolean current =
            m.optBoolean("current")
                && (s.optString("defaultCredential").isEmpty()
                    || id.equals(s.optString("defaultCredential")));
        String label =
            (current ? "✓  " : "")
                + model
                + "  ·  "
                + m.optInt("context", m.optInt("window"))
                + " tokens";
        if (!a.full()) {
          a.label(v, label);
          continue;
        }
        option(
            v,
            label,
            () ->
                select(
                    model,
                    Arrays.asList("用于后续任务", "上下文大小"),
                    i -> {
                      if (i == 0)
                        a.write(
                            "credential.setModel",
                            obj("id", id, "model", model),
                            r -> {
                              close();
                              a.toast("已切换模型");
                            });
                      else {
                        JSONArray sizes = m.optJSONArray("sizes");
                        List<Integer> values = new ArrayList<>();
                        values.add(0);
                        if (sizes != null)
                          for (int j = 0; j < sizes.length(); j++)
                            if (sizes.optInt(j) > 0) values.add(sizes.optInt(j));
                        List<String> names = new ArrayList<>();
                        for (int n : values) names.add(n == 0 ? "自动" : n + " tokens");
                        select(
                            "上下文大小",
                            names,
                            j ->
                                a.write(
                                    "credential.setContext",
                                    obj("id", id, "model", model, "context", values.get(j)),
                                    r -> {
                                      close();
                                      a.toast("已更新上下文");
                                    }));
                      }
                    }));
        if (current && m.optJSONArray("efforts") != null) {
          JSONArray e = m.optJSONArray("efforts");
          List<String> list = new ArrayList<>();
          for (int j = 0; j < e.length(); j++) list.add(e.optString(j));
          if (!list.isEmpty())
            option(
                v,
                "思考强度 · " + s.optString("reasoningEffort", "默认"),
                () -> select("思考强度", list, j -> patch("reasoningEffort", list.get(j))));
        }
      }
    }
    if (a.full()) {
      option(
          v,
          "默认执行者 · " + s.optString("defaultRuntime", "Index"),
          () -> agents(k -> patch("defaultRuntime", k)));
      JSONObject comp = s.optJSONObject("compaction");
      boolean off = comp != null && comp.optBoolean("off");
      option(v, off ? "开启自动压缩" : "关闭自动压缩", () -> patch("compaction.off", !off));
      option(
          v,
          "压缩时机 · " + (comp == null ? 80 : comp.optInt("threshold", 80)) + "%",
          () ->
              select(
                  "上下文使用比例",
                  Arrays.asList("50%", "60%", "70%", "80%", "90%"),
                  i -> patch("compaction.threshold", 50 + i * 10)));
    }
    sheet("模型与电脑设置", v);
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
    a.label(v, a.name(wid) + " · " + kind);
    if (sid.isEmpty() && a.full())
      option(
          v,
          "切换执行者",
          () ->
              agents(
                  k -> {
                    a.workspace.runtime = k;
                    a.workspace.permission = null;
                    close();
                    chatOptions();
                  }));
    boolean index = kind.equals("index");
    List<String> labels =
        index
            ? Arrays.asList("确认每一步", "自动接受编辑", "计划模式", "工作区内放行", "完全放行")
            : Arrays.asList("只读", "确认每一步", "工作区内放行", "完全放行");
    List<String> modes =
        index
            ? Arrays.asList("ask", "accept-edits", "plan", "workspace", "full")
            : Arrays.asList("read-only", "ask", "workspace", "full");
    if (a.full() && !a.workspace.terminal(sid))
      option(
          v,
          "权限 · " + (modes.contains(permission) ? labels.get(modes.indexOf(permission)) : "工作区内放行"),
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
    option(v, "模型、思考强度和上下文", this::settings);
    option(
        v,
        "打开项目",
        () -> {
          close();
          a.switchTab(1);
          a.project = wid;
          a.home(true);
        });
    option(
        v,
        "重新读取",
        () -> {
          close();
          a.refresh(true);
        });
    sheet("会话选项", v);
  }

  void diff(JSONObject target) {
    new Review(a, this, target).load();
  }
}
