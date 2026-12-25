package cloud.precinct.alcovego;

import java.util.*;

// What changed between two lists drawn below each other: the rows before and
// after the change keep their views.
final class Rows {
  final int same, removed, added;

  private Rows(int same, int removed, int added) {
    this.same = same;
    this.removed = removed;
    this.added = added;
  }

  static Rows diff(List<String> old, List<String> now) {
    int most = Math.min(old.size(), now.size()), head = 0, tail = 0;
    while (head < most && old.get(head).equals(now.get(head))) head++;
    while (tail < most - head
        && old.get(old.size() - 1 - tail).equals(now.get(now.size() - 1 - tail))) tail++;
    return new Rows(head, old.size() - head - tail, now.size() - head - tail);
  }

  // Short enough to keep, long enough to tell two texts apart.
  static String print(String text) {
    long h = 0xcbf29ce484222325L;
    for (int i = 0; i < text.length(); i++) h = (h ^ text.charAt(i)) * 0x100000001b3L;
    return text.length() + ":" + Long.toHexString(h);
  }
}
