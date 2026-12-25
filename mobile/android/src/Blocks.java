package cloud.precinct.alcovego;

import java.util.*;

// A reply cut into prose and fenced code. A reply that only grew is cut again
// from its last block on, and the blocks before stay the same objects.
final class Blocks {
  static final class Block {
    final String lang, text; // lang is null for prose
    final boolean open; // the fence has not ended
    final boolean cut; // prose that goes on in the next block
    final String print;

    Block(String lang, String text, boolean open, boolean cut) {
      this.cut = cut;
      this.lang = lang;
      this.text = text;
      this.open = open;
      print = (lang == null ? "p" : "f" + lang) + (open ? "+" : cut ? "~" : "=") + Rows.print(text);
    }

    boolean code() {
      return lang != null;
    }
  }

  // Prose longer than this is cut at the next empty line, so that what still
  // grows stays short.
  static final int CHUNK = 1500;
  static final int MAX_FENCES = 32;

  private final List<Block> done = new ArrayList<>();
  private String seen = "";
  private int settled, fences;

  private static boolean fence(String line) {
    if (!line.startsWith("\u0060\u0060\u0060")) return false;
    String lang = trimEnd(line.substring(3));
    for (int i = 0; i < lang.length(); i++) {
      char c = lang.charAt(i);
      if (!(c < 128 && Character.isLetterOrDigit(c) || c == '_' || c == '-')) return false;
    }
    return true;
  }

  // The first one or two marks of a fence.
  private static boolean begins(String line) {
    return !line.isEmpty() && "\u0060\u0060\u0060".startsWith(line);
  }

  private static String trimEnd(String s) {
    int n = s.length();
    while (n > 0 && s.charAt(n - 1) <= ' ') n--;
    return s.substring(0, n);
  }

  // more says the text is still being written.
  List<Block> update(String text, boolean more) {
    if (!text.startsWith(seen)) {
      done.clear();
      settled = fences = 0;
    }
    seen = text;
    int at = settled, from = settled;
    String lang = null;
    int body = 0, stop = text.length();
    while (at < text.length()) {
      int end = text.indexOf('\n', at);
      boolean whole = end >= 0;
      if (!whole) end = text.length();
      String line = text.substring(at, end);
      int next = whole ? end + 1 : end;
      if (lang != null) {
        // A closing fence, or one being written that may still go on.
        if (!whole && more && !line.isEmpty() && "\u0060\u0060\u0060".startsWith(trimEnd(line))) {
          stop = at;
          break;
        }
        if (line.startsWith("\u0060\u0060\u0060") && trimEnd(line).length() == 3) {
          done.add(new Block(lang, text.substring(body, at), false, false));
          lang = null;
          settled = from = next;
        }
      } else if (fences < MAX_FENCES
          && (whole ? fence(line) : more && (fence(line) || begins(line)))) {
        if (whole) {
          add(done, text.substring(from, at), false);
          fences++;
          lang = trimEnd(line.substring(3)).toLowerCase(Locale.ROOT);
          body = next;
          settled = from = at;
        } else {
          // Not shown as text for the moment before its line ends.
          List<Block> shown = new ArrayList<>(done);
          add(shown, text.substring(from, at), false);
          return shown;
        }
      } else if (whole && line.trim().isEmpty() && at - from > CHUNK) {
        add(done, text.substring(from, next), true);
        settled = from = next;
      }
      at = next;
    }
    List<Block> shown = new ArrayList<>(done);
    if (lang != null) {
      // Counted again when it is read again.
      fences--;
      shown.add(new Block(lang, text.substring(Math.min(body, stop), stop), true, false));
    } else add(shown, text.substring(from), false);
    return shown;
  }

  private static void add(List<Block> to, String text, boolean cut) {
    String s = text.trim();
    if (!s.isEmpty()) to.add(new Block(null, s, false, cut));
  }
}
