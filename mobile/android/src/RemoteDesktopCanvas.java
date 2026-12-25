package cloud.precinct.alcovego;

import android.content.res.Configuration;
import android.graphics.*;
import android.os.SystemClock;
import android.text.InputType;
import android.view.*;
import android.view.inputmethod.*;
import android.widget.*;
import java.util.*;
import org.json.JSONObject;

// The computer's picture, the fingers on it and the keyboard. What a finger means is ScreenTouch's
// business, what a key means ScreenKeys' and ScreenTyping's; this feeds them and shows the result.
final class RemoteDesktopCanvas extends ViewGroup {
  private final RemoteDesktop desk;
  private final FrameLayout picture;
  private final TextureView live;
  private final ImageView still;
  private final InputMethodManager methods;
  final ScreenTouch touch = new ScreenTouch();
  private final ScreenTouch.Pacer pacer = new ScreenTouch.Pacer();
  private int contentW, contentH;
  private float areaX, areaY, areaW, areaH;
  private boolean overKeyboard, ticking;
  // What an input method is still spelling out, and whoever shows it.
  final ScreenTyping typing;
  Runnable composed = () -> {};

  RemoteDesktopCanvas(RemoteDesktop desk) {
    super(desk.a);
    this.desk = desk;
    typing = new ScreenTyping(desk.keys);
    methods = desk.a.getSystemService(InputMethodManager.class);
    setBackgroundColor(Color.BLACK);
    setFocusable(true);
    setFocusableInTouchMode(true);
    setDefaultFocusHighlightEnabled(false);
    picture = new FrameLayout(desk.a);
    picture.setPivotX(0);
    picture.setPivotY(0);
    live = new TextureView(desk.a);
    live.setOpaque(false);
    still = new ImageView(desk.a);
    still.setScaleType(ImageView.ScaleType.FIT_XY);
    still.setVisibility(GONE);
    picture.addView(live, -1, -1);
    picture.addView(still, -1, -1);
    addView(picture);
    live.setSurfaceTextureListener(
        new TextureView.SurfaceTextureListener() {
          private Surface surface;

          @Override
          public void onSurfaceTextureAvailable(SurfaceTexture t, int w, int h) {
            surface = new Surface(t);
            desk.player.surface(surface, null);
          }

          @Override
          public void onSurfaceTextureSizeChanged(SurfaceTexture t, int w, int h) {}

          @Override
          public boolean onSurfaceTextureDestroyed(SurfaceTexture t) {
            Surface gone = surface;
            surface = null;
            desk.surfaceGone(
                () -> {
                  if (gone != null) gone.release();
                  t.release();
                });
            return false;
          }

          @Override
          public void onSurfaceTextureUpdated(SurfaceTexture t) {}
        });
  }

  @Override
  protected void onMeasure(int w, int h) {
    setMeasuredDimension(MeasureSpec.getSize(w), MeasureSpec.getSize(h));
    int[] p = drawn();
    picture.measure(
        MeasureSpec.makeMeasureSpec(p[0], MeasureSpec.EXACTLY),
        MeasureSpec.makeMeasureSpec(p[1], MeasureSpec.EXACTLY));
  }

  @Override
  protected void onLayout(boolean changed, int l, int t, int r, int b) {
    int[] p = drawn();
    picture.layout(0, 0, p[0], p[1]);
    place();
  }

  // Laid out once, as large as the phone shows it whole, and scaled from there: zooming moves no
  // views and the decoder's full size still reaches the screen.
  private int[] drawn() {
    int w = getMeasuredWidth(), h = getMeasuredHeight();
    if (contentW == 0 || w == 0 || h == 0) return new int[] {Math.max(1, w), Math.max(1, h)};
    float s = Math.min(w / (float) contentW, h / (float) contentH);
    return new int[] {
      Math.max(1, Math.round(contentW * s)), Math.max(1, Math.round(contentH * s))
    };
  }

