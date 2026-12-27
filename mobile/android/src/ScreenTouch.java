package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.util.*;
import org.json.*;

// Turns fingers on the picture of the computer into mouse events, with the rules of the iPhone
// app's ScreenTouch.swift. Lengths are in dp, times in milliseconds; needs no Android.
//
// Direct: a tap clicks where it lands; one finger pans an enlarged picture and scrolls the
// computer in the direction the picture does not overflow. Trackpad: one finger moves the pointer
// and a tap clicks at the pointer. Both: two fingers scroll or pinch, a two-finger tap or a long
// press is a right click, and a long press that then moves drags with the button down.
final class ScreenTouch {
  private enum Phase {
    IDLE,
    PRESSED,
    PANNING,
    SCROLLING,
    POINTING,
    HELD,
    DRAGGING,
    TWO_PRESSED,
    TWO_SCROLLING,
    PINCHING,
    SPENT // until every finger is up
  }

  static final double SLOP = 8, POINT_SLOP = 3;
  static final int SCROLL_STRIP = 30;
  static final long HOLD = 420;
  private static final long STOPPED_GLIDE = -1;

  // The picture: its own size, the room for it, and where it is drawn.
  double contentW, contentH, areaX, areaY, width, height;
  double scale = 1, left, top;
  double padX, padY, padWidth, padHeight;
  boolean whole;
  private boolean custom, automatic = true, pinchingPad;
  private boolean padBelow;

  boolean trackpad, knowsPointer;
  double x = .5, y = .5; // the pointer, as a fraction of the picture

  private Phase phase = Phase.IDLE;
  private double startX, startY, lastX, lastY, spread, speedX, speedY, tapX, tapY;
  private long startedAt, movedAt, glidedAt, tappedAt = Long.MIN_VALUE / 2;
  private boolean gliding, glidingPicture;
  private List<JSONObject> out = new ArrayList<>();

  void resize(double contentW, double contentH, double width, double height) {
    resize(contentW, contentH, 0, 0, width, height, false);
  }

  // The area is what bars and the keyboard leave free. Turning the phone starts over with what
  // suits the new shape; over a keyboard the picture keeps its size and can be panned instead.
  void resize(
      double contentW,
      double contentH,
      double x,
      double y,
      double width,
      double height,
      boolean keyboard) {
    resize(contentW, contentH, x, y, width, height, keyboard, false);
  }

  void resize(double contentW, double contentH, double x, double y,
              double width, double height, boolean keyboard, boolean padBelow) {
    if (contentW <= 0 || contentH <= 0 || width <= 0 || height <= 0) return;
    boolean other =
        contentW != this.contentW || contentH != this.contentH || Math.abs(width - this.width) > 1;
    if (!other && height == this.height && x == areaX && y == areaY && padBelow == this.padBelow) return;
    // What was in the middle, before the area changes under it.
    double nx = across(areaX + this.width / 2), ny = middleY();
    this.padBelow = padBelow;
    this.contentW = contentW;
    this.contentH = contentH;
    this.width = width;
    this.height = height;
    areaX = x;
    areaY = y;
    // Centre the initial picture independently of the order in which the
    // video, bars and pad appear. Keep an explicit zoom across height changes.
    if (other || automatic && !keyboard) {
      automatic = true;
      show(!keyboard, .5, .5);
    } else if (custom || keyboard) clamp();
    else show(whole, nx, ny);
  }

  double wholeScale() {
    return Math.min(width / contentW, height / contentH);
  }

  double fillScale() {
    return Math.max(width / contentW, height / contentH);
  }

  double maxScale() {
    return Math.max(2, Math.max(fillScale() * 1.5, wholeScale() * 4));
  }

  // The arrow is 24 desktop points tall, bounded to 8–30 dp on the phone.
  double pointerScale() {
    return Math.min(1.25, Math.max(1.0 / 3, scale));
  }

  void toggle() {
    if (contentW <= 0) return;
    automatic = false;
    show(!whole, across(areaX + width / 2), middleY());
  }

  private double middleY() {
    return contentH * scale <= height ? .5 : down(areaY + height / 2);
  }

  double padTop() {
    return Math.min(areaY + height, top + contentH * scale);
  }

  private void show(boolean whole, double nx, double ny) {
    this.whole = whole;
    custom = false;
    scale = whole ? wholeScale() : fillScale();
    left = areaX + width / 2 - nx * contentW * scale;
    top = areaY + height / 2 - ny * contentH * scale;
    clamp();
  }

