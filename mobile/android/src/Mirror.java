package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.graphics.*;
import android.media.*;
import android.os.SystemClock;
import android.view.*;
import android.webkit.WebView;
import android.widget.*;
import java.nio.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;
import org.json.*;

// Terminal watch IDs and frame numbers are scoped to a single subscription.
// All terminal state belongs to the UI thread. Audio/video decode off it.
final class Mirror {
  final MainActivity a;

  Mirror(MainActivity a) {
    this.a = a;
  }

  WebView term;
  Dialog window;
  String sid, wid;
  long watch, seq;
  boolean answered;
  final ArrayDeque<JSONObject> early = new ArrayDeque<>();
  volatile Player player;

  void close() {
    if (window != null) window.dismiss();
    stopScreen();
  }

  void frame(Remote owner, String method, JSONObject p) {
    if (method.equals("remote.terminal.frame")) {
      a.ui.post(
          () -> {
            if (owner != a.remote
                || term == null
                || !sid.equals(p.optString("sessionId"))
                || !wid.equals(p.optString("workspaceId"))) return;
            if (!answered) {
              if (early.size() == 512) early.removeFirst();
              early.add(p);
            } else if (p.optLong("watch") == watch && p.optLong("seq") > seq) draw(p);
          });
      return;
    }
    Player current = player;
    if (current == null || owner != current.owner) return;
    if (method.equals("remote.screen.state")) {
      if (!p.optBoolean("running"))
        a.ui.post(
            () -> {
              if (player == current) {
                a.toast(p.optString("error", tr("共享已结束")));
                stopScreen();
              }
            });
    } else current.push(method.endsWith("video"), p);
  }

  void draw(JSONObject p) {
    seq = p.optLong("seq");
    int cols = Math.max(1, Math.min(512, p.optInt("cols", 80))),
        rows = Math.max(1, Math.min(256, p.optInt("rows", 24)));
    term.evaluateJavascript(
        "frame(" + cols + "," + rows + "," + JSONObject.quote(p.optString("data")) + ")", null);
  }

  Dialog window(LinearLayout root, String title) {
    Dialog d =
        new Dialog(
            a,
            a.dark
                ? android.R.style.Theme_Material_NoActionBar
                : android.R.style.Theme_Material_Light_NoActionBar);
    root.setBackgroundColor(a.BG);
    LinearLayout top = a.row();
    a.pad(top, 8, 4);
    a.grow(top, a.text(title, 17, a.INK, true));
    top.addView(a.button(tr("返回"), a.BG, a.BLUE, d::dismiss));
    a.fill(root, top);
    a.fitInsets(root);
    d.setContentView(root);
    window = d;
    d.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    return d;
  }

  void start(String project) {
    a.write(
        Capabilities.TERMINAL,
        obj("workspaceId", project, "program", "shell"),
        r -> {
          String id = r.optString("sessionId");
          if (id.isEmpty()) {
            a.toast(tr("电脑没有返回会话，请刷新确认"));
            return;
          }
          a.controls.close();
          a.chat(project, id, tr("终端"));
          terminal();
        });
  }

  void restyle() {
    if (term != null)
      term.evaluateJavascript("look(" + a.prefs.terminal(a.terminalSettings.size()) + ")", null);
  }

  private LinearLayout ownKeys;

  void drawKeys() {
    if (ownKeys == null) return;
    ownKeys.removeAllViews();
    for (TerminalPrefs.CustomKey k : a.terminalSettings.keys())
      ownKeys.addView(
          a.button(
              k.label,
              a.well,
              a.INK,
              () -> {
                if (k.runs())
                  a.controls.confirm(
                      tr("在当前终端执行？"), TerminalPrefs.display(k.bytes), () -> input(k.payload()));
                else input(k.payload());
              }));
  }

