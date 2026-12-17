package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.content.*;
import android.graphics.*;
import android.net.Uri;
import android.view.*;
import android.widget.*;
import java.time.Instant;
import java.util.*;
import java.util.concurrent.*;
import org.json.*;

// All Computers overview/aggregation, Connection Logs viewer, App Update UI,
// Outbox queue manager, and Terminal font size / custom keys editor.
final class DiagnosticsSheet {
  private final MainActivity a;
  private final ExecutorService probePool = Executors.newFixedThreadPool(3);
  private final Map<String, JSONObject> hostSummaries = new LinkedHashMap<>();
  AppUpdater.State updateState = new AppUpdater.State();
  private boolean checkingUpdate;

  DiagnosticsSheet(MainActivity a) {
    this.a = a;
  }

  void loadLocalState() {
    SharedPreferences sp = a.getSharedPreferences("diagnostics", Context.MODE_PRIVATE);
    updateState = AppUpdater.State.fromJson(sp.getString("update", ""));
    String cacheRaw = sp.getString("hosts", "");
    hostSummaries.clear();
    if (!cacheRaw.isEmpty()) {
      try {
        JSONObject root = new JSONObject(cacheRaw);
        for (Iterator<String> it = root.keys(); it.hasNext(); ) {
          String k = it.next();
          JSONObject v = root.optJSONObject(k);
          if (v != null) hostSummaries.put(k, v);
        }
      } catch (JSONException ignored) {
      }
    }
  }

  private void saveHostCache() {
    JSONObject root = new JSONObject();
    try {
      for (Map.Entry<String, JSONObject> e : hostSummaries.entrySet()) {
        root.put(e.getKey(), e.getValue());
      }
    } catch (JSONException ignored) {
    }
    a.getSharedPreferences("diagnostics", Context.MODE_PRIVATE)
        .edit()
        .putString("hosts", root.toString())
        .apply();
  }

  private void saveUpdateState() {
    a.getSharedPreferences("diagnostics", Context.MODE_PRIVATE)
        .edit()
        .putString("update", updateState.toJson().toString())
        .apply();
  }

  void shutdown() {
    probePool.shutdownNow();
  }

  // Record active host's live metrics into the All Computers summary cache.
  void updateActiveHostSummary() {
    if (a.desktop == null || a.remote == null || a.demo()) return;
    String id = a.desktop.optString("id");
    if (id.isEmpty()) return;
    int workspaces = rows(a.state, "workspaces").size();
    int pending = a.workspace.pending();
    int running = rows(a.state, "runningRuntimes").size();
    int sessions = a.workspace.list(null).size();
    hostSummaries.put(
        id,
        obj(
            "id",
            id,
            "name",
            a.desktop.optString("name"),
            "online",
            true,
            "transport",
            a.remote.transport,
            "workspaces",
            workspaces,
            "sessions",
            sessions,
            "running",
            running,
            "pending",
            pending,
            "updatedAt",
            System.currentTimeMillis(),
            "error",
            ""));
    saveHostCache();
  }

  void markActiveHostOffline(String reason) {
    if (a.desktop == null || a.demo()) return;
    String id = a.desktop.optString("id");
    if (id.isEmpty()) return;
    JSONObject prev = hostSummaries.get(id);
    if (prev == null) prev = obj("id", id, "name", a.desktop.optString("name"));
    try {
      prev.put("online", false);
      prev.put("error", ConnectionLog.redact(reason));
      prev.put("updatedAt", System.currentTimeMillis());
      hostSummaries.put(id, prev);
      saveHostCache();
    } catch (JSONException ignored) {
    }
  }

