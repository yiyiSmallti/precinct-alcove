package cloud.precinct.alcovego;

import java.util.*;
import org.json.*;

// Terminal font size clamping (8–26 px, default 13) and custom accessory keys storage/codec.
final class TerminalPrefs {
  static final int MIN_FONT_PX = 8;
  static final int MAX_FONT_PX = 26;
  static final int DEFAULT_FONT_PX = 13;

  static final class CustomKey {
    final String id;
    final String label;
    final String bytes;
    final boolean enter;

    CustomKey(String id, String label, String bytes, boolean enter) {
      this.id = (id == null || id.isEmpty()) ? UUID.randomUUID().toString() : id;
      this.label = label == null ? "" : label;
      this.bytes = bytes == null ? "" : bytes;
      this.enter = enter;
    }

    // Runs something in the shell, so it is confirmed first.
    boolean runs() {
      String typed = bytes.startsWith("\033") ? bytes.substring(1) : bytes;
      return enter || typed.length() > 1 && (typed.indexOf('\r') >= 0 || typed.indexOf('\n') >= 0);
    }

    String payload() {
      return enter ? bytes + "\r" : bytes;
    }

    JSONObject toJson() {
      return Remote.obj("id", id, "label", label, "bytes", bytes, "enter", enter);
    }

    static CustomKey fromJson(JSONObject o) {
      if (o == null) return null;
      String label = o.optString("label").trim();
      String bytes = o.optString("bytes");
      if (label.isEmpty() || (bytes.isEmpty() && !o.optBoolean("enter"))) return null;
      return new CustomKey(o.optString("id"), label, bytes, o.optBoolean("enter"));
    }
  }

  static int clampFontPx(int px) {
    return Math.max(MIN_FONT_PX, Math.min(MAX_FONT_PX, px));
  }

  static List<CustomKey> presets() {
    List<CustomKey> out = new ArrayList<>();
    out.add(new CustomKey("preset-ctrl-d", "Ctrl+D", "\004", false));
    out.add(new CustomKey("preset-ctrl-z", "Ctrl+Z", "\032", false));
    out.add(new CustomKey("preset-ctrl-l", "Ctrl+L", "\014", false));
    out.add(new CustomKey("preset-ctrl-a", "Ctrl+A", "\001", false));
    out.add(new CustomKey("preset-ctrl-e", "Ctrl+E", "\005", false));
    out.add(new CustomKey("preset-ctrl-r", "Ctrl+R", "\022", false));
    out.add(new CustomKey("preset-shift-tab", "Shift+Tab", "\033[Z", false));
    out.add(new CustomKey("preset-alt-enter", "Alt+Enter", "\033\r", false));
    out.add(new CustomKey("preset-home", "Home", "\033[H", false));
    out.add(new CustomKey("preset-end", "End", "\033[F", false));
    out.add(new CustomKey("preset-pgup", "PgUp", "\033[5~", false));
    out.add(new CustomKey("preset-pgdn", "PgDn", "\033[6~", false));
    return out;
  }

  static List<CustomKey> parseKeys(String raw) {
    List<CustomKey> out = new ArrayList<>();
    if (raw == null || raw.isEmpty()) return out;
    try {
      JSONArray arr = new JSONArray(raw);
      for (int i = 0; i < arr.length(); i++) {
        CustomKey k = CustomKey.fromJson(arr.optJSONObject(i));
        if (k != null) out.add(k);
      }
    } catch (JSONException ignored) {
    }
    return out;
  }

  static String serializeKeys(List<CustomKey> keys) {
    JSONArray arr = new JSONArray();
    if (keys != null) {
      for (CustomKey k : keys) arr.put(k.toJson());
    }
    return arr.toString();
  }

  // Decodes escape notations: \r, \n, \t, \e, \\, \xNN, and ^A..^Z caret control notation.
  static String decodeKeySpec(String spec) {
    if (spec == null || spec.isEmpty()) return "";
    if (spec.length() == 2 && spec.charAt(0) == '^') {
      char c = Character.toUpperCase(spec.charAt(1));
      if (c >= 'A' && c <= 'Z') return String.valueOf((char) (c - 'A' + 1));
    }
    StringBuilder out = new StringBuilder(spec.length());
    for (int i = 0; i < spec.length(); i++) {
      char c = spec.charAt(i);
      if (c == '\\' && i + 1 < spec.length()) {
        char n = spec.charAt(++i);
        switch (n) {
          case 'r':
            out.append('\r');
            break;
          case 'n':
            out.append('\n');
            break;
          case 't':
            out.append('\t');
            break;
          case 'e':
            out.append('\033');
            break;
          case '\\':
            out.append('\\');
            break;
          case 'x':
            if (i + 2 < spec.length()) {
              try {
                int code = Integer.parseInt(spec.substring(i + 1, i + 3), 16);
                out.append((char) code);
                i += 2;
                break;
              } catch (NumberFormatException ignored) {
              }
            }
            out.append("\\x");
            break;
          default:
            out.append('\\').append(n);
            break;
        }
      } else {
        out.append(c);
      }
    }
    return out.toString();
  }

  // The inverse of decodeKeySpec, so a saved key can be shown and edited.
  static String display(String bytes) {
    if (bytes.length() == 1 && bytes.charAt(0) >= 1 && bytes.charAt(0) <= 26)
      return "^" + (char) ('A' + bytes.charAt(0) - 1);
    StringBuilder out = new StringBuilder();
    for (char c : bytes.toCharArray())
      if (c == '\\') out.append("\\\\");
      else if (c == '\033') out.append("\\e");
      else if (c == '\r') out.append("\\r");
      else if (c == '\n') out.append("\\n");
      else if (c == '\t') out.append("\\t");
      else if (c < 32 || c == 127) out.append(String.format("\\x%02x", (int) c));
      else out.append(c);
    return out.toString();
  }
}
