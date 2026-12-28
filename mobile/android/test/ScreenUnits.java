package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import android.content.SharedPreferences;
import android.view.KeyEvent;
import java.io.*;
import java.lang.reflect.Proxy;
import java.net.*;
import java.util.*;
import org.json.*;

// The remote desktop's rules, without Android. Run by Units.
public final class ScreenUnits {
  private static void same(Object want, Object got) {
    if (!Objects.equals(want, got))
      throw new AssertionError("want <" + want + "> got <" + got + ">");
  }

  public static void main(String[] args) throws Exception {
    frames();
    health();
    automatic();
    freeze();
    retry();
    keys();
    typing();
    options();
    area();
    relay();
  }

  private static void frames() {
    ScreenFrames f = new ScreenFrames();
    // Nothing before the first keyframe, and one request a second for it.
    same(false, f.admit(1, false));
    same(true, f.ask(5000));
    same(false, f.ask(5999));
    same(true, f.ask(6000));
    same(true, f.admit(2, true));
    same(false, f.ask(9000));
    same(true, f.admit(3, false));
    // The computer skipped 4: what builds on it is no use, whatever follows.
    same(false, f.admit(5, false));
    same(false, f.admit(6, false));
    same(true, f.admit(7, true));
    same(true, f.admit(8, false));
    // The phone lost one.
    f.lost();
    same(false, f.admit(9, false));
    same(true, f.ask(9000));
    same(true, f.admit(10, true));
    // A new start counts from the beginning.
    same(false, f.admit(1, false));
    same(true, f.admit(2, true));
    same(6, f.dropped);
    // The decoder: a few failures in a row end it, a picture in between forgives them.
    for (int i = 1; i < ScreenFrames.FAILURES; i++) same(true, f.retry(10_000 + i));
    same(true, f.waiting());
    f.shown();
    for (int i = 1; i < ScreenFrames.FAILURES; i++) same(true, f.retry(11_000 + i));
    same(false, f.retry(12_000));
    same(true, f.retry(12_000 + ScreenFrames.FAILURES_WITHIN + 1));

    byte[] frame = {0, 0, 0, 2, 9, 9, 0, 0, 0, 1, 7};
    same(true, ScreenFrames.startCodes(frame));
    same("[0, 0, 0, 1, 9, 9, 0, 0, 0, 1, 7]", Arrays.toString(frame));
    same(false, ScreenFrames.startCodes(new byte[] {0, 0, 0, 9, 1}));
    same(false, ScreenFrames.startCodes(new byte[] {0, 0, 0, 1, 1, 0, 0}));
    same("[17, -112]", Arrays.toString(ScreenFrames.aac(48000, 2)));
    same("[18, 8]", Arrays.toString(ScreenFrames.aac(44100, 1)));
    same(null, ScreenFrames.aac(12345, 2));
  }

  private static void automatic() {
    ScreenHealth.Automatic q = new ScreenHealth.Automatic();
    for (int i = 0; i < 4; i++) same(false, q.update(true, 5, 340, true));
    same(false, q.update(true, 0, 340, true));
    for (int i = 0; i < 4; i++) same(false, q.update(true, 5, 340, true));
    same(false, q.update(true, 5, 340, false));
    same(true, q.update(true, 5, 340, true));
    same(true, q.reduced);
    for (int i = 0; i < 30; i++) same(false, q.update(false, 0, 20, true));
    for (int i = 0; i < 19; i++) same(false, q.update(false, 5, 25, true));
    same(true, q.update(false, 5, 25, true));
    same(false, q.reduced);
  }

