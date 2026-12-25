package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.Dialog;
import android.content.*;
import android.graphics.Color;
import android.graphics.drawable.ColorDrawable;
import android.net.*;
import android.os.*;
import android.view.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicLong;
import org.json.*;

// The computer's screen on the phone: which connection carries it, starting it, and starting it
// again when the connection goes. RemoteDesktopStage is what is on screen. UI thread, except where
// a method says otherwise.
final class RemoteDesktop {
  // A relay that shows nothing for this long is given up, and so is a connection that says nothing.
  private static final long FIRST_PICTURE = 8000, QUIET = 6000, DEAD = 10_000;
  static final int CLIPBOARD_MOST = 256 << 10;

  private enum State {
    CLOSED,
    CONNECTING,
    PLAYING,
    WAITING, // for the next try
    FAILED,
    PAUSED // the app is not in front
  }

  final MainActivity a;
  final ScreenKeys keys = new ScreenKeys();
  private final ScreenRetry retry = new ScreenRetry();
  RemoteDesktopStage stage;
  ScreenPlayer player;
  ScreenOptions options;
  private Dialog window;
  private State state = State.CLOSED;
  // Goes up with every start, so late answers of an earlier one are told apart.
  private int turn;

  // The connection the picture comes over: the chat's, or one of its own.
  private volatile Remote link;
  private boolean own, skipRelay;
  private ExecutorService sending;
  private volatile boolean pictured;
  private long startedAt, pingedAt;
  private boolean nudged, hurried;
  private ScreenRetry.Cause failure;

  // Counted on the reader's thread.
  private final AtomicLong bytes = new AtomicLong();
  private volatile ScreenHealth health = new ScreenHealth();
  private volatile long dataAt;
  private long lastBytes, lastCount;
  private int kbps;

  JSONArray displays = new JSONArray();
  long display;
  int width, height;
  boolean clipboard, mayControl = true;
  // What the computer can do, the window shown alone (0: none), and what it says the picture is of.
  boolean canWindow, canFit;
  long only;
  private JSONObject source;
  private volatile ScreenFreeze freeze = new ScreenFreeze();
  private boolean askedToFit, asleep;
  // The room for the picture without the keyboard, in dp.
  private float roomW, roomH;
  private boolean soundSent;

  RemoteDesktop(MainActivity a) {
    this.a = a;
  }

  private final Runnable turned =
      () -> {
        if (state == State.PLAYING && options.fit()) again();
      };
  private final Runnable again = this::retryNow, clock = this::everySecond;

  // What MainActivity tells.

  void open() {
    if (window != null) return;
    if (a.demo()) {
      a.toast(tr("演示里没有远程桌面，连上自己的电脑后可用"));
      return;
    }
    if (a.remote == null && !a.offline) return;
    options =
        new ScreenOptions(a.getSharedPreferences("options", 0), a.desktop.optString("id"));
    display = options.display();
    displays = new JSONArray();
    width = height = 0;
    only = 0;
    source = null;
    roomW = roomH = 0;
    bytes.set(0);
    lastBytes = 0;
    skipRelay = false;
    keys.held = 0;
    retry.reset();
    sending = Executors.newSingleThreadExecutor();
    player = new ScreenPlayer(a, playing);
    stage = new RemoteDesktopStage(this);
    window =
        new Dialog(a, android.R.style.Theme_Material_NoActionBar) {
          @Override
          public void onBackPressed() {
            if (stage == null || !stage.back()) RemoteDesktop.this.close();
          }
        };
    Window w = window.getWindow();
    w.addFlags(
        WindowManager.LayoutParams.FLAG_SECURE
            | WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS);
    w.setBackgroundDrawable(new ColorDrawable(Color.BLACK));
    w.setStatusBarColor(Color.BLACK);
    w.setNavigationBarColor(Color.BLACK);
    w.setSoftInputMode(
        WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
            | WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN);
    if (Build.VERSION.SDK_INT >= 28)
      w.getAttributes().layoutInDisplayCutoutMode =
          Build.VERSION.SDK_INT >= 30
              ? WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS
              : WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES;
    window.setContentView(stage, new ViewGroup.LayoutParams(-1, -1));
    window.setOnDismissListener(d -> closed());
    window.show();
    immersive();
    state = State.CONNECTING;
    begin(false);
    network(true);
    a.ui.post(clock);
  }

