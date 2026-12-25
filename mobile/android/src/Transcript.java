package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.util.*;
import org.json.*;

// The open conversation as far as this phone has it: the newest page, the
// earlier ones read since, and what is being written now, from the events. The
// computer numbers its events and says which ones an answer has, so none is
// shown twice or lost. An older computer sends the whole conversation and saves
// it only at the end of a turn.
final class Transcript {
  static final int PAGE = 60;
  // Marks an entry still being written.
  static final String STREAMING = "streaming";
  private static final int MAX_LIVE = 128_000;

  private final List<JSONObject> entries = new ArrayList<>();
  private final Map<String, JSONObject> streams = new HashMap<>();
  private final Map<String, String> attempts = new HashMap<>();
  private final Set<String> settled = new HashSet<>();
  private final List<JSONObject> heard = new ArrayList<>();
  private String etag = "";
  private boolean asking, paged, exact, ended;
  private long through, seq;
  private int start, window = PAGE, tries;
  boolean loaded;
  // When a copy from this phone was saved; 0 for the computer's own.
  long savedAt;

  // What to ask for the newest page.
  JSONObject ask(String wid, String sid) {
    asking = true;
    heard.clear();
    JSONObject p = obj("workspaceId", wid, "taskId", sid, "live", true, "limit", PAGE);
    return etag.isEmpty() ? p : with(p, "etag", etag);
  }

  private static JSONObject with(JSONObject o, String key, Object value) {
    try {
      return o.put(key, value);
    } catch (JSONException e) {
      throw new IllegalStateException(e);
    }
  }

  void failed() {
    asking = false;
    heard.clear();
  }

  // Another connection, perhaps to a computer that started again and counts anew.
  void moved() {
    failed();
    etag = "";
    through = 0;
  }

  private static JSONObject copy(JSONObject e) {
    JSONObject out = obj();
    for (Iterator<String> it = e.keys(); it.hasNext(); ) {
      String k = it.next();
      with(out, k, e.opt(k));
    }
    return out;
  }

  // The saved entries with the ones still being written at their places.
  private List<JSONObject> page(JSONObject snapshot) {
    List<JSONObject> out = new ArrayList<>(), saved = Rules.rows(snapshot, "entries");
    JSONObject live = snapshot == null ? null : snapshot.optJSONObject("live");
    List<JSONObject> writing = Rules.rows(live, "entries");
    int w = 0;
    for (int i = 0; i <= saved.size(); i++) {
      while (w < writing.size()
          && (i == saved.size() || writing.get(w).optInt("at") <= out.size()))
        writing(out, writing.get(w++));
      if (i < saved.size()) out.add(saved.get(i));
    }
    return out;
  }

  private void writing(List<JSONObject> out, JSONObject live) {
    JSONObject e = live.optJSONObject("entry");
    if (e == null) return;
    e = with(copy(e), STREAMING, true);
    out.add(e);
    if (!live.optString("key").isEmpty())
      streams.put(live.optString("stream") + ":" + live.optString("key"), e);
  }

  // True when what is shown changed.
  boolean take(JSONObject answer) {
    asking = false;
    long at = answer.optLong("through");
    if (answer.optBoolean("unchanged")) {
      through = Math.max(through, at);
      heard.clear();
      return false;
    }
    boolean had = loaded && savedAt == 0;
    savedAt = 0;
    JSONObject snapshot = answer.optJSONObject("snapshot");
    List<JSONObject> own = new ArrayList<>();
    exact = !answer.optString("status").isEmpty();
    long now = snapshot == null ? 0 : snapshot.optLong("seq");
    if (exact) {
      ended = false;
      through = at;
      settled.clear();
      attempts.clear();
      JSONObject live = snapshot == null ? null : snapshot.optJSONObject("live");
      JSONObject tried = live == null ? null : live.optJSONObject("attempts");
      if (tried != null)
        for (Iterator<String> it = tried.keys(); it.hasNext(); ) {
          String k = it.next();
          attempts.put(k, tried.optString(k));
        }
      JSONArray over = live == null ? null : live.optJSONArray("settled");
      for (int i = 0; over != null && i < over.length(); i++) settled.add(over.optString(i));
    } else if (had && now > seq) {
      ended = false;
      tries = 0;
    } else // It has the turns before this one only: what was heard stays until then.
      for (JSONObject e : entries) if (Turns.streaming(e)) own.add(e);
    streams.values().retainAll(own);
    seq = now;
    etag = answer.optString("etag");
    paged = answer.optBoolean("paged");
    List<JSONObject> page = page(snapshot);
    int from = paged ? answer.optInt("start") : 0, gap = from - start;
    List<JSONObject> before = new ArrayList<>();
    if (paged && had && gap > 0 && gap <= entries.size() && joins(gap, page))
      before.addAll(entries.subList(0, gap));
    else start = from;
    entries.clear();
    entries.addAll(before);
    entries.addAll(page);
    entries.addAll(own);
    loaded = true;
    // What was kept has the words heard meanwhile.
    if (own.isEmpty()) for (JSONObject push : new ArrayList<>(heard)) if (late(push)) fold(push);
    heard.clear();
    return true;
  }