  private static void health() {
    ScreenHealth h = new ScreenHealth();
    long now = 0, seq = 0;
    // Twenty frames a second, on time.
    for (int s = 0; s < 3; s++) {
      for (int i = 0; i < 20; i++) h.frame(++seq, (now + i * 50) * 1000, 40, now + i * 50 + 30);
      h.judge(now += 1000);
      same(false, h.slow());
    }
    same(20, h.fps);
    // A still screen is not a slow one.
    for (int s = 0; s < 5; s++) h.judge(now += 1000);
    same(false, h.slow());
    same(0, h.fps);
    // Skipped frames: slow after two seconds, fine again after three.
    for (int s = 0; s < 2; s++) {
      for (int i = 0; i < 10; i++) h.frame(seq += 2, (now + i * 50) * 1000, 40, now + i * 50 + 30);
      same(false, h.slow());
      h.judge(now += 1000);
    }
    same(true, h.slow());
    for (int s = 0; s < 3; s++) {
      same(true, h.slow());
      h.judge(now += 1000);
    }
    same(false, h.slow());
    // Frames that pile up on the way.
    for (int s = 1; s < 3; s++) {
      for (int i = 0; i < 5; i++)
        h.frame(++seq, (now + i * 50) * 1000, 0, now + i * 50 + 30 + s * 500);
      h.judge(now += 1000);
    }
    same(true, h.slow());
  }

  private static void freeze() {
    ScreenFreeze.Step fine = ScreenFreeze.Step.FINE;
    // An older computer never pulses, and a still screen owes nothing.
    ScreenFreeze f = new ScreenFreeze();
    for (int s = 0; s < 60; s++) same(fine, f.judge(s * 1000));
    f.shown(8, 60_000);
    for (int s = 60; s < 400; s++) {
      f.pulse(8, s * 1000);
      same(fine, f.judge(s * 1000 + 500));
      same(false, f.frozen());
    }
    // Sent and not shown: once a nudge, then a new connection.
    f = new ScreenFreeze();
    f.shown(8, 0);
    f.pulse(12, 1000);
    same(fine, f.judge(2000));
    same(ScreenFreeze.Step.NUDGE, f.judge(3000));
    same(true, f.frozen());
    for (int s = 4; s < 8; s++) {
      f.pulse(12, s * 1000);
      same(fine, f.judge(s * 1000));
    }
    same(ScreenFreeze.Step.REBUILD, f.judge(8000));
    f.shown(13, 8000);
    f.pulse(13, 8100);
    same(fine, f.judge(9000));
    same(false, f.frozen());
    // Behind but moving, and a computer that counts from one again.
    for (int s = 10; s < 40; s++) {
      f.shown(s * 10, s * 1000);
      f.pulse(s * 10 + 40, s * 1000);
      same(fine, f.judge(s * 1000 + 900));
    }
    f.shown(1, 41_000);
    f.pulse(1, 41_200);
    same(fine, f.judge(44_000));
    // Nothing at all any more.
    same(fine, f.judge(46_000));
    same(true, f.frozen());
    same(ScreenFreeze.Step.REBUILD, f.judge(48_200));
  }

  private static void retry() {
    ScreenRetry r = new ScreenRetry();
    ScreenRetry.Cause gone = ScreenRetry.Cause.COMPUTER;
    long before = 0, total = 0;
    int tries = 0;
    for (long wait; (wait = r.next(gone, 0)) >= 0; tries++) {
      same(true, wait >= before);
      before = wait;
      total += wait;
    }
    same(6, tries);
    same(true, total > 30_000 && total < 60_000);
    same(-1L, r.next(gone, 0));
    // A picture that lasted a moment is no recovery; one that lasted is.
    r.playing(1000);
    r.playing(2000);
    same(-1L, r.next(gone, 5000));
    r.playing(10_000);
    same(300L, r.next(gone, 10_000 + ScreenRetry.STEADY));
    r.reset();
    same(300L, r.next(ScreenRetry.Cause.NO_PICTURE, 0));
    // Each try may take long to fail; a minute is enough.
    same(1000L, r.next(gone, ScreenRetry.PATIENCE - 1));
    same(-1L, r.next(gone, ScreenRetry.PATIENCE));
    for (ScreenRetry.Cause c : ScreenRetry.Cause.values()) {
      same(true, ScreenRetry.words(c).length >= 2);
      r.reset();
      if (!ScreenRetry.passes(c)) same(-1L, r.next(c, 0));
    }
    same("PERMISSION", "" + ScreenRetry.from(0, "x", false));
    same("OUTDATED", "" + ScreenRetry.from(-32601, "x", true));
    same("REFUSED", "" + ScreenRetry.from(-32041, "x", false));
    same("UNSUPPORTED", "" + ScreenRetry.from(0, "当前系统暂不支持屏幕共享（仅支持 macOS 13+）", true));
    same("ENDED", "" + ScreenRetry.from(0, "显示器已断开", true));
    // Never take the picture back from another phone by itself.
    same(false, ScreenRetry.passes(ScreenRetry.Cause.ENDED));
  }

