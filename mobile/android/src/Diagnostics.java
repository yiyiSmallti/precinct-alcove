package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.content.*;
import android.content.pm.*;
import android.net.*;
import android.widget.*;
import java.security.MessageDigest;
import java.util.*;
import java.util.concurrent.*;
import org.json.*;

// What is not about one conversation: every paired computer at a glance, the
// connection log, and whether a newer app is out.
final class Diagnostics {
  private final MainActivity a;
  private final ExecutorService jobs = Executors.newFixedThreadPool(3);
  // Counts seen in this run, by computer. An absent one has not answered.
  private final Map<String, JSONObject> seen = new HashMap<>();
  private final Set<String> asking = new HashSet<>(), away = new HashSet<>();
  private final AppUpdater.State update;
  private boolean checking;
  private AppUpdater.Channel channel;

  Diagnostics(MainActivity a) {
    this.a = a;
    update = new AppUpdater.State();
  }

  void close() {
    jobs.shutdownNow();
  }

  void seen(JSONObject snapshot) {
    if (a.demo()) return;
    seen.put(a.computer(), Rules.summary(snapshot));
    away.remove(a.computer());
  }

  void computers() {
    LinearLayout box = a.column();
    Runnable draw = () -> draw(box);
    ask(draw);
    draw.run();
    a.controls.page(tr("所有电脑"), box, null);
  }

  private List<JSONObject> paired() {
    List<JSONObject> list = new ArrayList<>();
    for (Iterator<String> it = a.computers.keys(); it.hasNext(); ) {
      JSONObject c = a.computers.optJSONObject(it.next());
      if (c != null) list.add(c);
    }
    list.sort(Comparator.comparing(c -> c.optString("name")));
    return list;
  }

  private boolean current(JSONObject c) {
    return a.remote != null && !a.demo() && c.optString("id").equals(a.computer());
  }

  private void ask(Runnable draw) {
    JSONObject phone = a.phone;
    String name = a.phoneName();
    if (phone == null) return;
    for (JSONObject c : paired()) {
      String id = c.optString("id");
      if (current(c) || !asking.add(id)) continue;
      jobs.execute(
          () -> {
            JSONObject found = null;
            try (Remote r = Remote.connect(c, phone, name)) {
              r.start(() -> {}, () -> {});
              found = Rules.summary(r.call("snapshot", null));
            } catch (Exception ignored) {
              // The connection log has the reason.
            }
            JSONObject result = found;
            a.ui.post(
                () -> {
                  asking.remove(id);
                  if (result == null) away.add(id);
                  else {
                    away.remove(id);
                    seen.put(id, result);
                  }
                  draw.run();
                });
          });
    }
  }

  private void draw(LinearLayout box) {
    box.removeAllViews();
    int online = 0, projects = 0, sessions = 0, running = 0, waiting = 0;
    List<JSONObject> list = paired();
    for (JSONObject c : list) {
      String id = c.optString("id");
      JSONObject s = seen.get(id);
      if (s == null || away.contains(id) || asking.contains(id)) continue;
      online++;
      projects += s.optInt("projects");
      sessions += s.optInt("sessions");
      running += s.optInt("running");
      waiting += s.optInt("waiting");
    }
    LinearLayout total = a.card(box);
    LinearLayout head = a.row();
    a.grow(head, a.pc.line(tr("%d / %d 台在线", online, list.size()), 17, a.INK, true));
    head.addView(
        a.button(
            tr("刷新"),
            a.TINT,
            a.BLUE,
            () -> {
              ask(() -> draw(box));
              draw(box);
            }));
    a.fill(total, head);
    a.label(total, tr("%d 个项目 · %d 个会话", projects, sessions));
    a.label(total, tr("%d 进行中 · %d 待处理", running, waiting));
    for (JSONObject c : list) {
      String id = c.optString("id");
      JSONObject s = seen.get(id);
      boolean busy = asking.contains(id), off = away.contains(id), here = current(c);
      LinearLayout card = a.card(box);
      if (!here)
        a.action(
            card,
            a.WHITE,
            () -> {
              a.controls.close();
              a.selectComputer(c);
            });
      LinearLayout top = a.row();
      top.addView(
          a.pc.quiet(a.pc.line("●", 13, busy || off || s == null ? a.subtle : a.GREEN, true)));
      a.pc.gap(top, 8);
      a.grow(top, a.pc.line(c.optString("name"), 16, a.INK, true));
      top.addView(a.pc.line(here ? tr("正在使用") : tr("连接") + " 〉", 13, a.BLUE, false));
      a.fill(card, top);
      if (busy) a.label(card, tr("正在连接"));
      else if (off || s == null) a.label(card, tr("离线"));
      else {
        a.label(card, tr("%d 个项目 · %d 个会话", s.optInt("projects"), s.optInt("sessions")));
        a.label(card, tr("%d 进行中 · %d 待处理", s.optInt("running"), s.optInt("waiting")));
      }
      int queued = a.mail.box.count(id);
      if (queued > 0) a.label(card, tr("%d 条消息待发送", queued));
    }
  }

