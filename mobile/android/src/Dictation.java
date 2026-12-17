package cloud.precinct.alcovego;

// One use of the microphone button. The phone's recognizer ends at every pause,
// so going on means listening again until the user is done.
final class Dictation {
  // Phrases in a row without a word, a few seconds each, before giving up.
  static final int QUIET = 20;
  private final boolean keeps;
  private int quiet;
  private boolean finished, heard;

  Dictation(boolean hold, boolean stopsAtSilence) {
    keeps = hold || !stopsAtSilence;
  }

  void finish() {
    finished = true;
  }

  boolean heard() {
    return heard;
  }

  // The recognizer ended, with words or without. Whether to listen on.
  boolean again(boolean words) {
    heard |= words;
    quiet = words ? 0 : quiet + 1;
    return keeps && !finished && quiet < QUIET;
  }
}
