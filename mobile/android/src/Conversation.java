package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.rows;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.os.SystemClock;
import android.view.*;
import android.view.inputmethod.InputMethodManager;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

// The open conversation: its rows, the requests below them, and sending. Rows
// that stay the same keep their views, so a selection, an opened group of steps
// and a drawn page outlive what comes after them.
final class Conversation {
  // Between two drawings of a reply as it is written.
  private static final long STREAM = 100, STREAM_MOST = 800;

  private final MainActivity a;
  private final Requests requests;
  Transcript transcript;
  private LinearLayout history, waiting;
  private List<String> prints = new ArrayList<>();
  private String asked = "", kept = "", notice = "";
  // Which conversation the transcript is of, also while the page changes.
  private String wid = "", sid = "";
  // The page before is on its way, or was just put above the rest.
  private boolean earlier, above;
  private boolean keeping;
  // The last message that may not have arrived, and the id it had.
  private String tried = "", triedId = "";
  private long streaming = STREAM;
  private boolean scheduled;
  private final Runnable redraw = this::redraw;

  Conversation(MainActivity a) {
    this.a = a;
    requests = new Requests(a);
  }

  // A conversation picked from a list, shown the way its kind is set to open.
  void pick(String wid, String sid, String caption) {
    open(wid, sid, caption);
    if (a.prefs.opensTerminal(a.workspace.terminal(sid), a.remote != null)) a.mirror.terminal();
  }

  void open(String wid, String sid, String caption) {
    // Drawn again in another look, it is the same one.
    boolean same = transcript != null && wid.equals(a.project) && sid.equals(a.session);
    if (!same) {
      leave();
      transcript = new Transcript();
    }
    a.project = this.wid = wid;
    a.session = this.sid = sid;
    a.chatTitle = caption;
    clear();
    a.page();
    a.pc.chatTitle(wid, sid, caption);
    a.workspace.editing = null;
    history = a.column();
    a.fill(a.body, history);
    waiting = a.column();
    a.fill(a.body, waiting);
    if (sid.isEmpty()) a.pc.newChat(history, wid);
    String agent = a.pc.agent(wid, sid);
    a.input =
        a.editor(
            sid.isEmpty()
                ? tr("给 %s 发消息…", a.pc.agentName(agent))
                : tr("继续说…"));
    a.input.setText(a.mail.draft(a.draftKey()));
    a.input.setSelection(a.input.length());
    jump();
    a.composer =
        a.pc.composer(
            a.input,
            sid.isEmpty() ? a.controls::chatOptions : null,
            () -> send(wid, sid),
            sid.isEmpty() ? null : this::cancelTurn);
    a.pc.watch(a.input, s -> a.mail.draft(Outbox.key(a.computer(), wid, sid), s));
    a.composer.setVisibility(a.full() ? View.VISIBLE : View.GONE);
    a.attachments.load();
    if (!sid.isEmpty()) {
      if (!a.demo()) Link.get(a).alerts.read(a.computer(), sid);
      render();
      if (a.remote == null) restore();
      else a.connection.refresh(Needs.ALL, true);
    } else if (a.full()) {
      EditText field = a.input;
      field.requestFocus();
      field.postDelayed(
          () -> {
            if (a.input == field && field.hasFocus() && a.controls.dialogs.isEmpty())
              a.getSystemService(InputMethodManager.class).showSoftInput(field, 0);
          },
          180);
    }
  }

  private void jump() {
    ScrollView scroll = a.scroll;
    ImageView jump =
        a.pc.circle(R.drawable.ic_expand, tr("回到最新"), () -> scroll.fullScroll(View.FOCUS_DOWN));
    LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(a.dp(48), a.dp(48));
    at.gravity = Gravity.END;
    at.rightMargin = a.dp(16);
    a.bottom.addView(jump, at);
    jump.setVisibility(View.GONE);
    scroll.setOnScrollChangeListener(
        (v, x, y, oldX, oldY) ->
            jump.setVisibility(below(scroll, a.body) > a.dp(110) ? View.VISIBLE : View.GONE));
  }

  private static int below(ScrollView scroll, View body) {
    return body.getHeight() - scroll.getHeight() - scroll.getScrollY();
  }

  private void clear() {
    prints = new ArrayList<>();
    asked = "";
    history = waiting = null;
  }

  // Another page takes its place.
  void leave() {
    keep(true);
    requests.close();
    clear();
    transcript = null;
    kept = notice = "";
    earlier = above = false;
    a.ui.removeCallbacks(redraw);
    scheduled = false;
  }

  void lost() {
    if (transcript == null) return;
    transcript.moved();
    earlier = false;
    restore();
    render();
  }

