package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.view.*;
import android.widget.*;
import java.time.*;
import java.util.*;
import org.json.*;

final class Workspace {
  final MainActivity a;
  final Controls c;
  String runtime, permission;
  boolean recent;
  int group;
  String openBot;
  LinearLayout botBody;
  // The last line of Index's conversation as the computer told it, for
  // her row in 消息; null before that.
  JSONObject butlerLast;
  // The computer butlerLast was asked of, null before: another computer's
  // Index has a conversation of her own.
  String butlerAsked;
  // The group chat page open, its message list, and the messages not sent yet.
  String openRoom;
  LinearLayout roomHead, roomBody, roomMentions;
  ScrollView roomScroll;
  EditText roomInput;
  // What the page read last, and whether it sat at its newest message.
  private JSONObject roomRead;
  private boolean roomAtBottom = true;

  Workspace(MainActivity a) {
    this.a = a;
    this.c = a.controls;
  }

  EditText editing;

  boolean typing() {
    return editing != null && editing.isAttachedToWindow() && editing.hasFocus();
  }

  boolean searching;

  String defaultWorkspace() {
    String current = a.project != null ? a.project : a.state.optString("scratchId");
    List<JSONObject> spaces = rows(a.state, "workspaces");
    return current.isEmpty() && !spaces.isEmpty() ? spaces.get(0).optString("id") : current;
  }

  // 消息's own composer. To Index's conversation where the computer has it
  // (RuntimeNames.composer): a message goes to her by bot.send, and her
  // page opens; nothing of a task's is shown. Else it starts a task on the
  // built-in executor, with the task's options.
  void quick() {
    RuntimeNames.ComposerTarget target = RuntimeNames.composer(a.state, a.pc.indexName());
    String id = defaultWorkspace();
    if (!target.butler && id.isEmpty()) return;
    EditText field = a.editor(target.hint());
    editing = field;
    String key = Outbox.key(a.computer(), target.butler ? "bot:" + RuntimeNames.BUTLER_BOT : id, "");
    field.setText(a.mail.draft(key));
    a.pc.watch(field, s -> a.mail.draft(key, s));
    a.pc.composer(
        field,
        target.showsTaskOptions()
            ? () -> {
              runtime = "index";
              permission = null;
              a.chat(id, "", tr("新建会话"));
              c.chatOptions();
            }
            : null,
        () -> {
          String text = field.getText().toString().trim();
          if (target.butler) sendToButler(field, text);
          else
            a.send(
                id,
                "",
                "index",
                null,
                text,
                Collections.emptyList(),
                sid -> {
                  field.setText("");
                  if (sid != null) a.chat(id, sid, text);
                  else if (a.session == null) a.home(true);
                });
        },
        null);
  }

  // A message to Index: bot.send to her conversation. What was written
  // stays until the computer took it; then her page opens.
  void sendToButler(EditText field, String text) {
    if (!a.full() || !RuntimeNames.butler(a.state)) return;
    if (a.remote == null) {
      a.toast(tr("电脑离线，连上后再试"));
      return;
    }
    a.write(
        "bot.send",
        obj("botId", RuntimeNames.BUTLER_BOT, "id", UUID.randomUUID().toString(), "text", text,
            "ts", Instant.now().toString()),
        r -> {
          field.setText("");
          a.mail.draft(Outbox.key(a.computer(), "bot:" + RuntimeNames.BUTLER_BOT, ""), "");
          butler(RuntimeNames.BUTLER_BOT);
        });
  }

  void reset() {
    searching = false;
    editing = null;
    runtime = permission = openBot = openRoom = null;
    botBody = roomHead = roomBody = roomMentions = null;
    roomInput = null;
    roomScroll = null;
    roomRead = null;
    group = 0;
  }

  boolean terminal(String id) {
    if (id == null || id.isEmpty()) return false;
    for (JSONObject t : a.tasks(a.project))
      if (id.equals(t.optString("id")))
        return t.optJSONObject("terminal") != null || "terminal".equals(t.optString("runtime"));
    return false;
  }

  void projects() {
    LinearLayout box = a.column();
    if (searching)
      a.pc.search(tr("搜索项目"), q -> projectRows(box, q.trim().toLowerCase(Locale.ROOT)));
    a.fill(a.body, box);
    projectRows(box, "");
  }

  void projectRows(LinearLayout box, String query) {
    box.removeAllViews();
    List<JSONObject> spaces = rows(a.state, "workspaces");
    String scratch = a.state.optString("scratchId");
    spaces.sort(
        Comparator.comparing((JSONObject w) -> !scratch.equals(w.optString("id")))
            .thenComparing(w -> w.optString("name"), java.text.Collator.getInstance(Locale.CHINA)));
    for (JSONObject w : spaces) {
      String id = w.optString("id"), name = a.name(id);
      if (!(name + " " + w.optString("dir")).toLowerCase(Locale.ROOT).contains(query)) continue;
      List<JSONObject> chats = list(id);
      String detail = a.cached() ? w.optString("dir") : tr("%d 个会话", chats.size());
      if (!chats.isEmpty()) detail += " · " + a.pc.time(chats.get(0).optString("ts"));
      int count = 0;
      for (JSONObject t : chats) if (needs(t.optString("id"))) count++;
      if (box.getChildCount() > 0) a.pc.rule(box, 59);
      LinearLayout row =
          a.pc.listRow(
              box,
              a.pc.project(id, null),
              name,
              detail,
              "",
              count > 0 ? count + " " + tr("待处理") : "",
              false,
              () -> openProject(id));
      a.pc.gap(row, 4);
      row.addView(a.pc.icon(R.drawable.ic_chevron, 14, a.subtle));
      row.addView(
          a.pc.control(
              R.drawable.ic_more, tr("项目操作") + " · " + name, a.BLUE, () -> c.projectMenu(id)));
      row.setOnLongClickListener(
          v -> {
            c.projectMenu(id);
            return true;
          });
    }
    if (box.getChildCount() == 0) a.label(box, query.isEmpty() ? tr("还没有项目") : tr("没有匹配的项目"));
  }