  private float density() {
    return getResources().getDisplayMetrics().density;
  }

  void content(int w, int h) {
    if (w <= 0 || h <= 0 || w == contentW && h == contentH) return;
    contentW = w;
    contentH = h;
    arrange();
    requestLayout();
  }

  // The part free of bars and the keyboard, in pixels.
  void area(float x, float y, float w, float h, boolean keyboard) {
    boolean opened = keyboard && !overKeyboard;
    areaX = x;
    areaY = y;
    areaW = w;
    areaH = h;
    overKeyboard = keyboard;
    arrange();
    // What is being typed into is most likely where the last click was.
    if (opened) touch.showPointer();
    place();
  }

  private void arrange() {
    float d = density();
    touch.resize(contentW, contentH, areaX / d, areaY / d, areaW / d, areaH / d, overKeyboard);
    place();
  }

  private void place() {
    if (touch.contentW <= 0 || picture.getWidth() == 0) return;
    float d = density();
    picture.setTranslationX((float) (touch.left * d));
    picture.setTranslationY((float) (touch.top * d));
    picture.setScaleX((float) (touch.contentW * touch.scale * d / picture.getWidth()));
    picture.setScaleY((float) (touch.contentH * touch.scale * d / picture.getHeight()));
  }

  void toggleFit() {
    touch.toggle();
    if (touch.trackpad) touch.showPointer();
    place();
    desk.stage.fitChanged();
  }

  void trackpad(boolean on) {
    send(touch.cancelled());
    touch.trackpad = on;
    if (on) touch.showPointer();
    place();
  }

  // Keeps the last picture while there is no new one.
  void freeze() {
    if (still.getVisibility() == VISIBLE || !live.isAvailable()) return;
    try {
      Bitmap last = live.getBitmap();
      if (last == null) return;
      still.setImageBitmap(last);
      still.setVisibility(VISIBLE);
    } catch (RuntimeException | OutOfMemoryError e) {
      // Then what the view still holds has to do.
    }
  }

  void thaw() {
    still.setVisibility(GONE);
    still.setImageDrawable(null);
  }

  // Lets go of everything before the picture goes away.
  void letGo() {
    send(touch.cancelled());
  }

