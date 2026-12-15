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

  void quick() {
    List<JSONObject> spaces = rows(a.state, "workspaces");
    if (spaces.isEmpty()) return;
    String current = a.project != null ? a.project : a.state.optString("scratchId");
    String id = current.isEmpty() ? spaces.get(0).optString("id") : current;
    LinearLayout v = a.row();
    a.pad(v, 12, 5);
    EditText field = a.editor("发给 Index · " + a.name(id));
    editing = field;
    field.setText(drafts.getOrDefault(id, ""));
    field.addTextChangedListener(
        new android.text.TextWatcher() {
          public void beforeTextChanged(CharSequence s, int start, int count, int after) {}

          public void onTextChanged(CharSequence s, int start, int before, int count) {
            drafts.put(id, s.toString());
          }

          public void afterTextChanged(android.text.Editable e) {}
        });
    v.addView(
        a.button(
            "选项",
            BG,
            BLUE,
            () -> {
              runtime = "index";
              permission = null;
              a.chat(id, "", "新建会话");
              a.input.setText(field.getText());
              c.chatOptions();
            }));
    a.grow(v, field);
    v.addView(
        a.button(
            "发送",
            BLUE,
            WHITE,
            () -> {
              String text = field.getText().toString().trim();
              if (text.isEmpty()) return;
              a.write(
                  "task.send",
                  obj("workspaceId", id, "runtimeKind", "index", "text", text),
                  r -> {
                    drafts.remove(id);
                    if (!r.optString("sessionId").isEmpty())
                      a.chat(id, r.optString("sessionId"), text);
                  });
            }));
    a.fill(a.bottom, v);
  }

  void reset() {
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
    LinearLayout actions = a.row();
    a.grow(actions, a.button("搜索项目", TINT, BLUE, () -> search(true)));
    if (a.full()) a.grow(actions, a.button("新建项目", BLUE, WHITE, () -> c.dirs(null)));
    a.fill(a.body, actions);
    a.gap(a.body, 14);
    for (JSONObject w : rows(a.state, "workspaces")) {
      String id = w.optString("id");
      LinearLayout card = a.card(a.body), head = a.row();
      a.grow(head, a.text(w.optString("name"), 18, INK, true));
      head.addView(a.button("更多", TINT, BLUE, () -> c.projectMenu(id)));
      a.fill(card, head);
      a.label(card, a.tasks(id).size() + " 个会话 · " + w.optString("dir"));
      a.action(card, WHITE, () -> openProject(id));
      a.pad(card, 16, 14);
      card.setOnLongClickListener(
          v -> {
            c.projectMenu(id);
            return true;
          });
    }
    if (rows(a.state, "workspaces").isEmpty()) a.label(a.body, "还没有项目");
  }

  void openProject(String id) {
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

  void search(boolean projects) {
    c.ask(
        projects ? "搜索项目" : "搜索会话",
        projects ? "名称或路径" : "标题、项目或执行者",
        "",
        q -> {
          String filter = q.toLowerCase(Locale.ROOT);
          if (projects) {
            List<String> names = new ArrayList<>(), ids = new ArrayList<>();
            for (JSONObject w : rows(a.state, "workspaces")) {
              String s = w.optString("name") + " · " + w.optString("dir");
              if (s.toLowerCase(Locale.ROOT).contains(filter)) {
                names.add(s);
                ids.add(w.optString("id"));
              }
            }
            c.select("匹配的项目", names, i -> openProject(ids.get(i)));
          } else {
            List<JSONObject> ts = list(a.project);
            ts.removeIf(t -> !title(t).toLowerCase(Locale.ROOT).contains(filter));
            choose("匹配的会话", ts);
          }
        });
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
    LinearLayout bar = a.row();
    a.grow(bar, a.button("搜索", TINT, BLUE, () -> search(false)));
    if (a.project != null) a.grow(bar, a.button("项目概览", TINT, BLUE, () -> overview(a.project)));
    if (a.full()) a.grow(bar, a.button("新建会话", BLUE, WHITE, a::newChat));
    a.fill(a.body, bar);
    a.gap(a.body, 10);
    if (a.project != null) c.option(a.body, "项目操作", () -> c.projectMenu(a.project));
    List<JSONObject> ts = list(a.project);
    if (a.project == null) {
      if (pending() > 0)
        c.option(
            a.body,
            pending() + " 件事需要你处理 ›",
            () -> {
              group = 0;
              a.switchTab(2);
            });
      LinearLayout tabs = a.row();
      a.grow(
          tabs,
          a.button(
              "按助手",
              recent ? BG : WHITE,
              recent ? MUTED : BLUE,
              () -> {
                recent = false;
                a.home(true);
              }));
      a.grow(
          tabs,
          a.button(
              "最近会话",
              recent ? WHITE : BG,
              recent ? BLUE : MUTED,
              () -> {
                recent = true;
                a.home(true);
              }));
      a.fill(a.body, tabs);
      a.gap(a.body, 10);
      if (!recent) {
        Map<String, String> agents = new LinkedHashMap<>();
        for (JSONObject r : rows(a.state, "availableRuntimes"))
          if (r.optBoolean("ready")) agents.put(r.optString("kind"), r.optString("title"));
        for (JSONObject t : ts) agents.putIfAbsent(t.optString("kind"), t.optString("kind"));
        for (String kind : agents.keySet()) {
          List<JSONObject> chats = new ArrayList<>();
          for (JSONObject t : ts) if (kind.equals(t.optString("kind"))) chats.add(t);
          String name = kind.equals("terminal") ? "终端会话" : agents.get(kind);
          int wait = 0, active = 0;
          for (JSONObject t : chats) {
            if (needs(t.optString("id"))) wait++;
            else if (a.running(t.optString("id"))) active++;
          }
          LinearLayout card = a.card(a.body), h = a.row();
          a.grow(
              h,
              a.text(
                  name
                      + (wait > 0
                          ? " · " + wait + " 待处理"
                          : active > 0 ? " · " + active + " 进行中" : ""),
                  17,
                  INK,
                  true));
          if (!chats.isEmpty())
            h.addView(a.button("全部 " + chats.size(), TINT, BLUE, () -> choose(name, chats)));
          a.fill(card, h);
          a.label(card, chats.isEmpty() ? "开始新会话" : title(chats.get(0)));
          a.action(
              card,
              WHITE,
              () -> {
                if (!chats.isEmpty()) {
                  open(chats.get(0));
                  return;
                }
                if (!a.full()) return;
                runtime = kind;
                permission = null;
                pickWorkspace();
              });
          a.pad(card, 16, 12);
          card.setOnLongClickListener(
              v -> {
                choose(name, chats);
                return true;
              });
        }
        for (JSONObject bot : rows(a.state, "bots"))
          a.item(
              bot.optString("name"),
              "Bot · " + bot.optString("signature", bot.optString("status")),
              bot.optInt("busy") > 0,
              () -> bot(bot));
        if (agents.isEmpty() && ts.isEmpty()) a.label(a.body, "暂无可用执行者");
        return;
      }
    }
    if (ts.isEmpty()) a.label(a.body, "还没有会话");
    for (JSONObject t : ts.subList(0, Math.min(a.limit, ts.size()))) item(t);
    if (ts.size() > a.limit)
      c.option(
          a.body,
          "查看更多",
          () -> {
            a.limit += 50;
            a.home(false);
          });
  }

  void pickWorkspace() {
    List<String> labels = new ArrayList<>(), ids = new ArrayList<>();
    for (JSONObject w : rows(a.state, "workspaces")) {
      labels.add(w.optString("name"));
      ids.add(w.optString("id"));
    }
    c.select("选择项目", labels, i -> a.chat(ids.get(i), "", "新建会话"));
  }

  void item(JSONObject t) {
    String date = t.optString("ts");
    a.item(
        t.optString("title"),
        status(t)
            + " · "
            + a.name(t.optString("w"))
            + " · "
            + t.optString("kind")
            + " · "
            + date.substring(0, Math.min(date.length(), 10)),
        !status(t).equals("已结束"),
        () -> open(t));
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
    LinearLayout tabs = a.row();
    String[] names = {"待处理", "进行中", "已结束"};
    for (int i = 0; i < 3; i++) {
      int j = i;
      a.grow(
          tabs,
          a.button(
              names[i],
              i == group ? TINT : WHITE,
              i == group ? BLUE : MUTED,
              () -> {
                group = j;
                a.home(true);
              }));
    }
    a.fill(a.body, tabs);
    a.gap(a.body, 12);
    if (group == 0) {
      if (n == 0) a.label(a.body, "没有待处理的事项");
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
      a.fill(box, a.text(p.optString("title"), 17, INK, true));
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
    if (group == 1) c.option(a.body, "运行中的执行者", c::runtimes);
    String last = "";
    int count = 0;
    for (JSONObject t : list(null)) {
      if (!names[group].equals(status(t))) continue;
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
      item(t);
    }
    if (group == 2)
      for (JSONObject alert : rows(a.state, "taskAlerts"))
        a.label(a.body, alert.optString("message"));
  }

  void bot(JSONObject bot) {
    String id = bot.optString("id");
    openBot = id;
    LinearLayout v = a.column();
    botBody = a.column();
    a.fill(v, botBody);
    if (a.full()) {
      EditText input = a.editor("发送消息");
      a.fill(v, input);
      c.option(
          v,
          "发送",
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
          });
    }
    AlertDialog dialog = c.sheet(bot.optString("name"), v);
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
                    INK,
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
    stream = a.text(partial, 16, INK, false);
    if (partial.isEmpty()) stream.setVisibility(View.GONE);
    a.fill(v, stream);
    if (a.running(a.session)) a.label(v, "正在执行…");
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
    c.option(
        v,
        "本轮 " + steps.size() + " 步 · " + pending + " 未完成 · " + errors + " 出错",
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
  }
}
