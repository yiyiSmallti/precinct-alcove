package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import java.util.*;
import org.json.*;

// A conversation as the rows that are drawn for it, each with a print of all it
// shows. A row with the same print is not drawn again.
final class Turns {
  static final int EARLIER = 0,
      NOTICE = 1,
      USER = 2,
      TOOLS = 4,
      REPLY = 5,
      NOTE = 6,
      ACTIONS = 7,
      STEPS = 8,
      NOW = 9;

  // Match ToolVerb on iOS. Keep unfamiliar tool names visible, and the
  // exact call in the details, even when multiple calls share one label.
  static String toolLabel(String tool) {
    switch (tool.toLowerCase(Locale.ROOT)) {
      case "bash": case "shell": case "exec": case "exec_command":
      case "run": case "terminal": case "command": return tr("运行命令");
      case "read": case "read_file": case "view": case "cat": return tr("读取文件");
      case "write": case "write_file": case "create": case "create_file": return tr("写入文件");
      case "edit": case "multiedit": case "apply_patch": case "patch":
      case "str_replace": case "edit_file": return tr("修改文件");
      case "ls": case "list": case "list_dir": case "list_directory": case "glob": return tr("查看目录");
      case "grep": case "search": case "find": case "rg": case "search_files": return tr("搜索");
      case "task": case "agent": case "subagent": case "spawn_agent": return tr("子代理");
      case "fetch": case "web_fetch": case "webfetch": case "web_search":
      case "websearch": case "browse": case "navigate": case "open_url": return tr("访问网页");
      case "click": case "type": case "press": case "key": case "scroll": case "hover": return tr("操作网页");
      case "exit_plan_mode": return tr("提交计划");
      default: return tool;
    }
  }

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

  static List<Row> of(List<JSONObject> entries, boolean running) {
    List<Row> rows = new ArrayList<>();
    int n = entries.size();
    for (int i = 0; i < n; i++) {
      JSONObject e = entries.get(i);
      String kind = e.optString("kind"), text = e.optString("text");
      boolean tool = kind.equals("tool");
      if (!tool && text.trim().isEmpty()) continue;
      if (kind.equals("user")) {
        rows.add(new Row(USER, text));
        continue;
      }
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
