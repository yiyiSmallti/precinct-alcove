package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.content.res.ColorStateList;
import android.graphics.*;
import android.graphics.drawable.*;
import android.os.Build;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.*;
import android.view.accessibility.*;
import android.widget.*;
import java.util.Collections;
import org.json.JSONObject;

// What is on screen around the computer's picture: black, with round controls that fade once they
// are not wanted. Upright they sit above the picture, sideways beside it. The iPhone app's
// RemoteDesktopView has the same order and wording.
final class RemoteDesktopStage extends FrameLayout {
  private static final int INK = Color.WHITE,
      SOFT = 0xccffffff,
      FAINT = 0x99ffffff,
      AMBER = 0xffffc745,
      ORANGE = 0xffff9e59,
      GREEN = 0xff5cd680,
      GLASS = 0xe0212121,
      EDGE = 0x29ffffff,
      KEY = 0x29ffffff,
      SHEET = 0xff1c1c1c;
  private static final long FADE_AFTER = 4000;
  // A control, the strip it sits in, and the key bar with the gap below it, in dp.
  private static final int TARGET = 48, STRIP = 56, KEYS = 52;
  // Turns of the chevron, which points right.
  private static final int DOWN = 90, LEFT = 180, UP = -90;

  private final RemoteDesktop desk;
  private final MainActivity a;
  final RemoteDesktopCanvas canvas;
  private final View shade;
  private final FrameLayout middle, panels;
  private final LinearLayout bars, keyBar, keyRow;
  private final ScrollView barScroll;
  private final ImageView close, fit, mode, typing, more, arrow;
  private final LinearLayout chip, handle;
  private final ImageView[] signs = new ImageView[2];
  private final TextView word, warning, composing;
  private int left, top, right, bottom, keyboard, shownHeld;
  private boolean upright = true, keysUp, functions, controlsShown = true, busy = true, awaiting;
  // Reconnecting, over the last picture.
  private boolean again;
  // Keeps an open sheet up to date.
  private Runnable live;
  private final Runnable fade = () -> show(false);

  RemoteDesktopStage(RemoteDesktop desk) {
    super(desk.a);
    this.desk = desk;
    a = desk.a;
    setBackgroundColor(Color.BLACK);
    canvas = new RemoteDesktopCanvas(desk);
    canvas.touch.trackpad = desk.options.trackpad();
    canvas.setContentDescription(tr("电脑画面"));
    addView(canvas, -1, -1);
    shade = new View(a);
    shade.setBackgroundColor(0x99000000);
    addView(shade, -1, -1);

    warning = text("", 13, Color.BLACK, false);
    warning.setGravity(Gravity.CENTER);
    pad(warning, 14, 7);
    warning.setBackground(round(0xf0ffd60a, 16));
    warning.setVisibility(GONE);
    addView(warning, new LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL));

    bars = new LinearLayout(a);
    close = control(R.drawable.ic_screen_close, tr("关闭远程桌面"), desk::close);
    word = text("", 14, INK, true);
    word.setSingleLine(true);
    word.setEllipsize(TextUtils.TruncateAt.END);
    chip = pill(0, this::info);
    LinearLayout.LayoutParams after = new LinearLayout.LayoutParams(-2, -2);
    after.setMarginStart(dp(6));
    chip.addView(word, after);
    fit = control(R.drawable.ic_screen_fill, "", canvas::toggleFit);
    mode = control(R.drawable.ic_screen_touch, "", this::toggleMode);
    typing = control(R.drawable.ic_screen_keyboard, tr("键盘"), this::toggleKeys);
    more = control(R.drawable.ic_screen_more, tr("更多"), this::menu);
    barScroll = new ScrollView(a);
    barScroll.setVerticalScrollBarEnabled(false);
    barScroll.addView(bars, -1, -2);
    addView(barScroll);
    handle = pill(1, () -> show(true));
    arrow = mark(R.drawable.ic_chevron, INK);
    handle.addView(arrow, dp(18), dp(18));
    handle.setAlpha(0f);
    handle.setVisibility(GONE);
    addView(handle);

    keyBar = new LinearLayout(a);
    keyBar.setOrientation(LinearLayout.VERTICAL);
    composing = text("", 16, INK, false);
    composing.setSingleLine(true);
    composing.setEllipsize(TextUtils.TruncateAt.START);
    composing.setBackground(round(0xe6292929, 14));
    pad(composing, 12, 6);
    composing.setVisibility(GONE);
    LinearLayout.LayoutParams above = new LinearLayout.LayoutParams(-2, -2);
    above.setMargins(dp(8), 0, dp(8), dp(4));
    keyBar.addView(composing, above);
    LinearLayout line = new LinearLayout(a);
    GradientDrawable plate = round(0xf21c1c1c, 14);
    plate.setStroke(1, EDGE);
    line.setBackground(plate);
    line.setClipToOutline(true);
    line.setGravity(Gravity.CENTER_VERTICAL);
    HorizontalScrollView slide = new HorizontalScrollView(a);
    slide.setHorizontalScrollBarEnabled(false);
    slide.setFocusable(false);
    // Keys go on past the edge.
    slide.setHorizontalFadingEdgeEnabled(true);
    slide.setFadingEdgeLength(dp(32));
    keyRow = new LinearLayout(a);
    slide.addView(keyRow);
    line.addView(slide, new LinearLayout.LayoutParams(0, dp(TARGET), 1));
    View split = new View(a);
    split.setBackgroundColor(EDGE);
    line.addView(split, Math.max(1, dp(1)), dp(26));
    line.addView(key(tr("快捷键"), tr("快捷键"), this::shortcuts));
    LinearLayout.LayoutParams under = new LinearLayout.LayoutParams(-1, dp(TARGET));
    under.setMargins(dp(8), 0, dp(8), dp(KEYS - TARGET));
    keyBar.addView(line, under);
    keyBar.setVisibility(GONE);
    addView(keyBar, new LayoutParams(-1, -2, Gravity.BOTTOM));
    canvas.composed =
        () -> {
          String now = canvas.typing.composing;
          composing.setText(now);
          composing.setVisibility(now.isEmpty() ? GONE : VISIBLE);
        };