  void openProject(String id) {
    searching = false;
    a.tab = 1;
    a.project = id;
    a.session = null;
    a.limit = 50;
    a.home(true);
  }

  List<JSONObject> list(String wid) {
    List<JSONObject> items = new ArrayList<>();
    for (JSONObject w : rows(a.state, "workspaces")) {
      String id = w.optString("id");
      if (wid != null && !id.equals(wid)) continue;
      for (JSONObject t : a.tasks(id)) {
        String kind =
            t.optJSONObject("terminal") != null ? "terminal" : t.optString("runtime", "dsh");
        items.add(
            obj(
                "id",
                t.optString("id"),
                "w",
                id,
                "agent",
                t.optJSONObject("terminal") != null
                    ? t.optJSONObject("terminal").optString("program", "shell")
                    : Design.key(kind),
                "kind",
                kind,
                "title",
                t.optString("title").isEmpty() ? tr("未命名会话") : t.optString("title"),
                "ts",
                t.optString("updatedAt", t.optString("createdAt"))));
      }
    }
    items.sort((x, y) -> y.optString("ts").compareTo(x.optString("ts")));
    return items;
  }

  String title(JSONObject t) {
    return t.optString("title") + " · " + a.name(t.optString("w")) + " · " + t.optString("kind");
  }

  void choose(String title, List<JSONObject> ts) {
    List<String> labels = new ArrayList<>();
    for (JSONObject t : ts) labels.add(title(t));
    c.select(
        title,
        labels,
        i -> {
          c.close();
          open(ts.get(i));
        });
  }

  void open(JSONObject t) {
    a.openSession(t.optString("w"), t.optString("id"), t.optString("title"));
  }

  void filter(LinearLayout box, String query) {
    String q = query.toLowerCase(Locale.ROOT).trim();
    List<JSONObject> ts = list(a.project);
    ts.removeIf(
        t ->
            !(title(t) + " " + a.pc.agentName(t.optString("agent")))
                .toLowerCase(Locale.ROOT)
                .contains(q));
    box.removeAllViews();
    results(box, ts);
  }

  int pending() {
    int n = rows(a.state, "pendingApprovals").size() + rows(a.state, "pendingQuestions").size();
    for (JSONObject p : rows(a.state, "panelTasks")) if (waiting(p)) n++;
    for (JSONObject t : rows(a.state, "terminalSessions")) if (t.optBoolean("needsTerminal")) n++;
    return n;
  }

  boolean needs(String id) {
    for (String k : new String[] {"pendingApprovals", "pendingQuestions"})
      for (JSONObject p : rows(a.state, k)) {
        JSONObject r = p.optJSONObject("request");
        if (r != null && id.equals(r.optString("sessionId"))) return true;
      }
    for (JSONObject t : rows(a.state, "terminalSessions"))
      if (id.equals(t.optString("sessionId")) && t.optBoolean("needsTerminal")) return true;
    return false;
  }

  String status(JSONObject t) {
    String id = t.optString("id");
    return needs(id) ? tr("待处理") : a.running(id) ? tr("进行中") : tr("已结束");
  }

