package cloud.precinct.alcovego;

import java.time.Instant;
import java.util.*;
import java.util.regex.Pattern;
import org.json.*;

// Bounded per-host connection diagnostic log with repeat folding and secret redaction.
final class ConnectionLog {
  static final String INFO = "info";
  static final String OK = "ok";
  static final String WARN = "warn";
  static final String ERROR = "error";

  private static final int MAX_PER_HOST = 200;
  private static final int REPEAT_SCAN = 6;

  private static final Pattern PAIR_CODE = Pattern.compile("alcove-pair:v1:[A-Za-z0-9_\\-+/=]+");
  private static final Pattern SECRET_JSON =
      Pattern.compile(
          "([\"'])(tok|token|pairToken|resumeToken|deviceToken|authorization|credential|secret|seed|signature|password|publicKeyB64)\\1(\\s*:\\s*)([\"'])(?:Bearer\\s+)?(?:\\\\.|[^\\\\\"'\\r\\n])*\\4",
          Pattern.CASE_INSENSITIVE);
  private static final Pattern SECRET_KV =
      Pattern.compile(
          "\\b(tok|token|pairToken|resumeToken|deviceToken|authorization|credential|secret|seed|signature|password|publicKeyB64)(\\s*[:=]\\s*)(?:Bearer\\s+)?([^\\s;,}\"']+)",
          Pattern.CASE_INSENSITIVE);
  private static final Pattern SECRET_QUERY =
      Pattern.compile(
          "([?&](?:tok|token|credential|resumeToken|deviceToken|secret)=)[^&#\\s]+",
          Pattern.CASE_INSENSITIVE);
  private static final Pattern URL_USERINFO =
      Pattern.compile("((?:wss?|https?)://)[^\\s/?#]*@", Pattern.CASE_INSENSITIVE);

  static final class Entry {
    final long ts;
    long firstTs;
    final String hostId;
    final String hostName;
    final String level;
    final String code;
    final String message;
    final String detail;
    int repeatCount;

    Entry(
        long ts,
        long firstTs,
        String hostId,
        String hostName,
        String level,
        String code,
        String message,
        String detail,
        int repeatCount) {
      this.ts = ts;
      this.firstTs = firstTs;
      this.hostId = hostId == null ? "" : hostId;
      this.hostName = hostName == null ? "" : hostName;
      this.level = level == null ? INFO : level;
      this.code = code == null ? "" : code;
      this.message = redact(message);
      this.detail = redact(detail);
      this.repeatCount = Math.max(1, repeatCount);
    }

    String repeatKey() {
      return level + "|" + code + "|" + message + "|" + detail;
    }

    JSONObject toJson() {
      return Remote.obj(
          "ts",
          ts,
          "firstTs",
          firstTs,
          "hostId",
          hostId,
          "hostName",
          hostName,
          "level",
          level,
          "code",
          code,
          "message",
          message,
          "detail",
          detail,
          "repeatCount",
          repeatCount);
    }

    static Entry fromJson(JSONObject o) {
      long t = o.optLong("ts");
      return new Entry(
          t,
          o.optLong("firstTs", t),
          o.optString("hostId"),
          o.optString("hostName"),
          o.optString("level", INFO),
          o.optString("code"),
          o.optString("message"),
          o.optString("detail"),
          o.optInt("repeatCount", 1));
    }
  }

  private final Map<String, List<Entry>> byHost = new LinkedHashMap<>();

  static String redact(String raw) {
    if (raw == null || raw.isEmpty()) return "";
    String s = PAIR_CODE.matcher(raw).replaceAll("alcove-pair:v1:[redacted]");
    s = SECRET_JSON.matcher(s).replaceAll("$1$2$1$3$4[redacted]$4");
    s = SECRET_KV.matcher(s).replaceAll("$1$2[redacted]");
    s = SECRET_QUERY.matcher(s).replaceAll("$1[redacted]");
    s = URL_USERINFO.matcher(s).replaceAll("$1[redacted]@");
    return s;
  }

  synchronized void append(
      String hostId, String hostName, String level, String code, String message, String detail) {
    appendAt(System.currentTimeMillis(), hostId, hostName, level, code, message, detail);
  }

