package cloud.precinct.alcovego;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.function.Predicate;
import org.json.*;

// Names for executors as the phone shows them: runtime kind "index" (and
// legacy "dsh") is the built-in executor, not Index the butler contact.
final class RuntimeNames {
  static final String INDEX_NAME = "Index";
  /// The botId the desktop answers Index's own conversation under.
  static final String BUTLER_BOT = "index";

  // Whether the computer offers Index's own conversation: it says so in its
  // snapshot (assistant). An older computer, or one without the daily
  // assistant, leaves it out, and the phone shows only the built-in executor.
  static boolean butler(JSONObject state) {
    return state != null && state.optBoolean("assistant");
  }

  // The sessions the assistant runs herself (assistantSessions), so her
  // approvals and questions are shown in her conversation.
  static List<String> butlerSessions(JSONObject state) {
    List<String> out = new ArrayList<>();
    JSONArray a = state == null ? null : state.optJSONArray("assistantSessions");
    if (a != null) for (int i = 0; i < a.length(); i++) out.add(a.optString(i));
    return out;
  }

  // A bot only owns the requests from the tasks the computer assigned it.
  // Index's own sessions are separate from tasks run by the built-in executor.
  static boolean ownsRequest(JSONObject state, String bot, JSONObject pending) {
    JSONObject req = pending.optJSONObject("request");
    String sid = req == null ? "" : req.optString("sessionId");
    if (bot.isEmpty() || sid.isEmpty() || state == null) return false;
    if (BUTLER_BOT.equals(bot)) return butler(state) && butlerSessions(state).contains(sid);
    JSONObject tasks = state.optJSONObject("tasks");
    if (tasks == null) return false;
    for (JSONObject task : Rules.rows(tasks, pending.optString("workspaceId")))
      if (sid.equals(task.optString("id")) && bot.equals(task.optString("botId"))) return true;
    return false;
  }

  // The contact opens the same task it previews. A request comes first,
  // then an active task. Break ties by the list's newest-first order.
  static JSONObject preferredChat(List<JSONObject> chats, Predicate<JSONObject> waiting,
      Predicate<JSONObject> running) {
    JSONObject selected = null;
    int best = -1;
    for (JSONObject chat : chats) {
      int rank = (waiting.test(chat) ? 2 : 0) + (running.test(chat) ? 1 : 0);
      if (rank > best) {
        selected = chat;
        best = rank;
        if (best == 3) break;
      }
    }
    return selected;
  }

  // Where 消息's own composer sends. To Index's conversation when the
  // computer has it (she is named as the computer names her); else a new
  // task on the built-in executor, named as that, never a butler the
  // computer does not have.
  static final class ComposerTarget {
    final boolean butler;
    final String name;

    private ComposerTarget(boolean butler, String name) {
      this.butler = butler;
      this.name = name;
    }

    // The composer's placeholder.
    String hint() {
      return Strings.tr("给 %s 发消息…", name);
    }

    // The options button beside the composer: only a task takes where it
    // runs, by whom, its mode and model; the butler's conversation takes
    // none, so none is shown.
    boolean showsTaskOptions() {
      return !butler;
    }

    @Override
    public boolean equals(Object o) {
      return o instanceof ComposerTarget && ((ComposerTarget) o).butler == butler && ((ComposerTarget) o).name.equals(name);
    }

    @Override
    public int hashCode() {
      return (butler ? 31 : 1) * name.hashCode();
    }

    @Override
    public String toString() {
      return (butler ? "butler:" : "task:") + name;
    }
  }

  static ComposerTarget composer(JSONObject state, String butlerName) {
    return butler(state)
        ? new ComposerTarget(true, butlerName)
        : new ComposerTarget(false, builtinName());
  }

  // The botId the composer sends to, null for a task.
  static String botId(ComposerTarget t) {
    return t.butler ? BUTLER_BOT : null;
  }