  void logs() {
    LinearLayout root = a.column(), list = a.column(), tabs = a.column();
    boolean[] failures = {false};
    Runnable[] draw = new Runnable[1];
    draw[0] =
        () -> {
          tabs.removeAllViews();
          a.pc.segment(
              tabs,
              new String[] {tr("全部"), tr("只看失败")},
              failures[0] ? 1 : 0,
              i -> {
                failures[0] = i == 1;
                draw[0].run();
              });
          list.removeAllViews();
          List<ConnectionLog.Entry> entries = ConnectionLog.shared.list(failures[0]);
          if (entries.isEmpty()) a.label(list, tr("暂无记录"));
          for (ConnectionLog.Entry e : entries) {
            LinearLayout line = a.column();
            a.pad(line, 0, 8);
            boolean good = e.code.equals(ConnectionLog.CONNECTED);
            a.fill(
                line,
                a.pc.line(
                    e.label() + (e.times > 1 ? " ×" + e.times : ""),
                    15,
                    good ? a.GREEN : e.failure() ? a.RED : a.INK,
                    true));
            a.label(line, ConnectionLog.time(e.at) + " · " + e.name);
            if (!e.detail.isEmpty()) {
              TextView detail = a.text(e.detail, 12, a.subtle, false);
              detail.setTypeface(android.graphics.Typeface.MONOSPACE);
              detail.setTextIsSelectable(true);
              a.fill(line, detail);
            }
            a.fill(list, line);
            a.pc.rule(list, 0);
          }
        };
    draw[0].run();
    a.fill(root, tabs);
    a.label(root, tr("只保存在内存里，关闭应用后清空。复制的内容含电脑地址，分享前请留意。"));
    LinearLayout actions = a.row();
    a.grow(
        actions,
        a.button(
            tr("复制"), a.TINT, a.BLUE, () -> a.reader.copy(ConnectionLog.shared.report(version()))));
    a.pc.gap(actions, 8);
    a.grow(
        actions,
        a.button(
            tr("清空"),
            a.well,
            a.RED,
            () ->
                a.controls.confirm(
                    tr("清空连接日志？"),
                    "",
                    () -> {
                      ConnectionLog.shared.clear();
                      draw[0].run();
                    })));
    a.fill(root, actions);
    a.fill(root, list);
    a.controls.page(tr("连接日志"), root, null);
  }

  String lastCheck() {
    long at = stored().lastCheckedAt;
    return at <= 0
        ? ""
        : tr("上次检查 %s", Strings.ago(Math.max(0, System.currentTimeMillis() - at) / 60000));
  }

