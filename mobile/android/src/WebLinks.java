package cloud.precinct.alcovego;

import java.net.URI;
import java.util.*;
import java.util.regex.*;

// Finds web addresses in a message and decides where one may open.
final class WebLinks {
  static final class Found {
    final int from, to;
    final String text, url;

    Found(int from, int to, String text, String url) {
      this.from = from;
      this.to = to;
      this.text = text;
      this.url = url;
    }
  }

  private static final Pattern LINK =
      Pattern.compile(
          "\\[([^\\]\\n]{1,400})\\]\\((https?://[^\\s()<>]*(?:\\([^\\s()<>]*\\)[^\\s()<>]*)*)\\)"
              + "|https?://[^\\s<>\"'`，。；：！？、）】》」*]+");

  // Web addresses in a message, written as Markdown links or on their own.
  static List<Found> find(String text) {
    List<Found> out = new ArrayList<>();
    Matcher m = LINK.matcher(text);
    while (m.find() && out.size() < 200) {
      boolean named = m.group(1) != null;
      String url = named ? m.group(2) : m.group();
      int end = m.end();
      if (!named) {
        // A full stop or an unmatched bracket after an address is not part of it.
        while (!url.isEmpty()
            && (".,;:!?".indexOf(url.charAt(url.length() - 1)) >= 0
                || url.endsWith(")") && count(url, ')') > count(url, '('))) {
          url = url.substring(0, url.length() - 1);
          end--;
        }
      }
      if (web(url)) out.add(new Found(m.start(), end, named ? m.group(1) : url, url));
    }
    return out;
  }

  private static int count(String s, char c) {
    int n = 0;
    for (int i = 0; i < s.length(); i++) if (s.charAt(i) == c) n++;
    return n;
  }

  // A plain web address. One carrying a user name may be dressed up as another site.
  static boolean web(String url) {
    try {
      URI u = URI.create(url);
      return ("https".equals(u.getScheme()) || "http".equals(u.getScheme()))
          && u.getHost() != null
          && u.getUserInfo() == null;
    } catch (Exception e) {
      return false;
    }
  }

  // Unencrypted pages do not load inside the app.
  static boolean inApp(String url, boolean chosen) {
    return chosen && url.startsWith("https://") && web(url);
  }
}