  void back() {
    notice = "";
    if (transcript != null) transcript.moved();
  }

  void event(JSONObject push) {
    if (transcript == null || !push.optString("workspaceId").equals(a.project)) return;
    JSONObject ev = push.optJSONObject("event"), p = ev == null ? null : ev.optJSONObject("Params");
    if (p == null || !p.optString("sessionId").equals(a.session)) return;
    // Everything that came since the last drawing is drawn at once.
    if (!transcript.event(push) || scheduled) return;
    scheduled = true;
    a.ui.postDelayed(redraw, streaming);
  }

  void take(JSONObject answer) {
    boolean changed = transcript.take(answer);
    notice = "";
    if (changed) render();
    keep(false);
    if (transcript.behind()) a.connection.need(Needs.CHAT, 700);
  }

  // The computer said no to reading it.
  void unread(String why) {
    if (!transcript.loaded) {
      notice = why;
      render();
    } else a.toast(why);
  }

  private void redraw() {
    scheduled = false;
    if (a.visible) render();
  }

  // The look changed.
  void look() {
    if (a.session == null || history == null || a.session.isEmpty()) return;
    a.reader.clear();
    history.removeAllViews();
    prints = new ArrayList<>();
    asked = "";
    render();
  }

  private List<Turns.Row> plan(boolean running, boolean needs) {
    List<Turns.Row> plan = new ArrayList<>();
    if (!transcript.loaded) {
      plan.add(
          new Turns.Row(
              Turns.NOTICE,
              !notice.isEmpty()
                  ? notice
                  : a.remote == null ? tr("这个会话没有保存在手机上，连上电脑后才会显示。") : tr("正在读取会话…")));
      return plan;
    }
    List<JSONObject> shown = transcript.shown();
    if (transcript.savedAt > 0) {
      long age = Math.max(0, System.currentTimeMillis() - transcript.savedAt) / 60_000;
      plan.add(
          new Turns.Row(Turns.NOTICE, tr("离线数据 · %s保存在手机上，只有最近的内容", Strings.ago(age))));
    } else if (transcript.earlier()) plan.add(new Turns.Row(Turns.EARLIER, ""));
    if (shown.isEmpty()) plan.add(new Turns.Row(Turns.NOTICE, tr("暂无已保存的对话，稍后刷新查看。")));
    plan.addAll(Turns.of(shown, running, needs));
    List<JSONObject> steps = Turns.steps(shown);
    if (!steps.isEmpty()) plan.add(new Turns.Row(Turns.STEPS, "", steps, false));
    if (running && !needs) plan.add(new Turns.Row(Turns.NOW, String.valueOf(Orb.now(shown))));
    return plan;
  }

  void render() {
    if (a.session == null || a.composer == null || transcript == null) return;
    boolean writable = a.full();
    for (JSONObject task : a.tasks(a.project))
      if (a.session.equals(task.optString("id")) && MainActivity.locked(task)) writable = false;
    a.composer.setVisibility(writable ? View.VISIBLE : View.GONE);
    a.updateSend.run();
    if (a.session.isEmpty() || history == null) return;
    long from = SystemClock.elapsedRealtime();
    boolean running = a.remote != null && a.running(a.session);
    List<Turns.Row> plan = plan(running, a.workspace.needs(a.session));
    List<String> now = new ArrayList<>();
    for (Turns.Row r : plan) now.add(r.print);
    String ask = requests.print(a.project, a.session) + writable + a.full();
    if (now.equals(prints) && ask.equals(asked)) return;
    ScrollView scroll = a.scroll;
    int left = below(scroll, a.body);
    boolean follow = left < a.dp(90), hold = above;
    above = false;
    draw(plan, now);
    if (!ask.equals(asked)) {
      asked = ask;
      waiting.removeAllViews();
      requests.show(waiting);
      if (!writable) a.label(waiting, tr("当前会话仅供查看"));
    }
    if (follow || hold)
      scroll.post(
          () -> {
            // What was read stays in place when the page before it comes in.
            int end = a.body.getHeight() - scroll.getHeight();
            if (scroll == a.scroll) scroll.scrollTo(0, Math.max(0, follow ? end : end - left));
          });
    streaming =
        Math.max(STREAM, Math.min(STREAM_MOST, 4 * (SystemClock.elapsedRealtime() - from)));
  }

