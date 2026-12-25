package cloud.precinct.alcovego;

// Tells a picture that is stuck from a screen that is still: the computer says every second which
// frame it sent last, and the phone knows which one it showed last. Only frames handed to the
// screen count, not those that arrived. The iPhone's ScreenFreezeWatch follows the same rules.
final class ScreenFreeze {
  enum Step {
    FINE,
    NUDGE, // stuck: the decoder starts over with a keyframe. Said once.
    REBUILD // that did not help: the connection is made anew
  }

  static final long STUCK = 2000, QUIET = 4000, GIVE_UP = 7000;

  private long shown, owed;
  // Since when a frame that was sent is not on the screen.
  private long owedAt = -1;
  // -1 from an older computer, which never pulses: nothing is judged.
  private long pulseAt = -1;
  private boolean frozen, nudged;

  synchronized void shown(long seq, long now) {
    shown = seq; // smaller again after a new start
    // Behind but moving is slow, not stuck.
    owedAt = shown >= owed ? -1 : now;
  }

  synchronized void pulse(long seq, long now) {
    pulseAt = now;
    owed = seq;
    if (shown >= owed) owedAt = -1;
    else if (owedAt < 0) owedAt = now;
  }

  synchronized boolean frozen() {
    return frozen;
  }

  // About once a second.
  synchronized Step judge(long now) {
    long owing = owedAt < 0 ? 0 : now - owedAt, quiet = pulseAt < 0 ? 0 : now - pulseAt;
    frozen = owing >= STUCK || quiet >= QUIET;
    if (!frozen) {
      nudged = false;
      return Step.FINE;
    }
    if (Math.max(owing, quiet) >= GIVE_UP) return Step.REBUILD;
    if (nudged || owing < STUCK) return Step.FINE;
    nudged = true;
    return Step.NUDGE;
  }
}