  private static String keys(List<JSONObject> events) {
    StringBuilder b = new StringBuilder();
    for (JSONObject e : events) {
      if (b.length() > 0) b.append(' ');
      if (e.optString("kind").equals("text")) b.append('"').append(e.optString("text")).append('"');
      else
        b.append(e.optString("kind").equals("keyDown") ? '+' : '-')
            .append(e.optInt("keyCode"))
            .append('/')
            .append(e.optInt("modifiers"));
    }
    return b.toString();
  }

  private static void keys() {
    same(0, ScreenKeys.code('a'));
    same(8 | ScreenKeys.SHIFT << 16, ScreenKeys.code('C'));
    same(50, ScreenKeys.code('`'));
    same(50 | ScreenKeys.SHIFT << 16, ScreenKeys.code('~'));
    same(44 | ScreenKeys.SHIFT << 16, ScreenKeys.code('?'));
    same(21 | ScreenKeys.SHIFT << 16, ScreenKeys.code('$'));
    same(47 | ScreenKeys.SHIFT << 16, ScreenKeys.code('>'));
    same(49, ScreenKeys.code(' '));
    same(-1, ScreenKeys.code('\0'));
    same(-1, ScreenKeys.code('你'));
    for (char c = 'a'; c <= 'z'; c++)
      same(ScreenKeys.code(c) | ScreenKeys.SHIFT << 16, ScreenKeys.code((char) (c - 32)));

    same(12, ScreenKeys.hardware(KeyEvent.KEYCODE_Q));
    same(29, ScreenKeys.hardware(KeyEvent.KEYCODE_0));
    same(111, ScreenKeys.hardware(KeyEvent.KEYCODE_F12));
    same(ScreenKeys.DELETE, ScreenKeys.hardware(KeyEvent.KEYCODE_DEL));
    same(-1, ScreenKeys.hardware(KeyEvent.KEYCODE_VOLUME_UP));
    same(-1, ScreenKeys.hardware(KeyEvent.KEYCODE_BACK));
    same(
        ScreenKeys.COMMAND | ScreenKeys.SHIFT,
        ScreenKeys.modifiers(KeyEvent.META_META_ON | KeyEvent.META_SHIFT_ON));
    same(
        ScreenKeys.CONTROL | ScreenKeys.OPTION,
        ScreenKeys.modifiers(KeyEvent.META_CTRL_ON | KeyEvent.META_ALT_ON));

    // Held for one key, then let go.
    ScreenKeys k = new ScreenKeys();
    k.toggle(ScreenKeys.COMMAND);
    same("+8/8 -8/8", keys(k.type("c")));
    same("\"c\"", keys(k.type("c")));
    k.toggle(ScreenKeys.COMMAND);
    same("+8/9 -8/9", keys(k.type("C")));
    k.toggle(ScreenKeys.COMMAND);
    k.toggle(ScreenKeys.COMMAND);
    same("\"C\"", keys(k.type("C")));
    // A whole word is text even then, and the modifier waits for a key.
    k.toggle(ScreenKeys.OPTION);
    same("\"你好\"", keys(k.type("你好")));
    same("+123/4 -123/4", keys(k.press(ScreenKeys.LEFT)));
    same("+36/0 -36/0", keys(k.type("\n")));

    same("+55/8 +48/8 -48/8 -55/0", keys(k.press(ScreenKeys.TAB, ScreenKeys.COMMAND)));
    same("+48/1 -48/1", keys(k.press(ScreenKeys.TAB, ScreenKeys.SHIFT)));
    ScreenKeys.Quick[] shortcuts = ScreenKeys.shortcuts();
    same(12, shortcuts.length);
    Set<String> gestures = new HashSet<>();
    for (ScreenKeys.Quick item : shortcuts) {
      same(false, item.label.isEmpty());
      same(true, gestures.add(item.keys));
      same(item.keys.startsWith("⇧") ? 9 : 8, item.modifiers);
    }
    same(5, ScreenKeys.FAVORITES);
    same(8, shortcuts[0].code);
    same(ScreenKeys.TAB, shortcuts[3].code);
    same("+6/9 -6/9", keys(k.press(shortcuts[6].code, shortcuts[6].modifiers)));

    k.toggle(ScreenKeys.SHIFT);
    JSONObject move = obj("kind", "move", "x", .5, "y", .5);
    same(move, k.click(move));
    same(1, k.click(obj("kind", "leftDown", "x", .5, "y", .5)).optInt("modifiers"));
    same(1, k.click(obj("kind", "leftUp", "x", .5, "y", .5)).optInt("modifiers"));
    same(0, k.click(obj("kind", "leftDown", "x", .5, "y", .5)).optInt("modifiers"));
  }