  private void draw(List<Turns.Row> plan, List<String> now) {
    Rows d = Rows.diff(prints, now);
    for (int i = 0; i < Math.max(d.removed, d.added); i++) {
      int at = d.same + i;
      if (i >= d.added) {
        View gone = history.getChildAt(d.same + d.added);
        a.reader.release(gone);
        history.removeViewAt(d.same + d.added);
        continue;
      }
      Turns.Row row = plan.get(at);
      View old = i < d.removed ? history.getChildAt(at) : null;
      String was = old == null ? "" : prints.get(at);
      boolean alike = was.startsWith(row.type + "+") || was.startsWith(row.type + "=");
      if (alike && a.reader.update(old, row)) continue;
      View v = view(row, alike ? old : null);
      if (old != null) {
        a.reader.release(old);
        history.removeViewAt(at);
      }
      history.addView(v, at, new LinearLayout.LayoutParams(-1, -2));
    }
    prints = now;
  }

  private View view(Turns.Row row, View was) {
    LinearLayout v = a.column();
    switch (row.type) {
      case Turns.EARLIER:
        a.fill(v, a.button(tr("加载更早的消息"), a.TINT, a.BLUE, this::earlier));
        return v;
      case Turns.STEPS:
        a.workspace.steps(v, row.entries);
        return v;
      case Turns.NOW:
        LinearLayout now = a.row();
        now.addView(new Orb(a, Integer.parseInt(row.text), a.dark), a.dp(20), a.dp(20));
        a.pc.gap(now, 8);
        a.label(now, tr("正在执行…"));
        a.fill(v, now);
        return v;
      default:
        return a.reader.row(row, was);
    }
  }

  private void earlier() {
    if (earlier) return;
    Transcript t = transcript;
    JSONObject ask = t.askEarlier(a.project, a.session);
    if (ask == null) {
      above = true;
      render();
      return;
    }
    if (a.remote == null) {
      a.toast(tr("电脑离线，连上后再试"));
      return;
    }
    earlier = true;
    a.query(
        "transcript.get",
        ask,
        r -> {
          if (t != transcript) return;
          earlier = false;
          if (t.takeEarlier(ask.optInt("before"), r)) {
            above = true;
            render();
          } else {
            // The newest page moved meanwhile. It is read again, and a tap goes on.
            t.moved();
            a.connection.need(Needs.CHAT, 0);
          }
        },
        why -> {
          if (t != transcript) return;
          earlier = false;
          a.toast(why);
        });
  }

  // Copies on this phone.

  // Called with a state read from this phone: the conversations it has.
  JSONObject saved(JSONObject state) {
    if (!a.prefs.keepsChats()) return state;
    try {
      return state.put("tasks", a.chats.tasks(a.desktop));
    } catch (JSONException e) {
      throw new IllegalStateException(e);
    }
  }

  private void restore() {
    Transcript t = transcript;
    if (t == null || t.loaded || sid.isEmpty() || a.demo() || !a.prefs.keepsChats()) return;
    JSONObject computer = a.desktop;
    String wid = this.wid, sid = this.sid;
    a.disk.execute(
        () -> {
          JSONObject saved = a.chats.load(computer, wid, sid);
          if (saved != null)
            a.ui.post(
                () -> {
                  if (t != transcript || t.loaded || a.remote != null) return;
                  t.restore(saved);
                  render();
                });
        });
  }

  // At the end of a turn, and when the conversation is left in the middle of one.
  void keep(boolean leaving) {
    Transcript t = transcript;
    if (t == null || !t.loaded || t.savedAt > 0 || sid.isEmpty()) return;
    if (a.demo() || !a.prefs.keepsChats() || !leaving && a.running(sid)) return;
    JSONObject known = AlertPlan.task(a.state, wid, sid);
    if (known == null) return;
    JSONObject task = known.optJSONObject("task");
    List<JSONObject> entries = t.shown();
    entries.removeIf(Turns::streaming);
    StringBuilder all = new StringBuilder(task.optString("title"));
    for (Turns.Row r : Turns.of(entries, false, false)) all.append(r.print);
    String print = Rows.print(all.toString());
    if (print.equals(kept)) return;
    kept = print;
    JSONArray copy = ChatCache.keep(entries);
    JSONObject computer = a.desktop;
    String wid = this.wid;
    a.disk.execute(
        () -> {
          try {
            if (a.prefs.keepsChats())
              a.chats.save(computer, wid, task, copy, System.currentTimeMillis());
          } catch (Exception ignored) {
            // Only the offline copy goes stale.
          }
        });
  }

  void keepChats(boolean on) {
    a.prefs.turn("keepChats", on);
    kept = "";
    if (on) {
      keep(true);
      return;
    }
    a.disk.execute(a.chats::clear);
    // Copies on screen go too.
    if (a.remote == null && !a.offline) return;
    if (a.cached()) a.state.remove("tasks");
    if (transcript != null && transcript.savedAt > 0) transcript = new Transcript();
    if (a.session == null) a.home(true);
    else render();
  }

  // Writing.

