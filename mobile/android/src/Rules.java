package cloud.precinct.alcovego;

import static java.nio.charset.StandardCharsets.UTF_8;

import java.util.*;
import org.json.*;

// Limits and state checks shared with the desktop (mobile/remote-tools.md) that need no Android.
final class Rules {
  static final int MAX_FILES = 10, MAX_BYTES = 8 << 20, MAX_STAGE = 500;

  // The desktop writes an attachment under this name and refuses hidden files,
  // separators and more than 200 bytes. Keep the extension.
  static String fileName(String raw) {
    String s = raw == null ? "" : raw.replaceAll("[\\\\/:\\p{Cntrl}]", "_").trim();
    s = s.replaceFirst("^\\.+", "");
    if (s.isEmpty()) s = "file";
    int dot = s.lastIndexOf('.');
    String ext = dot > 0 && s.length() - dot <= 16 ? s.substring(dot) : "";
    String stem = s.substring(0, s.length() - ext.length());
    while (!stem.isEmpty() && (stem + ext).getBytes(UTF_8).length > 200)
      stem = stem.substring(0, stem.offsetByCodePoints(stem.length(), -1));
    return (stem.isEmpty() ? "file" : stem) + ext;
  }

  static boolean staged(String status) {
    return status.length() == 2 && status.charAt(0) != ' ' && status.charAt(0) != '?';
  }

  static boolean unstaged(String status) {
    return status.length() == 2 && status.charAt(1) != ' ';
  }

  static boolean conflicted(String status) {
    return status.contains("U") || status.equals("AA") || status.equals("DD");
  }

  // What a commit would contain, as far as git.status tells.
  static String stagedKey(JSONObject status) {
    StringBuilder b = new StringBuilder(status.optString("branch"));
    b.append('\0').append(status.optString("revision"));
    JSONArray files = status.optJSONArray("files");
    for (int i = 0; files != null && i < files.length(); i++) {
      JSONObject f = files.optJSONObject(i);
      if (f != null && staged(f.optString("status")))
        b.append('\0').append(f.optString("status")).append(f.optString("path"));
    }
    return b.toString();
  }

  // The same pull request, unchanged since it was shown.
  static boolean samePR(JSONObject shown, JSONArray now) {
    for (int i = 0; now != null && i < now.length(); i++) {
      JSONObject pr = now.optJSONObject(i);
      if (pr == null || pr.optInt("number") != shown.optInt("number")) continue;
      return pr.optString("headRefOid").equals(shown.optString("headRefOid"))
          && pr.optString("baseRefName").equals(shown.optString("baseRefName"))
          && !pr.optBoolean("isDraft");
    }
    return false;
  }

  static String size(long bytes) {
    if (bytes < 1024) return bytes + " B";
    if (bytes < 1 << 20) return String.format(Locale.US, "%.1f KB", bytes / 1024.0);
    return String.format(Locale.US, "%.1f MB", bytes / 1048576.0);
  }

  // Sessions, running and waiting counts of one computer, from its snapshot.
  static JSONObject summary(JSONObject snap) {
    int sessions = 0, waiting = 0;
    JSONObject tasks = snap.optJSONObject("tasks");
    if (tasks != null)
      for (Iterator<String> it = tasks.keys(); it.hasNext(); ) {
        JSONArray list = tasks.optJSONArray(it.next());
        if (list != null) sessions += list.length();
      }
    Set<String> running = new HashSet<>();
    for (JSONObject r : rows(snap, "runningRuntimes")) {
      JSONArray ids = r.optJSONArray("Running");
      for (int i = 0; ids != null && i < ids.length(); i++) running.add(ids.optString(i));
    }
    waiting += rows(snap, "pendingApprovals").size() + rows(snap, "pendingQuestions").size();
    for (JSONObject p : rows(snap, "panelTasks")) if (waits(p)) waiting++;
    for (JSONObject t : rows(snap, "terminalSessions"))
      if (t.optBoolean("needsTerminal")) waiting++;
    return Remote.obj(
        "projects",
        rows(snap, "workspaces").size(),
        "sessions",
        sessions,
        "running",
        running.size(),
        "waiting",
        waiting);
  }

  static boolean waits(JSONObject panelTask) {
    return !panelTask.optBoolean("offline") && !rows(panelTask, "actions").isEmpty();
  }

  static List<JSONObject> rows(JSONObject o, String field) {
    List<JSONObject> list = new ArrayList<>();
    JSONArray a = o == null ? null : o.optJSONArray(field);
    for (int i = 0; a != null && i < a.length(); i++)
      if (a.optJSONObject(i) != null) list.add(a.optJSONObject(i));
    return list;
  }

  static long[] usage(JSONObject counts) {
    JSONObject c = counts == null ? new JSONObject() : counts;
    return new long[] {
      c.optLong("Total"), c.optLong("Replies"), c.optLong("Input"),
      c.optLong("Output"), c.optLong("CacheRead"), c.optLong("CacheWrite")
    };
  }
}
