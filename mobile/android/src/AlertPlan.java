package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import java.util.*;
import org.json.*;

// What one notification says, where it leads and what may be answered from it.
// It stays on this phone, so it may name the conversation and the command.
final class AlertPlan {
  // More than this may not be readable in whole on a notification.
  private static final int MAX_COMMAND = 400, MAX_LINES = 8;

  String type = "other", title = "", text = "";
  String computer = "", workspace = "", session = "", request = "", bot = "", question = "", name = "";
  // found: the request itself is known, not only that there is one.
  boolean reject, allow, reply, found;

  // The same for the two ways a request is told, and for the newest word on a
  // conversation: a later one takes the place of the one before.
  String key() {
    if (!request.isEmpty()) return "request:" + computer + ":" + request;
    if (session.isEmpty()) return type + ":" + computer + ":" + bot;
    return (asks() ? type : "turn") + ":" + computer + ":" + session;
  }

  boolean asks() {
    return type.equals("approval") || type.equals("question");
  }

  // Whether what is allowed is known in whole. The computer cuts a long command
  // and marks the cut.
  static boolean whole(JSONObject request) {
    String reason = request.optString("reason").trim();
    if (reason.isEmpty() || reason.endsWith("…") || reason.endsWith("...")) return false;
    String tool = request.optString("toolName").toLowerCase(Locale.ROOT);
    if (!tool.equals("bash") && !tool.equals("shell") && !tool.equals("exec")) return true;
    return !command(reason).isEmpty();
  }

  // The part after the first colon, as the approval card shows it.
  static String command(String reason) {
    int at = colon(reason);
    return at < 0 ? "" : reason.substring(at + 1).trim();
  }

  static String before(String reason) {
    int at = colon(reason);
    return at < 0 ? reason : reason.substring(0, at).trim();
  }

  private static int colon(String reason) {
    int wide = reason.indexOf("：");
    return wide >= 0 ? wide : reason.indexOf(": ");
  }

  private static boolean brief(String text) {
    int lines = 1;
    for (int i = 0; i < text.length(); i++) if (text.charAt(i) == '\n') lines++;
    return text.length() <= MAX_COMMAND && lines <= MAX_LINES;
  }

  private static JSONObject find(JSONObject state, String field, String request, String session) {
    for (JSONObject p : Rules.rows(state, field)) {
      JSONObject r = p.optJSONObject("request");
      if (r == null) continue;
      if (request.isEmpty()
          ? !session.isEmpty() && session.equals(r.optString("sessionId"))
          : request.equals(r.optString("requestId"))) return p;
    }
    return null;
  }

  static JSONObject task(JSONObject state, String workspace, String session) {
    JSONObject all = state.optJSONObject("tasks");
    if (all == null || session.isEmpty()) return null;
    for (Iterator<String> it = all.keys(); it.hasNext(); ) {
      String wid = it.next();
      if (!workspace.isEmpty() && !workspace.equals(wid)) continue;
      for (JSONObject t : Rules.rows(all, wid))
        if (session.equals(t.optString("id"))) return obj("workspace", wid, "task", t);
    }
    return null;
  }

  static boolean locked(JSONObject task) {
    return task.optJSONObject("terminal") != null
        || "terminal".equals(task.optString("runtime"))
        || !task.optString("handedTo").isEmpty();
  }

