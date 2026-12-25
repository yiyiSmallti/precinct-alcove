package cloud.precinct.alcovego;

import java.nio.ByteBuffer;

// Which frames of the picture may go to the decoder. Every H.264 frame builds on the one before,
// so after a lost one nothing is shown until the next keyframe, which is asked for at most once a
// second. The iPhone's ScreenAVPipeline does the same.
final class ScreenFrames {
  static final long ASK_EVERY = 1000, FAILURES_WITHIN = 30_000;
  static final int FAILURES = 5;

  private boolean waiting = true;
  private long last = -1, askedAt = Long.MIN_VALUE / 2, failedAt = Long.MIN_VALUE / 2;
  private int failures;
  int dropped;

  // Whether to decode this frame. The computer numbers all it captures, sent or not, and starts
  // over with each start.
  synchronized boolean admit(long seq, boolean keyframe) {
    boolean follows = last >= 0 && seq == last + 1;
    last = seq;
    if (keyframe) waiting = false;
    else if (!follows) waiting = true;
    if (waiting) dropped++;
    return !waiting;
  }

  // A frame that was admitted did not reach the decoder after all.
  synchronized void lost() {
    if (!waiting) dropped++;
    waiting = true;
  }

  synchronized boolean waiting() {
    return waiting;
  }

  // Whether to ask the computer for a keyframe now.
  synchronized boolean ask(long now) {
    if (!waiting || now - askedAt < ASK_EVERY) return false;
    askedAt = now;
    return true;
  }

  // The decoder failed and is built anew. False once it keeps failing without a picture between.
  synchronized boolean retry(long now) {
    lost();
    if (now - failedAt > FAILURES_WITHIN) failures = 0;
    failedAt = now;
    return ++failures < FAILURES;
  }

  synchronized void shown() {
    failures = 0;
  }

  // Parts of a frame come with their length in front; the decoder wants a start code there.
  // False when the lengths do not add up.
  static boolean startCodes(byte[] frame) {
    ByteBuffer b = ByteBuffer.wrap(frame);
    while (b.remaining() >= 4) {
      int n = b.getInt();
      if (n < 1 || n > b.remaining()) return false;
      b.putInt(b.position() - 4, 1);
      b.position(b.position() + n);
    }
    return frame.length > 4 && b.remaining() == 0;
  }

  private static final int[] RATES = {
    96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350
  };

  // How an AAC-LC decoder is told what it gets, or null for a rate AAC does not have.
  static byte[] aac(int rate, int channels) {
    for (int i = 0; i < RATES.length; i++)
      if (RATES[i] == rate)
        return new byte[] {(byte) (2 << 3 | i >> 1), (byte) ((i & 1) << 7 | channels << 3)};
    return null;
  }
}