  // What a line of a conversation shows when its text is empty or short:
  // one sent with files but no text names them, and one with text has
  // them appended.
  static String lineOf(JSONObject m) {
    String text = shown(m);
    return m.optString("from").equals("me") ? Strings.tr("你：%s", text) : text;
  }

  // The same without who said it, for a bubble that names them above.
  static String shown(JSONObject m) {
    String text = m.optString("text").trim();
    JSONArray files = m.optJSONArray("files");
    List<String> names = new ArrayList<>();
    if (files != null) for (int i = 0; i < files.length(); i++) if (!files.optString(i).isEmpty()) names.add(files.optString(i));
    if (!names.isEmpty()) {
      StringBuilder joined = new StringBuilder();
      for (String n : names) {
        if (joined.length() > 0) joined.append("、");
        String word = fileWord(n) ? Strings.tr("图片：%s", n) : Strings.tr("文件：%s", n);
        joined.append(word);
      }
      text = text.isEmpty() ? joined.toString() : text + " · " + joined;
    }
    if (m.optJSONObject("card") != null && m.optJSONObject("card").optString("title").length() > 0) {
      String title = m.optJSONObject("card").optString("title");
      text = text.isEmpty() ? title : title + " · " + text;
    }
    JSONObject card = m.optJSONObject("card");
    if (card != null && text.isEmpty()) text = card.optString("question").trim();
    if (card != null && text.isEmpty()) text = card.optString("body").trim();
    return text.isEmpty() ? Strings.tr("（卡片消息）") : text;
  }

  private static boolean fileWord(String name) {
    int dot = name.lastIndexOf('.');
    String ext = dot < 0 ? "" : name.substring(dot + 1).toLowerCase(Locale.ROOT);
    return Arrays.asList("png", "jpg", "jpeg", "gif", "webp", "heic").contains(ext);
  }

  static String key(String kind) {
    String k = kind == null ? "" : kind.toLowerCase(Locale.ROOT).replaceFirst("-native$", "");
    if (k.equals("dsh") || k.isEmpty()) return "index";
    return k.equals("claude-code") ? "claude" : k;
  }

  static boolean builtin(String kind) { return key(kind).equals("index"); }

  // Index's name and portrait belong to the butler contact; an executor is
  // named by its kind, never by a title an older desktop still sends ("Index").
  static String indexName() { return INDEX_NAME; }

  static String builtinName() { return Strings.tr("内置执行者"); }

  static String runtimeName(String kind, String providerTitle) {
    String k = key(kind);
    if (k.equals("index")) return builtinName();
    if (k.equals("shell") || k.equals("terminal")) return Strings.tr("终端");
    if (providerTitle != null && !providerTitle.isEmpty()) return providerTitle;
    if (k.equals("claude")) return "Claude Code";
    return k.substring(0, 1).toUpperCase(Locale.ROOT) + k.substring(1);
  }

  // With no writable provider, keep the direct chat. Its clock can
  // still show older tasks without creating a second row for the CLI.
  static String directAgent(JSONObject bot, JSONArray runtimes) {
    if (!"local-agent".equals(bot.optString("source")) || hideLocalAgentBot(bot, runtimes))
      return "";
    String id = key(bot.optString("id"));
    return id.equals("index") ? "" : id;
  }

  // A coding CLI's synced bot (source local-agent) is left out of 消息 when
  // the computer offers that executor for new conversations; without it the
  // bot stays as the only entry.
  static boolean hideLocalAgentBot(JSONObject bot, JSONArray runtimes) {
    if (!"local-agent".equals(bot.optString("source"))) return false;
    String id = key(bot.optString("id"));
    if (runtimes == null) return false;
    for (int i = 0; i < runtimes.length(); i++) {
      JSONObject r = runtimes.optJSONObject(i);
      if (r == null || !r.optBoolean("ready") || r.optBoolean("readOnly")) continue;
      if (key(r.optString("kind")).equals(id)) return true;
    }
    return false;
  }
}