  // state is the last one the computer gave. Null when p is not worth telling.
  static AlertPlan of(String method, JSONObject p, JSONObject state, JSONObject computer) {
    if (!method.equals("remote.taskAlert") && !method.endsWith(".new")) return null;
    AlertPlan a = new AlertPlan();
    a.type = Prefs.alert(method, p.optString("kind"));
    a.computer = computer.optString("id");
    a.name = computer.optString("name", "AlcoveGO");
    a.session = p.optString("session");
    a.workspace = p.optString("workspace", p.optString("workspaceId"));
    a.request = p.optString("request");
    a.bot = p.optString("bot");
    a.text = p.optString("message");
    boolean full = "full".equals(state.optString("role"));
    JSONObject request = null;
    if (a.asks()) {
      JSONObject pending = p;
      if (p.optJSONObject("request") == null)
        pending =
            find(
                state,
                a.type.equals("approval") ? "pendingApprovals" : "pendingQuestions",
                a.request,
                a.session);
      request = pending == null ? null : pending.optJSONObject("request");
      if (request == null && p.optJSONObject("request") != null) a.request = "";
      if (request != null) {
        a.found = true;
        a.request = request.optString("requestId");
        a.session = request.optString("sessionId");
        a.workspace = pending.optString("workspaceId", a.workspace);
      }
    }
    JSONObject known = task(state, a.workspace, a.session);
    if (known != null) {
      a.workspace = known.optString("workspace");
      a.title = known.optJSONObject("task").optString("title");
    }
    if (a.title.isEmpty()) a.title = p.optString("title");
    if (a.title.isEmpty()) a.title = a.name;
    if (request != null && a.type.equals("approval")) {
      a.text = request.optString("reason").trim();
      if (a.text.isEmpty()) a.text = tr("执行 ") + request.optString("toolName", tr("操作"));
      a.reject = full;
      a.allow = full && whole(request) && brief(a.text);
    } else if (request != null) {
      List<JSONObject> questions = Rules.rows(request, "questions");
      StringBuilder all = new StringBuilder();
      for (JSONObject q : questions)
        all.append(all.length() == 0 ? "" : "\n").append(q.optString("question"));
      if (all.length() > 0) a.text = all.toString();
      if (questions.size() == 1) {
        a.question = questions.get(0).optString("id");
        for (JSONObject option : Rules.rows(questions.get(0), "options"))
          a.text += "\n· " + option.optString("label");
        a.reply = full;
      }
    } else if (!a.asks())
      a.reply =
          full
              && a.bot.isEmpty()
              && known != null
              && (a.type.equals("done") || a.type.equals("failed"))
              && !locked(known.optJSONObject("task"));
    if (a.text.isEmpty()) a.text = tr("有新的待处理事项");
    if (a.request.isEmpty()) a.reject = a.allow = false;
    return a;
  }

  // The answer to a question written in its notification.
  JSONObject answer(String text) {
    return obj(
        "requestId",
        request,
        "answers",
        new JSONArray()
            .put(obj("id", question, "selected", new JSONArray(), "custom", text)));
  }

  JSONObject message(String text, String id) {
    return obj(
        "workspaceId", workspace, "sessionId", session, "text", text, "mode", "queue", "messageId",
        id);
  }

  JSONObject save() {
    return obj(
        "type", type, "title", title, "text", text, "computer", computer, "workspace", workspace,
        "session", session, "request", request, "bot", bot, "question", question, "name", name, "reply",
        reply);
  }

  static AlertPlan restore(String saved) {
    AlertPlan a = new AlertPlan();
    try {
      JSONObject o = new JSONObject(saved);
      a.type = o.optString("type");
      a.title = o.optString("title");
      a.text = o.optString("text");
      a.computer = o.optString("computer");
      a.workspace = o.optString("workspace");
      a.session = o.optString("session");
      a.request = o.optString("request");
      a.bot = o.optString("bot");
      a.question = o.optString("question");
      a.name = o.optString("name");
      a.reply = o.optBoolean("reply");
    } catch (JSONException e) {
      return a;
    }
    return a;
  }

  // What came while the phone was away: the alerts after the last one seen, and
  // every request still waiting.
  static List<AlertPlan> missed(JSONObject state, JSONObject computer, long since) {
    Map<String, AlertPlan> all = new LinkedHashMap<>();
    List<JSONObject> alerts = Rules.rows(state, "taskAlerts");
    for (int i = alerts.size() - 1; i >= 0; i--) {
      JSONObject p = alerts.get(i);
      if (since <= 0 || p.optLong("at") <= since) continue;
      AlertPlan a = of("remote.taskAlert", p, state, computer);
      // A request that was answered meanwhile asks for nothing.
      if (a == null || a.asks()) continue;
      all.remove(a.key());
      all.put(a.key(), a);
    }
    List<AlertPlan> out = new ArrayList<>(all.values());
    if (out.size() > 5) out = new ArrayList<>(out.subList(out.size() - 5, out.size()));
    for (String field : new String[] {"pendingApprovals", "pendingQuestions"})
      for (JSONObject p : Rules.rows(state, field)) {
        AlertPlan a =
            of(
                field.equals("pendingApprovals") ? "remote.approval.new" : "remote.question.new",
                p,
                state,
                computer);
        if (a != null) out.add(a);
      }
    return out;
  }

  static long newest(JSONObject state) {
    long at = 0;
    for (JSONObject p : Rules.rows(state, "taskAlerts")) at = Math.max(at, p.optLong("at"));
    return at;
  }
}