  void zoom(double factor, double px, double py) {
    double next = Math.min(maxScale(), Math.max(wholeScale(), scale * factor));
    if (next == scale || !(factor > 0)) return;
    left = px - (px - left) * next / scale;
    top = py - (py - top) * next / scale;
    scale = next;
    automatic = false;
    whole = next == wholeScale();
    custom = !whole;
    clamp();
  }

  private void pan(double dx, double dy) {
    left += dx;
    top += dy;
    clamp();
  }

  private void clamp() {
    left = areaX + held(left - areaX, contentW * scale, width);
    top = padBelow && contentH * scale <= height ? areaY : areaY + held(top - areaY, contentH * scale, height);
  }

  private static double held(double at, double size, double room) {
    return size <= room ? (room - size) / 2 : Math.min(0, Math.max(room - size, at));
  }

  private double across(double px) {
    return contentW > 0 ? unit((px - left) / (contentW * scale)) : .5;
  }

  private double down(double py) {
    return contentH > 0 ? unit((py - top) / (contentH * scale)) : .5;
  }

  private static double unit(double v) {
    return Math.max(0, Math.min(1, v));
  }

  double pointerX() {
    return left + x * contentW * scale;
  }

  double pointerY() {
    return top + y * contentH * scale;
  }

  // Moves the picture just enough to bring the pointer off the edges.
  private void reveal() {
    double mx = Math.min(56, width / 3), my = Math.min(56, height / 3);
    double px = pointerX() - areaX, py = pointerY() - areaY;
    pan(
        Math.min(Math.max(px, mx), width - mx) - px, Math.min(Math.max(py, my), height - my) - py);
  }

  void showPointer() {
    if ((knowsPointer || trackpad) && contentW > 0) reveal();
  }

  boolean holding() {
    return phase == Phase.HELD || phase == Phase.DRAGGING;
  }

  boolean touching() {
    return phase != Phase.IDLE;
  }

  boolean needsTick() {
    return phase == Phase.PRESSED || gliding;
  }

  // Each step takes the fingers down, as x then y of each, and returns the events to send.
  List<JSONObject> began(double[] f, long time) {
    boolean caught = gliding;
    gliding = false;
    int n = f.length / 2;
    if (holding() || contentW <= 0) return done();
    // A touch starting on the controls must not click the nearest screen edge.
    // A drag that started in the picture can still leave it and release.
    boolean pictureOnly = true, padOnly = trackpad;
    for (int i = 0; i < f.length; i += 2) {
      double px = f[i], py = f[i + 1];
      boolean inArea = px >= areaX && py >= areaY && px < areaX + width && py < areaY + height;
      boolean inPicture =
          px >= left && py >= top && px < left + contentW * scale && py < top + contentH * scale;
      pictureOnly &= inArea && inPicture;
      padOnly &= px >= padX && py >= padY && px < padX + padWidth && py < padY + padHeight;
      if (!pictureOnly && !padOnly) {
        phase = Phase.SPENT;
        tappedAt = Long.MIN_VALUE / 2;
        return done();
      }
    }
    if (n == 1 && phase == Phase.IDLE) {
      // An edge scroll never arms a tap or long press.
      if (padOnly && f[0] >= padX + padWidth - SCROLL_STRIP) {
        phase = Phase.SCROLLING;
        begin(f[0], f[1], time);
        return done();
      }
      phase = Phase.PRESSED;
      // A finger that stops a glide only stops it; it may still drag.
      startedAt = caught ? STOPPED_GLIDE : time;
      begin(f[0], f[1], time);
    } else if (n == 2
        && (phase == Phase.IDLE
            || phase == Phase.PRESSED
            || phase == Phase.PANNING
            || phase == Phase.SCROLLING
            || phase == Phase.POINTING)) {
      startedAt = phase == Phase.IDLE || phase == Phase.PRESSED ? time : STOPPED_GLIDE;
      phase = Phase.TWO_PRESSED;
      spread = spread(f);
      pinchingPad = padOnly;
      begin((f[0] + f[2]) / 2, (f[1] + f[3]) / 2, time);
    } else phase = Phase.SPENT;
    return done();
  }

