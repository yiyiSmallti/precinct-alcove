package cloud.precinct.alcovego;

import org.json.JSONObject;

// What an event from the computer makes stale here. What Transcript shows from
// the event itself is not asked for again.
final class Needs {
  static final int NOTHING = 0, STATE = 1, CHAT = 2, ALL = STATE | CHAT;
  // After an event, so a burst of them is one question; and for the retries of
  // an away computer, in seconds.
  static final long SOON = 900;
  private static final int[] FRONT = {3, 6, 12, 25, 45, 60},
      AWAY = {3, 6, 12, 25, 45, 60, 120, 300, 600, 900};

  static long retry(int tries, boolean front) {
    int[] wait = front ? FRONT : AWAY;
    return wait[Math.max(0, Math.min(tries, wait.length - 1))] * 1000L;
  }

  // wid and sid are the open conversation, null or empty without one.
  static int of(String method, JSONObject p, String wid, String sid) {
    if (method.startsWith("remote.screen.") || method.equals("remote.terminal.frame"))
      return NOTHING;
    boolean open = sid != null && !sid.isEmpty();
    if (method.equals("remote.terminal.update"))
      return open && sid.equals(p.optString("sessionId")) ? ALL : STATE;
    if (!method.equals("remote.event")) return ask(open, ALL);
    if (!p.optString("botId").isEmpty()) return STATE;
    JSONObject ev = p.optJSONObject("event"), body = ev == null ? null : ev.optJSONObject("Params");
    if (body == null) return ask(open, ALL);
    // The output of a command that runs, or a reply as it is written.
    if ("session.live".equals(ev.optString("Method"))) return NOTHING;
    JSONObject e = body.optJSONObject("event");
    String type = e == null ? "" : e.optString("type");
    if (type.equals("assistant/live-chunk")) return NOTHING;
    boolean ours =
        open && sid.equals(body.optString("sessionId")) && p.optString("workspaceId").equals(wid);
    switch (type) {
      case "assistant/message":
      case "tool/call":
      case "tool/result":
        return ours ? CHAT : NOTHING;
      default:
        // Turns that begin and end, titles, and what a newer computer adds.
        return ours ? ALL : STATE;
    }
  }

  private static int ask(boolean open, int what) {
    return open ? what : STATE;
  }
}
