package cloud.precinct.alcovego;

import android.content.Context;
import android.media.*;
import android.os.*;
import android.view.Surface;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.*;
import org.json.JSONObject;

// Decodes the computer's picture and sound, each on its own thread, so neither waits for the
// other. ScreenFrames decides which frames are of use.
final class ScreenPlayer {
  // Called on the decoding threads.
  interface Events {
    void keyframe();

    // The frame of this number went to the screen.
    void picture(long seq);

    void failed();
  }

  // Half a second of picture at 60 frames, and a quarter of sound: past that the decoder is
  // behind, and what is new matters more.
  private static final int MOST_FRAMES = 30, MOST_SOUND = 12;

  final ScreenFrames frames = new ScreenFrames();
  private final Events events;
  private final AudioManager manager;
  private final ExecutorService seeing = Executors.newSingleThreadExecutor(),
      hearing = Executors.newSingleThreadExecutor();
  private final AtomicInteger seen = new AtomicInteger(),
      heard = new AtomicInteger(),
      round = new AtomicInteger();

  // The picture's thread.
  private Surface surface;
  private MediaCodec video;
  private byte[] sps, pps;
  private int inside;
  // Time stamp and number of what the decoder has.
  private final ArrayDeque<long[]> numbers = new ArrayDeque<>();

  // The sound's thread.
  private MediaCodec audio;
  private AudioTrack speaker;
  private int rate, channels, soundFailures;

  private AudioFocusRequest focus;
  private volatile boolean audible, quiet;

  ScreenPlayer(Context c, Events events) {
    this.events = events;
    manager = c.getSystemService(AudioManager.class);
  }

  // The widest picture this phone's decoder takes.
  static int widest() {
    try {
      for (MediaCodecInfo i : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos())
        if (!i.isEncoder())
          for (String type : i.getSupportedTypes())
            if (type.equalsIgnoreCase("video/avc"))
              return i.getCapabilitiesForType(type)
                  .getVideoCapabilities()
                  .getSupportedWidths()
                  .getUpper();
    } catch (RuntimeException e) {
      // Some phones list codecs they cannot describe.
    }
    return 1920;
  }

  // Null takes the surface away; then runs once nothing draws on the old one any more.
  void surface(Surface next, Runnable then) {
    seeing.execute(
        () -> {
          surface = next;
          release();
          skip();
          if (then != null) then.run();
        });
  }

  // Another start or connection follows: what is still queued belongs to the old one.
  void restart() {
    round.incrementAndGet();
    frames.lost();
  }

  // Gives the decoders back while nothing is watched.
  void idle() {
    restart();
    seeing.execute(this::release);
    hearing.execute(this::silence);
  }

  void stop() {
    sound(false);
    idle();
    seeing.shutdown();
    hearing.shutdown();
  }

  private void skip() {
    restart();
    ask();
  }

  private void ask() {
    if (frames.ask(SystemClock.elapsedRealtime())) events.keyframe();
  }

  private static byte[] data(JSONObject p, String key) {
    return Base64.getDecoder().decode(p.optString(key));
  }

  // From the connection's reader.
  void video(JSONObject p) {
    boolean key = p.optBoolean("keyframe") || p.has("sps") && p.has("pps");
    if (!frames.admit(p.optLong("seq"), key)) {
      ask();
      return;
    }
    // A keyframe needs nothing of what came before.
    int mine = key ? round.incrementAndGet() : round.get();
    if (seen.incrementAndGet() > MOST_FRAMES) {
      seen.decrementAndGet();
      skip();
      return;
    }
    try {
      seeing.execute(
          () -> {
            seen.decrementAndGet();
            if (mine == round.get()) show(p, key);
          });
    } catch (RejectedExecutionException e) {
      // The screen was closed.
    }
  }