  private static void typing() {
    ScreenTyping t = new ScreenTyping(new ScreenKeys());
    // Pinyin stays on the phone until a word is chosen.
    t.compose("ni");
    t.compose("nihao");
    same("nihao", t.composing);
    same("", keys(t.delete(1, 0)));
    same("\"你好\"", keys(t.commit("你好")));
    same("", t.composing);
    same("", keys(t.finish()));
    t.compose("ok");
    same("\"ok\"", keys(t.finish()));
    same("+51/0 -51/0 +51/0 -51/0 +117/0 -117/0", keys(t.delete(2, 1)));
    same(800, t.delete(100_000, 100_000).size());
    same("+36/0 -36/0", keys(t.commit("\r\n")));
  }

  // Only what ScreenOptions uses of the real thing.
  private static SharedPreferences store() {
    Map<String, Object> values = new HashMap<>();
    Object[] editor = new Object[1];
    editor[0] =
        Proxy.newProxyInstance(
            ScreenUnits.class.getClassLoader(),
            new Class<?>[] {SharedPreferences.Editor.class},
            (p, m, a) -> {
              if (m.getName().startsWith("put")) values.put((String) a[0], a[1]);
              if (m.getName().equals("remove")) values.remove(a[0]);
              return m.getName().equals("apply") ? null : editor[0];
            });
    return (SharedPreferences)
        Proxy.newProxyInstance(
            ScreenUnits.class.getClassLoader(),
            new Class<?>[] {SharedPreferences.class},
            (p, m, a) ->
                m.getName().equals("edit") ? editor[0] : values.getOrDefault(a[0], a[1]));
  }

  private static String chosen(ScreenOptions o) {
    return o.quality() + " " + o.display() + " " + o.sound() + " " + o.trackpad();
  }

  private static String asked(JSONObject r) {
    return r.opt("maxWidth")
        + " "
        + r.opt("fps")
        + " "
        + r.opt("bitrateKbps")
        + " "
        + r.opt("maxKbps")
        + " "
        + r.opt("audio");
  }

  private static void options() throws Exception {
    SharedPreferences store = store();
    ScreenOptions home = new ScreenOptions(store, "home"), work = new ScreenOptions(store, "work");
    same("auto 0 true false", chosen(home));
    home.quality(ScreenOptions.SAVER);
    home.display(7);
    home.sound(false);
    home.trackpad(true);
    same("saver 7 false true", chosen(home));
    same("auto 0 true false", chosen(work));
    home.fit(42, true);
    same(true, home.fit(42));
    same(false, home.fit(0));
    same(false, work.fit(42));
    home.fit(0, true);
    home.forget();
    same(false, home.fit(42));
    same(false, home.fit(0));
    same("auto 0 true false", chosen(home));
    home.quality("from a later version");
    same(ScreenOptions.AUTO, home.quality());

    same("1920 60 4000 null true", asked(ScreenOptions.start("auto", 3, true, 4096)));
    // As sharp as the display, or as the phone decodes.
    same("0 30 4000 12000 true", asked(ScreenOptions.start("sharp", 3, true, 0)));
    same("4096 30 4000 12000 true", asked(ScreenOptions.start("sharp", 3, true, 4096)));
    same("1280 20 1500 1500 false", asked(ScreenOptions.start("saver", 3, false, 4096)));

    JSONArray displays = new JSONArray("[{\"id\":1},{\"id\":2,\"main\":true},{\"id\":3}]");
    same(2, ScreenOptions.pick(displays, 0).getInt("id"));
    same(3, ScreenOptions.pick(displays, 3).getInt("id"));
    same(2, ScreenOptions.pick(displays, 9).getInt("id"));
    same(1, ScreenOptions.pick(new JSONArray("[{\"id\":1}]"), 0).getInt("id"));
    same(null, ScreenOptions.pick(new JSONArray(), 0));
  }