  // 1. All Computers Aggregation Sheet
  void openAllComputers() {
    updateActiveHostSummary();
    LinearLayout root = a.column();
    LinearLayout content = a.column();
    a.fill(root, content);

    Runnable[] renderRef = new Runnable[1];
    Runnable probeAll =
        () -> {
          if (a.phone == null) return;
          a.toast(a.tr("正在刷新所有电脑状态…", "Refreshing all computers…"));
          List<JSONObject> targets = pairedList();
          String activeId = a.desktop == null ? "" : a.desktop.optString("id");
          for (JSONObject desk : targets) {
            String id = desk.optString("id");
            if (id.equals(activeId) && a.remote != null && !a.demo()) {
              updateActiveHostSummary();
              continue;
            }
            JSONObject localId = a.phone;
            String phoneName = a.phoneName();
            probePool.execute(
                () -> {
                  JSONObject summary;
                  try (Remote probe = Remote.connect(desk, localId, phoneName, 2000, 4500)) {
                    probe.start(() -> {}, () -> {});
                    JSONObject snap = probe.call("snapshot", null);
                    int pending =
                        rows(snap, "pendingApprovals").size()
                            + rows(snap, "pendingQuestions").size();
                    for (JSONObject p : rows(snap, "panelTasks"))
                      if (!p.optBoolean("offline") && !rows(p, "actions").isEmpty()) pending++;
                    for (JSONObject t : rows(snap, "terminalSessions"))
                      if (t.optBoolean("needsTerminal")) pending++;
                    int sessions = 0;
                    JSONObject tasksMap = snap.optJSONObject("tasks");
                    if (tasksMap != null) {
                      for (Iterator<String> it = tasksMap.keys(); it.hasNext(); ) {
                        JSONArray arr = tasksMap.optJSONArray(it.next());
                        if (arr != null) sessions += arr.length();
                      }
                    }
                    summary =
                        obj(
                            "id",
                            id,
                            "name",
                            desk.optString("name"),
                            "online",
                            true,
                            "transport",
                            probe.transport,
                            "workspaces",
                            rows(snap, "workspaces").size(),
                            "sessions",
                            sessions,
                            "running",
                            rows(snap, "runningRuntimes").size(),
                            "pending",
                            pending,
                            "updatedAt",
                            System.currentTimeMillis(),
                            "error",
                            "");
                  } catch (Exception e) {
                    JSONObject old = hostSummaries.get(id);
                    summary =
                        obj(
                            "id",
                            id,
                            "name",
                            desk.optString("name"),
                            "online",
                            false,
                            "transport",
                            "",
                            "workspaces",
                            old == null ? 0 : old.optInt("workspaces"),
                            "sessions",
                            old == null ? 0 : old.optInt("sessions"),
                            "running",
                            0,
                            "pending",
                            old == null ? 0 : old.optInt("pending"),
                            "updatedAt",
                            System.currentTimeMillis(),
                            "error",
                            ConnectionLog.redact(a.error(e)));
                  }
                  a.ui.post(
                      () -> {
                        hostSummaries.put(id, summary);
                        saveHostCache();
                        if (renderRef[0] != null) renderRef[0].run();
                      });
                });
          }
        };

    renderRef[0] = () -> renderAllComputers(content, probeAll);
    a.controls.sheet(a.tr("所有电脑汇总", "All Computers"), root);
    renderRef[0].run();
  }

  private List<JSONObject> pairedList() {
    List<JSONObject> list = new ArrayList<>();
    for (Iterator<String> it = a.computers.keys(); it.hasNext(); ) {
      JSONObject desk = a.computers.optJSONObject(it.next());
      if (desk != null) list.add(desk);
    }
    list.sort((x, y) -> x.optString("name").compareToIgnoreCase(y.optString("name")));
    return list;
  }

