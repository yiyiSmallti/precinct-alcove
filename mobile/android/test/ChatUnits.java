package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.io.File;
import java.nio.file.Files;
import java.util.*;
import org.json.*;

// What a conversation shows, asks for and keeps, and what a notification says.
final class ChatUnits {
  private static void same(Object want, Object got) {
    if (!Objects.equals(want, got))
      throw new AssertionError("want <" + want + "> got <" + got + ">");
  }

  static void run() throws Exception {
    same("读取文件", Turns.toolLabel("read_file"));
    same("修改文件", Turns.toolLabel("apply_patch"));
    same("提交计划", Turns.toolLabel("exit_plan_mode"));
    same("my.call", Turns.toolLabel("my.call"));
    same("要选哪个？", RuntimeNames.lineOf(obj("from", "bot", "card", obj("question", "要选哪个？"))));
    botRequests();
    preferredChat();
    rows();
    blocks();
    turns();
    paging();
    live();
    olderComputer();
    needs();
    alerts();
    missed();
    chats();
    once();
  }

  private static void preferredChat() {
    JSONObject recent = obj("id", "recent"), active = obj("id", "active"), older = obj("id", "older");
    List<JSONObject> chats = Arrays.asList(recent, active, older);
    same(null, RuntimeNames.preferredChat(Collections.emptyList(), t -> true, t -> true));
    same(recent, RuntimeNames.preferredChat(chats, t -> false, t -> false));
    same(active, RuntimeNames.preferredChat(chats, t -> false, t -> t != recent));
    same(older, RuntimeNames.preferredChat(chats, t -> t == older, t -> t == active));
    same(active, RuntimeNames.preferredChat(chats, t -> true, t -> t != recent));
  }

  private static void botRequests() {
    JSONObject req = obj("workspaceId", "one", "request", obj("sessionId", "s"));
    JSONObject state = obj("assistant", true, "assistantSessions", new JSONArray().put("mine"),
        "tasks", obj("one", new JSONArray().put(obj("id", "s", "botId", "helper")),
            "two", new JSONArray().put(obj("id", "s", "botId", "other"))));
    same(true, RuntimeNames.ownsRequest(state, "helper", req));
    same(false, RuntimeNames.ownsRequest(state, "other", req));
    same(false, RuntimeNames.ownsRequest(state, "index", req));
    same(false, RuntimeNames.ownsRequest(state, "", req));
    same(true, RuntimeNames.ownsRequest(state, "index", obj("request", obj("sessionId", "mine"))));
    same(false, RuntimeNames.ownsRequest(state, "helper", obj("request", obj("sessionId", "mine"))));
  }

  private static void rows() {
    Rows d = Rows.diff(Arrays.asList("a", "b", "c"), Arrays.asList("a", "x", "y", "c"));
    same("1 1 2", d.same + " " + d.removed + " " + d.added);
    d = Rows.diff(Arrays.asList("a", "a"), Arrays.asList("a", "a", "a"));
    same("2 0 1", d.same + " " + d.removed + " " + d.added);
    d = Rows.diff(new ArrayList<>(), Arrays.asList("a"));
    same("0 0 1", d.same + " " + d.removed + " " + d.added);
    same(false, Rows.print("ab").equals(Rows.print("ba")));
  }

  private static String shape(List<Blocks.Block> blocks) {
    StringBuilder s = new StringBuilder();
    for (Blocks.Block b : blocks)
      s.append(b.code() ? b.lang + (b.open ? "<" : "|") : "").append(b.text).append('/');
    return s.toString();
  }

  private static void blocks() {
    String fence = "\u0060\u0060\u0060",
        text = "Hello\n\n" + fence + "Go\nx := 1\n" + fence + "\nbye **now**";
    // Written letter by letter it ends as it is when read at once.
    Blocks grown = new Blocks();
    List<Blocks.Block> last = null;
    for (int i = 0; i <= text.length(); i++) {
      List<Blocks.Block> now = grown.update(text.substring(0, i), true);
      for (Blocks.Block b : now) same(false, b.text.contains("\u0060"));
      last = now;
    }
    same("Hello/go|x := 1\n/bye **now**/", shape(last));
    same(shape(new Blocks().update(text, false)), shape(grown.update(text, false)));

    // What is finished stays the same object while the end grows.
    Blocks b = new Blocks();
    Blocks.Block first = b.update(text, true).get(1);
    same(true, first == b.update(text + " and later", true).get(1));

    // Long prose is cut at an empty line, and only there.
    StringBuilder all = new StringBuilder();
    for (int i = 0; i < 200; i++) all.append("line ").append(i).append(i % 10 == 9 ? "\n\n" : "\n");
    List<Blocks.Block> parts = new Blocks().update(all.toString(), false);
    same(true, parts.size() > 1);
    StringBuilder joined = new StringBuilder();
    for (Blocks.Block p : parts) {
      same(true, p.text.length() < 2 * Blocks.CHUNK);
      joined.append(joined.length() == 0 ? "" : "\n\n").append(p.text);
    }
    same(all.toString().trim(), joined.toString());

    // Another text starts over. A fence left open is still code.
    same("other/", shape(b.update("other", false)));
    same("sh<ls/", shape(new Blocks().update(fence + "sh\nls", false)));
  }