  void messages() {
    List<JSONObject> ts = list(a.project);
    if (a.project != null) {
      projectHeader(ts);
      LinearLayout box = a.column();
      a.fill(a.body, box);
      results(box, ts);
      return;
    }
    if (searching) {
      LinearLayout box = a.column();
      a.pc.search(tr("搜索会话、项目或助手"), q -> filter(box, q));
      a.fill(a.body, box);
      results(box, ts);
      return;
    }
    if (pending() > 0) a.pc.waiting(pending());
    a.pc.conversationFilter(
        a.body, recent, value -> {
          recent = value;
          a.home(true);
        });
    if (recent) {
      LinearLayout box = a.column();
      a.fill(a.body, box);
      results(box, ts);
      return;
    }
    a.gap(a.body, 10);
    // Index's own conversation, when the computer offers it: her row opens
    // it and writes to her. The built-in executor has a row of its own.
    if (RuntimeNames.butler(a.state)) {
      if (butlerAsked != null && !butlerAsked.equals(a.computer())) {
        butlerAsked = null;
        butlerLast = null;
      }
      loadButlerLast();
      LinearLayout row =
          a.pc.listRow(
              a.body,
              a.pc.indexAvatar(50),
              a.pc.indexName(),
              butlerLast == null ? tr("随时吩咐，在电脑上替你做事") : RuntimeNames.lineOf(butlerLast),
              butlerLast == null ? "" : a.pc.time(butlerLast.optString("ts")),
              "",
              false,
              () -> butler(RuntimeNames.BUTLER_BOT));
      row.setTag("agent-butler");
      a.pc.rule(a.body, 62);
    }
    Map<String, String> agents = new LinkedHashMap<>();
    agents.put("index", "index");
    for (JSONObject r : rows(a.state, "availableRuntimes")) {
      String kind = r.optString("kind");
      if (r.optBoolean("ready") && !kind.equals("terminal"))
        agents.putIfAbsent(Design.key(kind), kind);
    }
    for (JSONObject t : ts) agents.putIfAbsent(t.optString("agent"), t.optString("kind"));
    int n = 0;
    for (String key : agents.keySet()) {
      if (n++ > 0) a.pc.rule(a.body, 62);
      List<JSONObject> chats = new ArrayList<>();
      int wait = 0;
      for (JSONObject t : ts)
        if (key.equals(t.optString("agent"))) {
          chats.add(t);
          if (needs(t.optString("id"))) wait++;
        }
      JSONObject latest = chats.isEmpty() ? null : chats.get(0);
      // The built-in executor as an executor: its neutral mark and name,
      // Index's only where the computer offers her conversation (above).
      boolean executor = "index".equals(key);
      String name = a.pc.agentName(key);
      LinearLayout row =
          a.pc.listRow(
              a.body,
              a.pc.avatar(key, 50),
              name,
              latest == null
                  ? (executor ? tr("在电脑上替你做事") : tr("开始新会话"))
                  : a.name(latest.optString("w")) + " · " + latest.optString("title"),
              latest == null ? "" : a.pc.time(latest.optString("ts")),
              wait > 0 ? wait + " " + tr("待处理") : "",
              latest != null && a.running(latest.optString("id")),
              () -> {
                if (latest != null) {
                  open(latest);
                  return;
                }
                if (!a.full()) return;
                runtime = agents.get(key);
                permission = null;
                String id = defaultWorkspace();
                if (!id.isEmpty()) a.chat(id, "", tr("新建会话"));
                else a.toast(tr("请先创建项目"));
              });
      if (!chats.isEmpty())
        row.setOnLongClickListener(
            v -> {
              if (!a.full() || "terminal".equals(agents.get(key))) {
                choose(tr("%s 的会话", name), chats);
                return true;
              }
              c.select(
                  name,
                  Arrays.asList(tr("新会话"), tr("全部会话")),
                  i -> {
                    if (i == 1) choose(tr("%s 的会话", name), chats);
                    else {
                      String wid = defaultWorkspace();
                      if (!wid.isEmpty()) {
                        runtime = agents.get(key);
                        permission = null;
                        a.chat(wid, "", tr("新建会话"));
                      }
                    }
                  });
              return true;
            });
    }
    // The computer's bots; the butler's own conversation is her row above.
    List<JSONObject> bots = new ArrayList<>();
    for (JSONObject bot : rows(a.state, "bots"))
      if (!RuntimeNames.hideLocalAgentBot(bot, a.state.optJSONArray("availableRuntimes")))
        bots.add(bot);
    // Group chats sit in the same list as the bots, as on the desktop; a
    // desktop from before them lists none.
    List<JSONObject> rooms =
        a.offers(Capabilities.ROOM_LIST) ? Rooms.list(a.state) : Collections.emptyList();
    if (!bots.isEmpty() || !rooms.isEmpty())
      a.pc.section(a.body, tr("助手  ") + (bots.size() + rooms.size()));
    for (JSONObject bot : bots) {
      String name = bot.optString("name");
      a.pc.listRow(
          a.body,
          MobileEffects.portrait(a, bot, 46),
          name,
          bot.optString("signature", bot.optString("status")),
          "",
          "",
          bot.optInt("busy") > 0,
          () -> bot(bot));
      a.pc.rule(a.body, 58);
    }
    for (JSONObject room : rooms) {
      String id = room.optString("id");
      a.pc.listRow(
          a.body,
          MobileEffects.roomPortrait(a, room, 46),
          room.optString("name"),
          Rooms.preview(room),
          room.has("last") ? a.pc.time(room.optJSONObject("last").optString("at")) : "",
          Rooms.badge(room),
          room.optBoolean("replying"),
          () -> room(room));
      a.pc.rule(a.body, 58);
    }
  }