  private void send(String wid, String sid) {
    EditText field = a.input;
    String content = field.getText().toString().trim();
    send(
        wid,
        sid,
        a.workspace.runtime,
        a.workspace.permission,
        content,
        new ArrayList<>(a.attachments.list()),
        id -> {
          field.setText("");
          if (id == null || a.input != field) return;
          if (a.session.isEmpty()) {
            open(a.project, id, content.isEmpty() ? tr("附件") : content);
          } else {
            a.toast(tr("已发送"));
            a.scroll.post(() -> a.scroll.fullScroll(View.FOCUS_DOWN));
          }
        });
  }

  // Send now, or keep the message until the computer is back. Later messages to
  // a conversation wait behind the ones already waiting for it.
  void send(
      String wid,
      String sid,
      String runtime,
      String permission,
      String content,
      List<Attachments.Item> files,
      Consumer<String> sent) {
    if (content.isEmpty() && files.isEmpty()) {
      a.toast(tr("请输入消息"));
      return;
    }
    if (!a.full() || keeping) return;
    String key = Outbox.key(a.computer(), wid, sid);
    Consumer<String> gone =
        id -> {
          tried = "";
          a.attachments.sent(key, files);
          a.mail.draft(key, "");
          sent.accept(id);
        };
    // The same message again is the same one to the computer.
    String same = key + "\0" + runtime + "\0" + permission + "\0" + content + "\0" + files.hashCode();
    if (!same.equals(tried)) triedId = UUID.randomUUID().toString();
    String id = triedId;
    Outbox.Item item = item(id, wid, sid, runtime, permission, content, files);
    if (a.offline || !a.demo() && a.mail.box.holds(a.computer(), wid, sid)) {
      queue(item, files, gone, a.offline ? tr("已留在手机，连上电脑后发送") : tr("已排在前面的消息之后"));
      return;
    }
    JSONObject params =
        obj(
            "workspaceId",
            wid,
            "sessionId",
            sid.isEmpty() ? null : sid,
            "runtimeKind",
            sid.isEmpty() ? runtime : null,
            "permission",
            sid.isEmpty() ? permission : null,
            "text",
            content,
            "messageId",
            id);
    if (!files.isEmpty())
      try {
        params.put("attachments", Attachments.json(files));
      } catch (JSONException e) {
        throw new IllegalStateException(e);
      }
    boolean once = !a.demo() && a.state.optBoolean("sendOnce");
    a.write(
        files.isEmpty() ? "task.send" : Capabilities.SEND_FILES,
        params,
        res -> {
          String to = res.optString("sessionId");
          if (to.isEmpty()) a.toast(tr("电脑没有返回会话，请刷新确认"));
          else gone.accept(to);
        },
        once,
        // Cut off on its way. A computer that takes it once gets it again by itself.
        () -> {
          tried = same;
          if (!once) return false;
          item.paused = item.once = true;
          item.problem = Outbox.UNSURE;
          queue(item, files, gone, tr("发送时连接断了，连上后自动重发，不会重复"));
          return true;
        });
  }

  private Outbox.Item item(
      String id,
      String wid,
      String sid,
      String runtime,
      String permission,
      String content,
      List<Attachments.Item> files) {
    JSONArray names = new JSONArray();
    for (Attachments.Item f : files) names.put(f.name);
    JSONObject settings = a.state.optJSONObject("settings");
    if (settings == null) settings = obj();
    // Defaults as they are now: they may be looser by the time this goes out.
    String tier = permission == null ? settings.optString("defaultPermission") : permission,
        kind = runtime == null ? settings.optString("defaultRuntime") : runtime;
    return new Outbox.Item(
        id,
        a.computer(),
        a.desktop.optString("pub"),
        wid,
        sid,
        kind,
        tier.isEmpty() ? "workspace" : tier,
        content,
        names,
        System.currentTimeMillis());
  }

  private void queue(
      Outbox.Item item, List<Attachments.Item> files, Consumer<String> gone, String told) {
    keeping = true;
    a.mail.add(
        item,
        files,
        ok -> {
          keeping = false;
          if (!ok) return;
          gone.accept(null);
          a.toast(told);
        });
  }

  void cancelTurn() {
    if (a.session == null || a.session.isEmpty()) return;
    a.controls.confirm(
        tr("停止当前任务？"),
        a.chatTitle,
        () ->
            a.write(
                "task.cancel",
                obj("workspaceId", a.project, "sessionId", a.session),
                res -> {
                  a.controls.close();
                  a.toast(res.optBoolean("cancelled") ? tr("已停止") : tr("当前没有运行中的任务"));
                }));
  }

  void requests(LinearLayout target) {
    requests.show(target);
  }
}
