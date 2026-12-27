package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.rows;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.graphics.Color;
import android.graphics.Typeface;
import android.widget.*;
import java.util.*;
import java.util.concurrent.*;
import org.json.*;

// How the screen gets to its computer and what it reads from it: pairing, the
// first connection, a direct way instead of a relay, trying again, and asking
// for what an event made stale. Link has the connection itself, which may go on
// without the screen.
final class Connection implements Link.Screen {
  private final MainActivity a;
  private final Link link;
  private Future<?> dialing;
  boolean connecting;
  private boolean loading, scheduled, fresh, ended;
  // What is asked for next, as Needs has it.
  private int wanted;
  private int retries;
  // The project list as it is on screen.
  private String drawn = "", known = "";
  private LinearLayout bar;
  // Made on another thread and not yet taken. A screen that goes away closes them.
  private final Set<Remote> spare = ConcurrentHashMap.newKeySet();
  private final Runnable retry = this::reconnect;
  private final Runnable reload =
      () -> {
        scheduled = false;
        refresh(Needs.NOTHING, false);
      };

  Connection(MainActivity a) {
    this.a = a;
    link = Link.get(a);
    link.show(this);
  }

  // Link.Screen.

  @Override
  public boolean visible() {
    return a.visible;
  }

  @Override
  public void push(Remote owner, String method, JSONObject p) {
    if (method.startsWith("remote.screen.")) {
      a.remoteDesktop.frame(owner, method, p);
      return;
    }
    if (method.equals("remote.terminal.frame")) {
      a.mirror.frame(owner, p);
      return;
    }
    a.ui.post(
        () -> {
          if (a.remote != owner) return;
          if (method.equals("remote.event")) {
            a.workspace.event(p);
            a.conversation.event(p);
          }
          // A group's messages, pause or reply moved on the desktop: the
          // open page reads them again now, ahead of the next snapshot.
          if (method.equals("remote.stateChanged") && "rooms".equals(p.optString("reason")))
            a.loadRooms();
          need(Needs.of(method, p, a.project, a.session), Needs.SOON);
        });
  }

  @Override
  public void lost(Remote r) {
    if (a.remote == r) lost();
  }

  // The app comes to the front, leaves it, and goes away.

  void front() {
    link.front(true);
    if (a.demo()) return;
    Remote kept = a.offline ? link.kept(a.desktop) : null;
    if (kept != null) adopt(kept, false);
    else if (a.offline) {
      retries = 0;
      reconnect();
    } else if (a.remote != null && !connecting) {
      refresh(Needs.ALL, false);
      seekDirect(a.remote);
    }
  }

  void away() {
    a.ui.removeCallbacks(retry);
    a.ui.removeCallbacks(reload);
    scheduled = false;
    link.front(false);
  }

  void end() {
    ended = true;
    a.generation++;
    seeking++;
    if (dialing != null) dialing.cancel(true);
    for (Remote r : spare) r.close();
    if (a.demo()) a.remote.close();
    // Kept for the alerts, or closed.
    link.leave(this);
    a.remote = null;
  }

  private void hand(Remote r, Runnable then) {
    spare.add(r);
    a.ui.post(
        () -> {
          if (spare.remove(r)) then.run();
        });
    if (ended) r.close();
  }

  // The first connection.

  void connect(String raw) {
    if (raw != null && Demo.CODE.equals(raw.trim())) {
      try {
        a.realDesktop = a.desktop;
        link.drop();
        a.remote = new Remote(new Demo());
        a.desktop = a.remote.desktop;
        refresh(Needs.ALL, true);
      } catch (Exception e) {
        a.toast(a.error(e));
      }
      return;
    }
    if (connecting) return;
    Remote kept = raw == null ? link.kept(a.desktop) : null;
    JSONObject saved = raw == null && a.desktop != null ? a.cache.load(a.desktop) : null;
    if (saved != null) {
      // The projects are known, so writing can start while the computer is called.
      a.generation++;
      a.offline = true;
      a.retrying = fresh = false;
      retries = 0;
      a.state = a.conversation.saved(saved);
      a.home(true);
      a.opening.go();
      if (kept != null) adopt(kept, false);
      else reconnect();
      return;
    }
    final JSONObject target, identity = a.phone == null ? Remote.identity() : a.phone;
    try {
      target = raw == null ? a.desktop : Remote.invite(raw);
    } catch (Exception e) {
      a.toast(a.error(e));
      return;
    }
    connecting = true;
    int attempt = ++a.generation;
    if (kept != null) {
      a.remote = kept;
      accepted(kept, identity);
      return;
    }
    if (raw == null) a.welcome("");
    else {
      a.page();
      a.title(tr("正在连接"));
      a.label(a.body, tr("正在核验电脑身份…"));
      a.fill(a.body, a.button(tr("取消"), a.WHITE, a.BLUE, () -> a.disconnect("")));
    }
    dialing =
        a.io.submit(
            () -> {
              try {
                Remote r = Remote.connect(target, identity, a.phoneName());
                hand(
                    r,
                    () -> {
                      if (attempt != a.generation) {
                        r.close();
                        return;
                      }
                      a.remote = r;
                      if (raw == null) accepted(r, identity);
                      else compare(r, identity);
                    });
              } catch (Exception e) {
                a.ui.post(
                    () -> {
                      if (attempt == a.generation) a.disconnect(a.error(e));
                    });
              }
            });
  }