  void projectHeader(List<JSONObject> ts) {
    String id = a.project;
    Design pc = a.pc;
    LinearLayout hero = a.column();
    hero.setGravity(Gravity.CENTER);
    a.gap(hero, 4);
    View icon = pc.project(id, null);
    icon.setScaleX(1.4f);
    icon.setScaleY(1.4f);
    a.gap(hero, 14);
    hero.addView(icon);
    a.gap(hero, 18);
    hero.addView(pc.center(a.name(id), 20, a.INK, true));
    for (JSONObject w : rows(a.state, "workspaces"))
      if (id.equals(w.optString("id"))) {
        TextView path = pc.center(w.optString("dir"), 13, a.subtle, false);
        path.setTypeface(android.graphics.Typeface.MONOSPACE);
        path.setEllipsize(android.text.TextUtils.TruncateAt.MIDDLE);
        a.gap(hero, 7);
        a.fill(hero, path);
      }
    a.fill(a.body, hero);
    if (a.cached()) return;
    a.gap(a.body, 12);
    LinearLayout box = a.column();
    a.action(box, a.well, () -> overview(id));
    a.pad(box, 14, 14);
    LinearLayout heading = a.row();
    heading.addView(pc.icon(R.drawable.ic_mode, 20, a.MUTED));
    pc.gap(heading, 8);
    a.grow(heading, pc.line(tr("项目概览"), 15, a.INK, true));
    heading.addView(pc.line(tr("近 7 天"), 13, a.MUTED, false));
    heading.addView(pc.icon(R.drawable.ic_expand, 16, a.MUTED));
    a.fill(box, heading);
    int wait = 0, live = 0;
    for (JSONObject t : ts)
      if (needs(t.optString("id"))) wait++;
      else if (a.running(t.optString("id"))) live++;
    pc.stats(
        box,
        new int[] {wait, live, ts.size() - wait - live},
        new int[] {a.waitColor, a.BLUE, a.subtle},
        new String[] {tr("待处理"), tr("进行中"), tr("未运行")});
    a.fill(a.body, box);
    List<Controls.Tool> tools = c.tools(id);
    if (tools.isEmpty()) return;
    LinearLayout row = a.row();
    for (Controls.Tool t : tools) {
      row.addView(a.button(t.label, a.well, a.BLUE, t.open));
      pc.gap(row, 8);
    }
    HorizontalScrollView scroll = new HorizontalScrollView(a);
    scroll.setHorizontalScrollBarEnabled(false);
    scroll.addView(row);
    a.gap(a.body, 10);
    a.fill(a.body, scroll);
  }

  void results(LinearLayout box, List<JSONObject> ts) {
    if (a.cached()) {
      a.gap(box, 8);
      a.label(
          box,
          ts.isEmpty()
              ? tr("会话要连上电脑后才会显示。现在可以先写新会话，连上后自动发送。")
              : tr("这里只有保存在手机上的最近会话。现在也可以写新消息，连上后自动发送。"));
      if (ts.isEmpty()) return;
    }
    a.pc.section(box, tr("会话  ") + ts.size());
    for (JSONObject t : ts.subList(0, Math.min(a.limit, ts.size()))) item(box, t);
    if (ts.size() > a.limit)
      c.option(
          box,
          tr("查看更多"),
          () -> {
            a.limit += 50;
            box.removeAllViews();
            results(box, ts);
          });
  }

  void item(LinearLayout box, JSONObject t) {
    String id = t.optString("id"), wid = t.optString("w"), key = t.optString("agent");
    String badge = "";
    if (needs(id)) {
      badge = tr("待回答");
      for (JSONObject p : rows(a.state, "pendingApprovals"))
        if (p.optJSONObject("request") != null
            && id.equals(p.optJSONObject("request").optString("sessionId"))) badge = tr("待确认");
    }
    a.pc.listRow(
        box,
        a.pc.project(wid, key),
        t.optString("title"),
        a.pc.agentName(key) + (a.project == null ? " · " + a.name(wid) : ""),
        a.pc.time(t.optString("ts")),
        badge,
        a.running(id),
        () -> open(t));
    a.pc.rule(box, 60);
  }

  void overview(String wid) {
    Map<String, List<JSONObject>> sections = new LinkedHashMap<>();
    List<JSONObject> ts = list(wid);
    sections.put(tr("全部会话"), ts);
    for (String name : new String[] {tr("待处理"), tr("进行中"), tr("已结束")})
      sections.put(name, new ArrayList<>());
    for (int i = 0; i < 7; i++)
      sections.put(LocalDate.now().minusDays(i).toString(), new ArrayList<>());
    for (JSONObject t : ts) {
      sections.get(status(t)).add(t);
      try {
        String day =
            Instant.parse(t.optString("ts"))
                .atZone(ZoneId.systemDefault())
                .toLocalDate()
                .toString();
        if (sections.containsKey(day)) sections.get(day).add(t);
      } catch (Exception ignored) {
      }
    }
    LinearLayout panel = a.column();
    for (Map.Entry<String, List<JSONObject>> e : sections.entrySet())
      c.option(
          panel,
          e.getKey() + "  ·  " + e.getValue().size(),
          () -> choose(e.getKey(), e.getValue()));
    c.sheet(a.name(wid) + tr(" · 项目概览"), panel);
  }

  boolean waiting(JSONObject p) {
    return Rules.waits(p);
  }

