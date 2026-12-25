package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import java.util.*;
import org.json.*;

// What a group chat's row, header and @ picker say, decided without Android so
// test/Units.java can check it. The desktop's own rules are followed: a member
// is named as @名字, 所有人 reaches everyone when the room says so, and a
// member who is not in the room is refused there.
final class Rooms {
  private Rooms() {}

  // The most messages one history answer brings back, as the desktop caps it.
  static final int PAGE = 100;

  static List<JSONObject> list(JSONObject state) {
    return Rules.rows(state, "rooms");
  }

  static JSONObject find(JSONObject state, String id) {
    for (JSONObject r : list(state)) if (id.equals(r.optString("id"))) return r;
    return null;
  }

  // One line for the list: who said what last, folded; a reply under way; or
  // that the group has not spoken yet.
  static String preview(JSONObject room) {
    if (room.optBoolean("replying")) return tr("成员正在回复");
    JSONObject last = room.optJSONObject("last");
    if (last == null) return tr("还没有消息");
    String text = last.optString("text");
    int nl = text.indexOf('\n');
    return last.optString("sender") + "：" + (nl < 0 ? text : text.substring(0, nl));
  }

  // What the row's badge says, or "" for none: a key point waiting for the
  // owner first, then a reply under way, then an owner's pause.
  static String badge(JSONObject room) {
    if (!room.optString("waitingPoint").isEmpty()) return tr("等你看过了");
    if (room.optBoolean("replying")) return tr("回复中");
    if (room.optBoolean("paused")) return tr("已暂停");
    return "";
  }

  // The header's line of counts: 进行中 / 完成, and 排队 when there are any.
  static String counts(JSONObject room) {
    int active = room.optInt("activeCards"), done = room.optInt("doneCards"), queued = room.optInt("queuedCards");
    if (active == 0 && done == 0 && room.optInt("totalCards") == 0) return "";
    String line = tr("%d 张进行中", active) + " · " + tr("%d 张完成", done);
    if (queued > 0) line += " · " + tr("%d 张排队", queued);
    return line;
  }

  // The members an @ may name, matching what is typed after it; 所有人 is
  // among them when it matches, as the desktop's own picker offers it.
  static List<JSONObject> mentions(List<JSONObject> members, String word) {
    List<JSONObject> out = new ArrayList<>();
    String w = word.toLowerCase(Locale.ROOT);
    for (JSONObject m : members)
      if (w.isEmpty() || m.optString("name").toLowerCase(Locale.ROOT).startsWith(w)) out.add(m);
    // 所有人 is shown in the phone's language; the desktop takes either
    // spelling, case aside.
    String all = tr("所有人");
    if (w.isEmpty() || all.toLowerCase(Locale.ROOT).startsWith(w) || "所有人".startsWith(w) || "everyone".startsWith(w))
      out.add(obj("id", "", "name", all));
    return out;
  }

  // The word after the @ being typed at the end of text, or null when the
  // text does not end in one.
  static String mentionWord(String text) {
    int at = text.lastIndexOf('@');
    if (at < 0) return null;
    String word = text.substring(at + 1);
    if (word.contains(" ") || at > 0 && !boundary(text.charAt(at - 1))) return null;
    return word;
  }

  // Where the @ being typed starts, or -1.
  static int mentionAt(String text) {
    int at = text.lastIndexOf('@');
    return at < 0 || mentionWord(text) == null ? -1 : at;
  }

  private static boolean boundary(char c) {
    return Character.isWhitespace(c) || c == '@' || c == '/' || c == '\\' || ".,:;!?()[]{}<>\"'“”".indexOf(c) >= 0;
  }

  // text with the @ and what follows it replaced by the member's name.
  static String insertMention(String text, JSONObject member) {
    int at = mentionAt(text);
    if (at < 0) return text;
    return text.substring(0, at) + "@" + member.optString("name") + " " + text.substring(at + 1 + mentionWord(text).length());
  }

  // A message the desktop will refuse before posting: too long or empty.
  static String problem(String text) {
    if (text.trim().isEmpty()) return tr("消息不能为空");
    if (text.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 16384) return tr("消息不能为空或超过 16 KiB");
    return null;
  }

  // Why a failed send is final (shown, not retried by itself): the desktop
  // answered with a refusal; a lost connection is retried.
  static boolean refused(Exception e) {
    return e instanceof Remote.RpcException && !((Remote.RpcException) e).methodNotFound();
  }

  // One message of the phone's that has not gone in yet, with the id it was
  // given: a retry sends it again under that id, so it goes in once.
  static final class Pending {
    final String id, text;
    final long at;

    Pending(String id, String text, long at) {
      this.id = id;
      this.text = text;
      this.at = at;
    }
  }

  // The messages not sent yet, by room, newest last. Kept in memory: a retry
  // is for a connection that dropped, not for a phone that was closed.
  private static final Map<String, List<Pending>> pending = new HashMap<>();

  static synchronized List<Pending> pending(String room) {
    return Collections.unmodifiableList(pending.getOrDefault(room, Collections.emptyList()));
  }

  // Holds a message that did not go, unless it is already held (a retry
  // that failed again keeps the one bubble it had).
  static synchronized void hold(String room, String id, String text) {
    List<Pending> list = pending.computeIfAbsent(room, k -> new ArrayList<>());
    if (list.stream().noneMatch(p -> p.id.equals(id))) list.add(new Pending(id, text, System.currentTimeMillis()));
  }

  static synchronized void forget(String room, String id) {
    List<Pending> list = pending.get(room);
    if (list != null) {
      list.removeIf(p -> p.id.equals(id));
      if (list.isEmpty()) pending.remove(room);
    }
  }

  // What becomes of the words after a send failed. The desktop turning them
  // down for good (a bad @, too long) leaves them in the composer to be
  // fixed and retries nothing; a failure on the way (no connection, no
  // answer) hands them to a bubble that retries with the same id, so the
  // composer is free and the message goes in once however many times it is
  // tried.
  static boolean[] afterFailure(Exception e) {
    boolean refused = refused(e);
    return new boolean[] {refused, !refused}; // {composer keeps, bubble holds}
  }

  // Whether to scroll the page to its newest message after the messages were
  // redrawn: only when it was at the bottom already (so reading older ones
  // is not interrupted) or the phone's own message just went in.
  static boolean follow(boolean wasAtBottom, boolean ownMessage) {
    return wasAtBottom || ownMessage;
  }

  // A snapshot replaces the computer's whole state; the rooms read from the
  // same computer (its device.deviceId) go with it, and another computer's,
  // or none read yet, are not carried.
  static JSONArray carryRooms(JSONObject was, JSONObject now) {
    if (was == null || now == null) return null;
    JSONObject wasDevice = was.optJSONObject("device"), nowDevice = now.optJSONObject("device");
    String before = wasDevice == null ? "" : wasDevice.optString("deviceId");
    String after = nowDevice == null ? "" : nowDevice.optString("deviceId");
    JSONArray rooms = was.optJSONArray("rooms");
    if (before.isEmpty() || !before.equals(after) || rooms == null) return null;
    return rooms;
  }
}