  private void show(JSONObject p, boolean key) {
    try {
      if (surface == null) {
        skip();
        return;
      }
      if (key && p.has("sps") && p.has("pps")) {
        byte[] s = data(p, "sps"), t = data(p, "pps");
        // Another size or display.
        if (!Arrays.equals(s, sps) || !Arrays.equals(t, pps)) release();
        sps = s;
        pps = t;
      }
      if (video == null) {
        if (!key || sps == null) {
          skip();
          return;
        }
        open(p.optInt("width", 1920), p.optInt("height", 1080));
      }
      byte[] bytes = data(p, "data");
      if (!ScreenFrames.startCodes(bytes)) {
        skip();
        return;
      }
      int in = -1;
      for (int i = 0; i < 20 && in < 0; i++) {
        in = video.dequeueInputBuffer(10_000);
        if (in < 0) draw(0);
      }
      if (in < 0) throw new IllegalStateException("decoder is stuck");
      ByteBuffer b = video.getInputBuffer(in);
      if (b == null || b.capacity() < bytes.length) throw new IllegalStateException("large frame");
      b.clear();
      b.put(bytes);
      video.queueInputBuffer(in, 0, bytes.length, p.optLong("ptsUs"), 0);
      inside++;
      numbers.add(new long[] {p.optLong("ptsUs"), p.optLong("seq")});
      // The computer sends nothing while its screen is still, so the last frame has to come out
      // without another one behind it.
      long until = SystemClock.elapsedRealtime() + 150;
      do draw(seen.get() > 0 ? 0 : 10_000);
      while (inside > 0 && seen.get() == 0 && SystemClock.elapsedRealtime() < until);
    } catch (IOException | RuntimeException e) {
      release();
      boolean again = frames.retry(SystemClock.elapsedRealtime());
      round.incrementAndGet();
      if (again) ask();
      else events.failed();
    }
  }