  void todo(int n) {
    String[] names = {tr("待处理"), tr("进行中"), tr("已结束"), tr("通知")};
    int active = 0;
    for (JSONObject t : list(null)) if (a.running(t.optString("id"))) active++;
    for (JSONObject p : rows(a.state, "panelTasks"))
      if (!waiting(p) && p.optString("state").matches("running|planning|queued")) active++;
    a.pc.segment(
        a.body,
        new String[] {
          tr("待处理") + (n > 0 ? " " + n : ""),
          tr("进行中") + (active > 0 ? " " + active : ""),
          tr("已结束"),
          tr("通知")
        },
        group,
        i -> {
          group = i;
          a.home(true);
        });
    if (group == 3) {
      List<JSONObject> alerts = rows(a.state, "taskAlerts");
      if (alerts.isEmpty()) a.label(a.body, tr("暂无通知"));
      for (JSONObject r : alerts) {
        String when = a.pc.time(Instant.ofEpochMilli(r.optLong("at")).toString());
        a.pc.listRow(
            a.body,
            a.pc.icon(R.drawable.ic_clock, 22, a.subtle),
            r.optString("message"),
            when,
            "",
            "",
            false,
            () -> {
              group = 0;
              a.home(true);
            });
        a.pc.rule(a.body, 34);
      }
      return;
    }
    if (group == 0) {
      if (a.cached()) a.label(a.body, tr("连上电脑后才能看到待办。"));
      else if (n == 0) {
        a.gap(a.body, 65);
        a.fill(a.body, a.pc.center(tr("没有等你的事"), 19, a.INK, true));
        a.label(a.body, tr("审批、内置执行者交来的问题和等你按键的终端会出现在这里。"));
      }
      a.requests(a.body);
    }
    for (JSONObject p : rows(a.state, "panelTasks")) {
      String state = p.optString("state");
      int g =
          waiting(p)
              ? 0
              : state.matches("done|closed|failed|completed|cancelled|canceled|stopped|archived")
                  ? 2
                  : 1;
      if (g != group) continue;
      LinearLayout box = a.card(a.body);
      a.fill(box, a.text(p.optString("title"), 17, a.INK, true));
      a.label(box, state + " · " + p.optString("detail"));
      for (JSONObject r : rows(p, "attempts"))
        a.label(
            box,
            r.optString("executor") + " · " + r.optString("state") + " " + r.optString("summary"));
      for (JSONObject r : rows(p, "gates"))
        a.label(box, r.optString("question") + " " + r.optString("answer"));
      if (a.full() && !p.optBoolean("offline"))
        for (JSONObject action : rows(p, "actions")) {
          String label = action.optString("label");
          c.option(
              box,
              label,
              () ->
                  c.confirm(
                      label,
                      p.optString("title"),
                      () ->
                          a.write(
                              "task.action",
                              obj(
                                  "plugin",
                                  p.optString("plugin"),
                                  "id",
                                  p.optString("id"),
                                  "action",
                                  action.optString("id")),
                              r -> a.toast(tr("已提交")))));
        }
      c.option(
          box,
          tr("查看改动"),
          () -> c.diff(obj("plugin", p.optString("plugin"), "panelId", p.optString("id"))));
    }
    String last = "";
    int count = 0;
    for (JSONObject t : list(null)) {
      if (group == 1 ? !a.running(t.optString("id")) : !names[group].equals(status(t))) continue;
      if (group == 0 && !t.optString("kind").equals("terminal")) continue;
      if (group == 2) {
        String day = tr("更早");
        try {
          long age =
              LocalDate.now().toEpochDay()
                  - Instant.parse(t.getString("ts"))
                      .atZone(ZoneId.systemDefault())
                      .toLocalDate()
                      .toEpochDay();
          day = age <= 0 ? tr("今天") : age == 1 ? tr("昨天") : age < 7 ? tr("近 7 天") : tr("更早");
        } catch (Exception ignored) {
        }
        if (!last.equals(day)) a.label(a.body, day);
        last = day;
      }
      if (++count > a.limit) {
        c.option(
            a.body,
            tr("查看更多"),
            () -> {
              a.limit += 50;
              a.home(false);
            });
        break;
      }
      item(a.body, t);
    }
    if (group == 1) c.runtimeRows(a.body, tr("运行时"));
  }

  void bot(JSONObject bot) {
    open(bot.optString("id"), bot.optString("name"));
  }

  // Index's own conversation (the butler): read and written as a bot's,
  // under the botId the desktop answers it, and shown as hers.
  void butler(String id) {
    open(id, a.pc.indexName());
  }

  void open(String id, String name) {
    boolean butler = RuntimeNames.BUTLER_BOT.equals(id);
    openBot = id;
    LinearLayout v = a.column();
    if (!butler && a.full() && a.offers(Capabilities.BOTS)) {
      a.fill(v, a.button(tr("助手设置"), a.well, a.BLUE, () -> new OpsSheet(a).bot(id)));
      a.gap(v, 8);
    }
    botBody = a.column();
    a.fill(v, botBody);
    if (butler && !RuntimeNames.butler(a.state))
      a.label(v, tr("这台电脑还没有 Index 的对话"));
    if (a.full()) {
      EditText input = a.editor(butler ? tr("给 %s 发消息…", name) : tr("发送消息"));
      String key = Outbox.key(a.computer(), "bot", id);
      input.setText(a.mail.draft(key));
      a.pc.watch(input, s -> a.mail.draft(key, s));
      LinearLayout row = a.row();
      MobileEffects.composer(a, row, input);
      a.grow(row, input);
      a.fill(v, row);
      Runnable send =
          () -> {
            String s = input.getText().toString().trim();
            if (s.isEmpty()) return;
            a.write(
                "bot.send",
                obj(
                    "botId",
                    id,
                    "id",
                    UUID.randomUUID().toString(),
                    "text",
                    s,
                    "ts",
                    Instant.now().toString()),
                r -> {
                  input.setText("");
                  history(id);
                });
          };
      ImageView submit = a.pc.control(R.drawable.ic_send, tr("发送"), a.onAccent, send);
      a.pad(submit, 13, 13);
      row.addView(submit);
      Runnable update = () -> {
        boolean enabled = !input.getText().toString().trim().isEmpty();
        submit.setEnabled(enabled);
        submit.setColorFilter(enabled ? a.onAccent : a.subtle);
        submit.setBackground(MobileEffects.submit(a, enabled, false));
      };
      a.pc.watch(input, s -> update.run());
      update.run();
      a.pc.enterSends(input, send);
    }
    Dialog dialog = c.chatSheet(name, v, false);
    dialog.setOnDismissListener(
        d -> {
          a.remoteDesktop.closePreview(dialog.getWindow());
          c.dialogs.remove(dialog);
          openBot = null;
          botBody = null;
        });
    history(id);
  }