  private void renderAllComputers(LinearLayout box, Runnable probeAll) {
    box.removeAllViews();
    List<JSONObject> list = pairedList();
    if (list.isEmpty()) {
      a.label(box, a.tr("尚未配对任何电脑", "No paired computers yet"));
      return;
    }
    int onlineCount = 0, totalPending = 0, totalRunning = 0, totalWorkspaces = 0;
    String activeId = a.desktop == null ? "" : a.desktop.optString("id");
    for (JSONObject desk : list) {
      JSONObject s = hostSummaries.get(desk.optString("id"));
      if (s != null) {
        if (s.optBoolean("online")) onlineCount++;
        totalPending += s.optInt("pending");
        totalRunning += s.optInt("running");
        totalWorkspaces += s.optInt("workspaces");
      }
    }

    LinearLayout kpi = a.card(box);
    LinearLayout topRow = a.row();
    a.grow(
        topRow,
        a.pc.line(
            a.tr(
                list.size() + " 台电脑 · " + onlineCount + " 在线",
                list.size() + " computers · " + onlineCount + " online"),
            16,
            a.INK,
            true));
    if (!a.demo()) {
      topRow.addView(a.button(a.tr("刷新全部", "Refresh all"), a.TINT, a.BLUE, probeAll));
    }
    a.fill(kpi, topRow);
    a.pc.stats(
        kpi,
        new int[] {
          Math.max(0, totalPending),
          Math.max(0, totalRunning),
          Math.max(0, totalWorkspaces)
        },
        new int[] {a.waitColor, a.BLUE, a.GREEN},
        new String[] {a.tr("待处理", "Pending"), a.tr("运行中", "Running"), a.tr("项目", "Projects")});

    a.pc.section(box, a.tr("电脑列表", "Computers"));
    for (JSONObject desk : list) {
      String id = desk.optString("id");
      boolean isCurrent = id.equals(activeId) && a.remote != null && !a.demo();
      JSONObject s = hostSummaries.get(id);
      boolean online = isCurrent || (s != null && s.optBoolean("online"));

      LinearLayout card = a.card(box);
      LinearLayout hdr = a.row();
      hdr.addView(a.pc.line("●", 13, online ? a.GREEN : a.subtle, true));
      a.pc.gap(hdr, 8);
      a.grow(
          hdr,
          a.pc.line(
              desk.optString("name") + (isCurrent ? a.tr(" (当前)", " (active)") : ""),
              16,
              a.INK,
              true));
      int queued = a.outbox.count(id);
      if (queued > 0) {
        TextView qBadge = a.pc.badge(a.tr(queued + " 排队", queued + " queued"));
        hdr.addView(qBadge);
      }
      a.fill(card, hdr);

      if (s != null) {
        String statusLine =
            (online ? a.tr("在线", "Online") : a.tr("离线", "Offline"))
                + " · "
                + s.optInt("workspaces")
                + a.tr(" 项目 · ", " projects · ")
                + s.optInt("running")
                + a.tr(" 运行中 · ", " running · ")
                + s.optInt("pending")
                + a.tr(" 待处理", " pending");
        a.label(card, statusLine);
        if (!online && !s.optString("error").isEmpty()) {
          a.fill(card, a.pc.line(s.optString("error"), 12, a.RED, false));
        }
        long at = s.optLong("updatedAt");
        if (at > 0) {
          a.fill(
              card,
              a.pc.line(
                  a.tr("更新于 ", "Checked ") + a.pc.time(Instant.ofEpochMilli(at).toString()),
                  12,
                  a.subtle,
                  false));
        }
      } else {
        a.label(card, a.tr("点击「刷新全部」探测状态，或点击切换连接", "Tap Refresh all to probe, or tap to connect"));
      }
      if (!isCurrent) {
        a.action(
            card,
            a.WHITE,
            () -> {
              a.controls.close();
              a.selectComputer(desk);
            });
      }
    }
    if (a.account != null) {
      a.controls.option(box, a.tr("查找同账号电脑", "Find computers on same account"), a.controls::group);
    }
  }

