package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.content.res.ColorStateList;
import android.graphics.*;
import android.graphics.drawable.*;
import android.os.Build;
import android.os.SystemClock;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.*;
import android.view.accessibility.*;
import android.widget.*;
import java.util.Collections;
import org.json.JSONObject;

// The control strip is always outside the remote input area. The close
// button stays fixed even when the other controls need to scroll.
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
  // The 30 dp faces sit inside larger, non-overlapping touch targets.
  private static final int TARGET = 40, STRIP = 44, KEYS = 44, INSET = (TARGET - 30) / 2;
  static final int MOUSE_ROW = 48;
  // Turns of the chevron, which points right.
  private static final int DOWN = 90, UP = -90;

  private final RemoteDesktop desk;
  private final MainActivity a;
  final RemoteDesktopCanvas canvas;
  private final View shade;
  private final FrameLayout middle, panels;
  private final LinearLayout bars, keyBar, keyRow, mouseButtons, clicks;
  private final LinearLayout apps, appIcons;
  private final TextView switcher, previous;
  private long nextApps;
  private int appRequest;
  private final HorizontalScrollView slide;
  private final ScrollView barScroll;
  private final ImageView close, display, fit, mode, typing, more, statusIcon;
  private final LinearLayout chip;
  private final TextView word, warning, composing, sideShortcuts, all, hideKeys, restorePad;
  private String keyLayout = "general";
  private int quickCount;
  private int left, top, right, bottom, keyboard, shownHeld;
  private boolean upright = true, keysUp, functions, busy = true, awaiting, padHidden;
  // Reconnecting, over the last picture.
  private boolean again;
  // Keeps an open sheet up to date.
  private Runnable live;

  RemoteDesktopStage(RemoteDesktop desk) {
    super(desk.a);
    this.desk = desk;
    a = desk.a;
    setBackgroundColor(Color.BLACK);
    canvas = new RemoteDesktopCanvas(desk);
    canvas.touch.trackpad = !desk.previewing() && desk.options.trackpad();
    canvas.setContentDescription(tr("电脑画面"));
    addView(canvas, -1, -1);
    shade = new View(a);
    shade.setBackgroundColor(0x99000000);
    addView(shade, -1, -1);

    warning = text("", 13, Color.BLACK, false);
    warning.setGravity(Gravity.CENTER);
    warning.setOnClickListener(v -> { if (desk.inputStalled) desk.restart(); });
    pad(warning, 14, 7);
    warning.setBackground(round(0xf0ffd60a, 16));
    warning.setVisibility(GONE);
    addView(warning, new LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL));

    bars = new LinearLayout(a);
    close = control(R.drawable.ic_screen_close, tr("关闭远程桌面"), desk::close);
    word = text("", 13, SOFT, false);
    word.setFontFeatureSettings("tnum");
    word.setSingleLine(true);
    word.setEllipsize(TextUtils.TruncateAt.END);
    statusIcon = mark(R.drawable.ic_screen_good, GREEN);
    chip = pill(this::info);
    LinearLayout.LayoutParams after = new LinearLayout.LayoutParams(-2, -2);
    after.setMarginStart(dp(6));
    chip.addView(word, after);
    display = control(R.drawable.ic_screen_window, tr("显示与窗口"), this::windows);
    fit = control(R.drawable.ic_screen_fill, "", canvas::toggleFit);
    mode = control(R.drawable.ic_screen_touch, "", this::toggleMode);
    typing = control(R.drawable.ic_screen_keyboard, tr("键盘"), this::toggleKeys);
    sideShortcuts = text("⌘", 15, INK, true);
    sideShortcuts.setGravity(Gravity.CENTER);
    sideShortcuts.setBackground(pressable(new InsetDrawable(edged(GLASS), dp(INSET))));
    sideShortcuts.setContentDescription(tr("快捷键"));
    sideShortcuts.setLayoutParams(new LinearLayout.LayoutParams(dp(TARGET), dp(TARGET)));
    button(sideShortcuts, this::shortcuts);
    more = control(R.drawable.ic_screen_more, tr("更多"), this::menu);
    barScroll = new ScrollView(a);
    barScroll.setVerticalScrollBarEnabled(false);
    barScroll.addView(bars, -1, -2);
    addView(barScroll);
    addView(close);

    apps = new LinearLayout(a);
    apps.setOrientation(LinearLayout.VERTICAL);
    LinearLayout appHeading = new LinearLayout(a);
    switcher = key(tr("切换应用"), tr("切换应用"), this::switchApps);
    previous = key("↶ " + tr("上个应用"), tr("上个应用"), () -> desk.focusWindow(0));
    for (TextView action : new TextView[] {switcher, previous})
      action.setBackground(pressable(new ColorDrawable(Color.BLACK)));
    previous.setTextColor(SOFT);
    appHeading.addView(switcher);
    appHeading.addView(new Space(a), new LinearLayout.LayoutParams(0, 1, 1));
    appHeading.addView(previous);
    apps.addView(appHeading, -1, dp(44));
    HorizontalScrollView scroller = new HorizontalScrollView(a);
    scroller.setHorizontalScrollBarEnabled(false);
    appIcons = new LinearLayout(a);
    scroller.addView(appIcons, -2, -1);
    apps.addView(scroller, -1, dp(68));
    apps.setVisibility(GONE);
    addView(apps);

    keyBar = new LinearLayout(a);
    keyBar.setOrientation(LinearLayout.VERTICAL);
    mouseButtons = new LinearLayout(a);
    mouseButtons.setGravity(Gravity.CENTER);
    mouseButtons.setPadding(dp(10), 0, dp(10), 0);
    ImageView collapse = mark(R.drawable.ic_chevron, SOFT);
    collapse.setRotation(DOWN);
    pad(collapse, 12, 12);
    collapse.setContentDescription(tr("收起触控板"));
    button(collapse, () -> setPadHidden(true));
    mouseButtons.addView(collapse, dp(TARGET), dp(TARGET));
    clicks = new LinearLayout(a);
    clicks.setGravity(Gravity.CENTER_VERTICAL);
    clicks.setBackground(new InsetDrawable(round(0x12ffffff, 15), 0, dp(5), 0, dp(5)));
    clicks.setPadding(0, 0, 0, 0);
    mouseButton(clicks, tr("左键"), ScreenTouch.PointerButton.LEFT);
    mouseButton(clicks, tr("双击"), ScreenTouch.PointerButton.DOUBLE);
    mouseButton(clicks, tr("右键"), ScreenTouch.PointerButton.RIGHT);
    mouseButtons.addView(clicks, new LinearLayout.LayoutParams(0, dp(TARGET), 1));
    mouseButtons.addView(new Space(a), dp(TARGET), 1);
    keyBar.addView(mouseButtons, -1, dp(MOUSE_ROW));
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
    line.setBackgroundColor(Color.BLACK);
    line.setGravity(Gravity.CENTER_VERTICAL);
    restorePad = key("⌃ " + tr("触控板"), tr("展开触控板"), () -> setPadHidden(false));
    line.addView(restorePad);
    slide = new HorizontalScrollView(a);
    slide.setHorizontalScrollBarEnabled(false);
    slide.setFocusable(false);
    // Keys go on past the edge.
    slide.setHorizontalFadingEdgeEnabled(true);
    slide.setFadingEdgeLength(dp(20));
    keyRow = new LinearLayout(a);
    slide.addView(keyRow);
    line.addView(slide, new LinearLayout.LayoutParams(0, dp(TARGET), 1));
    View split = new View(a);
    split.setBackgroundColor(EDGE);
    line.addView(split, 1, dp(20));
    all = key(tr("快捷键") + " ⌃", tr("快捷键"), this::shortcuts);
    all.setBackground(pressable(new ColorDrawable(Color.BLACK)));
    line.addView(all);
    hideKeys = key("⌄", tr("收起键盘"), this::toggleKeys);
    line.addView(hideKeys);
    LinearLayout.LayoutParams under = new LinearLayout.LayoutParams(-1, dp(KEYS));
    under.setMargins(dp(8), 0, dp(8), 0);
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
    if (desk.previewing()) {
      close.setVisibility(GONE);
      barScroll.setVisibility(GONE);
      canvas.setFocusable(false);
    }
    fillKeys();
    fitChanged();
    modeChanged();
  }

  void expanded() {
    close.setVisibility(VISIBLE);
    barScroll.setVisibility(VISIBLE);
    canvas.setFocusableInTouchMode(true);
    canvas.trackpad(desk.mayControl && desk.options.trackpad());
    requestLayout();
  }

  @Override
  public boolean dispatchTouchEvent(MotionEvent event) {
    return desk.previewing() || super.dispatchTouchEvent(event);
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
    v.setOnClickListener(x -> r.run());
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
    return pressable(new InsetDrawable(round(color, 9), dp(3), dp(4), dp(3), dp(4)));
  }

  private ImageView control(int icon, String name, Runnable r) {
    ImageView v = new ImageView(a);
    v.setImageResource(icon);
    v.setScaleType(ImageView.ScaleType.FIT_CENTER);
    lit(v, false);
    v.setContentDescription(name);
    v.setLayoutParams(new LinearLayout.LayoutParams(dp(TARGET), dp(TARGET)));
    button(v, r);
    return v;
  }

  // How the link does, as a sign beside something else.
  private LinearLayout pill(Runnable r) {
    LinearLayout v = new LinearLayout(a);
    v.setGravity(Gravity.CENTER);
    v.setMinimumWidth(dp(TARGET));
    v.setMinimumHeight(dp(TARGET));
    v.setBackground(pressable(new InsetDrawable(edged(GLASS), 0, dp(INSET), 0, dp(INSET))));
    pad(v, 11, 0);
    v.addView(statusIcon, dp(6), dp(6));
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
    v.setBackground(pressable(new InsetDrawable(edged(on ? INK : GLASS), dp(INSET))));
    pad(v, 11, 11);
    v.setColorFilter(on ? Color.BLACK : INK);
    v.setSelected(on);
  }

  private TextView key(String label, String name, Runnable r) {
    TextView t = text(label, 13, INK, true);
    // The bar has a fixed height; larger letters than this would not fit it.
    t.setTextSize(
        TypedValue.COMPLEX_UNIT_DIP,
        13 * Math.min(1.35f, getResources().getConfiguration().fontScale));
    t.setSingleLine(true);
    t.setGravity(Gravity.CENTER);
    t.setMinWidth(dp(TARGET));
    t.setBackground(cap(GLASS));
    pad(t, 11, 0);
    t.setContentDescription(name);
    t.setLayoutParams(new LinearLayout.LayoutParams(-2, dp(TARGET)));
    button(t, r);
    return t;
  }

  private void mouseButton(LinearLayout row, String title, ScreenTouch.PointerButton action) {
    if (row.getChildCount() > 0) {
      View divider = new View(a);
      divider.setBackgroundColor(EDGE);
      row.addView(divider, 1, dp(14));
    }
    TextView v = text(title, 12, SOFT, true);
    v.setMaxLines(1);
    v.setEllipsize(TextUtils.TruncateAt.END);
    v.setAutoSizeTextTypeUniformWithConfiguration(9, 13, 1, TypedValue.COMPLEX_UNIT_DIP);
    v.setGravity(Gravity.CENTER);
    v.setBackground(pressable(new ColorDrawable(Color.TRANSPARENT)));
    pad(v, 3, 0);
    button(v, () -> canvas.press(action));
    row.addView(v, new LinearLayout.LayoutParams(0, dp(TARGET), 1));
  }

  private void setPadHidden(boolean hidden) {
    padHidden = hidden;
    arrange();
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
    if (desk.previewing()) return in;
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
    if (chip.getParent() != null) ((ViewGroup) chip.getParent()).removeView(chip);
    // Sideways there is room for the sign only.
    word.setVisibility(upright ? VISIBLE : GONE);
    if (!upright) bars.addView(chip, dp(TARGET), dp(TARGET));
    else {
      FrameLayout room = new FrameLayout(a);
      LayoutParams p = new LayoutParams(-2, -2, Gravity.CENTER);
      p.setMargins(dp(4), 0, dp(4), 0);
      room.addView(chip, p);
      bars.addView(room, new LinearLayout.LayoutParams(0, -2, 1));
    }
    for (View v : new View[] {display, fit, mode, typing, sideShortcuts, more}) bars.addView(v);
  }

  void arrange() {
    if (getWidth() == 0) return;
    if (desk.previewing()) {
      canvas.area(0, 0, getWidth(), getHeight(), false, 0, 0);
      return;
    }
    int strip = dp(STRIP), edge = dp((STRIP - TARGET) / 2), low = Math.max(bottom, keyboard);
    int gutter = upright ? dp(10) : edge;
    LayoutParams p;
    p = new LayoutParams(dp(TARGET), dp(TARGET), Gravity.TOP | (upright ? Gravity.LEFT : Gravity.RIGHT));
    p.setMargins(left + gutter, top + edge, right + gutter, 0);
    close.setLayoutParams(p);
    if (upright) {
      p = new LayoutParams(-1, dp(TARGET), Gravity.TOP);
      p.setMargins(left + gutter + dp(TARGET), top + edge, right + gutter, 0);
    } else {
      p = new LayoutParams(strip, -1, Gravity.RIGHT);
      p.setMargins(0, top + edge + dp(TARGET), right, low + (keysUp ? dp(KEYS) : 0));
    }
    barScroll.setLayoutParams(p);
    p = new LayoutParams(-1, -2, Gravity.BOTTOM);
    p.setMargins(0, 0, 0, low);
    keyBar.setLayoutParams(p);
    keyBar.setPadding(left, 0, right, 0);
    middle.setPadding(left, top, right, low);
    panels.setPadding(left, top, right, low);
    // The picture is drawn under all this; the area is where its edges can be brought to.
    int l = left, t = upright ? top + strip : 0, r = upright ? right : right + strip;
    float d = getResources().getDisplayMetrics().density;
    boolean input = a.full() && desk.mayControl;
    boolean actions = upright && input && !keysUp;
    int h = getHeight() - t - (upright ? bottom : 0);
    boolean canShowPad = actions && canvas.touch.trackpad && h + strip >= dp(400);
    int padHeight = canShowPad && !padHidden ? dp(ScreenTouch.trackpadHeight((h + strip) / d)) : 0;
    int reserved = actions ? dp(KEYS) + (padHeight > 0 ? dp(MOUSE_ROW) : 0) : 0;
    boolean showApps = !busy && actions && desk.offersSwitcher() && !desk.options.fit(0)
        && canvas.touch.contentW > 0 && h - reserved - padHeight - dp(120) >=
           (getWidth() - l - r) * canvas.touch.contentH / canvas.touch.contentW;
    int appsHeight = showApps ? dp(120) : 0;
    p = new LayoutParams(-1, appsHeight, Gravity.BOTTOM);
    p.setMargins(l + dp(10), 0, r + dp(10), low + reserved + padHeight);
    apps.setLayoutParams(p);
    if (showApps != (apps.getVisibility() == VISIBLE)) {
      apps.setVisibility(showApps ? VISIBLE : GONE);
      appRequest++;
      appIcons.removeAllViews();
      fillKeys();
      if (showApps) refreshApps();
    }
    p = new LayoutParams(-2, -2, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
    p.setMargins(left + edge, 0, right + edge + (upright ? 0 : strip), low + dp(12) + (keysUp ? dp(KEYS) : reserved));
    warning.setLayoutParams(p);
    keyBar.setVisibility(keysUp || actions && !busy ? VISIBLE : GONE);
    sideShortcuts.setVisibility(!upright && !keysUp && !busy && input ? VISIBLE : GONE);
    enableInput(!busy && input && !desk.inputStalled && !desk.focusing);
    hideKeys.setVisibility(keysUp ? VISIBLE : GONE);
    mouseButtons.setVisibility(padHeight > 0 ? VISIBLE : GONE);
    restorePad.setVisibility(canShowPad && padHidden ? VISIBLE : GONE);
    if (!keysUp && keyboard == 0) {
      desk.room((getWidth() - l - r) / d, (h - reserved - padHeight) / d);
    }
    boolean compact = upright && room() < dp(310) && display.getVisibility() == VISIBLE;
    fit.setVisibility(!busy && !compact ? VISIBLE : GONE);
    word.setVisibility(upright && room() >= dp(370) ? VISIBLE : GONE);
    int b = keysUp ? low + dp(KEYS) : upright ? bottom + reserved : 0;
    canvas.area(
        l, t, Math.max(1, getWidth() - l - r), Math.max(1, getHeight() - t - b), keysUp, padHeight, appsHeight);
  }

  // Keep the familiar layout while waiting for acknowledgement. The
  // keyboard can still be dismissed and the pad can still be collapsed.
  private void enableInput(boolean active) {
    for (LinearLayout row : new LinearLayout[] {clicks, keyRow, appIcons}) {
      row.setAlpha(active ? 1 : .4f);
      for (int i = 0; i < row.getChildCount(); i++) row.getChildAt(i).setEnabled(active);
    }
    for (View v : new View[] {all, sideShortcuts, typing, switcher, previous}) {
      boolean on = active || v == typing && keysUp;
      v.setEnabled(on);
      v.setAlpha(on ? 1 : .4f);
    }
  }

  // Whether the back button was used up here.
  boolean back() {
    if (panels.getVisibility() == VISIBLE) shut();
    else if (keysUp) toggleKeys();
    else return false;
    return true;
  }

  // What happens to the picture.

  void connecting(boolean again) {
    if (desk.previewing()) { desk.updatePreview(); return; }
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
  }

  // Never turn a tap on the waiting screen into a blind click.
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
    if (desk.previewing()) return;
    if (!busy || dozing) return;
    LinearLayout v = waiting(tr("还没有画面，请确认电脑已唤醒"));
    v.addView(choice(tr("重新连接"), KEY, desk::restart));
    dozing = true;
  }

  private boolean dozing;

  // The computer started. The first picture may still be on its way.
  void playing() {
    if (desk.previewing()) { desk.updatePreview(); return; }
    updateWarning();
    if (busy && !again) waiting(tr("正在等待画面…"));
    refresh();
  }

  private void updateWarning() {
    String reason = desk.inputStalled ? tr("电脑还没确认操作，已暂停输入") + " · " + tr("重新连接")
        : !a.full() ? tr("这部手机只有查看权限")
        : !desk.mayControl ? tr("电脑还没授予「辅助功能」权限，现在只能看，不能操作") : "";
    if (!reason.contentEquals(warning.getText())) {
      warning.setText(reason);
      arrange();
    }
    warning.setVisibility(reason.isEmpty() ? GONE : VISIBLE);
  }

  void pictured() {
    if (desk.previewing()) {
      canvas.thaw();
      clear();
      desk.updatePreview();
      return;
    }
    if (!busy) return;
    busy = again = false;
    canvas.thaw();
    clear();
    refresh();
    middle.removeAllViews();
    tools(true);
    canvas.requestFocus();
    if (!a.getSharedPreferences("options", 0).getBoolean("screen.guided", false)) guide();
  }

  private void clear() {
    shade.animate().cancel();
    shade.setAlpha(1);
    shade.setVisibility(GONE);
  }

  void failed(ScreenRetry.Cause cause, String detail) {
    if (desk.previewing()) { desk.updatePreview(); return; }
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
        cause == ScreenRetry.Cause.DECODER && !desk.effectiveQuality().equals(ScreenOptions.SAVER);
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
    display.setVisibility(on && (desk.displays.length() > 1 || desk.canWindow || desk.canFit && desk.mayControl) ? VISIBLE : GONE);
    for (View v : new View[] {fit, more, chip}) v.setVisibility(on ? VISIBLE : GONE);
    for (View v : new View[] {mode, typing}) v.setVisibility(on && a.full() && desk.mayControl ? VISIBLE : GONE);
    arrange();
  }

  // Every second while playing.
  void refresh() {
    if (desk.previewing()) { desk.updatePreview(); return; }
    if (idle() && SystemClock.elapsedRealtime() >= nextApps) refreshApps();
    if (desk.playing()) updateWarning();
    String now = status();
    String label = now.equals(tr("流畅")) && canvas.touch.contentW > 0
        ? (int) canvas.touch.contentW + " × " + (int) canvas.touch.contentH : now;
    if (!label.contentEquals(word.getText())) {
      word.setText(label);
      boolean paused = again || desk.stuck() || desk.inputStalled;
      statusIcon.setImageDrawable(round(INK, 3));
      statusIcon.setColorFilter(paused ? ORANGE : !desk.mayControl || desk.slow() ? AMBER : GREEN);
      chip.setContentDescription(tr("连接状态") + ", " + now);
    }
    if (live != null) live.run();
  }

  private String status() {
    if (!again && desk.inputStalled) return tr("输入待确认");
    if (!again && !desk.mayControl) return tr("只看画面");
    return again
        ? tr("重连中")
        : desk.stuck() ? tr("画面卡住") : desk.slow() ? tr("较慢") : tr("流畅");
  }

  private void sign(ImageView v) {
    boolean slow = desk.slow(), broken = again || desk.stuck() || desk.inputStalled;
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
    if (!desk.options.trackpad()) padHidden = false;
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

  boolean idle() {
    return !keysUp && !canvas.interacting() && panels.getVisibility() != VISIBLE;
  }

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
    lit(typing, on);
    if (!on) {
      desk.keys.held = 0;
      modifiersChanged();
    }
    fillKeys();
    slide.scrollTo(0, 0);
    arrange();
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
    if (keysUp)
      for (int i = 0; i < MODIFIERS.length; i++) dress((TextView) keyRow.getChildAt(quickCount + i), i);
    // Not from inside the input method's own call.
    if (other) post(canvas::modifiersChanged);
  }

  private void dress(TextView v, int i) {
    boolean on = (desk.keys.held & MODIFIERS[i]) != 0;
    v.setTextColor(on ? Color.BLACK : INK);
    v.setSelected(on);
    v.setBackground(cap(on ? INK : KEY));
  }

  void keyLayout(String layout) {
    if (keyLayout.equals(layout)) return;
    keyLayout = layout;
    fillKeys();
    enableInput(!busy && a.full() && desk.mayControl && !desk.inputStalled && !desk.focusing);
    slide.scrollTo(0, 0);
  }

  private void fillKeys() {
    keyRow.removeAllViews();
    ScreenKeys.Quick[] quick = ScreenKeys.quick(keyLayout);
    quickCount = quick.length;
    if (!keysUp) press("Esc", "Escape", ScreenKeys.ESCAPE, false);
    for (ScreenKeys.Quick q : quick) quickButton(q);
    if (!keysUp) {
      press("Tab", "Tab", ScreenKeys.TAB, false);
      ScreenKeys.Quick[] shortcuts = ScreenKeys.shortcuts();
      for (int i = 0; i < ScreenKeys.FAVORITES; i++) quickButton(shortcuts[i]);
      press("↵", tr("回车"), ScreenKeys.RETURN, false);
    }
    if (keysUp) fillModifiers();
    press("←", tr("左"), ScreenKeys.LEFT, true);
    press("↑", tr("上"), ScreenKeys.UP, true);
    press("↓", tr("下"), ScreenKeys.DOWN, true);
    press("→", tr("右"), ScreenKeys.RIGHT, true);
    press("⌦", tr("向前删除"), ScreenKeys.FORWARD_DELETE, true);
    press("Home", "Home", ScreenKeys.HOME, false);
    press("End", "End", ScreenKeys.END, false);
    press("PgUp", tr("上一页"), ScreenKeys.PAGE_UP, true);
    press("PgDn", tr("下一页"), ScreenKeys.PAGE_DOWN, true);
    fillFunctionKeys();
  }

  private void quickButton(ScreenKeys.Quick q) {
    boolean switchApp = q.code == ScreenKeys.TAB && q.modifiers == ScreenKeys.COMMAND;
    if (switchApp && apps.getVisibility() == VISIBLE) return;
    keyRow.addView(key(q.label, q.label, () -> {
      if (switchApp && desk.offersSwitcher()) switchApps();
      else shortcut(q);
    }));
  }

  private void shortcut(ScreenKeys.Quick q) {
    if (!desk.showingPicture() || !desk.mayControl || desk.inputStalled) return;
    desk.keys.held = 0;
    desk.type(desk.keys.press(q.code, q.modifiers));
  }

  private void fillModifiers() {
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
  }

  private void fillFunctionKeys() {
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
          if (!v.isPressed() || !v.isEnabled() || !v.isAttachedToWindow()) return;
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
    canvas.letGo();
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
    return v;
  }

  private void shut() {
    live = null;
    panels.removeAllViews();
    panels.setVisibility(GONE);
  }

  private void head(LinearLayout v, String title) {
    TextView t = text(title, 13, FAINT, true);
    t.setPadding(dp(20), dp(14), dp(20), dp(4));
    heading(t);
    v.addView(t);
  }

  private LinearLayout row(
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
    return row;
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
    if (desk.offersSwitcher() && !desk.inputStalled && !desk.focusing) {
      row(v, R.drawable.ic_screen_window, tr("切换应用"), "", false, this::switchApps);
      row(v, R.drawable.ic_screen_retry, tr("上个应用"), "", false, () -> desk.focusWindow(0));
      rule(v);
    }
    if (fit.getVisibility() != VISIBLE)
      row(v, R.drawable.ic_screen_fill, fit.getContentDescription().toString(), "", false, canvas::toggleFit);
    boolean wanted = desk.options.sound(), taken = wanted && !desk.player.sounding();
    row(
        v,
        wanted && !taken ? R.drawable.ic_screen_sound : R.drawable.ic_screen_mute,
        tr("声音"),
        taken ? tr("声音正被通话或其他应用占用") : wanted ? tr("已打开") : tr("已关闭"),
        false,
        () -> desk.sound(!wanted || taken));
    head(v, tr("画质"));
    if (desk.saving())
      row(v, R.drawable.ic_screen_retry, tr("恢复自动画质"), tr("自动 · 暂时省流量"), false,
          () -> desk.quality(ScreenOptions.AUTO));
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

  // A title-free list while the app strip is visible. Window previews
  // are requested only while the full picker is open.
  void refreshApps() {
    if (apps.getVisibility() != VISIBLE || !desk.showingPicture() || desk.inputStalled || desk.focusing) return;
    nextApps = SystemClock.elapsedRealtime() + 8000;
    int request = ++appRequest;
    desk.windows(false, "apps", list -> {
      if (request != appRequest || apps.getVisibility() != VISIBLE || !desk.offersSwitcher()) return;
      appIcons.removeAllViews();
      if (list == null || list.length() == 0) {
        appIcons.addView(key(tr("全部窗口"), tr("全部窗口"), this::switchApps));
        return;
      }
      for (int i = 0; i < list.length(); i++) {
        JSONObject app = list.optJSONObject(i);
        if (app == null) continue;
        long id = app.optLong("id");
        if (id == 0) continue;
        String name = app.optString("app");
        LinearLayout tile = new LinearLayout(a);
        tile.setOrientation(LinearLayout.VERTICAL);
        tile.setGravity(Gravity.CENTER);
        tile.setContentDescription(name);
        tile.setSelected(i == 0);
        tile.setEnabled(!desk.inputStalled && !desk.focusing);
        tile.setBackground(pressable(round(i == 0 ? KEY : Color.TRANSPARENT, 12)));
        ImageView icon = mark(R.drawable.ic_screen_window, SOFT);
        thumbnail(icon, app.optString("icon"));
        tile.addView(icon, dp(42), dp(42));
        TextView label = text(name, 11, i == 0 ? INK : SOFT, false);
        label.setEllipsize(TextUtils.TruncateAt.END);
        label.setSingleLine(true);
        tile.addView(label);
        button(tile, i == 0 ? this::switchApps : () -> desk.focusWindow(id));
        LinearLayout.LayoutParams cell = new LinearLayout.LayoutParams(dp(68), dp(68));
        cell.setMarginEnd(dp(4));
        appIcons.addView(tile, cell);
      }
    });
  }

  private void switchApps() {
    if (!desk.offersSwitcher() || desk.inputStalled || desk.focusing || !desk.showingPicture()) return;
    if (keysUp) toggleKeys();
    LinearLayout v = sheet(tr("切换应用"));
    row(v, R.drawable.ic_screen_retry, tr("上个应用"), "", false, () -> desk.focusWindow(0));
    rule(v);
    windowChoices(v, true);
  }

  // The computer's windows, to see one alone.
  private void windows() {
    canvas.letGo();
    if (keysUp) toggleKeys();
    LinearLayout v = sheet(tr("显示与窗口"));
    if (desk.mayControl && (desk.only == 0 ? desk.canFit : desk.canWindow)) {
      boolean fitOn = desk.options.fit(desk.only);
      row(v, R.drawable.ic_screen_phone, tr("适配手机屏幕") + " · " + (fitOn ? tr("已打开") : tr("已关闭")),
          desk.only == 0
              ? tr("在 Mac 上创建临时显示器，移动可调整的窗口。记住这台电脑的选择，断开后尝试还原。")
              : tr("在 Mac 上调整所选窗口的大小。记住这台电脑的选择，断开后尝试还原。"),
          fitOn, () -> desk.fit(!fitOn));
      rule(v);
    }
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
            id == desk.display && desk.only == 0 && !desk.onPhoneDisplay(),
            () -> desk.display(id));
      }
      rule(v);
    } else if (desk.canWindow) {
      JSONObject d = desk.displays.optJSONObject(0);
      row(v, R.drawable.ic_desktop, tr("整个屏幕"), "", desk.only == 0 && !desk.onPhoneDisplay(),
          () -> { if (d != null) desk.display(d.optLong("id")); else desk.watch(0); });
    }
    if (!desk.canWindow) return;
    windowChoices(v, false);
  }

  private void windowChoices(LinearLayout v, boolean switching) {
    String scope = switching ? "switcher" : "";
    ProgressBar p = new ProgressBar(a);
    p.setIndeterminateTintList(ColorStateList.valueOf(INK));
    LinearLayout.LayoutParams small = new LinearLayout.LayoutParams(dp(28), dp(28));
    small.gravity = Gravity.CENTER_HORIZONTAL;
    small.setMargins(0, dp(16), 0, dp(16));
    v.addView(p, small);
    desk.windows(false, scope,
        list -> {
          if (!v.isAttachedToWindow()) return;
          v.removeView(p);
          if (list == null) {
            TextView unavailable = text(tr("窗口列表暂不可用，请重新打开"), 14, FAINT, false);
            pad(unavailable, 20, 14);
            v.addView(unavailable);
            return;
          }
          java.util.Map<Long, ImageView> targets = new java.util.HashMap<>();
          for (int i = 0; i < list.length(); i++) {
            JSONObject w = list.optJSONObject(i);
            if (w == null) continue;
            long id = w.optLong("id");
            String app = w.optString("app"), title = w.optString("title");
            boolean named = !title.isEmpty() && !title.equals(app);
            LinearLayout entry = row(
                v,
                0,
                named ? title : app,
                named ? app : "",
                switching ? i == 0 : id == desk.only,
                switching ? () -> desk.focusWindow(id) : () -> desk.watch(id));
            ImageView thumb = mark(R.drawable.ic_screen_window, SOFT);
            thumb.setScaleType(ImageView.ScaleType.CENTER_INSIDE);
            thumb.setBackground(round(KEY, 6));
            thumb.setClipToOutline(true);
            if (switching) thumbnail(thumb, w.optString("icon"));
            LinearLayout.LayoutParams slot = new LinearLayout.LayoutParams(dp(72), dp(46));
            slot.setMarginEnd(dp(14));
            entry.addView(thumb, 0, slot);
            thumb.setTag(w);
            targets.put(id, thumb);
          }
          if (!targets.isEmpty() && !desk.slow() && !ScreenOptions.SAVER.equals(desk.effectiveQuality())) {
            desk.windows(true, scope, images -> {
              if (!v.isAttachedToWindow() || images == null) return;
              for (int i = 0; i < Math.min(8, images.length()); i++) {
                JSONObject w = images.optJSONObject(i);
                if (w == null) continue;
                ImageView thumb = targets.get(w.optLong("id"));
                if (thumb == null) continue;
                JSONObject original = (JSONObject) thumb.getTag();
                if (original.optString("title").equals(w.optString("title"))
                    && original.optString("app").equals(w.optString("app")))
                  thumbnail(thumb, w.optString("thumbnail"));
              }
            });
          }
          if (list.length() == 0) {
            TextView none = text(tr("电脑上现在没有打开的窗口"), 14, FAINT, false);
            pad(none, 20, 14);
            v.addView(none);
          }
        });
  }

  private static void thumbnail(ImageView thumb, String encoded) {
    if (encoded.isEmpty() || encoded.length() > 22000) return;
    try {
      byte[] data = android.util.Base64.decode(encoded, android.util.Base64.DEFAULT);
      BitmapFactory.Options bounds = new BitmapFactory.Options();
      bounds.inJustDecodeBounds = true;
      BitmapFactory.decodeByteArray(data, 0, data.length, bounds);
      if (bounds.outWidth > 192 || bounds.outHeight > 120 || bounds.outWidth < 1 || bounds.outHeight < 1) return;
      Bitmap image = BitmapFactory.decodeByteArray(data, 0, data.length);
      if (image == null) return;
      thumb.clearColorFilter();
      thumb.setImageTintList(null);
      thumb.setScaleType(ImageView.ScaleType.FIT_CENTER);
      thumb.setImageBitmap(image);
    } catch (IllegalArgumentException ignored) {
      // Missing or invalid thumbnails keep the title and app icon.
    }
  }

  private void shortcuts() {
    LinearLayout v = sheet(tr("快捷键"));
    if (!upright && !keysUp) {
      if (canvas.touch.trackpad) {
        row(v, 0, tr("左键"), "", false, () -> canvas.press(ScreenTouch.PointerButton.LEFT));
        row(v, 0, tr("双击"), "", false, () -> canvas.press(ScreenTouch.PointerButton.DOUBLE));
        row(v, 0, tr("右键"), "", false, () -> canvas.press(ScreenTouch.PointerButton.RIGHT));
        rule(v);
      }
      row(v, 0, "Esc", "", false, () -> desk.type(desk.keys.press(ScreenKeys.ESCAPE)));
      row(v, 0, "Tab", "", false, () -> desk.type(desk.keys.press(ScreenKeys.TAB)));
      row(v, 0, tr("回车"), "", false, () -> desk.type(desk.keys.press(ScreenKeys.RETURN)));
      for (ScreenKeys.Quick q : ScreenKeys.quick(keyLayout))
        row(v, 0, q.label, "", false, () -> shortcut(q));
      rule(v);
    }
    for (ScreenKeys.Quick q : ScreenKeys.shortcuts()) {
      LinearLayout item = row(v, 0, q.label, "", false, () -> shortcut(q));
      item.setMinimumHeight(dp(44));
      item.addView(text(q.keys, 13, FAINT, false));
      item.setContentDescription(q.label + ", " + q.keys);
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
    if (!desk.effectiveQuality().equals(ScreenOptions.SAVER)) {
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
    pair(v, tr("控制按钮"), tr("关闭按钮始终可见，轻点它返回原页面"), 84);
    LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
    p.setMargins(dp(20), dp(12), dp(20), dp(8));
    v.addView(choice(tr("知道了"), INK, this::shut), p);
  }
}