    middle = new FrameLayout(a);
    addView(middle, -1, -1);
    panels = new FrameLayout(a);
    panels.setVisibility(GONE);
    addView(panels, -1, -1);

    // The picture belongs to the computer up to the very edges: a finger there is not a way back.
    if (Build.VERSION.SDK_INT >= 29)
      canvas.addOnLayoutChangeListener(
          (v, l, t, r, b, ol, ot, or, ob) ->
              v.setSystemGestureExclusionRects(
                  Collections.singletonList(new Rect(0, 0, r - l, b - t))));
    layBars();
    fillKeys();
    fitChanged();
    modeChanged();
  }

  void end() {
    removeCallbacks(fade);
  }

  // Building blocks.

  private int dp(int n) {
    return a.dp(n);
  }

  private void pad(View v, int x, int y) {
    v.setPadding(dp(x), dp(y), dp(x), dp(y));
  }

  private GradientDrawable round(int color, int radius) {
    GradientDrawable d = new GradientDrawable();
    d.setColor(color);
    d.setCornerRadius(dp(radius));
    return d;
  }

  private TextView text(String s, int sp, int color, boolean bold) {
    TextView t = new TextView(a);
    t.setText(s);
    t.setTextSize(sp);
    t.setTextColor(color);
    t.setIncludeFontPadding(false);
    if (bold) t.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
    return t;
  }

  private void heading(TextView t) {
    if (Build.VERSION.SDK_INT >= 28) t.setAccessibilityHeading(true);
  }

  private void button(View v, Runnable r) {
    v.setOnClickListener(
        x -> {
          r.run();
          show(true);
        });
    // Keys go to the computer, so nothing here takes the focus from the picture.
    v.setFocusable(false);
    v.setAccessibilityDelegate(
        new AccessibilityDelegate() {
          @Override
          public void onInitializeAccessibilityNodeInfo(View w, AccessibilityNodeInfo info) {
            super.onInitializeAccessibilityNodeInfo(w, info);
            info.setClassName(Button.class.getName());
          }
        });
  }

  private Drawable pressable(Drawable d) {
    return new RippleDrawable(ColorStateList.valueOf(0x40ffffff), d, null);
  }

  private Drawable cap(int color) {
    return pressable(new InsetDrawable(round(color, 8), dp(3), dp(6), dp(3), dp(6)));
  }

  // 48 dp to touch, 40 to see.
  private ImageView control(int icon, String name, Runnable r) {
    ImageView v = new ImageView(a);
    v.setImageResource(icon);
    v.setScaleType(ImageView.ScaleType.FIT_CENTER);
    pad(v, 14, 14);
    lit(v, false);
    v.setContentDescription(name);
    v.setLayoutParams(new LinearLayout.LayoutParams(dp(TARGET), dp(TARGET)));
    button(v, r);
    return v;
  }

  // How the link does, as a sign beside something else.
  private LinearLayout pill(int which, Runnable r) {
    LinearLayout v = new LinearLayout(a);
    v.setGravity(Gravity.CENTER);
    v.setMinimumWidth(dp(TARGET));
    v.setMinimumHeight(dp(TARGET));
    pad(v, 12, 0);
    v.setBackground(pressable(new InsetDrawable(edged(GLASS), 0, dp(4), 0, dp(4))));
    signs[which] = mark(R.drawable.ic_screen_good, GREEN);
    v.addView(signs[which], dp(18), dp(18));
    button(v, r);
    return v;
  }

  private GradientDrawable edged(int color) {
    GradientDrawable d = round(color, 20);
    d.setStroke(1, EDGE);
    return d;
  }

  // A control that is on is white, as a held key is.
  private void lit(ImageView v, boolean on) {
    v.setBackground(pressable(new InsetDrawable(edged(on ? INK : GLASS), dp(4))));
    v.setColorFilter(on ? Color.BLACK : INK);
    v.setSelected(on);
  }

  private TextView key(String label, String name, Runnable r) {
    TextView t = text(label, 15, INK, true);
    // The bar has a fixed height; larger letters than this would not fit it.
    t.setTextSize(
        TypedValue.COMPLEX_UNIT_DIP,
        15 * Math.min(1.35f, getResources().getConfiguration().fontScale));
    t.setSingleLine(true);
    t.setGravity(Gravity.CENTER);
    t.setMinWidth(dp(TARGET));
    t.setPadding(dp(12), 0, dp(12), 0);
    t.setBackground(cap(KEY));
    t.setContentDescription(name);
    t.setLayoutParams(new LinearLayout.LayoutParams(-2, dp(TARGET)));
    button(t, r);
    return t;
  }

  private TextView choice(String label, int color, Runnable r) {
    TextView t = text(label, 16, color == INK ? Color.BLACK : INK, true);
    t.setGravity(Gravity.CENTER);
    t.setMinHeight(dp(TARGET));
    t.setMinWidth(dp(104));
    pad(t, 18, 10);
    t.setBackground(pressable(round(color, 24)));
    button(t, r);
    return t;
  }

  // The bars.

  @Override
  public WindowInsets onApplyWindowInsets(WindowInsets in) {
    if (Build.VERSION.SDK_INT >= 30) {
      Insets edge =
          in.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
      left = edge.left;
      top = edge.top;
      right = edge.right;
      bottom = edge.bottom;
      keyboard = in.getInsets(WindowInsets.Type.ime()).bottom;
    } else {
      left = in.getSystemWindowInsetLeft();
      top = in.getSystemWindowInsetTop();
      right = in.getSystemWindowInsetRight();
      int low = in.getSystemWindowInsetBottom(), still = in.getStableInsetBottom();
      // Only a keyboard is this much taller than the navigation bar.
      keyboard = low > still + dp(80) ? low : 0;
      bottom = keyboard > 0 ? 0 : low;
      if (Build.VERSION.SDK_INT >= 28 && in.getDisplayCutout() != null) {
        DisplayCutout c = in.getDisplayCutout();
        left = Math.max(left, c.getSafeInsetLeft());
        top = Math.max(top, c.getSafeInsetTop());
        right = Math.max(right, c.getSafeInsetRight());
      }
    }
    if (keyboard > 0) {
      awaiting = false;
      if (!keysUp) keysShown(true);
    } else if (keysUp && !awaiting && !canvas.hardwareKeyboard()) keysShown(false);
    arrange();
    return in;
  }

  @Override
  protected void onSizeChanged(int w, int h, int oldW, int oldH) {
    super.onSizeChanged(w, h, oldW, oldH);
    // Changing children during layout does not take.
    post(
        () -> {
          boolean now = getHeight() > getWidth();
          if (now != upright) {
            upright = now;
            layBars();
            // A sheet laid out for the other way round.
            shut();
          }
          arrange();
        });
  }

  private void layBars() {
    bars.removeAllViews();
    bars.setOrientation(upright ? LinearLayout.HORIZONTAL : LinearLayout.VERTICAL);
    bars.setGravity(upright ? Gravity.CENTER_VERTICAL : Gravity.CENTER_HORIZONTAL);
    bars.addView(close);
    if (chip.getParent() != null) ((ViewGroup) chip.getParent()).removeView(chip);
    // Sideways there is room for the sign only.
    word.setVisibility(upright ? VISIBLE : GONE);
    handle.setOrientation(upright ? LinearLayout.HORIZONTAL : LinearLayout.VERTICAL);
    arrow.setRotation(upright ? DOWN : LEFT);
    if (!upright) bars.addView(chip, dp(TARGET), dp(TARGET));
    else {
      FrameLayout room = new FrameLayout(a);
      LayoutParams p = new LayoutParams(-2, -2, Gravity.LEFT | Gravity.CENTER_VERTICAL);
      p.setMargins(dp(4), 0, dp(4), 0);
      room.addView(chip, p);
      bars.addView(room, new LinearLayout.LayoutParams(0, -2, 1));
    }
    for (View v : new View[] {fit, mode, typing, more}) bars.addView(v);
  }

  private void arrange() {
    if (getWidth() == 0) return;
    int strip = dp(STRIP), edge = dp(4), low = Math.max(bottom, keyboard);
    LayoutParams p;
    if (upright) {
      p = new LayoutParams(-1, strip, Gravity.TOP);
      p.setMargins(left + edge, top + edge, right + edge, 0);
    } else {
      p = new LayoutParams(strip, -1, Gravity.RIGHT);
      p.setMargins(0, top + edge, right, low + (keysUp ? dp(KEYS) : 0));
    }
    barScroll.setLayoutParams(p);
    // Where 更多 is, never where 关闭 is: a second tap must not end it.
    p =
        new LayoutParams(
            upright ? -2 : dp(TARGET), dp(upright ? TARGET : 64), Gravity.TOP | Gravity.RIGHT);
    p.setMargins(0, top + edge + (upright ? 0 : 5 * dp(TARGET)), right + edge, 0);
    handle.setLayoutParams(p);
    p = new LayoutParams(-1, -2, Gravity.BOTTOM);
    p.setMargins(0, 0, 0, low);
    keyBar.setLayoutParams(p);
    keyBar.setPadding(left, 0, right, 0);
    p = new LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
    p.setMargins(left + edge, 0, right + edge + (upright ? 0 : strip), low + dp(keysUp ? 60 : 12));
    warning.setLayoutParams(p);
    middle.setPadding(left, top, right, low);
    panels.setPadding(left, top, right, low);
    // The picture is drawn under all this; the area is where its edges can be brought to.
    int l = left, t = upright ? top + strip : 0, r = upright ? right : right + strip;
    float d = getResources().getDisplayMetrics().density;
    if (!keysUp && keyboard == 0)
      desk.room((getWidth() - l - r) / d, (getHeight() - t - (upright ? bottom : 0)) / d);
    int b = keysUp ? low + dp(KEYS) : upright ? bottom : 0;
    canvas.area(
        l, t, Math.max(1, getWidth() - l - r), Math.max(1, getHeight() - t - b), keysUp);
  }

  // Bars that nobody uses fade, all but a way to get them back.
  private void show(boolean on) {
    removeCallbacks(fade);
    if (!on && !mayFade()) on = true;
    if (on != controlsShown) {
      controlsShown = on;
      swap(barScroll, on, 1);
      swap(handle, !on, .7f);
    }
    if (on && mayFade()) postDelayed(fade, FADE_AFTER);
  }

  private void swap(View v, boolean on, float to) {
    v.animate().cancel();
    if (on) v.setVisibility(VISIBLE);
    v.animate()
        .alpha(on ? to : 0)
        .setDuration(220)
        .withEndAction(on ? null : () -> v.setVisibility(GONE));
  }

  private boolean mayFade() {
    AccessibilityManager m = a.getSystemService(AccessibilityManager.class);
    return !busy
        && !keysUp
        && panels.getVisibility() != VISIBLE
        && !(m.isEnabled() && m.isTouchExplorationEnabled());
  }

  // Whether the back button was used up here.
  boolean back() {
    if (panels.getVisibility() == VISIBLE) shut();
    else if (keysUp) toggleKeys();
    else if (!controlsShown) show(true);
    else return false;
    return true;
  }

  // What happens to the picture.

  void connecting(boolean again) {
    // One more try of the same: what is on screen stays as it is.
    if (again && this.again && !dozing) return;
    boolean fresh = !this.again;
    busy = true;
    this.again = again;
    setKeepScreenOn(true);
    warning.setVisibility(GONE);
    shade.setVisibility(again ? VISIBLE : GONE);
    String name = a.desktop == null ? "" : a.desktop.optString("name");
    if (again) {
      LinearLayout v = waiting(tr("正在重新连接"));
      TextView t = text(tr("画面停在断开前"), 14, SOFT, false);
      t.setGravity(Gravity.CENTER);
      t.setPadding(0, dp(6), 0, dp(14));
      v.addView(t);
      v.addView(choice(tr("现在就试"), KEY, desk::restart));
      // A quick change of paths is over before this needs to show.
      if (fresh)
        for (View w : new View[] {v, shade}) {
          w.setAlpha(0);
          w.animate().alpha(1).setStartDelay(400).setDuration(220);
        }
    } else waiting(name.isEmpty() ? tr("正在连接远程桌面…") : tr("正在连接「%s」…", name));
    tools(false);
    if (again) chip.setVisibility(VISIBLE);
    refresh();
    show(true);
  }

  // Fingers go through it to the computer: a touch may be what wakes it.
  private LinearLayout waiting(String what) {
    LinearLayout v = new LinearLayout(a);
    v.setOrientation(LinearLayout.VERTICAL);
    v.setGravity(Gravity.CENTER);
    pad(v, 28, 22);
    // The last picture may be a white window full of text.
    if (again) v.setBackground(round(SHEET, 22));
    ProgressBar p = new ProgressBar(a);
    p.setIndeterminateTintList(ColorStateList.valueOf(INK));
    v.addView(p, dp(36), dp(36));
    TextView t = text(what, 16, INK, true);
    t.setGravity(Gravity.CENTER);
    t.setMaxWidth(dp(280));
    t.setPadding(0, dp(14), 0, 0);
    t.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
    v.addView(t);
    middle.removeAllViews();
    middle.addView(v, new LayoutParams(-2, -2, Gravity.CENTER));
    dozing = false;
    return v;
  }

  // Started seconds ago, and still nothing to see.
  void asleep() {
    if (!busy || dozing) return;
    waiting(tr("还没有画面。电脑可能在休眠，轻点屏幕唤醒它"));
    dozing = true;
  }

  private boolean dozing;

  // The computer started. The first picture may still be on its way.
  void playing() {
    warning.setText(a.full() ? tr("电脑还没授予「辅助功能」权限，现在只能看，不能操作") : tr("这部手机只有查看权限"));
    warning.setVisibility(desk.mayControl && a.full() ? GONE : VISIBLE);
    if (busy && !again) waiting(tr("正在等待画面…"));
    refresh();
  }

  void pictured() {
    if (!busy) return;
    busy = again = false;
    canvas.thaw();
    clear();
    refresh();
    middle.removeAllViews();
    tools(true);
    canvas.requestFocus();
    show(true);
    if (!a.getSharedPreferences("options", 0).getBoolean("screen.guided", false)) guide();
  }

  private void clear() {
    shade.animate().cancel();
    shade.setAlpha(1);
    shade.setVisibility(GONE);
  }

  void failed(ScreenRetry.Cause cause, String detail) {
    busy = true;
    again = false;
    setKeepScreenOn(false);
    if (keysUp) toggleKeys();
    shut();
    warning.setVisibility(GONE);
    clear();
    shade.setVisibility(VISIBLE);
    LinearLayout v = new LinearLayout(a);
    v.setOrientation(LinearLayout.VERTICAL);
    v.setGravity(Gravity.CENTER_HORIZONTAL);
    pad(v, 24, 20);
    v.addView(mark(R.drawable.ic_desktop, SOFT), dp(40), dp(40));
    String[] words = ScreenRetry.words(cause);
    TextView t = text(words[0], 20, INK, true);
    t.setGravity(Gravity.CENTER);
    t.setPadding(0, dp(12), 0, dp(8));
    heading(t);
    t.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
    v.addView(t);
    t = text(words[1], 15, SOFT, false);
    t.setLineSpacing(dp(3), 1);
    t.setGravity(Gravity.CENTER);
    v.addView(t);
    if (!detail.isEmpty() && !ScreenRetry.explains(cause)) {
      t = text(detail, 13, SOFT, false);
      t.setGravity(Gravity.CENTER);
      t.setPadding(0, dp(8), 0, 0);
      v.addView(t);
    }
    if (words.length > 2) {
      LinearLayout steps = new LinearLayout(a);
      steps.setOrientation(LinearLayout.VERTICAL);
      steps.setBackground(round(0xff1f1f1f, 16));
      pad(steps, 0, 8);
      for (int i = 2; i < words.length; i++) pair(steps, "" + (i - 1), words[i], 24);
      LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
      p.topMargin = dp(18);
      v.addView(steps, p);
    }
    LinearLayout row = new LinearLayout(a);
    row.setPadding(0, dp(18), 0, 0);
    row.setGravity(Gravity.CENTER);
    boolean smaller =
        cause == ScreenRetry.Cause.DECODER && !desk.options.quality().equals(ScreenOptions.SAVER);
    row.addView(
        choice(tr("关闭"), KEY, desk::close), new LinearLayout.LayoutParams(0, -1, 1));
    row.addView(new Space(a), dp(12), 1);
    row.addView(
        choice(
            smaller ? tr("换成省流量画质") : tr("重试"),
            INK,
            () -> {
              if (smaller) desk.quality(ScreenOptions.SAVER);
              else desk.restart();
            }),
        new LinearLayout.LayoutParams(0, -1, 1));
    v.addView(row, -1, -2);
    centre(v);
    tools(false);
    show(true);
  }

  private void centre(View v) {
    middle.removeAllViews();
    ScrollView s = new ScrollView(a);
    s.addView(v);
    middle.addView(
        s, new LayoutParams(Math.min(dp(380), room() - dp(32)), -2, Gravity.CENTER));
  }

  private int room() {
    int w = getWidth() == 0 ? getResources().getDisplayMetrics().widthPixels : getWidth();
    return w - left - right;
  }

  // Closing always works, the rest needs a picture.
  private void tools(boolean on) {
    for (View v : new View[] {fit, more, chip}) v.setVisibility(on ? VISIBLE : GONE);
    for (View v : new View[] {mode, typing}) v.setVisibility(on && a.full() ? VISIBLE : GONE);
  }

  // Every second while playing.
  void refresh() {
    String now = status();
    if (!now.contentEquals(word.getText())) {
      word.setText(now);
      for (ImageView v : signs) sign(v);
      chip.setContentDescription(tr("连接状态") + ", " + now);
      handle.setContentDescription(tr("显示工具") + ", " + now);
    }
    if (live != null) live.run();
  }

  private String status() {
    return again
        ? tr("重连中")
        : desk.stuck() ? tr("画面卡住") : desk.slow() ? tr("较慢") : tr("流畅");
  }

  private void sign(ImageView v) {
    boolean slow = desk.slow(), broken = again || desk.stuck();
    v.setImageResource(
        broken
            ? R.drawable.ic_screen_retry
            : slow ? R.drawable.ic_screen_slow : R.drawable.ic_screen_good);
    v.setColorFilter(broken ? ORANGE : slow ? AMBER : GREEN);
  }

  void fitChanged() {
    boolean whole = canvas.touch.whole;
    fit.setImageResource(whole ? R.drawable.ic_screen_fill : R.drawable.ic_screen_whole);
    fit.setContentDescription(whole ? tr("放大铺满") : tr("显示整个屏幕"));
  }

  private void toggleMode() {
    desk.trackpad(!desk.options.trackpad());
    modeChanged();
    a.toast(desk.options.trackpad() ? tr("触控板模式") : tr("直触模式"));
  }

  private void modeChanged() {
    boolean pad = desk.options.trackpad();
    mode.setImageResource(pad ? R.drawable.ic_screen_pointer : R.drawable.ic_screen_touch);
    mode.setContentDescription(pad ? tr("触控板模式") : tr("直触模式"));
  }

  // The keyboard, and the bar of keys it lacks.

  private void toggleKeys() {
    boolean on = !keysUp;
    awaiting = on;
    canvas.keyboard(on);
    keysShown(on);
    // Some keyboards take their time; one that never comes takes the bar with it.
    if (on)
      postDelayed(
          () -> {
            if (!awaiting) return;
            awaiting = false;
            if (keyboard == 0 && !canvas.hardwareKeyboard()) keysShown(false);
          },
          2000);
  }

  private void keysShown(boolean on) {
    if (on == keysUp) return;
    keysUp = on;
    keyBar.setVisibility(on ? VISIBLE : GONE);
    lit(typing, on);
    if (!on) {
      desk.keys.held = 0;
      modifiersChanged();
    }
    arrange();
    show(true);
  }

  // Command, control, option and shift, in the order of the bar.
  private static final int[] MODIFIERS = {
    ScreenKeys.COMMAND, ScreenKeys.CONTROL, ScreenKeys.OPTION, ScreenKeys.SHIFT
  };

  // A held modifier turns white, and the keyboard into one of plain letters.
  void modifiersChanged() {
    int held = desk.keys.held;
    if (held == shownHeld) return;
    boolean other = (shownHeld != 0) != (held != 0);
    shownHeld = held;
    for (int i = 0; i < MODIFIERS.length; i++) dress((TextView) keyRow.getChildAt(i), i);
    // Not from inside the input method's own call.
    if (other) post(canvas::modifiersChanged);
  }

  private void dress(TextView v, int i) {
    boolean on = (desk.keys.held & MODIFIERS[i]) != 0;
    v.setTextColor(on ? Color.BLACK : INK);
    v.setSelected(on);
    v.setBackground(cap(on ? INK : KEY));
  }

  private void fillKeys() {
    keyRow.removeAllViews();
    String[] signs = {"⌘", "⌃", "⌥", "⇧"}, names = {"Command", "Control", "Option", "Shift"};
    for (int i = 0; i < MODIFIERS.length; i++) {
      int bit = MODIFIERS[i];
      TextView v =
          key(
              signs[i],
              names[i],
              () -> {
                desk.keys.toggle(bit);
                modifiersChanged();
              });
      dress(v, i);
      keyRow.addView(v);
    }
    press("Esc", "Escape", ScreenKeys.ESCAPE, false);
    press("Tab", "Tab", ScreenKeys.TAB, false);
    press("←", tr("左"), ScreenKeys.LEFT, true);
    press("↑", tr("上"), ScreenKeys.UP, true);
    press("↓", tr("下"), ScreenKeys.DOWN, true);
    press("→", tr("右"), ScreenKeys.RIGHT, true);
    press("⌦", tr("向前删除"), ScreenKeys.FORWARD_DELETE, true);
    press("Home", "Home", ScreenKeys.HOME, false);
    press("End", "End", ScreenKeys.END, false);
    press("PgUp", tr("上一页"), ScreenKeys.PAGE_UP, true);
    press("PgDn", tr("下一页"), ScreenKeys.PAGE_DOWN, true);
    TextView fn =
        key(
            functions ? "F1–12 ‹" : "F1–12 ›",
            tr("F1 到 F12"),
            () -> {
              functions = !functions;
              fillKeys();
            });
    fn.setTextColor(functions ? Color.BLACK : INK);
    fn.setSelected(functions);
    fn.setBackground(cap(functions ? INK : KEY));
    keyRow.addView(fn);
    if (functions)
      for (int i = 0; i < 12; i++) press("F" + (i + 1), "F" + (i + 1), ScreenKeys.F[i], false);
  }

  private void press(String label, String name, int code, boolean repeats) {
    TextView v = key(label, name, () -> desk.type(desk.keys.press(code)));
    keyRow.addView(v);
    if (!repeats) return;
    // Held down it goes on, as on a keyboard.
    Runnable[] again = new Runnable[1];
    again[0] =
        () -> {
          if (!v.isPressed() || !v.isAttachedToWindow()) return;
          desk.type(desk.keys.press(code));
          v.postDelayed(again[0], 70);
        };
    v.setOnLongClickListener(
        x -> {
          again[0].run();
          return true;
        });
  }

  // Sheets over the picture: from below on an upright phone, at the side of one held sideways.

  private LinearLayout sheet(String title) {
    TextView t = text(title, 18, INK, true);
    pad(t, 20, 10);
    heading(t);
    return sheet(
        title,
        t,
        0x80000000,
        upright
            ? Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL
            : Gravity.RIGHT | Gravity.CENTER_VERTICAL);
  }

  private LinearLayout sheet(String title, View top, int dim, int where) {
    panels.removeAllViews();
    live = null;
    View behind = new View(a);
    behind.setBackgroundColor(dim);
    behind.setOnClickListener(v -> shut());
    behind.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
    // Over the insets too.
    LayoutParams p = new LayoutParams(-1, -1);
    p.setMargins(
        -panels.getPaddingLeft(),
        -panels.getPaddingTop(),
        -panels.getPaddingRight(),
        -panels.getPaddingBottom());
    panels.addView(behind, p);
    LinearLayout v = new LinearLayout(a);
    v.setOrientation(LinearLayout.VERTICAL);
    v.setPadding(0, dp(10), 0, dp(10));
    v.addView(top, -1, -2);
    ScrollView s = new ScrollView(a);
    s.setBackground(round(SHEET, 20));
    s.setClipToOutline(true);
    s.setClickable(true);
    s.addView(v);
    p =
        new LayoutParams(
            Math.min(dp(upright ? 480 : 360), room() - dp(16)),
            -2,
            where);
    // From the top it hangs below the controls.
    boolean hangs = upright && (where & Gravity.VERTICAL_GRAVITY_MASK) == Gravity.TOP;
    p.setMargins(dp(8), dp(hangs ? STRIP + 8 : 8), dp(8), dp(8));
    panels.addView(s, p);
    panels.setVisibility(VISIBLE);
    if (Build.VERSION.SDK_INT >= 28) s.setAccessibilityPaneTitle(title);
    show(true);
    return v;
  }

  private void shut() {
    live = null;
    panels.removeAllViews();
    panels.setVisibility(GONE);
    show(true);
  }

  private void head(LinearLayout v, String title) {
    TextView t = text(title, 13, FAINT, true);
    t.setPadding(dp(20), dp(14), dp(20), dp(4));
    heading(t);
    v.addView(t);
  }

  private void row(
      LinearLayout v, int icon, String title, String about, boolean chosen, Runnable r) {
    LinearLayout row = new LinearLayout(a);
    row.setGravity(Gravity.CENTER_VERTICAL);
    row.setMinimumHeight(dp(52));
    pad(row, 20, 8);
    if (icon != 0) {
      LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(dp(22), dp(22));
      p.setMarginEnd(dp(16));
      row.addView(mark(icon, SOFT), p);
    }
    LinearLayout words = new LinearLayout(a);
    words.setOrientation(LinearLayout.VERTICAL);
    words.addView(text(title, 16, INK, false));
    if (!about.isEmpty()) {
      TextView t = text(about, 13, FAINT, false);
      t.setPadding(0, dp(3), 0, 0);
      words.addView(t);
    }
    row.addView(words, new LinearLayout.LayoutParams(0, -2, 1));
    if (chosen) row.addView(mark(R.drawable.ic_screen_check, INK), dp(22), dp(22));
    row.setBackground(
        new RippleDrawable(
            ColorStateList.valueOf(0x40ffffff), null, new ColorDrawable(Color.WHITE)));
    row.setContentDescription(
        title + (about.isEmpty() ? "" : ", " + about) + (chosen ? ", " + tr("已选") : ""));
    button(
        row,
        () -> {
          shut();
          r.run();
        });
    v.addView(row, -1, -2);
  }

  private void rule(LinearLayout v) {
    View line = new View(a);
    line.setBackgroundColor(EDGE);
    LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, 1);
    p.setMargins(dp(20), dp(8), dp(20), dp(8));
    v.addView(line, p);
  }

  private ImageView mark(int icon, int color) {
    ImageView i = new ImageView(a);
    i.setImageResource(icon);
    i.setColorFilter(color);
    return i;
  }

  private void menu() {
    LinearLayout v = sheet(tr("更多"));
    if (desk.displays.length() > 1) {
      head(v, tr("显示器"));
      for (int i = 0; i < desk.displays.length(); i++) {
        JSONObject d = desk.displays.optJSONObject(i);
        if (d == null) continue;
        long id = d.optLong("id");
        row(
            v,
            R.drawable.ic_desktop,
            d.optString("name"),
            d.optInt("width") + " × " + d.optInt("height"),
            id == desk.display && desk.only == 0,
            () -> desk.display(id));
      }
    }
    if (desk.canWindow && a.full())
      row(
          v,
          R.drawable.ic_screen_window,
          desk.only == 0 ? tr("看单个窗口…") : tr("换个窗口或看整个屏幕…"),
          "",
          false,
          this::windows);
    if ((desk.only == 0 ? desk.canFit : desk.canWindow) && a.full()) {
      boolean on = desk.options.fit();
      row(
          v,
          R.drawable.ic_screen_phone,
          tr("适配手机屏幕"),
          on ? tr("已打开") : tr("已关闭"),
          false,
          () -> desk.fit(!on));
    }
    boolean wanted = desk.options.sound(), taken = wanted && !desk.player.sounding();
    row(
        v,
        wanted && !taken ? R.drawable.ic_screen_sound : R.drawable.ic_screen_mute,
        tr("声音"),
        taken ? tr("声音正被通话或其他应用占用") : wanted ? tr("已打开") : tr("已关闭"),
        false,
        () -> desk.sound(!wanted || taken));
    head(v, tr("画质"));
    for (String q : ScreenOptions.QUALITIES)
      row(
          v,
          0,
          ScreenOptions.label(q),
          ScreenOptions.about(q),
          q.equals(desk.options.quality()),
          () -> desk.quality(q));
    if (desk.clipboard && a.full()) {
      rule(v);
      row(v, R.drawable.ic_copy, tr("复制电脑剪贴板"), "", false, desk::copyFromComputer);
      row(v, R.drawable.ic_screen_paste, tr("粘贴到电脑"), "", false, desk::pasteToComputer);
    }
    rule(v);
    row(v, R.drawable.ic_screen_info, tr("连接信息"), "", false, this::info);
    row(v, R.drawable.ic_screen_touch, tr("手势说明"), "", false, this::guide);
  }

  // The computer's windows, to see one alone.
  private void windows() {
    LinearLayout v = sheet(tr("看哪个窗口"));
    row(v, R.drawable.ic_desktop, tr("整个屏幕"), "", desk.only == 0, () -> desk.watch(0));
    ProgressBar p = new ProgressBar(a);
    p.setIndeterminateTintList(ColorStateList.valueOf(INK));
    LinearLayout.LayoutParams small = new LinearLayout.LayoutParams(dp(28), dp(28));
    small.gravity = Gravity.CENTER_HORIZONTAL;
    small.setMargins(0, dp(16), 0, dp(16));
    v.addView(p, small);
    desk.windows(
        list -> {
          if (!v.isAttachedToWindow()) return;
          if (list == null) {
            shut();
            return;
          }
          v.removeView(p);
          for (int i = 0; i < list.length(); i++) {
            JSONObject w = list.optJSONObject(i);
            if (w == null) continue;
            long id = w.optLong("id");
            String app = w.optString("app"), title = w.optString("title");
            boolean named = !title.isEmpty() && !title.equals(app);
            row(
                v,
                R.drawable.ic_screen_window,
                named ? title : app,
                named ? app : "",
                id == desk.only,
                () -> desk.watch(id));
          }
          if (list.length() == 0) {
            TextView none = text(tr("电脑上现在没有打开的窗口"), 14, FAINT, false);
            pad(none, 20, 14);
            v.addView(none);
          }
        });
  }

  private void shortcuts() {
    LinearLayout v = sheet(tr("快捷键"));
    String[] names = ScreenKeys.shortcuts();
    for (int i = 0; i < names.length; i++) {
      int[] k = ScreenKeys.SHORTCUTS[i];
      row(
          v,
          0,
          names[i],
          ScreenKeys.SHORTCUT_KEYS[i],
          false,
          () -> desk.type(desk.keys.press(k[0], k[1])));
    }
  }

  // Under the sign it explains, and the picture stays in sight beside it.
  private void info() {
    LinearLayout top = new LinearLayout(a);
    top.setGravity(Gravity.CENTER_VERTICAL);
    top.setPadding(dp(20), 0, dp(8), 0);
    ImageView sign = mark(R.drawable.ic_screen_good, GREEN);
    top.addView(sign, dp(22), dp(22));
    TextView now = text(status(), 17, INK, true);
    now.setPadding(dp(10), 0, 0, 0);
    heading(now);
    top.addView(now, new LinearLayout.LayoutParams(0, -2, 1));
    ImageView x = mark(R.drawable.ic_screen_close, SOFT);
    pad(x, 15, 15);
    x.setContentDescription(tr("关闭连接信息"));
    button(x, this::shut);
    top.addView(x, dp(TARGET), dp(TARGET));
    LinearLayout v =
        sheet(
            tr("连接信息"),
            top,
            0,
            upright ? Gravity.TOP | Gravity.CENTER_HORIZONTAL : Gravity.TOP | Gravity.LEFT);

    LinearLayout slow = new LinearLayout(a);
    slow.setOrientation(LinearLayout.VERTICAL);
    pad(slow, 20, 4);
    slow.addView(text(tr("网络跟不上画面，操作会有延迟。"), 14, SOFT, false));
    if (!desk.options.quality().equals(ScreenOptions.SAVER)) {
      LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
      p.setMargins(0, dp(10), 0, dp(6));
      slow.addView(
          choice(
              tr("换成省流量画质"),
              INK,
              () -> {
                shut();
                desk.quality(ScreenOptions.SAVER);
              }),
          p);
    }
    v.addView(slow, -1, -2);

    String[][] rows = desk.details();
    TextView[] values = new TextView[rows.length];
    LinearLayout rest = new LinearLayout(a);
    rest.setOrientation(LinearLayout.VERTICAL);
    rest.setVisibility(GONE);
    for (int i = 0; i < rows.length; i++)
      values[i] = fact(i < RemoteDesktop.PLAIN_DETAILS ? v : rest, rows[i][0], rows[i][1]);
    rule(v);
    LinearLayout fold = new LinearLayout(a);
    fold.setGravity(Gravity.CENTER_VERTICAL);
    fold.setMinimumHeight(dp(TARGET));
    pad(fold, 20, 0);
    fold.addView(
        text(tr("排查用的细节"), 14, SOFT, false), new LinearLayout.LayoutParams(0, -2, 1));
    ImageView point = mark(R.drawable.ic_chevron, SOFT);
    point.setRotation(DOWN);
    fold.addView(point, dp(18), dp(18));
    fold.setContentDescription(tr("排查用的细节") + ", " + tr("已收起"));
    button(
        fold,
        () -> {
          boolean open = rest.getVisibility() != VISIBLE;
          rest.setVisibility(open ? VISIBLE : GONE);
          point.setRotation(open ? UP : DOWN);
          fold.setContentDescription(
              tr("排查用的细节") + ", " + (open ? tr("已展开") : tr("已收起")));
        });
    v.addView(fold, -1, -2);
    v.addView(rest, -1, -2);
    live =
        () -> {
          sign(sign);
          now.setText(status());
          slow.setVisibility(!again && desk.slow() ? VISIBLE : GONE);
          String[][] fresh = desk.details();
          for (int i = 0; i < fresh.length; i++) values[i].setText(fresh[i][1]);
        };
    live.run();
  }

  // A name, and its value at the other end of the line.
  private TextView fact(LinearLayout v, String name, String value) {
    LinearLayout row = new LinearLayout(a);
    pad(row, 20, 6);
    row.addView(text(name, 14, SOFT, false));
    TextView t = text(value, 14, INK, false);
    t.setGravity(Gravity.END);
    t.setPadding(dp(16), 0, 0, 0);
    t.setFontFeatureSettings("tnum");
    row.addView(t, new LinearLayout.LayoutParams(0, -2, 1));
    v.addView(row, -1, -2);
    return t;
  }

  private TextView pair(LinearLayout v, String name, String value, int width) {
    LinearLayout row = new LinearLayout(a);
    pad(row, 20, 7);
    row.addView(text(name, 14, SOFT, true), dp(width), -2);
    TextView t = text(value, 14, INK, false);
    t.setLineSpacing(dp(2), 1);
    row.addView(t, new LinearLayout.LayoutParams(0, -2, 1));
    v.addView(row, -1, -2);
    return t;
  }

  // Once by itself, then from the menu.
  private void guide() {
    a.getSharedPreferences("options", 0).edit().putBoolean("screen.guided", true).apply();
    boolean pad = desk.options.trackpad();
    LinearLayout v = sheet(pad ? tr("触控板模式") : tr("直触模式"));
    pair(v, tr("轻点"), pad ? tr("在指针处单击，连点两下是双击") : tr("单击，连点两下是双击"), 84);
    pair(v, tr("单指滑动"), pad ? tr("移动指针") : tr("滚动页面；画面放大后左右移动画面"), 84);
    pair(v, tr("双指滑动"), tr("滚动页面"), 84);
    pair(v, tr("双指捏合"), tr("放大、缩小画面"), 84);
    pair(v, tr("长按"), tr("右键，按住再移动是拖拽"), 84);
    pair(v, tr("双指轻点"), tr("右键"), 84);
    pair(v, tr("控制按钮"), tr("几秒后淡出，点角上的状态图标或按返回键再显示"), 84);
    LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
    p.setMargins(dp(20), dp(12), dp(20), dp(8));
    v.addView(choice(tr("知道了"), INK, this::shut), p);
  }
}