  private void watch(Dialog d) {
    a.query(
        "terminal.watch",
        obj("workspaceId", wid, "sessionId", sid, "watch", true),
        r -> {
          if (window != d) return;
          answered = true;
          watch = r.optLong("watch");
          draw(r);
          while (!early.isEmpty()) {
            JSONObject f = early.remove();
            if (f.optLong("watch") == watch && f.optLong("seq") > seq) draw(f);
          }
        });
  }

  // Another connection took over: an open terminal goes on over it.
  void moved() {
    if (term == null || window == null || !answered) return;
    answered = false;
    early.clear();
    watch(window);
  }

  void terminal() {
    if (window != null) return;
    sid = a.session;
    wid = a.project;
    answered = false;
    early.clear();
    LinearLayout root = a.column();
    Dialog d = window(root, tr("终端画面"));
    LinearLayout bar = (LinearLayout) root.getChildAt(0);
    int at = bar.getChildCount() - 1;
    for (int by : new int[] {-1, 1}) {
      TextView b = a.button(by < 0 ? "A−" : "A+", a.BG, a.INK, () -> a.terminalSettings.resize(by));
      b.setContentDescription(by < 0 ? tr("缩小字号") : tr("放大字号"));
      bar.addView(b, at++);
    }
    bar.addView(
        a.pc.control(R.drawable.ic_options, tr("终端设置"), a.MUTED, a.terminalSettings::open), at);
    JSONObject stop = obj("workspaceId", wid, "sessionId", sid, "watch", false);
    term =
        a.reader.web(
            new HashSet<>(Arrays.asList("xterm.js", "xterm.css")),
            () -> {
              if (window != d) return;
              restyle();
              watch(d);
            });
    term.getSettings().setSupportZoom(true);
    term.getSettings().setBuiltInZoomControls(true);
    term.getSettings().setDisplayZoomControls(false);
    a.grow(root, term);
    if (a.full()) {
      HorizontalScrollView sc = new HorizontalScrollView(a);
      LinearLayout keys = a.row();
      String[] labels = {
        tr("回车"), "Esc", "Tab", "↑", "↓", "←", "→", tr("退格"), "Ctrl+C", tr("继续运行")
      };
      String[] data = {"\r", "\033", "\t", "\033[A", "\033[B", "\033[D", "\033[C", "\177", "\003"};
      for (int i = 0; i < labels.length; i++) {
        int k = i;
        keys.addView(
            a.button(
                labels[i],
                a.TINT,
                a.BLUE,
                () -> {
                  if (k < data.length) input(data[k]);
                  else
                    a.query(
                        "terminal.resume",
                        obj("workspaceId", wid, "sessionId", sid),
                        r -> a.toast(tr("已请求继续")));
                }));
      }
      ownKeys = a.row();
      keys.addView(ownKeys);
      drawKeys();
      sc.addView(keys);
      a.fill(root, sc);
      LinearLayout row = a.row();
      EditText value = a.editor(tr("输入内容，回车单独发送"));
      a.grow(row, value);
      row.addView(
          a.button(
              tr("发送"),
              a.BLUE,
              a.WHITE,
              () -> {
                input(value.getText().toString());
                value.setText("");
              }));
      a.fill(root, row);
    }
    d.setOnDismissListener(
        x -> {
          if (window == d) {
            window = null;
            term.destroy();
            term = null;
            ownKeys = null;
            early.clear();
            a.query("terminal.watch", stop, r -> {});
          }
        });
    d.show();
    try {
      a.reader.terminalPage(term, a.prefs.terminal(a.terminalSettings.size()));
    } catch (Exception e) {
      d.dismiss();
      a.toast(a.error(e));
    }
  }

  void input(String s) {
    if (!a.full() || s.isEmpty() || !answered) return;
    a.query(
        "terminal.input",
        obj(
            "workspaceId",
            wid,
            "sessionId",
            sid,
            "data",
            Base64.getEncoder().encodeToString(s.getBytes(StandardCharsets.UTF_8))),
        r -> {
          if (a.demo() && term != null)
            a.query(
                "terminal.watch",
                obj("sessionId", sid, "workspaceId", wid, "watch", true),
                f -> {
                  if (term != null) draw(f);
                });
        });
  }