  synchronized void appendAt(
      long nowMs,
      String hostId,
      String hostName,
      String level,
      String code,
      String message,
      String detail) {
    String key = (hostId == null || hostId.isEmpty()) ? "_global" : hostId;
    List<Entry> list = byHost.get(key);
    if (list == null) {
      list = new ArrayList<>();
      byHost.put(key, list);
    }
    Entry entry = new Entry(nowMs, nowMs, key, hostName, level, code, message, detail, 1);
    if (!foldRepeat(list, entry)) {
      list.add(entry);
      if (list.size() > MAX_PER_HOST) {
        list.subList(0, list.size() - MAX_PER_HOST).clear();
      }
    }
  }

  private static boolean foldRepeat(List<Entry> entries, Entry next) {
    String rk = next.repeatKey();
    int floor = Math.max(0, entries.size() - REPEAT_SCAN);
    for (int i = entries.size() - 1; i >= floor; i--) {
      Entry prior = entries.get(i);
      if (OK.equals(prior.level) || "connect_start".equals(prior.code)) return false;
      if (prior.repeatKey().equals(rk)) {
        entries.remove(i);
        entries.add(
            new Entry(
                next.ts,
                prior.firstTs,
                prior.hostId,
                next.hostName.isEmpty() ? prior.hostName : next.hostName,
                prior.level,
                prior.code,
                prior.message,
                prior.detail,
                prior.repeatCount + 1));
        return true;
      }
    }
    return false;
  }

  synchronized List<Entry> list(String hostId, boolean errorsOnly) {
    List<Entry> out = new ArrayList<>();
    if (hostId != null && !hostId.isEmpty()) {
      List<Entry> items = byHost.get(hostId);
      if (items != null) collect(items, errorsOnly, out);
    } else {
      for (List<Entry> items : byHost.values()) collect(items, errorsOnly, out);
      out.sort((a, b) -> Long.compare(a.ts, b.ts));
    }
    return out;
  }

  private static void collect(List<Entry> src, boolean errorsOnly, List<Entry> dst) {
    for (Entry e : src) {
      if (!errorsOnly || ERROR.equals(e.level) || WARN.equals(e.level)) dst.add(e);
    }
  }

  synchronized void clear(String hostId) {
    if (hostId == null || hostId.isEmpty()) byHost.clear();
    else byHost.remove(hostId);
  }

  synchronized String exportReport(String appVersion, String transport, String hostId) {
    StringBuilder sb = new StringBuilder();
    sb.append("AlcoveGO Connection Log\n");
    if (appVersion != null && !appVersion.isEmpty()) sb.append("App: ").append(appVersion).append('\n');
    if (transport != null && !transport.isEmpty()) sb.append("Transport: ").append(transport).append('\n');
    sb.append("Generated: ").append(Instant.now().toString()).append("\n\n");
    List<Entry> entries = list(hostId, false);
    for (Entry e : entries) {
      sb.append(Instant.ofEpochMilli(e.ts).toString())
          .append(" [")
          .append(e.level.toUpperCase(Locale.ROOT))
          .append("] ");
      if (!e.hostName.isEmpty()) sb.append('(').append(e.hostName).append(") ");
      if (!e.code.isEmpty()) sb.append(e.code).append(": ");
      sb.append(e.message);
      if (!e.detail.isEmpty()) sb.append(" — ").append(e.detail);
      if (e.repeatCount > 1) sb.append(" (x").append(e.repeatCount).append(')');
      sb.append('\n');
    }
    return sb.toString();
  }

  synchronized String serialize() {
    JSONObject root = new JSONObject();
    try {
      for (Map.Entry<String, List<Entry>> e : byHost.entrySet()) {
        JSONArray arr = new JSONArray();
        for (Entry item : e.getValue()) arr.put(item.toJson());
        root.put(e.getKey(), arr);
      }
    } catch (JSONException ignored) {
    }
    return root.toString();
  }

  synchronized void load(String raw) {
    byHost.clear();
    if (raw == null || raw.isEmpty()) return;
    try {
      JSONObject root = new JSONObject(raw);
      for (Iterator<String> it = root.keys(); it.hasNext(); ) {
        String host = it.next();
        JSONArray arr = root.optJSONArray(host);
        if (arr == null) continue;
        List<Entry> list = new ArrayList<>();
        int start = Math.max(0, arr.length() - MAX_PER_HOST);
        for (int i = start; i < arr.length(); i++) {
          JSONObject o = arr.optJSONObject(i);
          if (o != null) list.add(Entry.fromJson(o));
        }
        if (!list.isEmpty()) byHost.put(host, list);
      }
    } catch (JSONException ignored) {
    }
  }
}