  // 2. Connection Logs Viewer
  void openConnectionLogs() {
    LinearLayout root = a.column();
    final boolean[] errorsOnly = {false};
    LinearLayout listBox = a.column();

    Runnable[] render = new Runnable[1];
    render[0] =
        () -> {
          listBox.removeAllViews();
          List<ConnectionLog.Entry> entries = a.connLog.list(null, errorsOnly[0]);
          if (entries.isEmpty()) {
            a.label(
                listBox,
                errorsOnly[0]
                    ? a.tr("暂无错误日志", "No error logs")
                    : a.tr("暂无连接日志", "No connection logs yet"));
            return;
          }
          for (int i = entries.size() - 1; i >= 0; i--) {
            ConnectionLog.Entry e = entries.get(i);
            LinearLayout card = a.card(listBox);
            LinearLayout head = a.row();
            int color =
                ConnectionLog.ERROR.equals(e.level)
                    ? a.RED
                    : ConnectionLog.WARN.equals(e.level)
                        ? a.waitColor
                        : ConnectionLog.OK.equals(e.level) ? a.GREEN : a.BLUE;
            TextView lvl = a.pc.line(e.level.toUpperCase(Locale.ROOT), 11, color, true);
            lvl.setBackground(a.shape(a.pc.tint(color), 8));
            a.pad(lvl, 6, 2);
            head.addView(lvl);
            a.pc.gap(head, 6);
            String title = (e.hostName.isEmpty() ? "" : e.hostName + " · ") + e.message;
            a.grow(head, a.pc.line(title, 14, a.INK, true));
            if (e.repeatCount > 1) {
              head.addView(a.pc.line("×" + e.repeatCount, 12, a.subtle, true));
            }
            a.fill(card, head);
            if (!e.detail.isEmpty()) {
              TextView det = a.text(e.detail, 12, a.MUTED, false);
              det.setTypeface(Typeface.MONOSPACE);
              a.fill(card, det);
            }
            a.fill(
                card,
                a.pc.line(
                    Instant.ofEpochMilli(e.ts).toString().replace('T', ' ').replace("Z", " UTC"),
                    11,
                    a.subtle,
                    false));
          }
        };

    a.pc.segment(
        root,
        new String[] {a.tr("全部", "All"), a.tr("仅错误", "Errors")},
        0,
        i -> {
          errorsOnly[0] = i == 1;
          render[0].run();
        });
    a.gap(root, 10);
    LinearLayout actions = a.row();
    a.grow(
        actions,
        a.button(
            a.tr("复制诊断日志", "Copy report"),
            a.TINT,
            a.BLUE,
            () -> {
              String report =
                  a.connLog.exportReport(
                      appVersion(),
                      a.remote == null ? "disconnected" : a.remote.transport,
                      null);
              a.reader.copy(report);
            }));
    a.pc.gap(actions, 8);
    a.grow(
        actions,
        a.button(
            a.tr("清空日志", "Clear"),
            a.well,
            a.RED,
            () ->
                a.controls.confirm(
                    a.tr("清空所有连接日志？", "Clear all connection logs?"),
                    "",
                    () -> {
                      a.connLog.clear(null);
                      a.saveConnLog();
                      render[0].run();
                    })));
    a.fill(root, actions);
    a.gap(root, 10);
    a.fill(root, listBox);
    render[0].run();
    a.controls.sheet(a.tr("连接日志", "Connection Logs"), root);
  }

  // 3. App Update Reminder
  String appVersion() {
    try {
      return a.getPackageManager().getPackageInfo(a.getPackageName(), 0).versionName;
    } catch (Exception e) {
      return "0.1.1";
    }
  }

  void checkUpdatesIfDue() {
    if (a.demo() || checkingUpdate) return;
    if (!updateState.isDue(System.currentTimeMillis())) return;
    checkUpdates(false);
  }