  void screen() {
    if (a.remote == null || !Arrays.asList("direct", "punched").contains(a.remote.transport)) {
      a.toast(tr("远程桌面需局域网或跨网直连"));
      return;
    }
    a.query(
        "screen.list",
        obj(),
        r -> {
          if (!r.optBoolean("supported")) {
            a.toast(r.optString("reason", tr("此电脑不支持远程桌面")));
            return;
          }
          List<JSONObject> screens = rows(r, "displays");
          List<String> labels = new ArrayList<>();
          for (JSONObject display : screens)
            labels.add(
                display.optString("name")
                    + "  "
                    + display.optInt("width")
                    + " × "
                    + display.optInt("height"));
          a.controls.select(
              tr("选择屏幕"),
              labels,
              i ->
                  a.controls.select(
                      tr("播放方式"),
                      Arrays.asList(tr("屏幕和声音"), tr("仅屏幕")),
                      j -> openScreen(screens.get(i), j == 0)));
        });
  }

  void stopScreen() {
    Player p = player;
    if (p != null) {
      player = null;
      p.stop();
      if (window != null) window.dismiss();
    }
  }

  void openScreen(JSONObject display, boolean sound) {
    if (window != null || a.remote == null) return;
    LinearLayout root = a.column();
    Dialog d = window(root, display.optString("name"));
    TextureView view = new TextureView(a);
    a.grow(root, view);
    view.setKeepScreenOn(true);
    Player p = new Player(a.remote);
    player = p;
    if (a.full()) {
      HorizontalScrollView sc = new HorizontalScrollView(a);
      LinearLayout bar = a.row();
      bar.addView(a.button(tr("整屏/放大"), a.TINT, a.BLUE, () -> p.toggle()));
      bar.addView(
          a.button(
              tr("键盘"),
              a.TINT,
              a.BLUE,
              () ->
                  a.controls.ask(
                      tr("向电脑输入文字"), tr("文字"), "", s -> p.input(obj("kind", "text", "text", s)))));
      bar.addView(a.button(tr("右键"), a.WHITE, a.BLUE, () -> p.send(p.touch.press("right"))));
      bar.addView(
          a.button(
              tr("触控板切换"),
              a.WHITE,
              a.BLUE,
              () -> {
                p.send(p.touch.cancelled());
                p.touch.trackpad = !p.touch.trackpad;
                a.toast(p.touch.trackpad ? tr("触控板模式") : tr("直触模式"));
              }));
      int[] keys = {36, 53, 51, 123, 124, 125, 126};
      String[] names = {tr("回车"), "Esc", tr("退格"), "←", "→", "↓", "↑"};
      for (int i = 0; i < keys.length; i++) {
        int code = keys[i];
        bar.addView(
            a.button(
                names[i],
                a.WHITE,
                a.BLUE,
                () -> {
                  for (String k : new String[] {"keyDown", "keyUp"})
                    p.input(obj("kind", k, "keyCode", code));
                }));
      }
      sc.addView(bar);
      a.fill(root, sc);
      view.setOnTouchListener((v, e) -> p.touch(view, e));
    }
    // A watcher can still enlarge the picture; events are only sent with full access.
    if (!a.full()) view.setOnTouchListener((v, e) -> p.touch(view, e));
    view.setSurfaceTextureListener(
        new TextureView.SurfaceTextureListener() {
          public void onSurfaceTextureAvailable(SurfaceTexture texture, int w, int h) {
            if (player != p) return;
            p.surface = new Surface(texture);
            p.resize(view, display.optInt("width"), display.optInt("height"));
            a.query(
                "screen.start",
                obj(
                    "displayId",
                    display.optLong("id"),
                    "maxWidth",
                    1920,
                    "fps",
                    60,
                    "audio",
                    sound),
                r -> {
                  if (player != p) return;
                  p.resize(view, r.optInt("width"), r.optInt("height"));
                  JSONObject perm = r.optJSONObject("permissions");
                  if (perm != null && !perm.optBoolean("accessibility"))
                    a.toast(tr("电脑未开启辅助功能，仅可查看"));
                  a.query("screen.keyframe", obj(), res -> {});
                });
          }

          public boolean onSurfaceTextureDestroyed(SurfaceTexture texture) {
            if (player == p) stopScreen();
            return true;
          }

          public void onSurfaceTextureUpdated(SurfaceTexture texture) {}

          public void onSurfaceTextureSizeChanged(SurfaceTexture t, int w, int h) {
            p.resize(view, p.width, p.height);
          }
        });
    d.setOnDismissListener(
        x -> {
          if (window == d) {
            window = null;
            stopScreen();
          }
        });
    d.show();
  }