  private static JSONObject said(String kind, String text) {
    return obj("kind", kind, "text", text);
  }

  private static JSONObject step(String name, boolean done) {
    return obj("kind", "tool", "toolName", name, "done", done);
  }

  private static String types(List<Turns.Row> rows) {
    StringBuilder s = new StringBuilder();
    for (Turns.Row r : rows) s.append(r.type);
    return s.toString();
  }

  private static void turns() {
    List<JSONObject> chat =
        new ArrayList<>(
            Arrays.asList(
                said("user", "fix it"),
                step("read", true),
                step("edit", false),
                said("assistant", "Working")));
    List<Turns.Row> busy = Turns.of(chat, true);
    same("" + Turns.USER + Turns.TOOLS + Turns.REPLY, types(busy));
    same(true, busy.get(1).live);
    List<Turns.Row> done = Turns.of(chat, false);
    same("" + Turns.USER + Turns.TOOLS + Turns.REPLY + Turns.ACTIONS, types(done));

    // A row changes its print with what it shows, and only then.
    List<Turns.Row> again = Turns.of(chat, true);
    for (int i = 0; i < busy.size(); i++) same(busy.get(i).print, again.get(i).print);
    chat.set(2, step("edit", true));
    List<Turns.Row> later = Turns.of(chat, true);
    same(busy.get(0).print, later.get(0).print);
    same(false, busy.get(1).print.equals(later.get(1).print));
    same(2, Turns.steps(chat).size());
    chat.add(said("user", "next"));
    same(0, Turns.steps(chat).size());
  }

  private static JSONObject entry(int n) {
    return obj("uid", "u" + n, "kind", n % 2 == 0 ? "user" : "assistant", "text", "t" + n);
  }

  // As a computer with paging answers: the entries from..to of a conversation.
  private static JSONObject page(int from, int to, String etag, long through) {
    JSONArray list = new JSONArray();
    for (int i = from; i < to; i++) list.put(entry(i));
    return obj(
        "found", true, "paged", true, "start", from, "total", to, "etag", etag, "status", "idle",
        "through", through, "snapshot", obj("seq", to, "entries", list));
  }

  private static String text(Transcript t) {
    List<JSONObject> shown = t.shown();
    if (shown.isEmpty()) return "";
    return shown.size()
        + ":"
        + shown.get(0).optString("text")
        + ".."
        + shown.get(shown.size() - 1).optString("text");
  }

  private static void paging() throws Exception {
    Transcript t = new Transcript();
    JSONObject ask = t.ask("w", "s");
    same(60, ask.getInt("limit"));
    same(false, ask.has("etag") || ask.has("before"));
    same(true, t.take(page(100, 160, "e1", 1)));
    same("60:t100..t159", text(t));
    same(true, t.earlier());

    // Nothing new: the answer is empty and all stays.
    same("e1", t.ask("w", "s").getString("etag"));
    same(false, t.take(obj("paged", true, "unchanged", true, "through", 5, "status", "idle")));
    same("60:t100..t159", text(t));

    ask = t.askEarlier("w", "s");
    same(100, ask.getInt("before"));
    same(true, t.takeEarlier(100, page(40, 100, "x", 1)));
    same("120:t40..t159", text(t));
    // Late, for a place that has moved on.
    same(false, t.takeEarlier(100, page(40, 100, "x", 1)));

    // New entries: the earlier pages join the newest one.
    t.ask("w", "s");
    t.take(page(105, 165, "e2", 9));
    same("125:t40..t164", text(t));
    // More came than a page holds: no hole, the rest is asked for again.
    t.ask("w", "s");
    t.take(page(400, 460, "e3", 20));
    same("60:t400..t459", text(t));
    same(400, t.askEarlier("w", "s").getInt("before"));
    // Places moved: a page that has what is here is not put above it.
    JSONObject moved = page(341, 401, "x", 1).put("start", 340);
    same(false, t.takeEarlier(400, moved));
    // The conversation was cut back, so other entries have those places.
    t.takeEarlier(400, page(340, 400, "x", 1));
    JSONObject cut = page(342, 402, "e4", 30).put("start", 341);
    t.ask("w", "s");
    t.take(cut);
    same("60:t342..t401", text(t));

    // From the start there is nothing earlier. Another connection forgets the etag.
    t.ask("w", "s");
    t.take(page(0, 3, "e5", 31));
    same(false, t.earlier());
    t.moved();
    same(false, t.ask("w", "s").has("etag"));
    same("3:t0..t2", text(t));
  }