  void history(String id) {
    boolean butler = RuntimeNames.BUTLER_BOT.equals(id);
    if (butler && !RuntimeNames.butler(a.state)) return;
    a.query(
        "bot.history",
        obj("botId", id),
        r -> {
          if (!id.equals(openBot)) return;
          botBody.removeAllViews();
          for (JSONObject m : rows(r, "messages")) {
            JSONObject card = m.optJSONObject("card");
            LinearLayout box = a.card(botBody);
            a.label(box, m.optString("from").equals("me") ? tr("你") : tr("助手"));
            String text =
                m.optString("from").equals("me")
                    ? RuntimeNames.shown(m)
                    : m.optString("text", card == null ? "" : card.optString("title"));
            if (text.isEmpty()) text = tr("（卡片消息）");
            a.fill(box, a.text(text, 16, a.INK, false));
            if (card != null) {
              a.label(box, card.optString("body"));
              if (a.full())
                for (JSONObject opt : rows(card, "actions"))
                  c.option(
                      box,
                      opt.optString("label"),
                      () ->
                          a.write(
                              "bot.action",
                              obj(
                                  "botId",
                                  id,
                                  "messageId",
                                  m.optString("id"),
                                  "action",
                                  opt.optString("id")),
                              x -> history(id)));
            }
          }
          // Her approvals and questions wait in her own sessions, which
          // the computer names; they are answered from 待办 as anywhere else.
          if (butler) {
            List<String> mine = RuntimeNames.butlerSessions(a.state);
            for (String k : new String[] {"pendingApprovals", "pendingQuestions"})
              for (JSONObject p : rows(a.state, k)) {
                JSONObject req = p.optJSONObject("request");
                if (req == null || !mine.contains(req.optString("sessionId"))) continue;
                LinearLayout box = a.card(botBody);
                a.label(box, tr("等你处理"));
                a.fill(
                    box,
                    a.button(
                        tr("去待办"),
                        a.well,
                        a.BLUE,
                        () -> {
                          c.close();
                          a.switchTab(2);
                        }));
              }
          }
        });
  }

  // Reads the last of Index's conversation for her row, once per page,
  // while it is on screen.
  void loadButlerLast() {
    if (butlerAsked != null || a.remote == null) return;
    String of = a.computer();
    butlerAsked = of;
    a.query(
        "bot.history",
        obj("botId", RuntimeNames.BUTLER_BOT),
        r -> {
          List<JSONObject> msgs = rows(r, "messages");
          if (!of.equals(a.computer())) return;
          butlerLast = msgs.isEmpty() ? null : msgs.get(msgs.size() - 1);
          if (a.session == null && a.tab == 0) a.home(false);
        },
        why -> {});
  }

  void event(JSONObject push) {
    String bot = push.optString("botId");
    if (openBot != null && openBot.equals(bot)) history(openBot);
    // Her row keeps up with her conversation.
    if (RuntimeNames.BUTLER_BOT.equals(bot) && push.optJSONObject("botMessage") != null) {
      butlerLast = push.optJSONObject("botMessage");
      if (a.session == null && a.tab == 0 && openBot == null) a.home(false);
    }
  }

  // What the computer said changed (remote.stateChanged): a group's messages,
  // pause or reply may have moved, so the open page reads them again.
  void changed(boolean own) {
    if (openRoom == null) return;
    roomHeader();
    roomHistory(openRoom, own);
  }