  void checkUpdates(boolean manual) {
    if (checkingUpdate) {
      if (manual) a.toast(a.tr("正在检查更新…", "Checking for updates…"));
      return;
    }
    checkingUpdate = true;
    if (manual) a.toast(a.tr("正在检查更新…", "Checking for updates…"));
    String installed = appVersion();
    probePool.execute(
        () -> {
          AppUpdater.ReleaseInfo found = null;
          Exception err = null;
          try {
            found = AppUpdater.fetchLatest(installed);
          } catch (Exception e) {
            err = e;
          }
          AppUpdater.ReleaseInfo finalFound = found;
          Exception finalErr = err;
          a.ui.post(
              () -> {
                checkingUpdate = false;
                if (finalErr != null) {
                  if (manual)
                    a.toast(a.tr("检查更新失败，请稍后重试", "Update check failed, please retry later"));
                  return;
                }
                updateState.lastCheckedAt = System.currentTimeMillis();
                if (finalFound != null) {
                  updateState.latestVersion = finalFound.version;
                  updateState.latestUrl = finalFound.pageUrl;
                  saveUpdateState();
                  if (manual) {
                    a.controls.confirm(
                        a.tr("发现新版本 v" + finalFound.version, "Update available: v" + finalFound.version),
                        a.tr("当前版本为 v" + installed + "，是否前往下载页更新？",
                            "Installed: v" + installed + ". Open download page?"),
                        () -> openUpdateUrl(finalFound.pageUrl));
                  } else if (a.session == null) {
                    a.home(false);
                  }
                } else {
                  updateState.latestVersion = "";
                  updateState.latestUrl = "";
                  saveUpdateState();
                  if (manual) {
                    a.toast(a.tr("当前已是最新版本 (v" + installed + ")", "Up to date (v" + installed + ")"));
                  }
                }
              });
        });
  }

  void renderUpdateBanner(LinearLayout target) {
    AppUpdater.ReleaseInfo rel = updateState.undismissed(appVersion());
    if (rel == null) return;
    LinearLayout card = a.card(target);
    card.setBackground(a.pc.surface(a.TINT, 14));
    LinearLayout row = a.row();
    a.grow(
        row,
        a.pc.line(
            a.tr("发现新版本 v" + rel.version, "Update available: v" + rel.version),
            15,
            a.INK,
            true));
    row.addView(
        a.button(
            a.tr("更新", "Update"), a.BLUE, a.WHITE, () -> openUpdateUrl(rel.pageUrl)));
    a.pc.gap(row, 6);
    row.addView(
        a.button(
            a.tr("忽略", "Dismiss"),
            Color.TRANSPARENT,
            a.MUTED,
            () -> {
              updateState.dismissedVersion = rel.version;
              saveUpdateState();
              target.removeView(card);
            }));
    a.fill(card, row);
  }