  private void open(int width, int height) throws IOException {
    MediaFormat f = MediaFormat.createVideoFormat("video/avc", width, height);
    f.setByteBuffer("csd-0", csd(sps));
    f.setByteBuffer("csd-1", csd(pps));
    f.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, Math.max(1 << 20, width * height * 3 / 4));
    f.setInteger(MediaFormat.KEY_PRIORITY, 0);
    if (Build.VERSION.SDK_INT >= 30) f.setInteger(MediaFormat.KEY_LOW_LATENCY, 1);
    video = MediaCodec.createDecoderByType("video/avc");
    video.configure(f, surface, null, 0);
    video.start();
    inside = 0;
    numbers.clear();
  }

  private static ByteBuffer csd(byte[] b) {
    ByteBuffer out = ByteBuffer.allocate(b.length + 4).putInt(1).put(b);
    out.flip();
    return out;
  }

  // Shows the newest picture that is ready and skips those before it.
  private void draw(long wait) {
    MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
    int ready = -1;
    long stamp = 0;
    for (int i; (i = video.dequeueOutputBuffer(info, wait)) != MediaCodec.INFO_TRY_AGAIN_LATER; ) {
      if (i < 0) continue;
      if (ready >= 0) video.releaseOutputBuffer(ready, false);
      ready = i;
      stamp = info.presentationTimeUs;
      inside--;
      wait = 0;
    }
    if (ready < 0) return;
    video.releaseOutputBuffer(ready, true);
    frames.shown();
    long seq = 0;
    for (long[] n; seq == 0 && (n = numbers.poll()) != null; ) if (n[0] == stamp) seq = n[1];
    if (seq > 0) events.picture(seq);
  }

  private void release() {
    MediaCodec old = video;
    video = null;
    if (old != null) old.release();
  }

  // Sound. The person's choice, on the UI thread. False when another app, such as a call, will
  // not give the speaker up.
  boolean sound(boolean on) {
    if (on == (focus != null)) return true;
    if (!on) {
      manager.abandonAudioFocusRequest(focus);
      focus = null;
      audible = false;
      return true;
    }
    AudioFocusRequest wanted =
        new AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
            .setAudioAttributes(ATTRIBUTES)
            .setWillPauseWhenDucked(false)
            .setOnAudioFocusChangeListener(this::changed, new Handler(Looper.getMainLooper()))
            .build();
    if (manager.requestAudioFocus(wanted) != AudioManager.AUDIOFOCUS_REQUEST_GRANTED) return false;
    focus = wanted;
    quiet = false;
    audible = true;
    return true;
  }

  // Whether the speaker is ours: another app may have taken it for good.
  boolean sounding() {
    return focus != null;
  }

  private static final AudioAttributes ATTRIBUTES =
      new AudioAttributes.Builder()
          .setUsage(AudioAttributes.USAGE_MEDIA)
          .setContentType(AudioAttributes.CONTENT_TYPE_MOVIE)
          .build();

  private void changed(int now) {
    if (focus == null) return;
    if (now == AudioManager.AUDIOFOCUS_LOSS) sound(false);
    else {
      audible = now != AudioManager.AUDIOFOCUS_LOSS_TRANSIENT;
      quiet = now == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT_CAN_DUCK;
    }
  }

  // From the connection's reader.
  void audio(JSONObject p) {
    if (!audible) return;
    if (heard.incrementAndGet() > MOST_SOUND) {
      heard.decrementAndGet();
      return;
    }
    try {
      hearing.execute(
          () -> {
            heard.decrementAndGet();
            if (audible && soundFailures < 3) play(p);
          });
    } catch (RejectedExecutionException e) {
      // The screen was closed.
    }
  }

  private void play(JSONObject p) {
    try {
      int r = p.optInt("sampleRate", 48000), n = p.optInt("channels", 2);
      if (audio == null || r != rate || n != channels) listen(r, n);
      byte[] bytes = data(p, "data");
      int i = audio.dequeueInputBuffer(10_000);
      if (i >= 0) {
        ByteBuffer b = audio.getInputBuffer(i);
        b.clear();
        b.put(bytes);
        audio.queueInputBuffer(i, 0, bytes.length, p.optLong("ptsUs"), 0);
      }
      speaker.setVolume(quiet ? .25f : 1);
      MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
      while ((i = audio.dequeueOutputBuffer(info, 0)) != MediaCodec.INFO_TRY_AGAIN_LATER) {
        if (i < 0) continue;
        ByteBuffer out = audio.getOutputBuffer(i);
        out.position(info.offset).limit(info.offset + info.size);
        speaker.write(out, info.size, AudioTrack.WRITE_BLOCKING);
        audio.releaseOutputBuffer(i, false);
        soundFailures = 0;
      }
    } catch (IOException | RuntimeException e) {
      soundFailures++;
      silence();
    }
  }

  private void listen(int r, int n) throws IOException {
    silence();
    byte[] csd = ScreenFrames.aac(r, n);
    if (csd == null || n < 1 || n > 2) throw new IOException("sound format");
    rate = r;
    channels = n;
    MediaFormat f = MediaFormat.createAudioFormat("audio/mp4a-latm", r, n);
    f.setByteBuffer("csd-0", ByteBuffer.wrap(csd));
    audio = MediaCodec.createDecoderByType("audio/mp4a-latm");
    audio.configure(f, null, null, 0);
    audio.start();
    int out = n == 1 ? AudioFormat.CHANNEL_OUT_MONO : AudioFormat.CHANNEL_OUT_STEREO;
    int least = AudioTrack.getMinBufferSize(r, out, AudioFormat.ENCODING_PCM_16BIT);
    speaker =
        new AudioTrack.Builder()
            .setAudioAttributes(ATTRIBUTES)
            .setAudioFormat(
                new AudioFormat.Builder()
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setSampleRate(r)
                    .setChannelMask(out)
                    .build())
            // A tenth of a second evens out what the network does.
            .setBufferSizeInBytes(Math.max(least, r / 10 * n * 2))
            .build();
    speaker.play();
  }

  private void silence() {
    if (audio != null) audio.release();
    if (speaker != null) speaker.release();
    audio = null;
    speaker = null;
  }
}