  private static JSONObject push(long n, String type, JSONObject data) {
    return obj(
        "workspaceId", "w", "n", n, "event",
        obj(
            "Method", "session.event", "Params",
            obj("sessionId", "s", "event", obj("type", type, "data", data))));
  }

  private static JSONObject chunk(long n, String text) {
    return push(
        n,
        "assistant/live-chunk",
        obj("turn", 2, "step", 1, "chunk", obj("type", "text-delta", "index", 0, "text", text)));
  }

  private static void live() throws Exception {
    Transcript t = new Transcript();
    t.ask("w", "s");
    t.take(page(0, 2, "e1", 10).put("status", "running"));
    // Already in the answer.
    same(false, t.event(chunk(9, "old")));
    same(true, t.event(chunk(11, "Hel")));
    same(true, t.event(chunk(12, "lo")));
    same("3:t0..Hello", text(t));
    same(true, Turns.streaming(t.shown().get(2)));

    // Words that come while an answer is on its way are neither lost nor doubled.
    t.ask("w", "s");
    t.event(chunk(13, " wor"));
    t.event(chunk(14, "ld"));
    same("3:t0..Hello world", text(t));
    JSONObject now = page(0, 2, "e2", 13).put("status", "running");
    now.getJSONObject("snapshot")
        .put(
            "live",
            obj(
                "entries",
                new JSONArray()
                    .put(
                        obj(
                            "at", 2, "stream", "text", "key", "2/1/0", "entry",
                            said("assistant", "Hello wor")))));
    same(true, t.take(now));
    same("3:t0..Hello world", text(t));

    // The whole message takes the place of what was streamed.
    same(false, t.event(push(15, "assistant/message", obj("turn", 2, "step", 1))));
    same(false, t.event(chunk(16, "late")));
    t.ask("w", "s");
    t.take(page(0, 3, "e3", 16));
    same("3:t0..t2", text(t));
  }

  private static void olderComputer() throws Exception {
    Transcript t = new Transcript();
    t.ask("w", "s");
    JSONArray all = new JSONArray();
    for (int i = 0; i < 130; i++) all.put(entry(i));
    t.take(obj("found", true, "snapshot", obj("seq", 130, "entries", all)));
    // It sends everything. The phone still shows a page at a time.
    same("60:t70..t129", text(t));
    same(true, t.earlier());
    same(null, t.askEarlier("w", "s"));
    same("120:t10..t129", text(t));

    // What is streamed stays until the turn is saved.
    t.event(chunk(0, "Hi"));
    t.ask("w", "s");
    t.take(obj("found", true, "snapshot", obj("seq", 130, "entries", all)));
    same(true, text(t).endsWith("..Hi"));
    same(false, t.behind());
    t.event(push(0, "turn/end", obj("turn", 2)));
    same(true, t.behind());
    all.put(entry(130));
    t.ask("w", "s");
    t.take(obj("found", true, "snapshot", obj("seq", 131, "entries", all)));
    same(true, text(t).endsWith("..t130"));
    same(false, t.behind());

    // A copy from this phone goes when the computer answers.
    t = new Transcript();
    t.restore(obj("at", 7, "entries", new JSONArray().put(entry(1))));
    same("1:t1..t1 7", text(t) + " " + t.savedAt);
    t.ask("w", "s");
    t.take(page(0, 3, "e", 1));
    same("3:t0..t2 0", text(t) + " " + t.savedAt);
  }

