package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.app.*;
import android.graphics.*;
import android.media.*;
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
                a.toast(p.optString("error", "共享已结束"));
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
    return window(root, title, null);
  }

  Dialog window(LinearLayout root, String title, java.util.function.Consumer<LinearLayout> extraTop) {
    Dialog d =
        new Dialog(
            a,
            a.dark
                ? android.R.style.Theme_Material_NoActionBar
                : android.R.style.Theme_Material_Light_NoActionBar);
    LinearLayout top = a.row();
    a.pad(top, 8, 4);
    a.grow(top, a.text(title, 17, a.INK, true));
    if (extraTop != null) extraTop.accept(top);
    top.addView(a.button(a.tr("返回"), a.BG, a.BLUE, d::dismiss));
    a.fill(root, top);
    a.fitInsets(root);
    d.setContentView(root);
    window = d;
    d.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    return d;
  }

  void openNewTerminal(String wid) {
    if (!a.full() || !a.capabilities.supports(Capabilities.TERMINAL_OPEN)) return;
    String targetWid = (wid == null || wid.isEmpty()) ? a.workspace.defaultWorkspace() : wid;
    if (targetWid.isEmpty()) {
      a.toast(a.tr("请先创建项目", "Create a project first"));
      return;
    }
    List<String> labels = Arrays.asList("Shell", "Claude Code", "Codex");
    List<String> programs = Arrays.asList("shell", "claude", "codex");
    a.controls.select(
        a.tr("新开终端", "New Terminal"),
        labels,
        i -> {
          String prog = programs.get(i);
          a.writeOptional(
              Capabilities.TERMINAL_OPEN,
              obj("workspaceId", targetWid, "program", prog, "cols", 80, "rows", 24),
              res -> {
                String newSid = res.optString("sessionId", res.optString("id"));
                String newWid = res.optString("workspaceId", targetWid);
                if (newSid.isEmpty()) {
                  a.toast(a.tr("电脑未返回终端会话", "Host did not return a terminal session"));
                  return;
                }
                a.controls.close();
                a.project = newWid;
                a.session = newSid;
                a.chatTitle = a.tr("终端", "Terminal") + " (" + labels.get(i) + ")";
                terminal();
              });
        });
  }

  void applyTerminalFont() {
    if (term != null) {
      term.evaluateJavascript("setFontSize(" + a.diagnostics.terminalFontPx() + ")", null);
    }
  }

  void terminal() {
    if (window != null) return;
    sid = a.session;
    wid = a.project;
    answered = false;
    early.clear();
    LinearLayout root = a.column();
    LinearLayout keys = a.row();
    Runnable[] rebuildKeys = new Runnable[1];
    Dialog d =
        window(
            root,
            a.tr("终端画面"),
            top -> {
              top.addView(
                  a.button(
                      "A−",
                      a.BG,
                      a.INK,
                      () -> {
                        a.diagnostics.setTerminalFontPx(a.diagnostics.terminalFontPx() - 1);
                        applyTerminalFont();
                      }));
              top.addView(
                  a.button(
                      "A+",
                      a.BG,
                      a.INK,
                      () -> {
                        a.diagnostics.setTerminalFontPx(a.diagnostics.terminalFontPx() + 1);
                        applyTerminalFont();
                      }));
              top.addView(
                  a.button(
                      a.tr("按键", "Keys"),
                      a.BG,
                      a.BLUE,
                      () ->
                          a.diagnostics.openTerminalPrefs(
                              () -> {
                                applyTerminalFont();
                                if (rebuildKeys[0] != null) rebuildKeys[0].run();
                              })));
            });
    JSONObject start = obj("workspaceId", wid, "sessionId", sid, "watch", true),
        stop = obj("workspaceId", wid, "sessionId", sid, "watch", false);
    term =
        a.reader.web(
            new HashSet<>(Arrays.asList("xterm.js", "xterm.css")),
            () -> {
              if (window != d) return;
              applyTerminalFont();
              a.query(
                  "terminal.watch",
                  start,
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
            });
    term.getSettings().setSupportZoom(true);
    term.getSettings().setBuiltInZoomControls(true);
    term.getSettings().setDisplayZoomControls(false);
    a.grow(root, term);
    if (a.full()) {
      HorizontalScrollView sc = new HorizontalScrollView(a);
      rebuildKeys[0] =
          () -> {
            keys.removeAllViews();
            String[] labels = {
              a.tr("回车"), "Esc", "Tab", "↑", "↓", "←", "→", a.tr("退格"), "Ctrl+C", a.tr("继续运行")
            };
            String[] data = {
              "\r", "\033", "\t", "\033[A", "\033[B", "\033[D", "\033[C", "\177", "\003"
            };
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
                              r -> a.toast(a.tr("已请求继续")));
                      }));
            }
            for (TerminalPrefs.CustomKey ck : a.diagnostics.customKeys()) {
              if (!ck.visible) continue;
              keys.addView(a.button(ck.label, a.well, a.INK, () -> input(ck.payload())));
            }
          };
      rebuildKeys[0].run();
      sc.addView(keys);
      a.fill(root, sc);
      LinearLayout row = a.row();
      EditText value = a.editor(a.tr("输入内容，回车单独发送"));
      a.grow(row, value);
      row.addView(
          a.button(
              a.tr("发送"),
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
            early.clear();
            a.query("terminal.watch", stop, r -> {});
          }
        });
    d.show();
    try {
      a.reader.terminalPage(term, a.diagnostics.terminalFontPx());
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
      a.toast("远程桌面需局域网或跨网直连");
      return;
    }
    a.query(
        "screen.list",
        obj(),
        r -> {
          if (!r.optBoolean("supported")) {
            a.toast(r.optString("reason", "此电脑不支持远程桌面"));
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
              "选择屏幕",
              labels,
              i ->
                  a.controls.select(
                      "播放方式",
                      Arrays.asList("屏幕和声音", "仅屏幕"),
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
      bar.addView(
          a.button(
              "键盘",
              a.TINT,
              a.BLUE,
              () ->
                  a.controls.ask(
                      "向电脑输入文字", "文字", "", s -> p.input(obj("kind", "text", "text", s)))));
      bar.addView(a.button("右键", a.WHITE, a.BLUE, () -> p.click("right")));
      bar.addView(
          a.button(
              "触控板切换",
              a.WHITE,
              a.BLUE,
              () -> {
                p.trackpad = !p.trackpad;
                a.toast(p.trackpad ? "触控板模式" : "直触模式");
              }));
      for (int direction : new int[] {1, -1})
        bar.addView(
            a.button(
                direction == 1 ? "上滚" : "下滚",
                a.WHITE,
                a.BLUE,
                () -> p.input(obj("kind", "scroll", "deltaY", direction * 120))));
      int[] keys = {36, 53, 51, 123, 124, 125, 126};
      String[] names = {"回车", "Esc", "退格", "←", "→", "↓", "↑"};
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
                    30,
                    "audio",
                    sound),
                r -> {
                  if (player != p) return;
                  p.resize(view, r.optInt("width"), r.optInt("height"));
                  JSONObject perm = r.optJSONObject("permissions");
                  if (perm != null && !perm.optBoolean("accessibility")) a.toast("电脑未开启辅助功能，仅可查看");
                  a.query("screen.keyframe", obj(), res -> {});
                });
          }

          public boolean onSurfaceTextureDestroyed(SurfaceTexture texture) {
            if (player == p) stopScreen();
            return true;
          }

          public void onSurfaceTextureUpdated(SurfaceTexture texture) {}

          public void onSurfaceTextureSizeChanged(SurfaceTexture t, int w, int h) {
            p.resize(view, display.optInt("width"), display.optInt("height"));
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
    double x = .5, y = .5;
    float lastX, lastY;
    long last;
    boolean trackpad;
    float scaleX = 1, scaleY = 1;

    Player(Remote owner) {
      this.owner = owner;
    }

    void resize(TextureView v, int w, int h) {
      if (w <= 0 || h <= 0 || v.getWidth() == 0 || v.getHeight() == 0) return;
      float ratio = (float) w * v.getHeight() / h / v.getWidth();
      scaleX = Math.min(1, ratio);
      scaleY = Math.min(1, 1 / ratio);
      Matrix m = new Matrix();
      m.setScale(scaleX, scaleY, v.getWidth() / 2f, v.getHeight() / 2f);
      v.setTransform(m);
    }

    boolean touch(TextureView v, MotionEvent e) {
      if (e.getAction() == MotionEvent.ACTION_DOWN) {
        lastX = e.getX();
        lastY = e.getY();
      }
      if (e.getAction() == MotionEvent.ACTION_MOVE && e.getEventTime() - last < 45) return true;
      last = e.getEventTime();
      double nx =
          trackpad
              ? x + (e.getX() - lastX) / v.getWidth()
              : .5 + (e.getX() / v.getWidth() - .5) / scaleX;
      double ny =
          trackpad
              ? y + (e.getY() - lastY) / v.getHeight()
              : .5 + (e.getY() / v.getHeight() - .5) / scaleY;
      if (!trackpad
          && e.getAction() == MotionEvent.ACTION_DOWN
          && (nx < 0 || nx > 1 || ny < 0 || ny > 1)) return false;
      x = Math.max(0, Math.min(1, nx));
      y = Math.max(0, Math.min(1, ny));
      lastX = e.getX();
      lastY = e.getY();
      if (trackpad) {
        if (e.getAction() == MotionEvent.ACTION_UP && last - e.getDownTime() < 220) click("left");
        else pointer("move");
      } else
        pointer(
            e.getAction() == MotionEvent.ACTION_DOWN
                ? "leftDown"
                : e.getAction() == MotionEvent.ACTION_MOVE ? "leftDrag" : "leftUp");
      return true;
    }

    void pointer(String kind) {
      input(obj("kind", kind, "x", x, "y", y));
    }

    void click(String button) {
      pointer(button + "Down");
      pointer(button + "Up");
    }

    void input(JSONObject data) {
      if (player == this && owner == a.remote && a.full()) a.query("screen.input", data, r -> {});
    }

    void stop() {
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
                      a.toast("设备无法解码当前共享内容");
                      stopScreen();
                    }
                  });
            }
          });
    }
  }
}
