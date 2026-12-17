package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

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
  String liveId = "", partial = "";
  TextView stream;
  String openBot;
  LinearLayout botBody;

  Workspace(MainActivity a) {
    this.a = a;
    this.c = a.controls;
  }

  EditText editing;
  final Map<String, String> drafts = new HashMap<>();

  boolean typing() {
    return editing != null && editing.isAttachedToWindow() && editing.hasFocus();
  }

  boolean searching;

  String defaultWorkspace() {
    String current = a.project != null ? a.project : a.state.optString("scratchId");
    List<JSONObject> spaces = rows(a.state, "workspaces");
    return current.isEmpty() && !spaces.isEmpty() ? spaces.get(0).optString("id") : current;
  }

  void quick() {
    String id = defaultWorkspace();
    if (id.isEmpty()) return;
    EditText field = a.editor(a.tr("给 Index 发消息…"));
    editing = field;
    String cid = a.computerId();
    field.setText(a.outbox.getDraft(cid, id, "_quick"));
    a.pc.watch(
        field,
        s -> {
          a.outbox.setDraft(cid, id, "_quick", s);
          a.saveOutbox();
        });
    a.pc.composer(
        field,
        () -> {
          runtime = "index";
          permission = null;
          a.chat(id, "", a.tr("新建会话"));
          a.input.setText(field.getText());
          c.chatOptions();
        },
        () -> {
          String text = field.getText().toString().trim();
          if (text.isEmpty()) return;
          a.sendChatMessage(
              id,
              "",
              "index",
              null,
              text,
              new JSONArray(),
              sid -> {
                a.outbox.clearDraft(cid, id, "_quick");
                a.saveOutbox();
                field.setText("");
                if (sid != null && !sid.isEmpty()) a.chat(id, sid, text);
              });
        },
        null);
  }

  void reset() {
    searching = false;
    editing = null;
    drafts.clear();
    runtime = permission = openBot = null;
    stream = null;
    botBody = null;
    liveId = partial = "";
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
    if (searching) a.pc.search(a.tr("搜索项目"), q -> projectRows(box, q.trim().toLowerCase(Locale.ROOT)));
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
      String detail = chats.size() + a.tr(" 个会话", " chats");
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
              count > 0 ? count + " " + a.tr("待处理") : "",
              false,
              () -> openProject(id));
      a.pc.gap(row, 4);
      row.addView(a.pc.icon(R.drawable.ic_chevron, 14, a.subtle));
      row.addView(
          a.pc.control(
              R.drawable.ic_more, a.tr("项目操作") + " · " + name, a.BLUE, () -> c.projectMenu(id)));
      row.setOnLongClickListener(
          v -> {
            c.projectMenu(id);
            return true;
          });
    }
    if (box.getChildCount() == 0)
      a.label(box, query.isEmpty() ? a.tr("还没有项目") : a.tr("没有匹配的项目"));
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
                t.optString("title").isEmpty() ? "未命名会话" : t.optString("title"),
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
    a.chat(t.optString("w"), t.optString("id"), t.optString("title"));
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
    return needs(id) ? "待处理" : a.running(id) ? "进行中" : "已结束";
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
      a.pc.search(a.tr("搜索会话、项目或助手"), q -> filter(box, q));
      a.fill(a.body, box);
      results(box, ts);
      return;
    }
    if (pending() > 0) a.pc.waiting(pending());
    a.pc.segment(
        a.body,
        new String[] {a.tr("按助手"), a.tr("最近会话")},
        recent ? 1 : 0,
        i -> {
          recent = i == 1;
          a.home(true);
        });
    if (recent) {
      LinearLayout box = a.column();
      a.fill(a.body, box);
      results(box, ts);
      return;
    }
    a.gap(a.body, 10);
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
      String name = a.pc.agentName(key);
      LinearLayout row =
          a.pc.listRow(
              a.body,
              a.pc.avatar(key, 50),
              name,
              latest == null
                  ? a.tr("开始新会话")
                  : a.name(latest.optString("w")) + " · " + latest.optString("title"),
              latest == null ? "" : a.pc.time(latest.optString("ts")),
              wait > 0 ? wait + " " + a.tr("待处理") : "",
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
                if (!id.isEmpty()) a.chat(id, "", a.tr("新建会话"));
                else a.toast(a.tr("请先创建项目", "Create a project first"));
              });
      if (!chats.isEmpty())
        row.setOnLongClickListener(
            v -> {
              if (!a.full() || "terminal".equals(agents.get(key))) {
                choose(name + a.tr(" 的会话", " sessions"), chats);
                return true;
              }
              c.select(
                  name,
                  Arrays.asList(a.tr("新会话"), a.tr("全部会话")),
                  i -> {
                    if (i == 1) choose(name + a.tr(" 的会话", " sessions"), chats);
                    else {
                      String wid = defaultWorkspace();
                      if (!wid.isEmpty()) {
                        runtime = agents.get(key);
                        permission = null;
                        a.chat(wid, "", a.tr("新建会话"));
                      }
                    }
                  });
              return true;
            });
    }
    List<JSONObject> bots = rows(a.state, "bots");
    if (!bots.isEmpty()) a.pc.section(a.body, a.tr("助手", "Bots") + "  " + bots.size());
    for (JSONObject bot : bots) {
      String name = bot.optString("name");
      a.pc.listRow(
          a.body,
          a.pc.avatar(name, 46),
          name,
          bot.optString("signature", bot.optString("status")),
          "",
          "",
          bot.optInt("busy") > 0,
          () -> bot(bot));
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
    a.gap(a.body, 12);
    LinearLayout box = a.column();
    a.action(box, a.well, () -> overview(id));
    a.pad(box, 14, 14);
    LinearLayout heading = a.row();
    heading.addView(pc.icon(R.drawable.ic_mode, 20, a.MUTED));
    pc.gap(heading, 8);
    a.grow(heading, pc.line(a.tr("项目概览"), 15, a.INK, true));
    heading.addView(pc.line(a.tr("近 7 天"), 13, a.MUTED, false));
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
        new String[] {a.tr("待处理"), a.tr("进行中"), a.tr("未运行")});
    a.fill(a.body, box);
    LinearLayout tools = a.row();
    if (a.capabilities.supports(Capabilities.FILES_LIST)) {
      tools.addView(
          a.button(a.tr("文件", "Files"), a.well, a.BLUE, () -> a.filesSheet.open(id, "")));
      pc.gap(tools, 8);
    }
    if (a.capabilities.supports(Capabilities.GIT_STATUS)) {
      tools.addView(
          a.button(a.tr("Git", "Git"), a.well, a.BLUE, () -> a.gitSheet.openGit(id)));
      pc.gap(tools, 8);
    }
    if (a.capabilities.supports(Capabilities.PR_GET)) {
      tools.addView(
          a.button(a.tr("PR", "PR"), a.well, a.BLUE, () -> a.gitSheet.openPr(id)));
      pc.gap(tools, 8);
    }
    if (a.full() && a.capabilities.supports(Capabilities.TERMINAL_OPEN)) {
      tools.addView(
          a.button(
              a.tr("新开终端", "Terminal"), a.TINT, a.BLUE, () -> a.mirror.openNewTerminal(id)));
    }
    if (tools.getChildCount() > 0) {
      a.gap(a.body, 10);
      HorizontalScrollView hsv = new HorizontalScrollView(a);
      hsv.setHorizontalScrollBarEnabled(false);
      hsv.addView(tools);
      a.fill(a.body, hsv);
    }
  }

  void results(LinearLayout box, List<JSONObject> ts) {
    a.pc.section(box, "会话  " + ts.size());
    for (JSONObject t : ts.subList(0, Math.min(a.limit, ts.size()))) item(box, t);
    if (ts.size() > a.limit)
      c.option(
          box,
          "查看更多",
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
      badge = "待回答";
      for (JSONObject p : rows(a.state, "pendingApprovals"))
        if (p.optJSONObject("request") != null
            && id.equals(p.optJSONObject("request").optString("sessionId"))) badge = "待确认";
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
    sections.put("全部会话", ts);
    for (String name : new String[] {"待处理", "进行中", "已结束"}) sections.put(name, new ArrayList<>());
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
    c.sheet(a.name(wid) + " · 项目概览", panel);
  }

  boolean waiting(JSONObject p) {
    return !p.optBoolean("offline") && !rows(p, "actions").isEmpty();
  }

  void todo(int n) {
    String[] names = {"待处理", "进行中", "已结束", "通知"};
    int active = 0;
    for (JSONObject t : list(null)) if (a.running(t.optString("id"))) active++;
    for (JSONObject p : rows(a.state, "panelTasks"))
      if (!waiting(p) && p.optString("state").matches("running|planning|queued")) active++;
    a.pc.segment(
        a.body,
        new String[] {
          a.tr("待处理") + (n > 0 ? " " + n : ""),
          a.tr("进行中") + (active > 0 ? " " + active : ""),
          a.tr("已结束"),
          a.tr("通知")
        },
        group,
        i -> {
          group = i;
          a.home(true);
        });
    if (a.capabilities.supports(Capabilities.AUTOMATIONS_LIST)) {
      a.gap(a.body, 10);
      a.fill(
          a.body,
          a.button(
              a.tr("自动化任务与启停", "Automations"),
              a.well,
              a.BLUE,
              a.opsSheet::openAutomations));
    }
    if (group == 3) {
      List<JSONObject> alerts = rows(a.state, "taskAlerts");
      if (alerts.isEmpty()) a.label(a.body, "暂无通知");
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
      if (n == 0) {
        a.gap(a.body, 65);
        a.fill(a.body, a.pc.center("没有等你的事", 19, a.INK, true));
        a.label(a.body, "审批、Index 交来的问题和等你按键的终端会出现在这里。");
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
                              r -> a.toast("已提交"))));
        }
      c.option(
          box,
          "查看改动",
          () -> c.diff(obj("plugin", p.optString("plugin"), "panelId", p.optString("id"))));
    }
    String last = "";
    int count = 0;
    for (JSONObject t : list(null)) {
      if (group == 1 ? !a.running(t.optString("id")) : !names[group].equals(status(t))) continue;
      if (group == 0 && !t.optString("kind").equals("terminal")) continue;
      if (group == 2) {
        String day = "更早";
        try {
          long age =
              LocalDate.now().toEpochDay()
                  - Instant.parse(t.getString("ts"))
                      .atZone(ZoneId.systemDefault())
                      .toLocalDate()
                      .toEpochDay();
          day = age <= 0 ? "今天" : age == 1 ? "昨天" : age < 7 ? "近 7 天" : "更早";
        } catch (Exception ignored) {
        }
        if (!last.equals(day)) a.label(a.body, day);
        last = day;
      }
      if (++count > a.limit) {
        c.option(
            a.body,
            "查看更多",
            () -> {
              a.limit += 50;
              a.home(false);
            });
        break;
      }
      item(a.body, t);
    }
    if (group == 1) c.runtimeRows(a.body, "运行时");
  }

  void bot(JSONObject bot) {
    String id = bot.optString("id");
    openBot = id;
    LinearLayout v = a.column();
    a.fill(
        v,
        a.button(
            a.tr("Bot 设置", "Bot Settings"),
            a.well,
            a.BLUE,
            () -> a.opsSheet.openBotSettings(id)));
    a.gap(v, 8);
    botBody = a.column();
    a.fill(v, botBody);
    if (a.full()) {
      EditText input = a.editor(a.tr("发送消息"));
      String cid = a.computerId();
      input.setText(a.outbox.getDraft(cid, "_bot", id));
      a.pc.watch(
          input,
          s -> {
            a.outbox.setDraft(cid, "_bot", id, s);
            a.saveOutbox();
          });
      a.fill(v, input);
      c.option(
          v,
          a.tr("发送"),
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
                  a.outbox.clearDraft(cid, "_bot", id);
                  a.saveOutbox();
                  input.setText("");
                  history(id);
                });
          });
    }
    Dialog dialog = c.sheet(bot.optString("name"), v);
    dialog.setOnDismissListener(
        d -> {
          c.dialogs.remove(dialog);
          openBot = null;
          botBody = null;
        });
    history(id);
  }

  void history(String id) {
    a.query(
        "bot.history",
        obj("botId", id),
        r -> {
          if (!id.equals(openBot)) return;
          botBody.removeAllViews();
          for (JSONObject m : rows(r, "messages")) {
            JSONObject card = m.optJSONObject("card");
            LinearLayout box = a.card(botBody);
            a.label(box, m.optString("from").equals("me") ? "你" : "助手");
            a.fill(
                box,
                a.text(
                    m.optString("text", card == null ? "" : card.optString("title")),
                    16,
                    a.INK,
                    false));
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
        });
  }

  void event(JSONObject push) {
    if (openBot != null && openBot.equals(push.optString("botId"))) history(openBot);
    if (a.session == null || !a.project.equals(push.optString("workspaceId"))) return;
    JSONObject ev = push.optJSONObject("event"), p = ev == null ? null : ev.optJSONObject("Params");
    if (p == null || !a.session.equals(p.optString("sessionId"))) return;
    JSONObject e = p.optJSONObject("event");
    if (e == null) return;
    String type = e.optString("type");
    if (!liveId.equals(a.session)) {
      partial = "";
      liveId = a.session;
    }
    if (type.equals("assistant/live-chunk")) {
      JSONObject data = e.optJSONObject("data"),
          chunk = data == null ? null : data.optJSONObject("chunk");
      if (chunk != null
          && chunk.optString("type").equals("text-delta")
          && partial.length() < 128000) partial += chunk.optString("text");
    } else if (type.equals("assistant/message") || type.equals("turn/end")) partial = "";
    if (stream != null) {
      stream.setText(partial);
      stream.setVisibility(partial.isEmpty() ? View.GONE : View.VISIBLE);
    }
  }

  void synced() {
    if (a.session == null || !a.session.equals(liveId)) {
      partial = "";
      stream = null;
    }
  }

  void live(LinearLayout v) {
    stream = a.text(partial, 16, a.INK, false);
    if (partial.isEmpty()) stream.setVisibility(View.GONE);
    a.fill(v, stream);
    if (a.running(a.session) && !needs(a.session)) a.label(v, "正在执行…");
  }

  void stats(LinearLayout v, List<JSONObject> all) {
    List<JSONObject> steps = new ArrayList<>();
    for (JSONObject e : all) {
      if ("user".equals(e.optString("kind"))) steps.clear();
      if ("tool".equals(e.optString("kind"))) steps.add(e);
    }
    if (steps.isEmpty()) return;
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
                    + (e.optBoolean("isError") ? "出错" : e.optBoolean("done") ? "完成" : "未完成")
                    + "  "
                    + e.optString("agentStatus"));
          c.sheet("执行步骤", box);
        });
    a.gap(v, 10);
    a.fill(summary, a.pc.line("本轮执行 · " + steps.size() + " 步", 13, a.INK, true));
    a.pc.stats(
        summary,
        new int[] {steps.size() - errors - pending, pending, errors},
        new int[] {a.GREEN, a.BLUE, a.RED},
        new String[] {"成功", "进行中", "出错"});
    a.fill(v, summary);
    a.gap(v, 16);
  }
}