  // Places move when a conversation is cut back. An entry's own id does not.
  private boolean joins(int at, List<JSONObject> page) {
    if (at == entries.size() || page.isEmpty()) return true;
    String ours = entries.get(at).optString("uid"), theirs = page.get(0).optString("uid");
    return ours.isEmpty() || theirs.isEmpty() || ours.equals(theirs);
  }

  // Not in the last answer.
  private boolean late(JSONObject push) {
    long n = push.optLong("n");
    return !exact || n == 0 || n > through;
  }

  // A computer that gives no numbers saves a turn just after telling of its end.
  boolean behind() {
    return loaded && !exact && ended && tries++ < 5;
  }

  boolean earlier() {
    return paged ? start > 0 : entries.size() > window;
  }

  // What to ask for the page before the first one here. Null when it was here
  // already and is shown from now on.
  JSONObject askEarlier(String wid, String sid) {
    if (!paged) {
      window += PAGE;
      return null;
    }
    return obj(
        "workspaceId", wid, "taskId", sid, "live", true, "limit", PAGE, "before", start);
  }

  // before is the one that was asked with.
  boolean takeEarlier(int before, JSONObject answer) {
    if (!paged || before != start || !answer.optBoolean("paged")) return false;
    List<JSONObject> page = Rules.rows(answer.optJSONObject("snapshot"), "entries");
    if (page.isEmpty() || page.size() != before - answer.optInt("start")) return false;
    // Places moved meanwhile: the newest page tells the new ones.
    Set<String> here = new HashSet<>();
    for (JSONObject e : entries) here.add(e.optString("uid"));
    here.remove("");
    for (JSONObject e : page) if (here.contains(e.optString("uid"))) return false;
    entries.addAll(0, page);
    start = answer.optInt("start");
    return true;
  }

  List<JSONObject> shown() {
    int from = paged ? 0 : Math.max(0, entries.size() - window);
    return new ArrayList<>(entries.subList(from, entries.size()));
  }

  // Whether an event of this conversation changed what is shown.
  boolean event(JSONObject push) {
    if (asking) heard.add(push);
    return late(push) && fold(push);
  }

  private static String prefix(JSONObject o) {
    return o.optInt("turn") + "/" + o.optInt("step") + "/";
  }

  private boolean fold(JSONObject push) {
    JSONObject ev = push.optJSONObject("event"), p = ev == null ? null : ev.optJSONObject("Params");
    if (p == null) return false;
    if ("session.live".equals(ev.optString("Method"))) {
      String at = prefix(p), kind = p.optString("kind"), attempt = p.optString("attempt");
      if (settled.contains(at)) return false;
      if (kind.equals("abandon")) return attempt.equals(attempts.get(at)) && drop(at);
      if (!kind.equals("chunk")) return false;
      // A retry starts over.
      boolean again = attempts.containsKey(at) && !attempts.get(at).equals(attempt) && drop(at);
      attempts.put(at, attempt);
      return chunk(at, p.optJSONObject("chunk")) || again;
    }
    JSONObject e = p.optJSONObject("event");
    if (e == null) return false;
    JSONObject data = e.optJSONObject("data");
    if (data == null) data = obj();
    switch (e.optString("type")) {
      case "assistant/live-chunk":
        return !settled.contains(prefix(data)) && chunk(prefix(data), data.optJSONObject("chunk"));
      case "assistant/message":
        settled.add(prefix(data));
        return false;
      case "user/message":
        // An older computer may count its turns anew.
        if (!exact) settled.clear();
        return false;
      case "turn/end":
        ended = true;
        return false;
      default:
        return false;
    }
  }

  private boolean chunk(String at, JSONObject c) {
    if (c == null) return false;
    boolean text = c.optString("type").equals("text-delta");
    if (!text && !c.optString("type").equals("reasoning-delta")) return false;
    String words = c.optString("text"),
        key = (text ? "text:" : "reasoning:") + at + c.optInt("index");
    if (words.isEmpty()) return false;
    JSONObject e = streams.get(key);
    if (e == null) {
      e = obj("kind", text ? "assistant" : "reasoning", "text", "", STREAMING, true);
      streams.put(key, e);
      entries.add(e);
    }
    String had = e.optString("text");
    if (had.length() >= MAX_LIVE) return false;
    with(e, "text", had + words);
    return true;
  }

  private boolean drop(String at) {
    boolean any = false;
    for (String key : new ArrayList<>(streams.keySet())) {
      if (!key.substring(key.indexOf(':') + 1).startsWith(at)) continue;
      JSONObject gone = streams.remove(key);
      any |= entries.removeIf(e -> e == gone);
    }
    return any;
  }

  // The newest entries as they were kept on this phone.
  void restore(JSONObject saved) {
    entries.clear();
    entries.addAll(Rules.rows(saved, "entries"));
    savedAt = saved.optLong("at");
    loaded = true;
  }
}