  private static void needs() {
    same(Needs.NOTHING, Needs.of("remote.event", chunk(1, "x"), "w", "s"));
    JSONObject result = push(1, "tool/result", obj());
    same(Needs.CHAT, Needs.of("remote.event", result, "w", "s"));
    same(Needs.NOTHING, Needs.of("remote.event", result, "w", "other"));
    JSONObject end = push(1, "turn/end", obj());
    same(Needs.ALL, Needs.of("remote.event", end, "w", "s"));
    same(Needs.STATE, Needs.of("remote.event", end, null, null));
    same(Needs.STATE, Needs.of("remote.approval.new", obj(), "w", ""));
    same(Needs.NOTHING, Needs.of("remote.terminal.frame", obj(), "w", "s"));
    same(3000L, Needs.retry(0, true));
    same(60_000L, Needs.retry(99, true));
    same(900_000L, Needs.retry(99, false));
  }

  private static final JSONObject PC = obj("id", "pc", "name", "Studio", "pub", "k");

  private static JSONObject state(String role) {
    return obj(
        "role", role, "tasks",
        obj("w", new JSONArray().put(obj("id", "s", "title", "Fix login", "runtime", "codex"))));
  }

  private static JSONObject approval(String reason) {
    return obj(
        "workspaceId", "w", "request",
        obj("requestId", "r1", "sessionId", "s", "toolName", "bash", "reason", reason));
  }

  private static void alerts() throws Exception {
    AlertPlan p = AlertPlan.of("remote.approval.new", approval("运行命令：git push"), state("full"), PC);
    same("Fix login", p.title);
    same("运行命令：git push", p.text);
    same("true true false", p.allow + " " + p.reject + " " + p.reply);
    // "Allow" only beside the whole command, and nothing for a phone that watches.
    for (String hidden : new String[] {"", "运行命令", "运行命令：git push && rm …", "运行命令：" + long_()}) {
      p = AlertPlan.of("remote.approval.new", approval(hidden), state("full"), PC);
      same("false true", p.allow + " " + p.reject);
    }
    p = AlertPlan.of("remote.approval.new", approval("运行命令：ls"), state("read"), PC);
    same("false false", p.allow + " " + p.reject);

    // The alert for the same request takes the place of the first.
    JSONObject known =
        state("full").put("pendingApprovals", new JSONArray().put(approval("运行命令：ls")));
    AlertPlan twin =
        AlertPlan.of(
            "remote.taskAlert",
            obj("kind", "approval", "session", "s", "request", "r1", "message", "x"), known, PC);
    same(p.key(), twin.key());
    same("运行命令：ls", twin.text);
    same(true, twin.allow);

    AlertPlan done =
        AlertPlan.of(
            "remote.taskAlert", obj("kind", "done", "session", "s", "message", "done"),
            state("full"), PC);
    same("w true", done.workspace + " " + done.reply);
    same("m1", done.message("more", "m1").getString("messageId"));
    AlertPlan back = AlertPlan.restore(done.save().toString());
    same(done.key(), back.key());
    same("w s pc", back.workspace + " " + back.session + " " + back.computer);
    same("", AlertPlan.restore("{").computer);

    JSONObject ask =
        obj(
            "workspaceId", "w", "request",
            obj(
                "requestId", "q1", "sessionId", "s", "questions",
                new JSONArray()
                    .put(
                        obj(
                            "id", "a", "question", "Which?", "options",
                            new JSONArray().put(obj("label", "One"))))));
    AlertPlan q = AlertPlan.of("remote.question.new", ask, state("full"), PC);
    same("Which?\n· One", q.text);
    same(true, q.reply);
    same(
        "One",
        q.answer("One").getJSONArray("answers").getJSONObject(0).getString("custom"));
    ask.getJSONObject("request").getJSONArray("questions").put(obj("id", "b", "question", "And?"));
    same(false, AlertPlan.of("remote.question.new", ask, state("full"), PC).reply);
    same("运行命令", AlertPlan.before("运行命令：ls"));
    same("ls", AlertPlan.command("Run: ls"));
  }

  private static String long_() {
    char[] c = new char[500];
    Arrays.fill(c, 'x');
    return new String(c);
  }

  private static void missed() throws Exception {
    JSONObject state =
        state("full")
            .put(
                "taskAlerts",
                new JSONArray()
                    .put(obj("at", 30, "kind", "done", "session", "s", "message", "second"))
                    .put(obj("at", 20, "kind", "failed", "session", "s", "message", "first"))
                    .put(obj("at", 10, "kind", "done", "session", "s", "message", "seen")))
            .put("pendingApprovals", new JSONArray().put(approval("运行命令：ls")));
    List<AlertPlan> plans = AlertPlan.missed(state, PC, 10);
    same(2, plans.size());
    same("second", plans.get(0).text);
    same("r1", plans.get(1).request);
    same(30L, AlertPlan.newest(state));
    // The first time there is no telling what was seen.
    same(1, AlertPlan.missed(state, PC, 0).size());
  }