  private void compare(Remote r, JSONObject identity) {
    a.page();
    a.root.setBackgroundColor(a.BG);
    a.gap(a.body, 38);
    a.body.addView(a.pc.indexAvatar(64));
    a.gap(a.body, 16);
    TextView heading = a.text(tr("核对安全码"), 28, a.INK, true);
    a.pc.heading(heading);
    a.fill(a.body, heading);
    a.gap(a.body, 12);
    a.label(a.body, tr("在电脑「设置 › 设备」中找到这部手机，确认两端显示的安全码完全一致。"));
    LinearLayout card = a.card(a.body);
    a.label(card, r.desktop.optString("name"));
    TextView safety = a.text(r.safety, 22, a.INK, true);
    safety.setTypeface(Typeface.MONOSPACE);
    a.fill(card, safety);
    a.pad(a.bottom, 20, 10);
    a.fill(a.bottom, a.button(tr("一致，开始使用"), a.BLUE, a.WHITE, () -> accepted(r, identity)));
    a.fill(
        a.bottom,
        a.button(
            tr("不一致，取消配对"),
            a.BG,
            a.RED,
            () -> a.disconnect(tr("已断开，请在电脑的设备列表移除本次配对。"))));
  }

  private void accepted(Remote r, JSONObject identity) {
    try {
      a.computers.put(r.desktop.getString("id"), r.desktop);
    } catch (Exception e) {
      a.disconnect(a.error(e));
      return;
    }
    if (!a.saveDevice(identity, r.desktop, a.computers, a.account)) {
      a.disconnect(tr("无法保存配对"));
      return;
    }
    connecting = false;
    a.page();
    a.title(tr("正在同步"));
    a.label(a.body, tr("正在获取项目和会话…"));
    listen(r);
    refresh(Needs.ALL, true);
  }

  private void listen(Remote r) {
    fresh = false;
    if (link.kept(a.desktop) != r) {
      link.watch(r);
      link.use(r, a.phone);
    }
    seekDirect(r);
  }

  // Seconds before each try for a direct way while on a relay, as on iOS
  // (Connector.directRetries). Then the relay stays until the next connection.
  private static final long[] SEEK = {3, 15, 60, 180};
  private int seeking;

  private void seekDirect(Remote r) {
    int seek = ++seeking;
    if (r.relayed()) seekDirect(r, seek, 0);
  }

  private void seekDirect(Remote r, int seek, int turn) {
    if (turn == SEEK.length) return;
    a.ui.postDelayed(
        () -> {
          // Coming back to the front starts over.
          if (a.remote != r || seek != seeking || !a.visible) return;
          JSONObject target = a.desktop, identity = a.phone;
          a.io.execute(
              () -> {
                try {
                  Remote direct = Remote.connectDirect(target, identity, a.phoneName());
                  hand(
                      direct,
                      () -> {
                        link.watch(direct);
                        takeOver(r, direct, seek, turn);
                      });
                } catch (Remote.RefusedException e) {
                  // The relayed session still works. Asking again changes nothing.
                } catch (Exception e) {
                  a.ui.post(() -> seekDirect(r, seek, turn + 1));
                }
              });
        },
        SEEK[turn] * 1000);
  }

  // The relayed session goes on until nothing sent over it waits for an answer,
  // so no action is cut off by the change.
  private void takeOver(Remote old, Remote direct, int seek, int turn) {
    spare.remove(direct);
    if (a.remote != old || seek != seeking) {
      direct.close();
      return;
    }
    if (!direct.alive()) {
      seekDirect(old, seek, turn + 1);
      return;
    }
    if (connecting || loading || a.waits() || !old.idle()) {
      spare.add(direct);
      a.ui.postDelayed(() -> takeOver(old, direct, seek, turn), 200);
      return;
    }
    try {
      a.computers.put(direct.desktop.getString("id"), direct.desktop);
    } catch (JSONException ignored) {
    }
    a.remote = direct;
    a.desktop = direct.desktop;
    seeking++;
    a.saveDevice(a.phone, a.desktop, a.computers, a.account);
    link.use(direct, a.phone);
    a.mirror.moved();
    a.remoteDesktop.moved();
    refresh(Needs.ALL, false);
    retire(old);
  }