  List<JSONObject> moved(double[] f, long time) {
    if (f.length < 2) return done();
    boolean two = f.length == 4;
    double px = two ? (f[0] + f[2]) / 2 : f[0], py = two ? (f[1] + f[3]) / 2 : f[1];
    switch (phase) {
      case PRESSED:
        if (trackpad) {
          // The first move that is meant counts from where the finger landed, or short strokes
          // are lost.
          if (Math.hypot(px - startX, py - startY) <= POINT_SLOP) break;
          phase = Phase.POINTING;
          movePointer(follow(px, py, time));
          mouse("move");
          break;
        }
        if (Math.hypot(px - startX, py - startY) <= SLOP) break;
        boolean sideways = Math.abs(px - startX) > Math.abs(py - startY);
        if (sideways ? contentW * scale > width + 1 : contentH * scale > height + 1)
          phase = Phase.PANNING;
        else {
          phase = Phase.SCROLLING;
          point(startX, startY);
        }
        begin(px, py, time);
        break;
      case PANNING:
        {
          double[] d = follow(px, py, time);
          pan(d[0], d[1]);
          break;
        }
      case SCROLLING:
        scroll(follow(trackpad ? startX : px, py, time));
        break;
      case POINTING:
        movePointer(follow(px, py, time));
        mouse("move");
        break;
      case HELD:
        if (Math.hypot(f[0] - startX, f[1] - startY) <= SLOP) break;
        phase = Phase.DRAGGING;
        mouse("move");
        mouse("leftDown");
        drag(f[0], f[1], time);
        break;
      case DRAGGING:
        drag(f[0], f[1], time);
        break;
      case TWO_PRESSED:
        if (!two) break;
        if (Math.abs(spread(f) - spread) > SLOP * 1.5) {
          phase = Phase.PINCHING;
          spread = spread(f);
          begin(px, py, time);
        } else if (Math.hypot(px - startX, py - startY) > SLOP) {
          phase = Phase.TWO_SCROLLING;
          if (!trackpad) point(startX, startY);
          begin(px, py, time);
        }
        break;
      case TWO_SCROLLING:
        if (two) scroll(follow(px, py, time));
        break;
      case PINCHING:
        if (two) {
          double[] d = follow(px, py, time);
          if (!pinchingPad) pan(d[0], d[1]);
          double now = spread(f);
          if (spread > 1) zoom(now / spread, pinchingPad ? pointerX() : px, pinchingPad ? pointerY() : py);
          if (pinchingPad) showPointer();
          spread = now;
        }
        break;
      default:
    }
    return done();
  }

  // A finger lifted; left counts those still down.
  List<JSONObject> ended(int fingers, long time) {
    if (holding() && fingers > 0) return done();
    Phase was = phase;
    phase = fingers == 0 ? Phase.IDLE : Phase.SPENT;
    switch (was) {
      case PRESSED:
        if (startedAt != STOPPED_GLIDE) tap(time);
        break;
      case HELD:
        click("right");
        break;
      case DRAGGING:
        mouse("leftUp");
        break;
      case TWO_PRESSED:
        if (startedAt == STOPPED_GLIDE || time - startedAt >= HOLD) break;
        if (!trackpad) point(startX, startY);
        click("right");
        break;
      case PANNING:
      case SCROLLING:
      case TWO_SCROLLING:
        if (time - movedAt < 80 && Math.hypot(speedX, speedY) > .12) {
          gliding = true;
          glidingPicture = was == Phase.PANNING;
          glidedAt = time;
        }
        break;
      default:
    }
    return done();
  }

  // Ends whatever was going on without clicking, letting go of the button.
  List<JSONObject> cancelled() {
    if (phase == Phase.DRAGGING) mouse("leftUp");
    phase = Phase.IDLE;
    tappedAt = Long.MIN_VALUE / 2;
    gliding = false;
    return done();
  }

  // What happens without a finger moving: a long press taking hold, and a glide after a flick.
  List<JSONObject> tick(long time) {
    if (phase == Phase.PRESSED && startedAt != STOPPED_GLIDE && time - startedAt >= HOLD) {
      phase = Phase.HELD;
      if (!trackpad) point(startX, startY);
    } else if (gliding) {
      long dt = Math.min(50, Math.max(0, time - glidedAt));
      glidedAt = time;
      double[] d = {speedX * dt, speedY * dt};
      double slow = Math.exp(-.0026 * dt);
      speedX *= slow;
      speedY *= slow;
      if (Math.hypot(speedX, speedY) < .024) gliding = false;
      if (glidingPicture) {
        double wasLeft = left, wasTop = top;
        pan(d[0], d[1]);
        if (dt > 0 && left == wasLeft && top == wasTop) gliding = false;
      } else scroll(d);
    }
    return done();
  }

  enum PointerButton { LEFT, DOUBLE, RIGHT }

