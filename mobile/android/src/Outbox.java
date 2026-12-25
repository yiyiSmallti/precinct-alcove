package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import java.util.*;
import org.json.*;

// Drafts and messages written while the computer was away. A message goes only
// to the computer key it was written for, with the permission shown at the time.
// One that failed, or that this run did not write, waits for a tap: the computer
// may already have it. Only a computer that takes a message once, by its id, is
// sent it again without asking.
final class Outbox {
  static final int MAX_QUEUE = 50, MAX_DRAFTS = 200, MAX_TEXT = 100_000;
  // Reasons an item waits, kept as codes so they follow the display language.
  static final String RESTARTED = "restarted", UNSURE = "unsure";

  static final class Item {
    final String id, computer, pub, workspace, session, runtime, permission, text;
    final JSONArray files; // names only, the contents are in their own file
    final long at;
    // once: the first try went to a computer that knows a repeat by its id.
    boolean paused, saving, once;
    String problem = "";

    Item(
        String id,
        String computer,
        String pub,
        String workspace,
        String session,
        String runtime,
        String permission,
        String text,
        JSONArray files,
        long at) {
      this.id = id;
      this.computer = computer;
      this.pub = pub;
      this.workspace = workspace;
      this.session = session;
      this.runtime = runtime;
      this.permission = permission;
      this.text = text;
      this.files = files;
      this.at = at;
    }

    JSONObject params(JSONArray attachments) {
      JSONObject p =
          obj("workspaceId", workspace, "text", text, "mode", "queue", "messageId", id);
      try {
        if (!session.isEmpty()) p.put("sessionId", session);
        else p.put("runtimeKind", runtime).put("permission", permission);
        if (attachments.length() > 0) p.put("attachments", attachments);
      } catch (JSONException e) {
        throw new IllegalStateException(e);
      }
      return p;
    }
  }

  private final LinkedHashMap<String, String> drafts = new LinkedHashMap<>();
  // The files that hold the attachments of a draft, by its key.
  final LinkedHashMap<String, String> attached = new LinkedHashMap<>();
  final List<Item> queue = new ArrayList<>();

  static String key(String computer, String workspace, String session) {
    return computer + "|" + workspace + "|" + (session == null ? "" : session);
  }

  String draft(String key) {
    return drafts.getOrDefault(key, "");
  }

  void draft(String key, String text) {
    drafts.remove(key);
    if (text.trim().isEmpty()) return;
    drafts.put(key, text.length() > MAX_TEXT ? text.substring(0, MAX_TEXT) : text);
    if (drafts.size() > MAX_DRAFTS) drafts.remove(drafts.keySet().iterator().next());
  }

  void add(Item item) {
    if (queue.size() >= MAX_QUEUE) throw new IllegalStateException(tr("待发送消息已满，请先处理已有的消息"));
    queue.add(item);
  }

  Item find(String id) {
    for (Item i : queue) if (i.id.equals(id)) return i;
    return null;
  }

  // The next message to send, in writing order within a conversation.
  Item next(String computer, String pub) {
    Set<String> held = new HashSet<>();
    for (Item i : queue) {
      if (!i.computer.equals(computer)) continue;
      // New conversations do not wait for each other.
      String k = i.session.isEmpty() ? i.id : key(computer, i.workspace, i.session);
      if (!held.contains(k) && !i.paused && !i.saving && i.pub.equals(pub)) return i;
      held.add(k);
    }
    return null;
  }

  boolean holds(String computer, String workspace, String session) {
    return !session.isEmpty() && count(computer, workspace, session) > 0;
  }

  int count(String computer, String workspace, String session) {
    int n = 0;
    for (Item i : queue)
      if (i.computer.equals(computer) && i.workspace.equals(workspace) && i.session.equals(session))
        n++;
    return n;
  }

  int count(String computer) {
    int n = 0;
    for (Item i : queue) if (i.computer.equals(computer)) n++;
    return n;
  }

  int draftCount(String computer) {
    Set<String> all = new HashSet<>(drafts.keySet());
    all.addAll(attached.keySet());
    int n = 0;
    for (String k : all) if (k.startsWith(computer + "|")) n++;
    return n;
  }

  void pause(String id, String problem) {
    Item i = find(id);
    if (i == null) return;
    i.paused = true;
    i.problem = problem;
  }

  // Mark the message before sending: if the app dies mid-request, the next run
  // must ask before sending it again.
  void uncertain(String id, boolean once) {
    pause(id, UNSURE);
    Item i = find(id);
    if (i != null) i.once = once;
  }

  // Messages cut off on their way to a computer that takes each once go again.
  boolean again(String computer, String pub) {
    boolean any = false;
    for (Item i : queue)
      if (i.paused
          && i.once
          && i.problem.equals(UNSURE)
          && i.computer.equals(computer)
          && i.pub.equals(pub)) {
        i.paused = false;
        i.problem = "";
        any = true;
      }
    return any;
  }

  void clear() {
    drafts.clear();
    attached.clear();
    queue.clear();
  }

  void resume(String id) {
    Item i = find(id);
    if (i == null) return;
    i.paused = false;
    i.problem = "";
  }

  void remove(String id) {
    queue.removeIf(i -> i.id.equals(id));
  }

  List<String> forget(String computer) {
    List<String> gone = new ArrayList<>();
    for (Item i : queue) if (i.computer.equals(computer)) gone.add(i.id);
    queue.removeIf(i -> i.computer.equals(computer));
    drafts.keySet().removeIf(k -> k.startsWith(computer + "|"));
    for (Map.Entry<String, String> f : attached.entrySet())
      if (f.getKey().startsWith(computer + "|")) gone.add(f.getValue());
    attached.keySet().removeIf(k -> k.startsWith(computer + "|"));
    return gone;
  }

  JSONObject save() {
    JSONArray list = new JSONArray();
    for (Item i : queue)
      list.put(
          obj(
              "id", i.id,
              "computer", i.computer,
              "pub", i.pub,
              "workspace", i.workspace,
              "session", i.session,
              "runtime", i.runtime,
              "permission", i.permission,
              "text", i.text,
              "files", i.files,
              "at", i.at,
              "paused", i.paused,
              "once", i.once,
              "problem", i.problem));
    return obj(
        "drafts", new JSONObject(drafts), "attached", new JSONObject(attached), "queue", list);
  }

  void restore(JSONObject saved) throws JSONException {
    JSONObject d = saved.getJSONObject("drafts");
    for (Iterator<String> it = d.keys(); it.hasNext(); ) {
      String k = it.next();
      drafts.put(k, d.getString(k));
    }
    JSONObject files = saved.optJSONObject("attached");
    if (files != null)
      for (Iterator<String> it = files.keys(); it.hasNext(); ) {
        String k = it.next();
        attached.put(k, files.getString(k));
      }
    for (JSONObject o : Rules.rows(saved, "queue")) {
      Item i =
          new Item(
              o.getString("id"),
              o.getString("computer"),
              o.getString("pub"),
              o.getString("workspace"),
              o.getString("session"),
              o.getString("runtime"),
              o.getString("permission"),
              o.getString("text"),
              o.getJSONArray("files"),
              o.getLong("at"));
      i.paused = true;
      i.once = o.optBoolean("once");
      i.problem = o.optBoolean("paused") ? o.optString("problem") : RESTARTED;
      queue.add(i);
    }
  }
}