  // A caller may have picked the old session up just before the change.
  private void retire(Remote old) {
    spare.add(old);
    a.ui.postDelayed(
        () -> {
          if (old.alive() && !old.idle()) retire(old);
          else {
            spare.remove(old);
            old.close();
          }
        },
        5000);
  }

  // Nothing on screen goes away: an unsent message or a half-edited file would
  // go with it. Try again by itself while the app is in front. Behind it, Link
  // does while the alerts are on.
  private void lost() {
    if (!a.state.has("role")) {
      a.disconnect(tr("与电脑的连接已断开，请重连后确认任务状态。"));
      return;
    }
    a.mirror.close();
    if (a.visible)
      a.toast(a.unsure() ? tr("连接中断，重连后请确认刚才的操作是否完成") : tr("与电脑的连接已断开，正在重连"));
    a.remote.close();
    a.remote = null;
    a.offline = true;
    a.remoteDesktop.lost();
    fresh = loading = false;
    wanted = Needs.NOTHING;
    a.cutOff();
    a.conversation.lost();
    retries = 0;
    updateLink();
    if (a.updateSend != null) a.updateSend.run();
    if (a.visible) a.ui.postDelayed(retry, 1500);
  }

  void now() {
    retries = 0;
    reconnect();
  }

  void reconnect() {
    a.ui.removeCallbacks(retry);
    if (!a.offline || a.retrying) return;
    a.retrying = true;
    updateLink();
    int attempt = ++a.generation;
    JSONObject target = a.desktop, identity = a.phone;
    dialing =
        a.io.submit(
            () -> {
              try {
                Remote r = Remote.connect(target, identity, a.phoneName());
                hand(
                    r,
                    () -> {
                      if (attempt != a.generation || !a.offline) r.close();
                      else adopt(r, true);
                    });
              } catch (Exception e) {
                a.ui.post(
                    () -> {
                      if (attempt != a.generation) return;
                      a.retrying = false;
                      if (e instanceof Remote.RefusedException) {
                        a.disconnect(a.error(e));
                        return;
                      }
                      updateLink();
                      if (a.visible) a.ui.postDelayed(retry, Needs.retry(retries++, true));
                    });
              }
            });
  }

  // r is a new connection, or the one kept while the screen was away.
  private void adopt(Remote r, boolean made) {
    a.generation++;
    a.ui.removeCallbacks(retry);
    if (!made && dialing != null) dialing.cancel(true);
    a.offline = a.retrying = false;
    try {
      a.computers.put(r.desktop.getString("id"), r.desktop);
    } catch (Exception ignored) {
    }
    a.saveDevice(a.phone, r.desktop, a.computers, a.account);
    a.remote = r;
    listen(r);
    updateLink();
    if (a.updateSend != null) a.updateSend.run();
    a.conversation.back();
    a.remoteDesktop.back();
    refresh(Needs.ALL, false);
  }

  void disconnect() {
    a.generation++;
    seeking++;
    if (dialing != null) dialing.cancel(true);
    a.offline = a.retrying = fresh = loading = connecting = scheduled = false;
    wanted = Needs.NOTHING;
    drawn = known = "";
    a.ui.removeCallbacks(retry);
    a.ui.removeCallbacks(reload);
    link.drop();
    if (a.remote != null) a.remote.close();
    a.remote = null;
  }

  void bind(LinearLayout target) {
    bar = target;
    bar.setAccessibilityLiveRegion(android.view.View.ACCESSIBILITY_LIVE_REGION_POLITE);
    updateLink();
  }

  private void updateLink() {
    a.settings.linked();
    if (bar == null) return;
    bar.removeAllViews();
    if (!a.offline) return;
    LinearLayout row = a.row();
    a.pad(row, 16, 4);
    row.setBackgroundColor(a.pc.tint(a.waitColor));
    a.grow(
        row,
        a.pc.line(
            a.retrying ? tr("正在重新连接…") : tr("电脑离线 · 消息会留在手机，连上后发送"), 13, a.INK, true));
    if (!a.retrying)
      row.addView(a.button(tr("重连"), Color.TRANSPARENT, a.BLUE, this::now));
    a.fill(bar, row);
  }

  // What the computer has.

  boolean synced() {
    return fresh;
  }

  // Asks for what within wait, with whatever else is wanted by then.
  void need(int what, long wait) {
    if (what == Needs.NOTHING) return;
    wanted |= what;
    if (!a.visible || scheduled) return;
    scheduled = true;
    a.ui.postDelayed(reload, wait);
  }