  // A group chat's page. Its head (the goal, the counts, what the group
  // waits for with 继续 and 看过了，继续) is fixed under the bar, in view the
  // moment the page opens; only the messages scroll, under their own
  // ScrollView, to the bottom when the page was at the bottom or the phone's
  // own message just went in. The composer's @ offers the members.
  void room(JSONObject room) {
    String id = room.optString("id");
    openRoom = id;
    roomRead = null;
    roomAtBottom = true;
    LinearLayout v = a.column();
    roomHead = a.column();
    a.fill(v, roomHead);
    roomScroll = new ScrollView(a);
    roomScroll.setVerticalScrollBarEnabled(false);
    roomBody = a.column();
    a.pad(roomBody, 18, 6);
    roomScroll.addView(roomBody, -1, -2);
    a.grow(v, roomScroll);
    // Follow the newest message only while the page is at its bottom.
    LinearLayout list = roomBody;
    roomScroll.setOnScrollChangeListener(
        (sc, x, y, ox, oy) -> {
          View last = list.getChildAt(list.getChildCount() - 1);
          roomAtBottom = last == null || y + sc.getHeight() >= last.getBottom() - a.dp(24);
        });
    if (a.full()) {
      roomMentions = a.column();
      a.pad(roomMentions, 18, 0);
      a.fill(v, roomMentions);
      roomInput = a.editor(tr("给群成员发消息…"));
      String key = Outbox.key(a.computer(), "room", id);
      roomInput.setText(a.mail.draft(key));
      a.pc.watch(
          roomInput,
          s -> {
            a.mail.draft(key, s);
            mentions();
          });
      LinearLayout row = a.row();
      MobileEffects.composer(a, row, roomInput);
      a.grow(row, roomInput);
      a.fill(v, row);
      Runnable send =
          () -> {
            String s = roomInput.getText().toString().trim();
            String problem = Rooms.problem(s);
            if (problem != null) {
              if (!s.isEmpty()) a.toast(problem);
              return;
            }
            sendRoom(id, s, UUID.randomUUID().toString());
          };
      ImageView submit = a.pc.control(R.drawable.ic_send, tr("发送"), a.onAccent, send);
      a.pad(submit, 13, 13);
      row.addView(submit);
      Runnable update =
          () -> {
            boolean enabled = !roomInput.getText().toString().trim().isEmpty();
            submit.setEnabled(enabled);
            submit.setColorFilter(enabled ? a.onAccent : a.subtle);
            submit.setBackground(MobileEffects.submit(a, enabled, false));
          };
      a.pc.watch(roomInput, s -> update.run());
      update.run();
      a.pc.enterSends(roomInput, send);
    }
    Dialog dialog = c.chatSheet(room.optString("name"), v, true);
    dialog.setOnDismissListener(
        d -> {
          a.remoteDesktop.closePreview(dialog.getWindow());
          c.dialogs.remove(dialog);
          openRoom = null;
          roomHead = roomBody = roomMentions = null;
          roomInput = null;
          roomScroll = null;
          roomRead = null;
        });
    roomHeader();
    roomHistory(id, false); // a page opens at its newest, so it follows there
  }

  // Sends with a given id: a first send makes one, a retry keeps the one it
  // failed with, so the desktop takes it once. The words leave the composer
  // when they went in or moved to a retrying bubble; only the desktop's own
  // refusal keeps them in the composer, to be fixed.
  void sendRoom(String id, String text, String mid) {
    String draft = roomInput == null ? "" : roomInput.getText().toString().trim();
    a.write(
        "room.send",
        obj("roomId", id, "id", mid, "text", text, "ts", Instant.now().toString()),
        r -> {
          Rooms.forget(id, mid);
          if (roomInput != null && draft.equals(text)) roomInput.setText("");
          changed(true);
        },
        e -> {
          boolean[] place = Rooms.afterFailure(e);
          if (place[1]) Rooms.hold(id, mid, text);
          if (roomInput != null && draft.equals(text) && !place[0]) roomInput.setText("");
          a.toast(a.error(e));
          redrawRoom();
        });
  }

  // The top of the page, fixed: the goal (two lines at most), the counts,
  // and what the group waits for.
  void roomHeader() {
    if (openRoom == null || roomHead == null) return;
    JSONObject room = Rooms.find(a.state, openRoom);
    if (room == null) return;
    LinearLayout box = a.column();
    a.pad(box, 18, 8);
    String goal = room.optString("goal");
    if (!goal.isEmpty()) {
      TextView g = a.pc.center(goal, 13, a.subtle, false);
      g.setMaxLines(2);
      g.setEllipsize(android.text.TextUtils.TruncateAt.END);
      a.fill(box, g);
    }
    String counts = Rooms.counts(room);
    if (!counts.isEmpty()) a.fill(box, a.pc.center(counts, 12, a.subtle, false));
    boolean waiting = !room.optString("waitingPoint").isEmpty();
    if (waiting || room.optBoolean("paused")) {
      a.gap(box, 8);
      LinearLayout banner = a.card(box);
      a.fill(
          banner,
          a.text(
              waiting ? tr("关键节点「%s」等你看过", room.optString("waitingPoint")) : tr("群已暂停"),
              16,
              a.INK,
              true));
      String reason = room.optString("pauseReason");
      if (!reason.isEmpty()) a.label(banner, reason);
      if (a.full()) {
        if (waiting)
          a.fill(
              banner,
              a.button(
                  tr("看过了，继续"),
                  a.BLUE,
                  a.onAccent,
                  () ->
                      a.write(
                          "room.confirmPoint",
                          obj("roomId", openRoom, "milestoneId", room.optString("waitingPointId")),
                          r -> changed(false))));
        if (room.optBoolean("paused"))
          a.fill(banner, a.button(tr("继续"), a.well, a.BLUE, () -> setPaused(false)));
      }
    }
    if (room.optBoolean("replying")) {
      LinearLayout line = a.row();
      a.gap(box, 6);
      a.grow(line, a.pc.line(tr("成员正在回复"), 14, a.INK, false));
      if (a.full())
        line.addView(
            a.button(
                tr("停止"),
                a.well,
                a.RED,
                () -> a.write("room.stop", obj("roomId", openRoom), r -> changed(false))));
      a.fill(box, line);
    }
    // Only the head is rebuilt; the messages stay as they are.
    roomHead.removeAllViews();
    a.fill(roomHead, box);
  }

