package cloud.precinct.alcovego;

import java.util.*;
import org.json.*;

// A conversation as the rows that are drawn for it, each with a print of all it
// shows. A row with the same print is not drawn again.
final class Turns {
  static final int EARLIER = 0,
      NOTICE = 1,
      USER = 2,
      HEAD = 3,
      TOOLS = 4,
      REPLY = 5,
      NOTE = 6,
      ACTIONS = 7,
      STEPS = 8,
      NOW = 9;

  static final class Row {
    final int type;
    final List<JSONObject> entries;
    final String text, print;
    final boolean live;

    Row(int type, String text, List<JSONObject> entries, boolean live) {
      this.type = type;
      this.text = text;
      this.entries = entries;
      this.live = live;
      StringBuilder all = new StringBuilder(Rows.print(text));
      for (JSONObject e : entries) all.append(' ').append(mark(e));
      print = type + (live ? "+" : "=") + all;
    }

    Row(int type, String text) {
      this(type, text, Collections.emptyList(), false);
    }
  }

  // Written while the reply is, and not yet in the computer's transcript.
  static boolean streaming(JSONObject e) {
    return e.optBoolean(Transcript.STREAMING);
  }

  // Kept with the entry: nothing changes in one once the computer gave it, and
  // a call's result may be long.
  private static final String MARK = "\0print";

  private static String mark(JSONObject e) {
    String known = e.optString(MARK);
    if (!known.isEmpty()) return known;
    StringBuilder b = new StringBuilder();
    for (String k : new String[] {"toolName", "args", "result", "agent", "agentStatus"})
      b.append(e.optString(k)).append('\0');
    b.append(e.optBoolean("isError")).append(e.optBoolean("done")).append(e.optString("text"));
    String print = Rows.print(b.toString());
    if (!streaming(e))
      try {
        e.put(MARK, print);
      } catch (JSONException x) {
        throw new IllegalStateException(x);
      }
    return print;
  }

  static List<Row> of(List<JSONObject> entries, boolean running, boolean waiting) {
    List<Row> rows = new ArrayList<>();
    boolean start = true;
    int n = entries.size();
    for (int i = 0; i < n; i++) {
      JSONObject e = entries.get(i);
      String kind = e.optString("kind"), text = e.optString("text");
      boolean tool = kind.equals("tool");
      if (!tool && text.trim().isEmpty()) continue;
      if (kind.equals("user")) {
        rows.add(new Row(USER, text));
        start = true;
        continue;
      }
      if (start) rows.add(new Row(HEAD, waiting ? "waiting" : ""));
      start = false;
      if (tool) {
        int first = i;
        boolean done = e.optBoolean("done");
        while (i + 1 < n && entries.get(i + 1).optString("kind").equals("tool"))
          done &= entries.get(++i).optBoolean("done");
        rows.add(
            new Row(TOOLS, "", new ArrayList<>(entries.subList(first, i + 1)), running && !done));
      } else if (kind.equals("assistant")) {
        rows.add(new Row(REPLY, text, Collections.emptyList(), streaming(e)));
        if (!running
            && !streaming(e)
            && (i + 1 == n || entries.get(i + 1).optString("kind").equals("user")))
          rows.add(new Row(ACTIONS, text));
      } else rows.add(new Row(NOTE, text, Collections.singletonList(e), false));
    }
    return rows;
  }

  // The calls of the last turn.
  static List<JSONObject> steps(List<JSONObject> entries) {
    List<JSONObject> steps = new ArrayList<>();
    for (JSONObject e : entries) {
      if ("user".equals(e.optString("kind"))) steps.clear();
      if ("tool".equals(e.optString("kind"))) steps.add(e);
    }
    return steps;
  }
}