  private static void area() {
    ScreenInputWatch watch = new ScreenInputWatch();
    same(0L, watch.number("keyUp", 10));
    watch.reset(true);
    same(0L, watch.number("move", 20));
    same(true, watch.allows("leftDown", 0, 30));
    long first = watch.number("leftDown", 30);
    long next = watch.number("leftUp", 40);
    same(false, watch.stalled(3029));
    same(true, watch.stalled(3030));
    same(false, watch.allows("rightDown", 0, 3031));
    same(false, watch.allows("rightUp", 0, 3032));
    same(true, watch.allows("leftUp", 0, 3033));
    same(false, watch.allows("leftUp", 0, 3034));
    watch.acknowledge(first, 3040);
    same(false, watch.stalled(3041));
    watch.reset(true);
    watch.number("text", 5000);
    watch.acknowledge(next, 6000);
    same(true, watch.stalled(8000));
    same(0, ScreenKeys.quick("general").length);
    same(33, ScreenKeys.quick("browser")[0].code);
    same(17, ScreenKeys.quick("browser")[4].code);
    same(ScreenKeys.COMMAND, ScreenKeys.quick("browser")[4].modifiers);
    same(ScreenKeys.CONTROL, ScreenKeys.quick("terminal")[0].modifiers);
    same(false, ScreenOptions.canPreview(obj()));
    same(false, ScreenOptions.canPreview(obj("canPreview", false)));
    same(false, ScreenOptions.canPreview(obj("canPreview", "true")));
    same(true, ScreenOptions.canPreview(obj("canPreview", true)));
    JSONObject preview = ScreenOptions.preview(42);
    same(42, preview.optInt("displayId"));
    same(true, preview.optBoolean("preview"));
    same(false, preview.optBoolean("audio", true));
    same(650, preview.optInt("maxKbps"));
    same(false, preview.has("fitWidth"));
    same(false, preview.has("windowId"));
    ScreenTouch t = new ScreenTouch();
    // The desktop starts whole, and fills on request.
    t.resize(1500, 1000, 0, 100, 400, 700, false);
    same(true, t.whole);
    t.toggle();
    same(.7, t.scale);
    same(100d, t.top);
    same(-325d, Math.rint(t.left));
    // A click near the bottom, then the keyboard: same size, and the place comes into view.
    t.began(new double[] {200, 780}, 1000);
    t.ended(0, 1050);
    t.resize(1500, 1000, 0, 100, 400, 350, true);
    same(.7, t.scale);
    t.showPointer();
    // As far as the picture goes: 20 above its lower edge, which now sits on the keyboard.
    same(430L, Math.round(t.pointerY()));
    // Gone again: back to filling.
    t.resize(1500, 1000, 0, 100, 400, 700, false);
    same(100d, t.top);
    // Turned: the whole picture, centred in what the bar at the side leaves.
    t.resize(1500, 1000, 30, 0, 700, 400, false);
    same(true, t.whole);
    same(80d, t.left);
    same(0d, t.top);

    ScreenTouch initial = new ScreenTouch();
    initial.resize(1920, 1080, 0, 114, 430, 320, false);
    initial.resize(1920, 1080, 0, 114, 430, 496, false);
    same(true, initial.whole);
    same(215L, Math.round(initial.pointerX()));
    same(362L, Math.round(initial.pointerY()));
    same(430L, Math.round(initial.scale * initial.contentW));
    initial.toggle();
    same(496L, Math.round(initial.scale * initial.contentH));
    same(.75, initial.pointerScale());
    initial.toggle();
    initial.resize(1920, 1080, 0, 114, 430, 480, false);
    same(true, initial.whole);
    same(18L, Math.round(initial.pointerScale() * 24));
    initial.zoom(100, initial.pointerX(), initial.pointerY());
    same(30L, Math.round(initial.pointerScale() * 24));
    initial.resize(540, 1050, 0, 114, 430, 496, false);
    same(true, initial.whole);
    same(true, initial.press(ScreenTouch.PointerButton.LEFT).isEmpty());

    same(116, ScreenTouch.trackpadHeight(406));
    same(167, ScreenTouch.trackpadHeight(760));
    same(180, ScreenTouch.trackpadHeight(1160));
    ScreenTouch docked = new ScreenTouch();
    docked.resize(1920, 1080, 0, 106, 390, 490, false);
    same(true, docked.whole);
    same(351d, docked.pointerY());
    same(596d, docked.padTop());
    docked.zoom(1.4, docked.pointerX(), docked.pointerY());
    same(596d, docked.padTop());
    docked.toggle();
    docked.toggle();
    same(195L, Math.round(docked.pointerX()));
    same(596L, Math.round(docked.padTop()));
    docked.toggle();
    docked.resize(1920, 1080, 0, 106, 390, 490, false);
    same(351L, Math.round(docked.pointerY()));
    docked.resize(1920, 1080, 0, 106, 390, 490, false);
    same(596d, docked.padTop());

    ScreenTouch padButtons = new ScreenTouch();
    padButtons.resize(1500, 1000, 0, 100, 400, 700, false);
    padButtons.toggle();
    padButtons.trackpad = true;
    padButtons.padX = 12;
    padButtons.padY = 812;
    padButtons.padWidth = 376;
    padButtons.padHeight = 148;
    padButtons.began(new double[] {376, 880}, 100);
    same(true, padButtons.tick(600).isEmpty());
    same(true, padButtons.ended(0, 650).isEmpty());
    padButtons.began(new double[] {376, 880}, 700);
    List<JSONObject> strip = padButtons.moved(new double[] {328, 856}, 800);
    same(1, strip.size());
    same("scroll", strip.get(0).optString("kind"));
    same(0d, strip.get(0).optDouble("deltaX"));
    same(-24 / padButtons.scale, strip.get(0).optDouble("deltaY"));
    same(true, padButtons.ended(0, 900).isEmpty());
    same(.5, padButtons.x);
    same(.5, padButtons.y);
    padButtons.began(new double[] {172, 880, 228, 880}, 1000);
    padButtons.moved(new double[] {158, 880, 242, 880}, 1020);
    padButtons.moved(new double[] {116, 880, 284, 880}, 1040);
    same(true, padButtons.ended(0, 1100).isEmpty());
    same(200L, Math.round(padButtons.pointerX()));
    same(450L, Math.round(padButtons.pointerY()));
    same(1.4, padButtons.scale);
    for (ScreenTouch.PointerButton b : ScreenTouch.PointerButton.values()) {
      List<JSONObject> events = padButtons.press(b);
      String button = b == ScreenTouch.PointerButton.RIGHT ? "right" : "left";
      same(b == ScreenTouch.PointerButton.DOUBLE ? 5 : 3, events.size());
      same("move", events.get(0).optString("kind"));
      for (int i = 1; i < events.size(); i++) {
        same(button + (i % 2 == 1 ? "Down" : "Up"), events.get(i).optString("kind"));
        same(padButtons.x, events.get(i).optDouble("x"));
        same(padButtons.y, events.get(i).optDouble("y"));
      }
    }
    padButtons.began(new double[] {180, 880}, 1500);
    padButtons.tick(2100);
    padButtons.moved(new double[] {216, 880}, 2150);
    same(true, padButtons.press(ScreenTouch.PointerButton.DOUBLE).isEmpty());
    same("leftUp", padButtons.cancelled().get(0).optString("kind"));

    for (boolean pad : new boolean[] {false, true}) {
      ScreenTouch u = new ScreenTouch();
      u.trackpad = pad;
      u.resize(1500, 1000, 0, 100, 400, 700, false);
      noClick(u, 34, 88);
      u.resize(1500, 1000, 0, 100, 400, 310, true);
      noClick(u, 80, 433);
      u.resize(1500, 1000, 30, 0, 700, 400, false);
      noClick(u, 760, 42);
      noClick(u, 46, 100);
      u.padX = 15;
      u.padY = 430;
      u.padWidth = 360;
      u.padHeight = 150;
      u.began(new double[] {120, 500}, 2150);
      same(pad, !u.ended(0, 2250).isEmpty());
      u.began(new double[] {200, 200, 120, 500}, 2260);
      same(true, u.ended(1, 2300).isEmpty());
      same(true, u.ended(0, 2310).isEmpty());
      u.began(new double[] {200, 200}, 2400);
      u.tick(3000);
      u.moved(new double[] {780, 200}, 3030);
      same("leftUp", u.ended(0, 3100).get(0).optString("kind"));
    }

    ScreenTouch turning = new ScreenTouch();
    turning.resize(1500, 1000, 0, 100, 390, 600, false);
    turning.resize(1500, 1000, 30, 0, 740, 112, true);
    same(true, turning.scale * 1500 >= 739);

    // The first real move of a trackpad finger counts in full.
    t.trackpad = true;
    double x = t.x;
    t.began(new double[] {200, 200}, 5000);
    same(0, t.moved(new double[] {202, 200}, 5010).size());
    same(1, t.moved(new double[] {210, 200}, 5020).size());
    same(true, t.x > x);
    t.ended(0, 5030);
  }

