package cloud.precinct.alcovego;

// Whether the picture keeps up, from the frames that arrive; the iPhone's ScreenLinkHealth. The
// computer sends none while its screen is still, so few frames alone say nothing. What counts is
// the round trip, frames the computer had to skip, and frames that take longer and longer.
final class ScreenHealth {
  static final int SLOW_ROUND_TRIP = 250;
  private static final double SLOW_LAG = 400;

  private boolean slow;
  int fps;
  long roundTrip;
  private long last = -1, lastAt, judgedAt = -1;
  private int received, skipped, bad, clean;
  private double baseline, lag;

  synchronized void frame(long seq, long ptsUs, long roundTrip, long now) {
    double travel = now - ptsUs / 1000.0;
    if (last >= 0 && seq > last) {
      skipped += Math.min(seq - last - 1, 10_000);
      // The two clocks drift apart a little; let the baseline follow.
      baseline = Math.min(travel, baseline + (now - lastAt) * .0005);
    } else baseline = travel; // the first frame, or capture started over
    lag = Math.max(lag, travel - baseline);
    last = seq;
    lastAt = now;
    received++;
    if (roundTrip > 0) this.roundTrip = roundTrip;
  }

  // About once a second. Two bad seconds turn it slow and three clean ones back, so one large
  // frame does not flicker.
  synchronized void judge(long now) {
    double span = Math.max(500, judgedAt < 0 ? 1000 : now - judgedAt);
    fps = (int) Math.round(received * 1000 / span);
    boolean late = received > 0 && (roundTrip >= SLOW_ROUND_TRIP || lag >= SLOW_LAG);
    if (late || skipped >= 3 && skipped * 5 >= received + skipped) {
      bad++;
      clean = 0;
    } else {
      bad = 0;
      clean++;
    }
    if (bad >= 2) slow = true;
    else if (clean >= 3) slow = false;
    received = skipped = 0;
    lag = 0;
    judgedAt = now;
  }

  // Only in automatic mode, after bitrate control has had time to react.
  // An idle desktop tells us nothing about the next full-size frame.
  static final class Automatic {
    boolean reduced;
    private int poor, stable, recovery = 20;

    boolean update(boolean slow, int fps, long trip, boolean idle) {
      if (fps == 0) {
        poor = 0;
        return false;
      }
      poor = slow ? Math.min(5, poor + 1) : 0;
      stable = !slow && trip > 0 && trip < 180 ? Math.min(recovery, stable + 1) : 0;
      if (!idle) return false;
      if (!reduced && poor >= 5) reduced = true;
      else if (reduced && stable >= recovery) {
        reduced = false;
        recovery = Math.min(120, recovery * 2);
      } else return false;
      stable = poor = 0;
      return true;
    }
  }

  synchronized boolean slow() {
    return slow;
  }
}
