package cloud.precinct.alcovego;

// Delivery to the helper is independent of video health. Never replay a
// click or keystroke after an unconfirmed result or a connection change.
final class ScreenInputWatch {
  private boolean enabled, confirmed;
  private final java.util.Set<String> held = new java.util.HashSet<>();
  private long issued, acknowledged, pendingSince = -1;

  void reset(boolean on) {
    enabled = on;
    held.clear();
    confirmed = false;
    acknowledged = issued;
    pendingSince = -1;
  }

  // Only a drag/key that began before a stall needs its release.
  boolean allows(String kind, int keyCode, long now) {
    if (!enabled) return true;
    if (!kind.endsWith("Up") && !kind.endsWith("Down")) return !stalled(now);
    String button = kind.startsWith("key") ? "key" + keyCode
        : kind.startsWith("left") ? "left" : "right";
    if (kind.endsWith("Up")) return held.remove(button);
    if (stalled(now)) return false;
    held.add(button);
    return true;
  }

  long number(String kind, long now) {
    if (!enabled || "move".equals(kind) || "leftDrag".equals(kind)) return 0;
    if (pendingSince < 0) pendingSince = now;
    return ++issued;
  }

  void acknowledge(long id, long now) {
    if (!enabled || id <= acknowledged || id > issued) return;
    acknowledged = id;
    confirmed = true;
    pendingSince = id == issued ? -1 : now;
  }

  String status() {
    if (!enabled) return Strings.tr("电脑未提供回执");
    if (pending()) return Strings.tr("等待电脑确认");
    return confirmed ? Strings.tr("电脑端已收到") : Strings.tr("尚未操作");
  }

  boolean pending() {
    return pendingSince >= 0;
  }

  boolean stalled(long now) {
    return pendingSince >= 0 && now - pendingSince >= 3000;
  }
}