  private static void noClick(ScreenTouch t, double x, double y) {
    t.began(new double[] {x, y}, 1000);
    same(0, t.tick(1600).size());
    same(0, t.moved(new double[] {200, 150}, 1700).size());
    same(0, t.ended(0, 1800).size());
    t.began(new double[] {200, 200}, 2000);
    t.began(new double[] {200, 200, x, y}, 2010);
    same(0, t.ended(1, 2020).size());
    same(0, t.ended(0, 2030).size());
  }

  private static String ticket(char c) {
    char[] t = new char[32];
    Arrays.fill(t, c);
    return new String(t);
  }

  private static void relay() throws Exception {
    for (String bad :
        new String[] {
          "10.0.0.1:443", "127.0.0.1:443", "100.64.0.1:1", "relay.example:443", "8.8.8.8:0",
          "8.8.8.8", "8.8.8.300:1", "008.8.8.8:443", "8.8.8.8:0443", "28.0.1.2:443",
          "198.18.1.1:443", "198.19.255.254:443"
        }) same(false, ScreenRelay.valid(obj("address", bad, "ticket", ticket('a'))));
    same(true, ScreenRelay.valid(obj("address", "8.8.8.8:443", "ticket", ticket('a'))));
    same(false, ScreenRelay.valid(obj("address", "8.8.8.8:443", "ticket", ticket('g'))));
    same(false, ScreenRelay.valid(null));

    // What follows the relay's line belongs to the encrypted stream and is left there.
    try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
      String[] asked = new String[1];
      Thread relay =
          new Thread(
              () -> {
                try (Socket s = server.accept()) {
                  asked[0] =
                      new BufferedReader(new InputStreamReader(s.getInputStream())).readLine();
                  s.getOutputStream()
                      .write("{\"type\":\"ready\",\"ok\":true}\nX".getBytes("UTF-8"));
                } catch (IOException e) {
                  asked[0] = e.toString();
                }
              });
      relay.start();
      try (Socket s =
          ScreenRelay.dial(
              new InetSocketAddress("127.0.0.1", server.getLocalPort()), ticket('a'))) {
        same('X', (char) s.getInputStream().read());
      }
      relay.join();
      JSONObject ask = new JSONObject(asked[0]);
      same("dial " + ticket('a'), ask.getString("type") + " " + ask.getString("targetDeviceId"));
      same(2, ask.length());
    }
  }
}