  final class Player {
    final Remote owner;
    final ThreadPoolExecutor jobs =
        new ThreadPoolExecutor(
            1,
            1,
            0,
            TimeUnit.SECONDS,
            new ArrayBlockingQueue<>(36),
            new ThreadPoolExecutor.DiscardPolicy());
    MediaCodec video, audio;
    AudioTrack speaker;
    volatile Surface surface;
    final ScreenTouch touch = new ScreenTouch();
    final ScreenTouch.Pacer pacer = new ScreenTouch.Pacer();
    int width, height;
    private TextureView view;
    private boolean ticking;

    Player(Remote owner) {
      this.owner = owner;
    }

    void resize(TextureView v, int w, int h) {
      if (w <= 0 || h <= 0 || v.getWidth() == 0 || v.getHeight() == 0) return;
      view = v;
      width = w;
      height = h;
      float d = density();
      touch.resize(w, h, v.getWidth() / d, v.getHeight() / d);
      place();
    }

    private float density() {
      return a.getResources().getDisplayMetrics().density;
    }

    // The view stretches the picture over itself; the matrix puts it where it belongs.
    private void place() {
      float d = density();
      Matrix m = new Matrix();
      m.setScale(
          (float) (width * touch.scale * d / view.getWidth()),
          (float) (height * touch.scale * d / view.getHeight()));
      m.postTranslate((float) (touch.left * d), (float) (touch.top * d));
      view.setTransform(m);
      view.invalidate();
    }

    void toggle() {
      touch.toggle();
      if (view != null) place();
    }

    boolean touch(TextureView v, MotionEvent e) {
      if (view == null) return false;
      long time = e.getEventTime();
      switch (e.getActionMasked()) {
        case MotionEvent.ACTION_DOWN:
        case MotionEvent.ACTION_POINTER_DOWN:
          send(touch.began(fingers(e), time));
          break;
        case MotionEvent.ACTION_MOVE:
          send(touch.moved(fingers(e), time));
          break;
        case MotionEvent.ACTION_POINTER_UP:
        case MotionEvent.ACTION_UP:
          send(touch.ended(e.getPointerCount() - 1, time));
          break;
        case MotionEvent.ACTION_CANCEL:
          send(touch.cancelled());
          break;
        default:
          return true;
      }
      place();
      tick();
      return true;
    }

    private double[] fingers(MotionEvent e) {
      float d = density();
      double[] f = new double[e.getPointerCount() * 2];
      for (int i = 0; i < e.getPointerCount(); i++) {
        f[i * 2] = e.getX(i) / d;
        f[i * 2 + 1] = e.getY(i) / d;
      }
      return f;
    }

    // Keeps time only while something is waiting for it.
    private void tick() {
      if (ticking || player != this || !touch.needsTick() && !pacer.waiting()) return;
      ticking = true;
      view.postOnAnimation(
          () -> {
            ticking = false;
            if (player != this) return;
            long now = SystemClock.uptimeMillis();
            boolean held = touch.holding();
            send(touch.tick(now));
            for (JSONObject e : pacer.flush(now)) input(e);
            if (touch.holding() && !held)
              view.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS);
            place();
            tick();
          });
    }