  private static byte[] flip(byte[] data) {
    byte[] out = data.clone();
    for (int i = 0; i < out.length; i++) out[i] ^= 0x5a;
    return out;
  }

  private static void chats() throws Exception {
    File dir = new File(Files.createTempDirectory("alcove").toFile(), "chats");
    ChatCache cache = new ChatCache(dir, ChatUnits::flip, ChatUnits::flip);
    JSONObject other = obj("id", "pc2", "pub", "k2");
    List<JSONObject> entries = new ArrayList<>();
    for (int i = 0; i < 100; i++) entries.add(entry(i));
    entries.get(99).put("result", long_()).put("private", "note");
    JSONArray kept = ChatCache.keep(entries);
    same(ChatCache.MAX_ENTRIES, kept.length());
    same("t99", kept.getJSONObject(kept.length() - 1).getString("text"));
    same(false, kept.toString().contains("note"));
    StringBuilder big = new StringBuilder();
    for (int i = 0; i < 100_000; i++) big.append('y');
    for (JSONObject e : entries) e.put("text", big);
    same(true, ChatCache.keep(entries).toString().length() <= ChatCache.MAX_BYTES + 4096);

    for (int i = 0; i < ChatCache.MAX_CHATS + 3; i++)
      cache.save(PC, "w", obj("id", "s" + i, "title", "Secret " + i), kept, 100 + i);
    cache.save(other, "w", obj("id", "s", "title", "Other"), kept, 9);
    List<JSONObject> tasks = Rules.rows(cache.tasks(PC), "w");
    same(ChatCache.MAX_CHATS, tasks.size());
    same("Secret 22", tasks.get(0).getString("title"));
    same(null, cache.load(PC, "w", "s0"));
    same(122L, cache.load(PC, "w", "s22").getLong("at"));
    same(ChatCache.MAX_CHATS + 3, dir.listFiles().length);
    for (File f : dir.listFiles())
      same(false, new String(Files.readAllBytes(f.toPath()), "UTF-8").contains("Secret"));

    // Deleted on the computer, deleted here.
    cache.prune(PC, new HashSet<>(Arrays.asList("w|s22", "w|s21")));
    same(2, Rules.rows(cache.tasks(PC), "w").size());
    same(null, cache.load(PC, "w", "s20"));

    // Another key under the same id sees nothing, and it is gone.
    same(null, cache.load(obj("id", "pc", "pub", "new"), "w", "s22"));
    same(null, cache.load(PC, "w", "s22"));
    same(0, cache.tasks(obj("id", "pc", "pub", "new")).length());
    same(0, cache.tasks(PC).length());
    same(1, Rules.rows(cache.tasks(other), "w").size());
    cache.forget("pc2");
    same(0, dir.listFiles().length);
    cache.save(PC, "w", obj("id", "s", "title", "x"), kept, 1);
    cache.clear();
    same(0, dir.listFiles().length);
  }

  private static Outbox.Item item(String id) {
    return new Outbox.Item(
        id, "pc", "key", "w", "s", "codex", "ask", "hi", new JSONArray(), 1);
  }

  private static void once() throws Exception {
    Outbox box = new Outbox();
    box.add(item("a"));
    box.add(item("b"));
    same("a", box.next("pc", "key").params(new JSONArray()).getString("messageId"));
    // Cut off on the way to a computer that takes it once: it goes again, first.
    box.uncertain("a", true);
    same(null, box.next("pc", "key"));
    same(false, box.again("pc", "changed"));
    same(true, box.again("pc", "key"));
    same("a", box.next("pc", "key").id);
    // Also after the app was closed meanwhile.
    box.uncertain("a", true);
    Outbox back = new Outbox();
    back.restore(new JSONObject(box.save().toString()));
    same(true, back.again("pc", "key"));
    same("a", back.next("pc", "key").id);
    // To any other computer, only with a tap.
    box.uncertain("a", false);
    same(false, box.again("pc", "key"));
    // Neither does one that was refused.
    box.uncertain("a", true);
    box.pause("a", "refused");
    same(false, box.again("pc", "key"));

    String key = Outbox.key("pc", "w", "s");
    box.attached.put(key, "draft-1");
    same(1, box.draftCount("pc"));
    back = new Outbox();
    back.restore(new JSONObject(box.save().toString()));
    same("draft-1", back.attached.get(key));
    same(true, back.forget("pc").contains("draft-1"));
    same(0, back.draftCount("pc"));
  }
}
