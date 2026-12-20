package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import java.time.*;
import java.time.format.DateTimeFormatter;
import java.util.*;
import java.util.regex.Pattern;

// What happened to each computer's connection since the app started. Kept in
// memory only. It names addresses and failures, never codes, keys or requests.
final class ConnectionLog {
  static final ConnectionLog shared = new ConnectionLog();
  static final String CONNECTED = "connected",
      DIRECT_FAILED = "directFailed",
      HANDSHAKE_FAILED = "handshakeFailed",
      TRY_WIDE = "tryWide",
      FAILED = "failed",
      REFUSED = "refused",
      LOST = "lost";
  static final int MAX = 300;

  static final class Entry {
    final String computer, name, code, detail;
    long at;
    int times = 1;

    Entry(long at, String computer, String name, String code, String detail) {
      this.at = at;
      this.computer = computer;
      this.name = name;
      this.code = code;
      this.detail = detail;
    }

    boolean failure() {
      return !code.equals(CONNECTED) && !code.equals(TRY_WIDE);
    }

    String label() {
      switch (code) {
        case CONNECTED:
          return tr("已连接");
        case DIRECT_FAILED:
          return tr("直连地址不通");
        case HANDSHAKE_FAILED:
          return tr("加密握手失败");
        case TRY_WIDE:
          return tr("尝试跨网连接");
        case REFUSED:
          return tr("电脑拒绝了连接");
        case LOST:
          return tr("连接中断");
        default:
          return tr("连接失败");
      }
    }
  }

  private static final Pattern CODE = Pattern.compile("alcove-pair:v1:\\S+"),
      USER = Pattern.compile("(?i)((?:wss?|https?)://)[^\\s/?#]*@"),
      SECRET =
          Pattern.compile(
              "(?i)([\"']?(?:tok|token|pairToken|secret|seed|sig|signature|password|authorization)"
                  + "[\"']?\\s*[:=]\\s*)(?:Bearer\\s+)?(?:\"[^\"]*\"|[^\\s,;}&]+)");

  private final ArrayDeque<Entry> entries = new ArrayDeque<>();

  static String redact(String raw) {
    if (raw == null) return "";
    String s = CODE.matcher(raw).replaceAll("alcove-pair:***");
    s = USER.matcher(s).replaceAll("$1***@");
    s = SECRET.matcher(s).replaceAll("$1***");
    return s.length() > 500 ? s.substring(0, 500) + "…" : s;
  }

  synchronized void add(String computer, String name, String code, String detail) {
    add(System.currentTimeMillis(), computer, name, code, detail);
  }

  synchronized void add(long at, String computer, String name, String code, String detail) {
    Entry e = new Entry(at, computer, name, code, redact(detail));
    // A computer that stays away repeats the same few failures. Fold them.
    int looked = 0;
    for (Iterator<Entry> it = entries.descendingIterator(); it.hasNext() && looked++ < 30; ) {
      Entry old = it.next();
      if (!old.computer.equals(computer)) continue;
      if (old.code.equals(CONNECTED)) break;
      if (!old.code.equals(code) || !old.detail.equals(e.detail)) continue;
      it.remove();
      e.times = old.times + 1;
      break;
    }
    entries.add(e);
    if (entries.size() > MAX) entries.remove();
  }

  synchronized List<Entry> list(boolean failures) {
    List<Entry> out = new ArrayList<>();
    for (Iterator<Entry> it = entries.descendingIterator(); it.hasNext(); ) {
      Entry e = it.next();
      if (!failures || e.failure()) out.add(e);
    }
    return out;
  }

  synchronized void clear() {
    entries.clear();
  }

  static String time(long at) {
    return DateTimeFormatter.ofPattern("MM-dd HH:mm:ss")
        .format(Instant.ofEpochMilli(at).atZone(ZoneId.systemDefault()));
  }

  String report(String app) {
    StringBuilder b = new StringBuilder("AlcoveGO Android ").append(app).append('\n');
    for (Entry e : list(false)) {
      b.append(Instant.ofEpochMilli(e.at)).append(' ').append(e.name).append(' ').append(e.code);
      if (!e.detail.isEmpty()) b.append(" · ").append(e.detail);
      if (e.times > 1) b.append(" ×").append(e.times);
      b.append('\n');
    }
    return b.toString();
  }
}