  // The phone went from one network to another, or came back to one.
  private final ConnectivityManager.NetworkCallback networks =
      new ConnectivityManager.NetworkCallback() {
        private Network last;

        @Override
        public void onAvailable(Network now) {
          boolean other = last != null && !last.equals(now);
          last = now;
          if (state == State.WAITING || state == State.FAILED && ScreenRetry.passes(failure))
            restart();
          else if (other && state == State.PLAYING) {
            // What worked over the old one is most likely gone. Ask, and do not wait long.
            hurried = true;
            pingedAt = 0;
            dataAt = SystemClock.elapsedRealtime() - QUIET;
          }
        }
      };

  private void network(boolean watch) {
    ConnectivityManager c = a.getSystemService(ConnectivityManager.class);
    try {
      if (watch) c.registerDefaultNetworkCallback(networks, a.ui);
      else c.unregisterNetworkCallback(networks);
    } catch (RuntimeException e) {
      // The regular question to the computer finds out too, only later.
    }
  }

  void immersive() {
    if (window == null) return;
    Window w = window.getWindow();
    if (Build.VERSION.SDK_INT >= 30) {
      w.setDecorFitsSystemWindows(false);
      WindowInsetsController c = w.getInsetsController();
      if (c == null) return;
      c.setSystemBarsBehavior(WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
      c.hide(WindowInsets.Type.systemBars());
    } else
      w.getDecorView()
          .setSystemUiVisibility(
              View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                  | View.SYSTEM_UI_FLAG_FULLSCREEN
                  | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                  | View.SYSTEM_UI_FLAG_LAYOUT_STABLE
                  | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                  | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION);
  }

  // The dialog tells of its end only later, when the activity may be gone too.
  void close() {
    Dialog d = window;
    closed();
    if (d != null) d.dismiss();
  }

  private void closed() {
    if (window == null) return;
    stage.canvas.letGo();
    network(false);
    leave(true);
    state = State.CLOSED;
    a.ui.removeCallbacks(again);
    a.ui.removeCallbacks(clock);
    a.ui.removeCallbacks(turned);
    sending.shutdown();
    player.stop();
    stage.end();
    window = null;
    stage = null;
  }

  // The app leaves the front: nothing runs until it is back, and the last picture stays.
  void stop() {
    if (window == null) return;
    stage.canvas.letGo();
    stage.canvas.freeze();
    leave(true);
    a.ui.removeCallbacks(again);
    a.ui.removeCallbacks(clock);
    turn++;
    player.sound(false);
    player.idle();
    state = State.PAUSED;
  }

  void resume() {
    if (window == null || state != State.PAUSED) return;
    retry.reset();
    immersive();
    a.ui.post(clock);
    begin(false);
  }

  // The chat's connection is gone; MainActivity calls again, and back() follows.
  void lost() {
    if (window == null || state == State.PAUSED || state == State.FAILED) return;
    // A picture with a connection of its own goes on.
    if (own && link != null && link.alive()) return;
    fail(ScreenRetry.Cause.COMPUTER, "");
  }

  void back() {
    if (window == null || state == State.PAUSED || state == State.PLAYING) return;
    if (state == State.FAILED && !ScreenRetry.passes(failure)) return;
    retry.reset();
    begin(false);
  }

  // The chat found a direct way. It is shorter than a relay, so the picture follows once no finger
  // is down.
  void moved() {
    if (window == null || state == State.PAUSED || state == State.FAILED) return;
    if (state == State.PLAYING && !Remote.SCREEN_RELAY.equals(link.transport)) return;
    follow(a.remote, 50);
  }

  private void follow(Remote direct, int turns) {
    if (window == null || state == State.PAUSED || a.remote != direct) return;
    if (state == State.PLAYING && stage.canvas.touch.touching() && turns > 0) {
      a.ui.postDelayed(() -> follow(direct, turns - 1), 100);
      return;
    }
    skipRelay = false;
    begin(state == State.PLAYING);
  }

  void forget(String computer) {
    new ScreenOptions(a.getSharedPreferences("options", 0), computer).forget();
  }

  // The reader's thread.
  void frame(Remote from, String method, JSONObject p) {
    if (from != link) return;
    dataAt = SystemClock.elapsedRealtime();
    if (method.equals("remote.screen.pulse")) {
      freeze.pulse(p.optLong("seq"), dataAt);
      boolean sleeps = p.optBoolean("asleep");
      if (sleeps != asleep) a.ui.post(() -> dozed(from, sleeps));
      return;
    }
    if (method.equals("remote.screen.state")) {
      if (p.optBoolean("running")) {
        JSONObject now = p.optJSONObject("source");
        if (now != null)
          a.ui.post(
              () -> {
                if (from != link || state != State.PLAYING) return;
                stage.canvas.letGo();
                shows(now, p.optString("note"));
              });
        return;
      }
      JSONObject may = p.optJSONObject("permissions");
      String why = p.optString("error");
      a.ui.post(
          () -> {
            if (from != link || state == State.PAUSED) return;
            fail(ScreenRetry.from(0, why, may == null || may.optBoolean("screenRecording")), why);
          });
      return;
    }
    boolean video = method.endsWith("video");
    if (!video && !method.endsWith("audio")) return;
    // Told the moment it is here, so the computer can follow the connection.
    long probe = p.optLong("probeID");
    if (probe > 0) post(from, "screen.input", obj("kind", "frameAck", "probeID", probe));
    // Base64 is four letters for three bytes.
    bytes.addAndGet(p.optString("data").length() * 3L / 4);
    if (!video) {
      player.audio(p);
      return;
    }
    health.frame(p.optLong("seq"), p.optLong("ptsUs"), p.optLong("roundTripMs"), dataAt);
    int w = p.optInt("width"), h = p.optInt("height");
    if (w > 0 && h > 0 && (w != width || h != height))
      a.ui.post(
          () -> {
            if (from == link) size(w, h);
          });
    player.video(p);
  }

  private void size(int w, int h) {
    width = w;
    height = h;
    // The computer's points where they fit what arrives, so another quality does not rescale it.
    int sw = source == null ? 0 : source.optInt("width"),
        sh = source == null ? 0 : source.optInt("height");
    boolean fits = sw > 0 && sh > 0 && Math.abs((double) sw / sh * h / w - 1) < .02;
    stage.canvas.content(fits ? sw : w, fits ? sh : h);
  }

  // The computer has the last word on what is shown: a window may have closed, or macOS refused a
  // display.
  private void shows(JSONObject now, String note) {
    source = now;
    display = now.optLong("displayId", display);
    only = now.optLong("windowId");
    if (askedToFit && only == 0 && !now.optBoolean("phoneDisplay")) options.fit(false);
    if (width > 0) size(width, height);
    if (!note.isEmpty()) a.toast(ScreenOptions.note(note));
  }

  private void dozed(Remote from, boolean sleeps) {
    if (from != link || sleeps == asleep) return;
    asleep = sleeps;
    if (sleeps && state == State.PLAYING) a.toast(tr("电脑的屏幕休眠了，轻点画面唤醒它"));
  }

  // A phone turned the other way needs another shape; one that is still turning can wait.
  void room(float w, float h) {
    boolean turn = roomW > 0 && Math.abs(w - roomW) > 1;
    roomW = w;
    roomH = h;
    if (!turn || !options.fit()) return;
    a.ui.removeCallbacks(turned);
    a.ui.postDelayed(turned, 600);
  }

  // Starting.

  boolean playing() {
    return state == State.PLAYING;
  }

  private boolean online() {
    ConnectivityManager c = a.getSystemService(ConnectivityManager.class);
    return c.getActiveNetwork() != null;
  }

  void restart() {
    skipRelay = false;
    retry.reset();
    begin(false);
  }

  private void retryNow() {
    if (state == State.WAITING) begin(false);
  }

  // Quietly keeps the picture that is there until the next one starts.
  private void begin(boolean quietly) {
    int mine = ++turn;
    a.ui.removeCallbacks(again);
    if (!quietly) {
      stage.canvas.letGo();
      leave(false);
      state = State.CONNECTING;
      if (width > 0) stage.canvas.freeze();
      stage.connecting(width > 0);
    }
    Remote chat = a.remote;
    if (chat == null || !chat.alive()) {
      a.reconnect();
      fail(ScreenRetry.Cause.COMPUTER, "");
      return;
    }
    boolean skip = skipRelay;
    JSONObject computer = a.desktop, phone = a.phone;
    String name = a.phoneName();
    a.io.execute(
        () -> {
          Remote use = null;
          boolean may = true;
          try {
            JSONObject list =
                chat.call(
                    "screen.list",
                    chat.relayed() && !skip ? obj("wantScreenRelay", true) : obj());
            JSONObject permissions = list.optJSONObject("permissions");
            may = permissions == null || permissions.optBoolean("screenRecording", true);
            String reason = list.optString("reason");
            if (!list.optBoolean("supported")) {
              ScreenRetry.Cause cause = ScreenRetry.from(0, reason, may);
              ended(
                  mine, cause == ScreenRetry.Cause.ENDED ? ScreenRetry.Cause.UNSUPPORTED : cause,
                  reason);
              return;
            }
            use = chat.relayed() ? another(skip ? null : list, computer, phone, name) : chat;
            Remote found = use;
            a.ui.post(() -> ready(mine, found, found != chat, list));
          } catch (Remote.RpcException e) {
            ended(mine, ScreenRetry.from(e.code, e.getMessage(), may), e.getMessage());
          } catch (NoPath e) {
            ended(mine, ScreenRetry.Cause.NO_PATH, "");
          } catch (Exception e) {
            ended(mine, ScreenRetry.Cause.COMPUTER, "");
          }
        });
  }

  private static final class NoPath extends Exception {}

  // The chat runs over a relay, which carries no picture: the relay made for it if the computer
  // offers one, else one more try for a direct way.
  private Remote another(JSONObject list, JSONObject computer, JSONObject phone, String name)
      throws NoPath {
    JSONObject offer = list == null ? null : list.optJSONObject("screenRelay");
    if (ScreenRelay.valid(offer))
      try {
        return Remote.connectScreen(offer, computer, phone, name);
      } catch (Exception e) {
        // Then without it.
      }
    try {
      return Remote.connectDirect(computer, phone, name);
    } catch (Exception e) {
      throw new NoPath();
    }
  }

  private void ended(int mine, ScreenRetry.Cause cause, String detail) {
    a.ui.post(
        () -> {
          if (mine == turn) fail(cause, detail);
        });
  }

  private void ready(int mine, Remote found, boolean separate, JSONObject list) {
    Remote chat = a.remote;
    // The chat may have found a direct way while this one was on its way.
    boolean better = separate && chat != null && chat.alive() && !chat.relayed();
    if (mine != turn || better) {
      if (separate) found.close();
      if (mine != turn) return;
      found = chat;
      separate = false;
    }
    leave(false);
    Remote use = found;
    link = use;
    own = separate;
    dataAt = SystemClock.elapsedRealtime();
    if (own) {
      use.receive =
          (method, p) -> {
            if (method.startsWith("remote.screen.")) frame(use, method, p);
          };
      use.start(() -> {}, () -> a.ui.post(() -> dropped(use)));
    }
    displays = list.optJSONArray("displays");
    if (displays == null) displays = new JSONArray();
    clipboard = list.optBoolean("clipboard");
    canWindow = list.optBoolean("windows");
    canFit = list.optBoolean("phoneDisplay");
    start(mine);
  }

  private void start(int mine) {
    Remote use = link;
    JSONObject pick = ScreenOptions.pick(displays, display);
    if (pick == null) {
      fail(ScreenRetry.Cause.ENDED, tr("电脑没有可以显示的屏幕"));
      return;
    }
    display = pick.optLong("id");
    pictured = false;
    startedAt = SystemClock.elapsedRealtime();
    pingedAt = 0;
    health = new ScreenHealth();
    freeze = new ScreenFreeze();
    asleep = false;
    nudged = hurried = false;
    player.restart();
    soundSent = options.sound();
    if (soundSent) player.sound(true);
    JSONObject ask =
        ScreenOptions.start(
            options.quality(), display, soundSent, ScreenPlayer.widest());
    askedToFit = options.fit() && (only != 0 ? canWindow : canFit) && roomW > 0 && roomH > 0;
    try {
      if (only != 0 && canWindow) ask.put("windowId", only);
      if (askedToFit)
        ask.put("fitWidth", Math.round(roomW * ScreenOptions.FIT))
            .put("fitHeight", Math.round(roomH * ScreenOptions.FIT));
    } catch (JSONException e) {
      throw new IllegalStateException(e);
    }
    a.io.execute(
        () -> {
          try {
            JSONObject r = use.call("screen.start", ask);
            a.ui.post(
                () -> {
                  if (mine == turn && use == link) started(r);
                });
          } catch (Remote.RpcException e) {
            ended(mine, ScreenRetry.from(e.code, e.getMessage(), true), e.getMessage());
          } catch (Exception e) {
            ended(mine, ScreenRetry.Cause.COMPUTER, "");
          }
        });
  }

  private void started(JSONObject r) {
    display = r.optLong("displayId", display);
    JSONObject now = r.optJSONObject("source");
    source = null;
    if (now != null) shows(now, r.optString("note"));
    size(Math.max(1, r.optInt("width")), Math.max(1, r.optInt("height")));
    clipboard |= r.optBoolean("clipboard");
    JSONObject may = r.optJSONObject("permissions");
    mayControl = may == null || may.optBoolean("accessibility");
    state = State.PLAYING;
    stage.playing();
    if (pictured) stage.pictured();
  }

  private final ScreenPlayer.Events playing =
      new ScreenPlayer.Events() {
        @Override
        public void keyframe() {
          Remote to = link;
          if (to != null) post(to, "screen.keyframe", obj());
        }

        @Override
        public void picture(long seq) {
          freeze.shown(seq, SystemClock.elapsedRealtime());
          if (pictured) return;
          pictured = true;
          a.ui.post(
              () -> {
                if (state == State.PLAYING) stage.pictured();
              });
        }

        @Override
        public void failed() {
          a.ui.post(
              () -> {
                if (state == State.PLAYING || state == State.CONNECTING)
                  fail(ScreenRetry.Cause.DECODER, "");
              });
        }
      };

  // The connection of our own closed by itself.
  private void dropped(Remote gone) {
    if (window == null || gone != link) return;
    // Next time without the relay if it never showed anything.
    if (!pictured) skipRelay = true;
    fail(ScreenRetry.Cause.COMPUTER, "");
  }

  private void fail(ScreenRetry.Cause cause, String detail) {
    if (window == null) return;
    turn++;
    if (cause == ScreenRetry.Cause.COMPUTER && !online()) cause = ScreenRetry.Cause.OFFLINE;
    stage.canvas.letGo();
    if (width > 0) stage.canvas.freeze();
    leave(true);
    player.restart();
    // Without a direct way from the start, waiting for one only hides the advice.
    boolean hopeless = cause == ScreenRetry.Cause.NO_PATH && width == 0;
    long wait = hopeless ? -1 : retry.next(cause, SystemClock.elapsedRealtime());
    if (wait >= 0) {
      state = State.WAITING;
      stage.connecting(width > 0);
      a.ui.removeCallbacks(again);
      a.ui.postDelayed(again, wait);
      return;
    }
    state = State.FAILED;
    failure = cause;
    player.sound(false);
    player.idle();
    stage.failed(cause, detail);
  }

  // Lets the connection go. A shared one stays open for the chat.
  private void leave(boolean stop) {
    Remote old = link;
    link = null;
    if (old == null) return;
    if (own) a.io.execute(old::close);
    else if (stop) post(old, "screen.stop", obj());
    own = false;
  }

  // Any thread. In the order called, without waiting for answers.
  private void post(Remote to, String method, JSONObject p) {
    try {
      sending.execute(
          () -> {
            try {
              to.post(method, p);
            } catch (Exception e) {
              // The connection reports its own end.
            }
          });
    } catch (RejectedExecutionException e) {
      // The screen was closed.
    }
  }

  private void everySecond() {
    a.ui.postDelayed(clock, 1000);
    long now = SystemClock.elapsedRealtime();
    long nowBytes = bytes.get();
    float seconds = Math.max(.5f, (now - lastCount) / 1000f);
    kbps = Math.round((nowBytes - lastBytes) * 8 / 1000f / seconds);
    lastCount = now;
    lastBytes = nowBytes;
    health.judge(now);
    if (state != State.PLAYING) return;
    if (pictured) {
      retry.playing(now);
      switch (freeze.judge(now)) {
        case NUDGE:
          player.restart();
          break;
        case REBUILD:
          fail(ScreenRetry.Cause.COMPUTER, "");
          return;
        default:
      }
      // Nothing comes from a still screen, not even the frame that would ask.
      if (player.frames.waiting() && player.frames.ask(now)) playing.keyframe();
    } else if (now - startedAt > FIRST_PICTURE && Remote.SCREEN_RELAY.equals(transportKind())) {
      skipRelay = true;
      fail(ScreenRetry.Cause.NO_PICTURE, "");
      return;
    } else {
      // The first keyframe was lost, or went into the decoder and never came out.
      if (now - startedAt > FIRST_PICTURE / 2 && !nudged) {
        nudged = true;
        player.restart();
      }
      if (now - startedAt > 3000) stage.asleep();
      if (now - startedAt > 1500 && player.frames.ask(now)) playing.keyframe();
    }
    ping(now);
    stage.refresh();
  }

  // A phone that changed networks may never hear that its connection is gone.
  private void ping(long now) {
    Remote to = link;
    if (to == null) return;
    if (now - dataAt < QUIET) {
      pingedAt = 0;
      hurried = false;
      return;
    }
    if (pingedAt != 0) {
      if (now - pingedAt > (hurried ? DEAD / 4 : DEAD)) a.io.execute(to::close);
      return;
    }
    pingedAt = now;
    a.io.execute(
        () -> {
          try {
            to.call("ping", obj());
          } catch (Remote.RpcException e) {
            // An older computer does not know the question. It answered.
          } catch (Exception e) {
            return;
          }
          dataAt = SystemClock.elapsedRealtime();
        });
  }

  void surfaceGone(Runnable then) {
    try {
      player.surface(null, then);
    } catch (RejectedExecutionException e) {
      then.run();
    }
  }

  // Keys and fingers.

  void pointer(JSONObject e) {
    boolean held = keys.held != 0;
    input(keys.click(e));
    if (held && keys.held == 0 && stage != null) stage.modifiersChanged();
  }

  void type(List<JSONObject> events) {
    for (JSONObject e : events) input(e);
    if (stage != null) stage.modifiersChanged();
  }

  private void input(JSONObject e) {
    Remote to = link;
    if (state == State.PLAYING && to != null && a.full()) post(to, "screen.input", e);
  }

  // Choices.

  void quality(String q) {
    if (q.equals(options.quality())) return;
    options.quality(q);
    again();
  }

  void display(long id) {
    if (id == display && only == 0) return;
    only = 0;
    display = id;
    options.display(id);
    again();
  }

  // One window alone, or with 0 the whole screen again.
  void watch(long id) {
    if (id == only) return;
    only = id;
    again();
  }

  void fit(boolean on) {
    if (on == options.fit()) return;
    options.fit(on);
    again();
  }

  interface Windows {
    void are(JSONArray list);
  }

  // Asked for when the list opens, so it is never an old one. Null: the reason was said.
  void windows(Windows then) {
    Remote from = link;
    if (from == null) return;
    a.io.execute(
        () -> {
          JSONArray list = null;
          String why = "";
          try {
            list = from.call("screen.windows", obj()).optJSONArray("windows");
            if (list == null) list = new JSONArray();
          } catch (Exception e) {
            why = a.error(e);
          }
          JSONArray got = list;
          String wrong = why;
          a.ui.post(
              () -> {
                if (from != link || stage == null) return;
                if (got == null) a.toast(tr("没有拿到电脑上的窗口：%s", wrong));
                then.are(got);
              });
        });
  }

  // Asks again on the same connection.
  private void again() {
    if (state == State.PLAYING) {
      stage.canvas.letGo();
      stage.canvas.freeze();
      stage.connecting(true);
      state = State.CONNECTING;
      start(++turn);
    } else restart();
  }

  void sound(boolean on) {
    options.sound(on);
    if (!on) player.sound(false);
    else if (!player.sound(true)) a.toast(tr("声音正被通话或其他应用占用"));
    // It was left out to save data.
    if (on && !soundSent) again();
  }

  void trackpad(boolean on) {
    options.trackpad(on);
    stage.canvas.trackpad(on);
  }

  // The clipboards, only ever on a tap.

  void copyFromComputer() {
    Remote from = link;
    if (from == null) return;
    long asked = SystemClock.elapsedRealtime();
    a.io.execute(
        () -> {
          try {
            JSONObject r = from.call("screen.clipboard.get", obj());
            a.ui.post(() -> copied(r));
          } catch (Exception e) {
            // Newer versions of macOS ask on the computer first; it waits 5 seconds for that.
            boolean asking =
                e instanceof Remote.RpcException
                    && SystemClock.elapsedRealtime() - asked > 4500;
            a.ui.post(
                () ->
                    a.toast(
                        asking
                            ? tr("电脑没有回应。macOS 可能在问是否允许读取剪贴板，请在电脑上点允许后再试")
                            : clipboardError(e)));
          }
        });
  }

  private void copied(JSONObject r) {
    String text = r.optString("text");
    if (r.optBoolean("concealed")) a.toast(tr("电脑剪贴板里是密码管理器标记的内容，没有复制"));
    else if (text.isEmpty()) a.toast(tr("电脑剪贴板里没有文字"));
    else {
      ClipData clip = ClipData.newPlainText("AlcoveGO", text);
      if (Build.VERSION.SDK_INT >= 33) {
        // Keeps the system from showing the text as it lands.
        PersistableBundle hide = new PersistableBundle();
        hide.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true);
        clip.getDescription().setExtras(hide);
      }
      try {
        a.getSystemService(ClipboardManager.class).setPrimaryClip(clip);
      } catch (RuntimeException e) {
        a.toast(tr("手机没有接受这段文字"));
        return;
      }
      a.toast(r.optBoolean("truncated") ? tr("内容太长，只复制了前 256 KB") : tr("已复制到手机"));
    }
  }