  void openUpdateUrl(String url) {
    String target = AppUpdater.isSafeHttpsUrl(url) ? url : AppUpdater.DOWNLOAD_PAGE;
    try {
      a.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(target)));
    } catch (Exception e) {
      a.toast(a.tr("无法打开浏览器", "Cannot open browser"));
    }
  }

  // 4. Outbox Queue Viewer
  void openOutboxSheet() {
    LinearLayout root = a.column();
    LinearLayout listBox = a.column();
    a.fill(root, listBox);

    Runnable[] render = new Runnable[1];
    render[0] =
        () -> {
          listBox.removeAllViews();
          List<Outbox.QueuedMessage> items = a.outbox.forComputer(null);
          if (items.isEmpty()) {
            a.label(listBox, a.tr("当前没有排队待发送的消息", "No queued messages"));
            return;
          }
          if (a.remote != null && !a.demo()) {
            a.fill(
                listBox,
                a.button(
                    a.tr("立即发送当前电脑队列", "Send queued for this computer"),
                    a.BLUE,
                    a.WHITE,
                    () -> {
                      a.controls.close();
                      a.flushOutbox();
                    }));
            a.gap(listBox, 8);
          }
          for (Outbox.QueuedMessage m : items) {
            LinearLayout card = a.card(listBox);
            String host = m.computerId;
            JSONObject desk = a.computers.optJSONObject(m.computerId);
            if (desk != null) host = desk.optString("name", host);
            a.fill(card, a.text(m.text.isEmpty() ? a.tr("[仅附件]", "[Attachments only]") : m.text, 15, a.INK, false));
            String meta =
                host
                    + " · "
                    + a.pc.time(Instant.ofEpochMilli(m.createdAt).toString())
                    + (m.attachments.length() > 0
                        ? " · " + m.attachments.length() + a.tr(" 个附件", " attachments")
                        : "");
            a.label(card, meta);
            a.fill(
                card,
                a.button(
                    a.tr("移除", "Remove"),
                    a.well,
                    a.RED,
                    () -> {
                      a.outbox.remove(m.id);
                      a.saveOutbox();
                      render[0].run();
                    }));
          }
        };
    render[0].run();
    a.controls.sheet(a.tr("待发送队列", "Queued Messages"), root);
  }

  // 5. Terminal Font Size & Custom Keys Sheet
  int terminalFontPx() {
    int stored =
        a.getSharedPreferences("options", Context.MODE_PRIVATE)
            .getInt("termFontPx", TerminalPrefs.DEFAULT_FONT_PX);
    return TerminalPrefs.clampFontPx(stored);
  }

  void setTerminalFontPx(int px) {
    int clamped = TerminalPrefs.clampFontPx(px);
    a.getSharedPreferences("options", Context.MODE_PRIVATE)
        .edit()
        .putInt("termFontPx", clamped)
        .apply();
  }

  List<TerminalPrefs.CustomKey> customKeys() {
    String raw =
        a.getSharedPreferences("options", Context.MODE_PRIVATE).getString("termCustomKeys", "");
    return TerminalPrefs.parseKeys(raw);
  }

  void saveCustomKeys(List<TerminalPrefs.CustomKey> keys) {
    a.getSharedPreferences("options", Context.MODE_PRIVATE)
        .edit()
        .putString("termCustomKeys", TerminalPrefs.serializeKeys(keys))
        .apply();
  }

  void openTerminalPrefs(Runnable onApplied) {
    LinearLayout root = a.column();

    a.pc.section(root, a.tr("终端字号", "Terminal Font Size"));
    LinearLayout fontCard = a.card(root);
    LinearLayout fontRow = a.row();
    TextView sizeVal = a.pc.center(terminalFontPx() + " pt", 16, a.INK, true);
    fontRow.addView(
        a.button(
            "A−",
            a.well,
            a.INK,
            () -> {
              int next = TerminalPrefs.clampFontPx(terminalFontPx() - 1);
              setTerminalFontPx(next);
              sizeVal.setText(next + " pt");
              if (onApplied != null) onApplied.run();
            }));
    a.grow(fontRow, sizeVal);
    fontRow.addView(
        a.button(
            "A+",
            a.well,
            a.INK,
            () -> {
              int next = TerminalPrefs.clampFontPx(terminalFontPx() + 1);
              setTerminalFontPx(next);
              sizeVal.setText(next + " pt");
              if (onApplied != null) onApplied.run();
            }));
    a.fill(fontCard, fontRow);

    a.pc.section(root, a.tr("自定义按键", "Custom Accessory Keys"));
    LinearLayout keysBox = a.column();
    a.fill(root, keysBox);

    Runnable[] renderKeys = new Runnable[1];
    renderKeys[0] =
        () -> {
          keysBox.removeAllViews();
          List<TerminalPrefs.CustomKey> list = customKeys();
          if (list.isEmpty()) {
            a.label(keysBox, a.tr("尚未添加自定义键，可从预设添加或自定义命令", "No custom keys yet. Add from presets or create your own."));
          } else {
            for (int i = 0; i < list.size(); i++) {
              int idx = i;
              TerminalPrefs.CustomKey k = list.get(i);
              LinearLayout row = a.row();
              a.pad(row, 4, 8);
              a.grow(
                  row,
                  a.pc.line(
                      k.label + (k.enter ? " ↵" : ""), 15, a.INK, true));
              row.addView(
                  a.button(
                      a.tr("删除", "Delete"),
                      a.well,
                      a.RED,
                      () -> {
                        List<TerminalPrefs.CustomKey> next = customKeys();
                        if (idx < next.size()) next.remove(idx);
                        saveCustomKeys(next);
                        renderKeys[0].run();
                        if (onApplied != null) onApplied.run();
                      }));
              a.fill(keysBox, row);
              a.pc.rule(keysBox, 4);
            }
          }
        };
    renderKeys[0].run();

    a.gap(root, 10);
    LinearLayout addRow = a.row();
    a.grow(
        addRow,
        a.button(
            a.tr("添加预设按键", "Add preset"),
            a.TINT,
            a.BLUE,
            () -> {
              List<TerminalPrefs.CustomKey> presets = TerminalPrefs.presets();
              List<String> labels = new ArrayList<>();
              for (TerminalPrefs.CustomKey p : presets) labels.add(p.label);
              a.controls.select(
                  a.tr("选择预设按键", "Choose preset key"),
                  labels,
                  i -> {
                    List<TerminalPrefs.CustomKey> next = customKeys();
                    TerminalPrefs.CustomKey p = presets.get(i);
                    next.add(
                        new TerminalPrefs.CustomKey(
                            UUID.randomUUID().toString(), p.label, p.bytes, p.enter, true));
                    saveCustomKeys(next);
                    renderKeys[0].run();
                    if (onApplied != null) onApplied.run();
                  });
            }));
    a.pc.gap(addRow, 8);
    a.grow(
        addRow,
        a.button(
            a.tr("新建自定义键", "New custom key"),
            a.well,
            a.BLUE,
            () -> showAddCustomKeyDialog(() -> {
              renderKeys[0].run();
              if (onApplied != null) onApplied.run();
            })));
    a.fill(root, addRow);

    a.controls.sheet(a.tr("终端设置", "Terminal Settings"), root);
  }

  private void showAddCustomKeyDialog(Runnable onSaved) {
    LinearLayout form = a.column();
    a.pad(form, 18, 12);
    EditText labelEdit = a.editor(a.tr("按键名称（如 Ctrl+D 或 git status）", "Label (e.g. Ctrl+D or git status)"));
    labelEdit.setSingleLine();
    EditText specEdit = a.editor(a.tr("发送内容（支持 ^D、\\e、\\t、\\r、\\x03）", "Bytes/text (supports ^D, \\e, \\t, \\r, \\x03)"));
    specEdit.setSingleLine();
    CheckBox enterBox = new CheckBox(a);
    enterBox.setText(a.tr("自动附加回车 (Enter)", "Append Enter"));
    enterBox.setTextColor(a.INK);
    a.fill(form, labelEdit);
    a.gap(form, 8);
    a.fill(form, specEdit);
    a.gap(form, 8);
    a.fill(form, enterBox);

    android.app.AlertDialog d =
        a.controls.show(
            new android.app.AlertDialog.Builder(a)
                .setTitle(a.tr("新建自定义键", "New custom key"))
                .setView(form)
                .setNegativeButton(a.tr("取消", "Cancel"), null)
                .setPositiveButton(a.tr("保存", "Save"), null));
    d.getButton(android.app.AlertDialog.BUTTON_POSITIVE)
        .setOnClickListener(
            v -> {
              String label = labelEdit.getText().toString().trim();
              String bytes = TerminalPrefs.decodeKeySpec(specEdit.getText().toString());
              boolean enter = enterBox.isChecked();
              if (label.isEmpty() || (bytes.isEmpty() && !enter)) {
                a.toast(a.tr("请填写按键名称和发送内容", "Enter label and key bytes"));
                return;
              }
              List<TerminalPrefs.CustomKey> next = customKeys();
              next.add(
                  new TerminalPrefs.CustomKey(
                      UUID.randomUUID().toString(), label, bytes, enter, true));
              saveCustomKeys(next);
              d.dismiss();
              if (onSaved != null) onSaved.run();
            });
  }
}