  void setPaused(boolean paused) {
    a.write("room.setPaused", obj("roomId", openRoom, "paused", paused), r -> changed(false));
  }

  // Reads the messages again and redraws the page: the bubbles not sent yet
  // above the messages they follow, and the page scrolled to its newest
  // when it was at the bottom or own says the phone's own just went in.
  void roomHistory(String id, boolean own) {
    a.query(
        "room.history",
        obj("roomId", id, "limit", Rooms.PAGE),
        r -> {
          if (!id.equals(openRoom)) return;
          drawRoom(r, own);
        });
  }

  // Redraws from what the page already read (a bubble's change), keeping
  // the scroll place unless the phone's own message just went in.
  void redrawRoom() {
    if (openRoom != null) drawRoom(roomRead == null ? obj() : roomRead, false);
  }

  private void drawRoom(JSONObject r, boolean own) {
    if (openRoom == null || roomBody == null) return;
    if (r.has("posts")) roomRead = r;
    boolean follow = Rooms.follow(roomAtBottom, own);
    roomBody.removeAllViews();
    for (JSONObject p : rows(r, "posts")) {
      boolean mine = "我".equals(p.optString("sender"));
      LinearLayout box = a.card(roomBody);
      if (!mine) a.label(box, p.optString("sender"));
      a.fill(
          box,
          a.text(p.optString("text"), 16, p.optBoolean("failed") ? a.RED : mine ? a.onAccent : a.INK, false));
      box.setBackground(a.pc.surface(mine ? a.BLUE : a.WHITE, 18));
      if (mine) box.setGravity(Gravity.END);
    }
    String id = openRoom;
    for (Rooms.Pending p : Rooms.pending(id)) {
      LinearLayout box = a.card(roomBody);
      a.fill(box, a.text(p.text, 16, a.INK, false));
      box.setBackground(a.pc.surface(a.well, 18));
      LinearLayout acts = a.row();
      a.grow(
          acts,
          a.button(
              tr("重试"),
              a.well,
              a.BLUE,
              () -> sendRoom(id, p.text, p.id)));
      a.grow(acts, a.button(tr("放弃"), a.well, a.subtle, () -> {
        Rooms.forget(id, p.id);
        redrawRoom();
      }));
      a.fill(box, acts);
      box.setGravity(Gravity.END);
    }
    ScrollView sc = roomScroll; // the page may be closed by the time this runs
    if (follow) sc.post(() -> sc.fullScroll(View.FOCUS_DOWN));
  }

  // The members an @ at the end of the draft may name, as chips to tap.
  void mentions() {
    if (roomMentions == null || roomInput == null) return;
    roomMentions.removeAllViews();
    String text = roomInput.getText().toString();
    String word = Rooms.mentionWord(text);
    if (word == null) return;
    JSONObject room = openRoom == null ? null : Rooms.find(a.state, openRoom);
    List<JSONObject> all = room == null ? Collections.emptyList() : rows(room, "members");
    for (JSONObject m : Rooms.mentions(all, word)) {
      TextView chip = a.text("@" + m.optString("name"), 14, a.INK, true);
      a.pad(chip, 12, 7);
      a.pc.pill(
          chip,
          () -> {
            roomInput.setText(Rooms.insertMention(roomInput.getText().toString(), m));
            roomInput.setSelection(roomInput.length());
          });
      roomMentions.addView(chip, -2, -2);
      a.gap(roomMentions, 4);
    }
  }

  // What the last turn did, in numbers.
  void steps(LinearLayout v, List<JSONObject> steps) {
    int errors = 0, pending = 0;
    for (JSONObject e : steps)
      if (e.optBoolean("isError")) errors++;
      else if (!e.optBoolean("done")) pending++;
    LinearLayout summary = a.column();
    a.action(
        summary,
        android.graphics.Color.TRANSPARENT,
        () -> {
          LinearLayout box = a.column();
          for (JSONObject e : steps)
            a.label(
                box,
                e.optString("toolName")
                    + " · "
                    + (e.optBoolean("isError")
                        ? tr("出错")
                        : e.optBoolean("done") ? tr("完成") : tr("未完成"))
                    + "  "
                    + e.optString("agentStatus"));
          c.sheet(tr("执行步骤"), box);
        });
    a.gap(v, 10);
    a.fill(summary, a.pc.line(tr("本轮执行 · ") + steps.size() + tr(" 步"), 13, a.INK, true));
    a.pc.stats(
        summary,
        new int[] {steps.size() - errors - pending, pending, errors},
        new int[] {a.GREEN, a.BLUE, a.RED},
        new String[] {tr("成功"), tr("进行中"), tr("出错")});
    a.fill(v, summary);
    a.gap(v, 16);
  }
}