  @Override
  public boolean onTouchEvent(MotionEvent e) {
    if (touch.contentW <= 0 || !desk.playing()) return true;
    long time = e.getEventTime();
    boolean whole = touch.whole;
    switch (e.getActionMasked()) {
      case MotionEvent.ACTION_DOWN:
        requestFocus();
        // fall through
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
    if (whole != touch.whole) desk.stage.fitChanged();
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
    if (ticking || !touch.needsTick() && !pacer.waiting()) return;
    ticking = true;
    postOnAnimation(
        () -> {
          ticking = false;
          long now = SystemClock.uptimeMillis();
          boolean held = touch.holding();
          send(touch.tick(now));
          for (JSONObject e : pacer.flush(now)) desk.pointer(e);
          if (touch.holding() && !held) performHapticFeedback(HapticFeedbackConstants.LONG_PRESS);
          place();
          tick();
        });
  }

  private void send(List<JSONObject> events) {
    long now = SystemClock.uptimeMillis();
    for (JSONObject e : events) for (JSONObject out : pacer.push(e, now)) desk.pointer(out);
  }

  // The keyboard.

  boolean hardwareKeyboard() {
    Configuration c = getResources().getConfiguration();
    return c.keyboard != Configuration.KEYBOARD_NOKEYS
        && c.hardKeyboardHidden == Configuration.HARDKEYBOARDHIDDEN_NO;
  }

  void keyboard(boolean show) {
    if (show) {
      requestFocus();
      methods.showSoftInput(this, 0);
    } else {
      dropComposition();
      methods.hideSoftInputFromWindow(getWindowToken(), 0);
    }
  }

  // Shortcuts are letters on a key, not something to compose words from.
  void modifiersChanged() {
    dropComposition();
    methods.restartInput(this);
  }

  private void dropComposition() {
    typing.composing = "";
    composed.run();
  }

  @Override
  public boolean onCheckIsTextEditor() {
    return desk.a.full();
  }

  @Override
  public InputConnection onCreateInputConnection(EditorInfo info) {
    boolean shortcut = desk.keys.held != 0;
    info.inputType =
        InputType.TYPE_CLASS_TEXT
            | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            | (shortcut ? InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD : 0);
    // What is typed here belongs to the computer: a password, for one.
    info.imeOptions =
        EditorInfo.IME_ACTION_NONE
            | EditorInfo.IME_FLAG_NO_FULLSCREEN
            | EditorInfo.IME_FLAG_NO_EXTRACT_UI
            | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING
            | (shortcut ? EditorInfo.IME_FLAG_FORCE_ASCII : 0);
    info.initialSelStart = info.initialSelEnd = 0;
    return new Typed();
  }

  // Holds nothing but the word being spelled: the computer has the rest.
  private final class Typed extends BaseInputConnection {
    Typed() {
      super(RemoteDesktopCanvas.this, true);
    }

    private boolean sent(List<JSONObject> events) {
      getEditable().clear();
      desk.type(events);
      methods.updateSelection(RemoteDesktopCanvas.this, 0, 0, -1, -1);
      composed.run();
      return true;
    }

    @Override
    public boolean setComposingText(CharSequence text, int cursor) {
      super.setComposingText(text, cursor);
      typing.compose(text.toString());
      composed.run();
      return true;
    }

    @Override
    public boolean commitText(CharSequence text, int cursor) {
      return sent(typing.commit(text.toString()));
    }

    @Override
    public boolean finishComposingText() {
      return typing.composing.isEmpty() || sent(typing.finish());
    }

    @Override
    public boolean deleteSurroundingText(int before, int after) {
      if (typing.composing.isEmpty()) return sent(typing.delete(before, after));
      return super.deleteSurroundingText(before, after);
    }

    @Override
    public boolean deleteSurroundingTextInCodePoints(int before, int after) {
      return deleteSurroundingText(before, after);
    }

    @Override
    public boolean performEditorAction(int action) {
      return sent(typing.commit("\n"));
    }

    @Override
    public boolean sendKeyEvent(KeyEvent e) {
      return key(e) || super.sendKeyEvent(e);
    }
  }

  @Override
  public boolean onKeyDown(int code, KeyEvent e) {
    return key(e) || super.onKeyDown(code, e);
  }

  @Override
  public boolean onKeyUp(int code, KeyEvent e) {
    return key(e) || super.onKeyUp(code, e);
  }

  @Override
  public boolean onKeyMultiple(int code, int count, KeyEvent e) {
    return key(e) || super.onKeyMultiple(code, count, e);
  }

  // A plugged-in keyboard, and input methods that press keys. Letters go by what the phone's own
  // layout makes of them; with a modifier they are the key itself.
  private boolean key(KeyEvent e) {
    if (!desk.a.full() || !desk.playing()) return false;
    if (e.getAction() == KeyEvent.ACTION_MULTIPLE) {
      if (e.getCharacters() == null) return false;
      desk.type(desk.keys.type(e.getCharacters()));
      return true;
    }
    int code = ScreenKeys.hardware(e.getKeyCode()), with = ScreenKeys.modifiers(e.getMetaState());
    int c = e.getUnicodeChar();
    boolean letter = c > ' ' && (with & ~ScreenKeys.SHIFT) == 0;
    if (code < 0 && !letter) return false;
    if (e.getAction() != KeyEvent.ACTION_DOWN) return true;
    desk.type(
        letter
            ? desk.keys.type(new String(Character.toChars(c & KeyCharacterMap.COMBINING_ACCENT_MASK)))
            : desk.keys.press(code & 0xffff, with));
    return true;
  }
}