  void pasteToComputer() {
    Remote to = link;
    ClipData clip = a.getSystemService(ClipboardManager.class).getPrimaryClip();
    CharSequence text =
        clip == null || clip.getItemCount() == 0 ? null : clip.getItemAt(0).coerceToText(a);
    if (to == null) return;
    if (text == null || text.length() == 0) {
      a.toast(tr("手机剪贴板里没有文字"));
      return;
    }
    String s = text.toString();
    if (s.getBytes(StandardCharsets.UTF_8).length > CLIPBOARD_MOST) {
      a.toast(tr("内容太长，一次最多 256 KB"));
      return;
    }
    a.io.execute(
        () -> {
          try {
            to.call("screen.clipboard.set", obj("text", s));
            a.ui.post(() -> a.toast(tr("已放进电脑剪贴板，按 ⌘V 粘贴")));
          } catch (Exception e) {
            a.ui.post(() -> a.toast(clipboardError(e)));
          }
        });
  }

  private String clipboardError(Exception e) {
    if (e instanceof Remote.RpcException && ((Remote.RpcException) e).methodNotFound())
      return tr("这台电脑的 Alcove 版本较旧，还不支持这项操作");
    return a.error(e);
  }

  // Connection details, as name then value.
  // The first few are for anyone, the others for finding a fault.
  static final int PLAIN_DETAILS = 5;