    void send(List<JSONObject> events) {
      long now = SystemClock.uptimeMillis();
      for (JSONObject e : events) for (JSONObject out : pacer.push(e, now)) input(out);
    }

    void input(JSONObject data) {
      if (player == this && owner == a.remote && a.full()) a.post("screen.input", data);
    }

    void stop() {
      for (JSONObject e : touch.cancelled())
        if (a.remote == owner && a.full()) a.post("screen.input", e);
      if (a.remote == owner) a.query("screen.stop", obj(), r -> {});
      jobs.getQueue().clear();
      jobs.execute(
          () -> {
            if (video != null) video.release();
            if (audio != null) audio.release();
            if (speaker != null) speaker.release();
            if (surface != null) surface.release();
          });
      jobs.shutdown();
    }

    byte[] data(JSONObject p, String key) {
      return Base64.getDecoder().decode(p.optString(key));
    }

    ByteBuffer csd(byte[] b) {
      return ByteBuffer.wrap(ByteBuffer.allocate(b.length + 4).putInt(1).put(b).array());
    }

    void push(boolean picture, JSONObject p) {
      jobs.execute(
          () -> {
            if (player != this || surface == null) return;
            try {
              if (picture && video == null) {
                if (!p.has("sps") || !p.has("pps")) return;
                MediaFormat f =
                    MediaFormat.createVideoFormat(
                        "video/avc", p.optInt("width", 1280), p.optInt("height", 720));
                f.setByteBuffer("csd-0", csd(data(p, "sps")));
                f.setByteBuffer("csd-1", csd(data(p, "pps")));
                video = MediaCodec.createDecoderByType("video/avc");
                video.configure(f, surface, null, 0);
                video.start();
              }
              if (!picture && audio == null) {
                MediaFormat f = MediaFormat.createAudioFormat("audio/mp4a-latm", 48000, 2);
                f.setByteBuffer("csd-0", ByteBuffer.wrap(new byte[] {0x11, (byte) 0x90}));
                audio = MediaCodec.createDecoderByType("audio/mp4a-latm");
                audio.configure(f, null, null, 0);
                audio.start();
                speaker =
                    new AudioTrack(
                        AudioManager.STREAM_MUSIC,
                        48000,
                        AudioFormat.CHANNEL_OUT_STEREO,
                        AudioFormat.ENCODING_PCM_16BIT,
                        Math.max(32768, AudioTrack.getMinBufferSize(48000, 12, 2)),
                        AudioTrack.MODE_STREAM);
                speaker.play();
              }
              MediaCodec codec = picture ? video : audio;
              byte[] bytes = data(p, "data");
              if (picture) {
                ByteBuffer data = ByteBuffer.wrap(bytes);
                while (data.remaining() >= 4) {
                  int n = data.getInt();
                  if (n < 1 || n > data.remaining()) return;
                  data.putInt(data.position() - 4, 1);
                  data.position(data.position() + n);
                }
              }
              int i = codec.dequeueInputBuffer(3000);
              if (i >= 0) {
                ByteBuffer b = codec.getInputBuffer(i);
                b.clear();
                b.put(bytes);
                codec.queueInputBuffer(i, 0, bytes.length, p.optLong("ptsUs"), 0);
              }
              MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
              while ((i = codec.dequeueOutputBuffer(info, 0)) >= 0) {
                if (!picture)
                  speaker.write(codec.getOutputBuffer(i), info.size, AudioTrack.WRITE_NON_BLOCKING);
                codec.releaseOutputBuffer(i, picture);
              }
            } catch (Exception e) {
              a.ui.post(
                  () -> {
                    if (player == this) {
                      a.toast(tr("设备无法解码当前共享内容"));
                      stopScreen();
                    }
                  });
            }
          });
    }
  }
}