  // Asks every paired computer the way connecting does, then says what to try.
  void check(LinearLayout found, TextView go) {
    ConnectivityManager net = a.getSystemService(ConnectivityManager.class);
    NetworkCapabilities link = net.getNetworkCapabilities(net.getActiveNetwork());
    boolean network = link != null,
        vpn = network && link.hasTransport(NetworkCapabilities.TRANSPORT_VPN),
        // Under a VPN the connection beneath is not told, so the advice covers both.
        wifi =
            network
                && (link.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
                    || link.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET));
    found.removeAllViews();
    a.gap(found, 8);
    result(
        found,
        network,
        tr("手机网络"),
        !network ? tr("没有联网") : vpn ? "VPN" : wifi ? "Wi-Fi" : tr("移动数据"));
    JSONObject phone = a.phone;
    List<JSONObject> list = phone == null ? new ArrayList<>() : paired();
    if (list.isEmpty()) {
      result(found, false, tr("已配对的电脑"), tr("还没有，先在电脑上生成配对码"));
      if (!network) advice(found, Checkup.causes(false, false, false, 0, 0, 0));
      return;
    }
    go.setEnabled(false);
    go.setText(tr("正在排查…"));
    int[] left = {list.size()}, online = {0}, away = {0}, refused = {0};
    Runnable one =
        () -> {
          if (--left[0] > 0) return;
          go.setEnabled(true);
          go.setText(tr("重新排查"));
          advice(found, Checkup.causes(network, wifi, vpn, online[0], away[0], refused[0]));
        };
    String name = a.phoneName();
    for (JSONObject c : list) {
      if (current(c)) {
        online[0]++;
        result(found, true, c.optString("name"), a.controls.transport());
        one.run();
        continue;
      }
      jobs.execute(
          () -> {
            String how = null, why = "";
            boolean no = false;
            try (Remote r = Remote.connect(c, phone, name)) {
              how = r.transport;
            } catch (Exception e) {
              no = e instanceof Remote.RefusedException;
              why = a.error(e);
            }
            String transport = how, reason = why;
            boolean turned = no;
            a.ui.post(
                () -> {
                  if (transport != null) {
                    online[0]++;
                    if (c.optString("id").equals(a.computer())) a.reconnect();
                  } else if (turned) refused[0]++;
                  else away[0]++;
                  result(
                      found,
                      transport != null,
                      c.optString("name"),
                      transport == null ? reason : Controls.transport(transport));
                  one.run();
                });
          });
    }
  }

  private void result(LinearLayout box, boolean good, String title, String detail) {
    LinearLayout line = a.row(), words = a.column();
    a.pad(line, 2, 6);
    TextView mark = a.pc.line(good ? "✓" : "✕", 16, good ? a.GREEN : a.RED, true);
    mark.setContentDescription(good ? tr("正常") : tr("有问题"));
    line.addView(mark, a.dp(24), -2);
    a.fill(words, a.pc.line(title, 15, a.INK, true));
    a.fill(words, a.text(detail, 13, a.subtle, false));
    a.grow(line, words);
    a.fill(box, line);
  }

  private void advice(LinearLayout box, List<String> causes) {
    a.gap(box, 6);
    if (causes.isEmpty()) {
      a.label(box, tr("没有发现问题。"));
      return;
    }
    a.label(box, tr("可以按顺序试试："));
    for (String cause : causes)
      a.controls.row(box, Checkup.title(cause), "", "", () -> a.settings.steps(cause));
  }

  // Android 8 has no SigningInfo. GET_SIGNATURES also returns the original
  // signer after key rotation, which is what identifies the update channel.
  @SuppressWarnings("deprecation")
  AppUpdater.Channel channel() {
    if (channel != null) return channel;
    try {
      PackageInfo info =
          a.getPackageManager().getPackageInfo(a.getPackageName(), PackageManager.GET_SIGNATURES);
      if (info.signatures != null && info.signatures.length == 1) {
        byte[] digest = MessageDigest.getInstance("SHA-256").digest(info.signatures[0].toByteArray());
        StringBuilder hex = new StringBuilder();
        for (byte b : digest) hex.append(String.format(Locale.ROOT, "%02x", b));
        channel = AppUpdater.Channel.forSigner(hex.toString());
      }
    } catch (Exception ignored) {
      // An unknown signature must not lead to an incompatible download.
    }
    if (channel == null) channel = AppUpdater.Channel.LOCAL;
    return channel;
  }

  String version() {
    try {
      return a.getPackageManager().getPackageInfo(a.getPackageName(), 0).versionName;
    } catch (Exception e) {
      return "";
    }
  }

  private SharedPreferences prefs() {
    return a.getSharedPreferences("options", 0);
  }

  private AppUpdater.State stored() {
    AppUpdater.State s =
        AppUpdater.State.fromJson(prefs().getString("update." + channel().name(), ""));
    s.failedAt = update.failedAt;
    return s;
  }

  private void store(AppUpdater.State s) {
    prefs().edit().putString("update." + channel().name(), s.toJson().toString()).apply();
  }

  // Asks GitHub's public release list once a day. Nothing about the phone or the
  // paired computers is in the request.
  void checkUpdate(boolean asked) {
    String installed = version();
    AppUpdater.Channel source = channel();
    if (checking || installed.isEmpty() || source == AppUpdater.Channel.LOCAL) return;
    if (!asked && !stored().isDue(System.currentTimeMillis())) return;
    checking = true;
    if (asked) a.toast(tr("正在检查更新…"));
    jobs.execute(
        () -> {
          AppUpdater.ReleaseInfo found = null;
          boolean failed = false;
          try {
            found = AppUpdater.fetchLatest(source, installed);
          } catch (Exception e) {
            failed = true;
          }
          AppUpdater.ReleaseInfo release = found;
          boolean missed = failed;
          a.ui.post(
              () -> {
                checking = false;
                if (missed) {
                  update.failedAt = System.currentTimeMillis();
                  if (asked) a.toast(tr("无法检查更新，请稍后再试"));
                  return;
                }
                AppUpdater.State s = stored();
                s.lastCheckedAt = System.currentTimeMillis();
                s.latestVersion = release == null ? "" : release.version;
                store(s);
                if (asked)
                  if (release == null) a.toast(tr("已是最新版本"));
                  else
                    a.controls.confirm(
                        tr("有新版本 %s", release.version),
                        tr("在浏览器中打开下载页。下载后直接覆盖安装，配对记录会保留。"),
                        () -> a.links.outside(release.pageUrl));
                else if (release != null && a.state.has("role") && a.session == null) a.home(false);
              });
        });
  }

  void updateNotice(LinearLayout box) {
    AppUpdater.ReleaseInfo release = stored().undismissed(channel(), version());
    if (release == null) return;
    LinearLayout row = a.row();
    a.pad(row, 14, 2);
    row.setBackground(a.shape(a.TINT, 13));
    a.grow(row, a.pc.line(tr("有新版本 %s", release.version), 14, a.INK, true));
    row.addView(
        a.button(
            tr("下载"),
            android.graphics.Color.TRANSPARENT,
            a.BLUE,
            () -> a.links.outside(release.pageUrl)));
    row.addView(
        a.button(
            tr("忽略"),
            android.graphics.Color.TRANSPARENT,
            a.MUTED,
            () -> {
              AppUpdater.State s = stored();
              s.dismissedVersion = release.version;
              store(s);
              box.removeView(row);
            }));
    a.fill(box, row);
    a.gap(box, 10);
  }
}