  // Only what is new since the last answer comes over the connection.
  void refresh(int what, boolean manual) {
    if (a.remote == null || connecting) return;
    wanted |= what;
    if (loading || wanted == Needs.NOTHING) return;
    Remote r = a.remote;
    boolean state = (wanted & Needs.STATE) != 0 || !fresh;
    String wid = a.project, sid = a.session;
    Transcript chat =
        (wanted & Needs.CHAT) == 0 || sid == null || sid.isEmpty()
            ? null
            : a.conversation.transcript;
    wanted = Needs.NOTHING;
    if (!state && chat == null) return;
    loading = true;
    JSONObject ask = chat == null ? null : chat.ask(wid, sid);
    boolean first = !fresh, full = a.full();
    ContactFaces.Photos photos = state ? new ContactFaces.Photos(a.state, r.desktop.optString("id")) : null;
    a.io.execute(
        () -> {
          try {
            JSONObject snap = photos == null ? null : r.call("snapshot", photos.request());
            if (snap != null) photos.restore(snap);
            boolean mayWrite = snap != null && "full".equals(snap.optString("role"));
            Capabilities found =
                snap == null || r.transport.equals("demo") || !first && mayWrite == full
                    ? null
                    : Capabilities.probe(r::call, mayWrite);
            String print = snap == null ? null : print(snap);
            JSONObject history = null;
            Exception problem = null;
            if (ask != null)
              try {
                history = r.call("transcript.get", ask);
              } catch (Remote.RpcException e) {
                problem = e;
              }
            JSONObject answer = history;
            Exception refused = problem;
            a.ui.post(
                () -> {
                  if (a.remote != r) return;
                  loading = false;
                  if (found != null) a.can = found;
                  if (snap != null) take(snap, print, manual);
                  // Taking it may have left the conversation.
                  if (chat != null && chat == a.conversation.transcript) {
                    if (answer != null) a.conversation.take(answer);
                    else {
                      chat.failed();
                      a.conversation.unread(a.error(refused));
                    }
                  }
                  a.mail.drain();
                  next();
                });
          } catch (Exception e) {
            a.ui.post(
                () -> {
                  if (a.remote != r) return;
                  loading = false;
                  if (chat != null) chat.failed();
                  if (!a.state.has("role")) {
                    a.disconnect(a.error(e));
                    return;
                  }
                  // A dead connection reports itself through lost().
                  if (e instanceof Remote.RpcException) a.toast(a.error(e));
                  next();
                });
          }
        });
  }

  private void next() {
    if (wanted != Needs.NOTHING && a.visible) need(wanted, 100);
  }

  // What the pages show of a state. Minutes, for the times beside the rows.
  private static String print(JSONObject snap) {
    Object at = snap.remove("capturedAt");
    String print = Rows.print(snap.toString()) + "@" + System.currentTimeMillis() / 60_000;
    try {
      snap.put("capturedAt", at);
    } catch (JSONException e) {
      throw new IllegalStateException(e);
    }
    return print;
  }

  private void take(JSONObject snap, String print, boolean manual) {
    boolean cached = a.cached(), first = !fresh;
    // A snapshot is the computer's whole state; the rooms read from the same
    // computer go with it, so the list keeps them until the next read.
    JSONArray rooms = Rooms.carryRooms(a.state, snap);
    a.state = snap;
    if (rooms != null)
      try {
        a.state.put("rooms", rooms);
      } catch (Exception ignored) {
      }
    fresh = true;
    remember(snap);
    a.workspace.botChanged();
    a.loadRooms();
    if (!a.demo()) link.seen(snap);
    a.controls.updateSignal();
    a.diagnostics.seen(snap);
    if (a.session != null) a.conversation.render();
    else if (manual || first || cached || !print.equals(drawn))
      drawn = a.home(manual) ? print : "";
    a.opening.go();
  }

  // What the next start without the computer needs.
  private void remember(JSONObject snap) {
    if (a.demo()) return;
    JSONObject computer = a.desktop, kept = OfflineCache.keep(snap);
    Set<String> alive = null;
    JSONArray unread = snap.optJSONArray("unreadableTasks");
    if (snap.optJSONObject("tasks") != null && (unread == null || unread.length() == 0)) {
      Set<String> all = new TreeSet<>();
      for (JSONObject w : rows(snap, "workspaces"))
        for (JSONObject t : a.tasks(w.optString("id")))
          all.add(w.optString("id") + "|" + t.optString("id"));
      if (!all.toString().equals(known)) {
        known = all.toString();
        alive = all;
      }
    }
    Set<String> prune = alive;
    a.disk.execute(
        () -> {
          try {
            a.cache.save(computer, kept, System.currentTimeMillis());
            if (prune != null) a.chats.prune(computer, prune);
          } catch (Exception ignored) {
            // Only the offline list goes stale. Messages have their own warning.
          }
        });
  }
}