  String[][] details() {
    int fps = health.fps;
    long trip = health.roundTrip;
    return new String[][] {
      {tr("连接方式"), transport()},
      {tr("往返延迟"), trip == 0 ? "—" : tr("%d 毫秒", trip)},
      {tr("流畅度"), fps == 0 ? tr("画面静止") : tr("每秒 %d 帧", fps)},
      {tr("画质"), ScreenOptions.label(options.quality()) + " · " + width + "×" + height},
      {tr("已用流量"), String.format(Locale.ROOT, "%.1f MB", bytes.get() / 1e6)},
      {
        tr("实时码率"),
        kbps >= 1000
            ? String.format(Locale.ROOT, "%.1f Mbps", kbps / 1000f)
            : kbps + " kbps"
      },
      {tr("丢弃的帧"), String.valueOf(player.frames.dropped)},
      {tr("辅助功能"), mayControl ? tr("已授权") : tr("未授权")}
    };
  }

  private String transportKind() {
    Remote on = link;
    return on == null ? "" : on.transport;
  }

  private String transport() {
    String t = transportKind();
    return t.isEmpty()
        ? "—"
        : t.equals(Remote.SCREEN_RELAY) ? tr("高速中继") : Controls.transport(t);
  }

  boolean stuck() {
    return freeze.frozen();
  }

  boolean slow() {
    return health.slow();
  }
}
