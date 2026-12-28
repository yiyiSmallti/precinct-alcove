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
  private ScreenTouch.Pacer pacer = new ScreenTouch.Pacer();
  private int contentW, contentH;
  private float areaX, areaY, areaW, areaH, padHeight, appsHeight;
  private Bitmap cursorImage;
  private float hotX, hotY, fingerX, fingerY;
  private long clickedAt;
  private int clickColor;
  private boolean overKeyboard, ticking, gesture;
  private final Paint overlay = new Paint(Paint.ANTI_ALIAS_FLAG);
  private final Path pointer = new Path();
  private final RectF pad = new RectF();
  // What an input method is still spelling out, and whoever shows it.
  final ScreenTyping typing;
  Runnable composed = () -> {};

  RemoteDesktopCanvas(RemoteDesktop desk) {
    super(desk.a);
    this.desk = desk;
    pointer.moveTo(0, 0);
    pointer.lineTo(0, 20);
    pointer.lineTo(5, 15);
    pointer.lineTo(9, 24);
    pointer.lineTo(13, 22);
    pointer.lineTo(9, 13);
    pointer.lineTo(16, 13);
    pointer.close();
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
    letGo();
    contentW = w;
    contentH = h;
    arrange();
    requestLayout();
  }

  // The part free of bars and the keyboard, in pixels.
  void area(float x, float y, float w, float h, boolean keyboard, float padHeight, float appsHeight) {
    boolean opened = keyboard && (!overKeyboard || w != areaW || h != areaH);
    if (x != areaX || y != areaY || w != areaW || h != areaH || this.padHeight != padHeight || this.appsHeight != appsHeight) letGo();
    areaX = x;
    areaY = y;
    areaW = w;
    areaH = h;
    this.padHeight = padHeight;
    this.appsHeight = appsHeight;
    overKeyboard = keyboard;
    arrange();
    // What is being typed into is most likely where the last click was.
    if (opened || touch.trackpad) touch.showPointer();
    place();
  }

  private void arrange() {
    float d = density();
    boolean whole = touch.whole;
    touch.resize(contentW, contentH, areaX / d, areaY / d, areaW / d, (areaH - padHeight - appsHeight) / d,
        overKeyboard);
    if (whole != touch.whole) desk.stage.fitChanged();
    place();
  }

  @Override
  protected void dispatchDraw(Canvas c) {
    float d = density();
    c.save();
    c.clipRect(areaX, areaY, areaX + areaW, areaY + (float) touch.height * d);
    super.dispatchDraw(c);
    c.restore();
    if (!desk.showingPicture()) return;
    if (!pad.isEmpty()) {
      overlay.setStyle(Paint.Style.FILL);
      overlay.setColor(0xff1e1e1e);
      // The buttons have their own hit targets on the bottom of the pad.
      float row = RemoteDesktopStage.MOUSE_ROW * d;
      c.drawRoundRect(pad.left, pad.top, pad.right, pad.bottom + row, 16 * d, 16 * d, overlay);
      if (!desk.inputStalled) padHint(c, d);
      if (gesture && pad.contains(fingerX, fingerY)) {
        overlay.setColor(0x5576d7e5);
        c.drawCircle(fingerX, fingerY, 18 * d, overlay);
      }
    }
    boolean local = desk.localCursor && touch.trackpad;
    long elapsed = SystemClock.uptimeMillis() - clickedAt;
    boolean held = touch.holding() && clickedAt > 0;
    if (!local && !held && elapsed >= 380) return;
    double px = touch.pointerX(), py = touch.pointerY();
    if (px < touch.areaX || px > touch.areaX + touch.width || py < touch.areaY || py > touch.areaY + touch.height) return;
    c.save();
    c.clipRect(areaX, areaY, areaX + areaW, areaY + (float) touch.height * d);
    c.scale(d, d);
    c.translate((float) px, (float) py);
    if (clickedAt > 0 && (held || elapsed < 380)) {
      overlay.setStyle(Paint.Style.STROKE);
      overlay.setColor(clickColor);
      overlay.setAlpha(held ? 255 : Math.max(0, (int) (255 * (380 - elapsed) / 380)));
      overlay.setStrokeWidth(2);
      c.drawCircle(0, 0, 14, overlay);
      if (!held) postInvalidateOnAnimation();
    }
    if (!local) { c.restore(); return; }
    float pointerScale = (float) touch.pointerScale();
    if (cursorImage != null) {
      float k = pointerScale * 24 / Math.max(cursorImage.getWidth(), cursorImage.getHeight());
      c.scale(k, k);
      overlay.setColor(Color.WHITE);
      overlay.setFilterBitmap(true);
      c.drawBitmap(cursorImage, -hotX, -hotY, overlay);
      c.restore();
      return;
    }
    c.scale(pointerScale, pointerScale);
    overlay.setStyle(Paint.Style.FILL);
    overlay.setColor(Color.BLACK);
    c.drawPath(pointer, overlay);
    overlay.setStyle(Paint.Style.STROKE);
    overlay.setStrokeJoin(Paint.Join.ROUND);
    overlay.setStrokeWidth(1.5f);
    overlay.setColor(Color.WHITE);
    c.drawPath(pointer, overlay);
    c.restore();
  }

  void cursor(JSONObject shape) {
    cursorImage = null;
    invalidate();
    if (shape == null) return;
    String encoded = shape.optString("png");
    if (encoded.isEmpty() || encoded.length() > 43700) return;
    try {
      byte[] data = android.util.Base64.decode(encoded, android.util.Base64.DEFAULT);
      BitmapFactory.Options size = new BitmapFactory.Options();
      size.inJustDecodeBounds = true;
      BitmapFactory.decodeByteArray(data, 0, data.length, size);
      hotX = (float) shape.optDouble("x", -1);
      hotY = (float) shape.optDouble("y", -1);
      if (size.outWidth < 1 || size.outHeight < 1 || size.outWidth > 128 || size.outHeight > 128
          || !(hotX >= 0 && hotX <= size.outWidth && hotY >= 0 && hotY <= size.outHeight)) return;
      cursorImage = BitmapFactory.decodeByteArray(data, 0, data.length);
      if (cursorImage != null) cursorImage.setDensity(Bitmap.DENSITY_NONE);
    } catch (IllegalArgumentException ignored) {
      // The built-in arrow stays visible.
    }
  }

  private void padHint(Canvas c, float d) {
    overlay.setTextAlign(Paint.Align.CENTER);
    overlay.setColor(gesture && pad.contains(fingerX, fingerY) ? 0x33c3c3c3 : 0xffc3c3c3);
    String hint = Strings.tr("单指移动指针 · 轻点单击 · 右侧滚动");
    overlay.setTextSize(12 * d);
    float free = pad.width() - 2 * ScreenTouch.SCROLL_STRIP * d;
    if (free > 0) overlay.setTextSize(12 * d * Math.min(1, free / overlay.measureText(hint)));
    c.drawText(hint, pad.centerX(), pad.centerY() + 4 * d, overlay);
    float x = pad.right - ScreenTouch.SCROLL_STRIP * d / 2;
    float half = Math.min(36 * d, pad.height() * .275f);
    overlay.setColor(0x3dffffff);
    c.drawRoundRect(x - 1.5f * d, pad.centerY() - half, x + 1.5f * d, pad.centerY() + half,
        1.5f * d, 1.5f * d, overlay);
  }

  private void place() {
    invalidate();
    if (touch.contentW <= 0 || picture.getWidth() == 0) return;
    float d = density();
    if (padHeight > 0) {
      pad.set(areaX + 10 * d, (float) (touch.padTop() + 8) * d + appsHeight,
          areaX + areaW - 10 * d, areaY + areaH - 4 * d);
    } else pad.setEmpty();
    touch.padX = pad.left / d;
    touch.padY = pad.top / d;
    touch.padWidth = pad.width() / d;
    touch.padHeight = pad.height() / d;
    picture.setTranslationX((float) (touch.left * d));
    picture.setTranslationY((float) (touch.top * d));
    picture.setScaleX((float) (touch.contentW * touch.scale * d / picture.getWidth()));
    picture.setScaleY((float) (touch.contentH * touch.scale * d / picture.getHeight()));
  }

  void toggleFit() {
    letGo();
    touch.toggle();
    if (touch.trackpad) touch.showPointer();
    place();
    desk.stage.fitChanged();
  }

  void press(ScreenTouch.PointerButton button) {
    if (!desk.showingPicture() || !desk.mayControl || desk.inputStalled) return;
    send(touch.press(button));
    place();
  }

  void trackpad(boolean on) {
    letGo();
    touch.trackpad = on;
    arrange();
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
    invalidate();
  }

  boolean interacting() {
    return touch.touching() || pacer.waiting();
  }

  void letGo() {
    gesture = false;
    clickedAt = 0;
    invalidate();
    send(touch.cancelled());
    pacer = new ScreenTouch.Pacer();
  }

  @Override
  public boolean onTouchEvent(MotionEvent e) {
    // Never turn an UP or extra finger into a click if the first finger
    // went down before the picture arrived or the layout was replaced.
    if (e.getActionMasked() == MotionEvent.ACTION_DOWN) {
      clickedAt = 0;
      gesture = touch.contentW > 0 && desk.showingPicture() && !desk.inputStalled && !desk.focusing;
    }
    if (!gesture || !desk.showingPicture() || desk.inputStalled || desk.focusing) return true;
    fingerX = e.getX();
    fingerY = e.getY();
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
        if (e.getActionMasked() == MotionEvent.ACTION_UP) gesture = false;
        send(touch.ended(e.getPointerCount() - 1, time));
        break;
      case MotionEvent.ACTION_CANCEL:
        gesture = false;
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
    for (JSONObject e : events) {
      for (JSONObject out : pacer.push(e, now)) desk.pointer(out);
      String kind = e.optString("kind");
      if (desk.mayControl && !desk.inputStalled && !desk.focusing &&
          ("leftDown".equals(kind) || "rightDown".equals(kind))) {
        clickedAt = now;
        clickColor = "rightDown".equals(kind) ? 0xffff9e59 : 0xff51dded;
        if (!touch.holding()) performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY);
      }
    }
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