  // Click the arrow's location, never the position of the button on the phone.
  List<JSONObject> press(PointerButton button) {
    if (!trackpad || touching() || contentW <= 0) return done();
    gliding = false;
    showPointer();
    mouse("move");
    click(button == PointerButton.RIGHT ? "right" : "left");
    if (button == PointerButton.DOUBLE) click("left");
    return done();
  }

  private List<JSONObject> done() {
    List<JSONObject> events = out;
    out = new ArrayList<>();
    return events;
  }

  private void begin(double px, double py, long time) {
    startX = lastX = px;
    startY = lastY = py;
    movedAt = time;
    speedX = speedY = 0;
  }

  private double[] follow(double px, double py, long time) {
    double[] d = {px - lastX, py - lastY};
    long dt = time - movedAt;
    if (dt > 0) {
      double fresh = dt > 100 ? 1 : .6;
      speedX = speedX * (1 - fresh) + d[0] / dt * fresh;
      speedY = speedY * (1 - fresh) + d[1] / dt * fresh;
      movedAt = time;
    }
    lastX = px;
    lastY = py;
    return d;
  }

  private void tap(long time) {
    if (trackpad) mouse("move");
    // Fingers land less exactly than a mouse: the second tap of a double click counts as the
    // same spot.
    else if (time - tappedAt >= 400 || Math.hypot(tapX - startX, tapY - startY) >= 28)
      point(startX, startY);
    tapX = startX;
    tapY = startY;
    tappedAt = time;
    click("left");
  }

  private void drag(double px, double py, long time) {
    double[] d = follow(px, py, time);
    if (trackpad) movePointer(d);
    else {
      x = across(px);
      y = down(py);
    }
    mouse("leftDrag");
  }

  // Slow fingers move the pointer less than they travel and quick ones more.
  private void movePointer(double[] d) {
    double gain = Math.min(2.2, .8 + Math.hypot(speedX, speedY) / .6);
    x = unit(x + d[0] * gain / (contentW * scale));
    y = unit(y + d[1] * gain / (contentH * scale));
    reveal();
  }

  private void point(double px, double py) {
    x = across(px);
    y = down(py);
    mouse("move");
  }

  private void mouse(String kind) {
    knowsPointer = true;
    out.add(obj("kind", kind, "x", x, "y", y));
  }

  private void click(String button) {
    mouse(button + "Down");
    mouse(button + "Up");
  }

  // The computer's page follows the finger, whatever the zoom.
  private void scroll(double[] d) {
    if (d[0] != 0 || d[1] != 0)
      out.add(obj("kind", "scroll", "deltaX", d[0] / scale, "deltaY", d[1] / scale));
  }

  private static double spread(double[] f) {
    return Math.hypot(f[0] - f[2], f[1] - f[3]);
  }

  // Thins out moves and scrolls, which come faster than the computer can show them, without
  // holding back or overtaking a click.
  static final class Pacer {
    // A move need not wait for the next video frame.
    static final long EVERY = 15, MOVE_EVERY = 7;
    private JSONObject waiting;
    private long sentAt = Long.MIN_VALUE / 2;
    private double owedX, owedY;

    boolean waiting() {
      return waiting != null;
    }

    List<JSONObject> push(JSONObject e, long time) {
      List<JSONObject> send = new ArrayList<>();
      String kind = e.optString("kind");
      boolean scroll = kind.equals("scroll");
      if (!scroll && !kind.equals("move") && !kind.equals("leftDrag")) {
        take(send);
        send.add(e);
        return send;
      }
      if (waiting != null && !waiting.optString("kind").equals(kind)) take(send);
      if (scroll) {
        owedX += e.optDouble("deltaX", 0);
        owedY += e.optDouble("deltaY", 0);
      }
      waiting = e;
      send.addAll(flush(time));
      return send;
    }

    List<JSONObject> flush(long time) {
      List<JSONObject> send = new ArrayList<>();
      if (waiting != null
          && time - sentAt >= (waiting.optString("kind").equals("scroll") ? EVERY : MOVE_EVERY)) {
        take(send);
        if (!send.isEmpty()) sentAt = time;
      }
      return send;
    }

    private void take(List<JSONObject> send) {
      JSONObject e = waiting;
      waiting = null;
      if (e == null) return;
      if (e.optString("kind").equals("scroll")) {
        // The computer scrolls by whole points; keep the rest for the next.
        long dx = (long) owedX, dy = (long) owedY;
        owedX -= dx;
        owedY -= dy;
        if (dx == 0 && dy == 0) return;
        e = obj("kind", "scroll", "deltaX", dx, "deltaY", dy);
      }
      send.add(e);
    }
  }
}
