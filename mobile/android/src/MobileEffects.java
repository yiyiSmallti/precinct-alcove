package cloud.precinct.alcovego;

import android.animation.ValueAnimator;
import android.content.Context;
import android.graphics.*;
import android.graphics.drawable.*;
import android.os.PowerManager;
import android.view.*;
import android.widget.*;
import org.json.JSONObject;

// Native counterparts to the Libraries.dev surfaces. Keep all effects behind
// text or in the foreground drawable, never over it as a touchable View.
final class MobileEffects {
  static boolean motion(Context context) {
    PowerManager power = context.getSystemService(PowerManager.class);
    return ValueAnimator.areAnimatorsEnabled() && (power == null || !power.isPowerSaveMode());
  }

  static void composer(MainActivity a, LinearLayout row, EditText input) {
    row.setBackground(a.pc.surface(a.raised, 28));
    row.setElevation(a.dp(2));
    a.pad(row, 6, 5);
    input.setBackground(null);
    a.pad(input, 4, 5);
    input.setMinHeight(a.dp(48));
    input.setHintTextColor(a.subtle);
    input.setOnFocusChangeListener(
        (v, focus) -> row.setForeground(focus ? new FocusBeam(a, row) : null));
  }

  private static final class FocusBeam extends Drawable {
    final View host;
    final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    final Matrix rotation = new Matrix();
    final RectF rect = new RectF();
    final int radius;

    FocusBeam(MainActivity a, View host) {
      this.host = host;
      radius = a.dp(28);
      paint.setStyle(Paint.Style.STROKE);
      paint.setColor(a.BLUE);
      paint.setStrokeWidth(a.dp(1));
    }

    @Override
    protected void onBoundsChange(Rect bounds) {
      rect.set(bounds);
      float inset = paint.getStrokeWidth() / 2;
      rect.inset(inset, inset);
      int blue = paint.getColor();
      paint.setShader(new SweepGradient(rect.centerX(), rect.centerY(),
          new int[] {blue, 0xff7cd9ed, 0x404483b8, 0x404483b8, blue},
          new float[] {0, .07f, .20f, .87f, 1}));
    }

    public void draw(Canvas c) {
      boolean animate = host.isShown() && host.hasWindowFocus() && motion(host.getContext());
      if (animate && paint.getShader() != null) {
        rotation.setRotate((android.os.SystemClock.uptimeMillis() % 6000) * .06f,
            rect.centerX(), rect.centerY());
        paint.getShader().setLocalMatrix(rotation);
        host.postInvalidateDelayed(33);
      }
      c.drawRoundRect(rect, radius, radius, paint);
    }

    public void setAlpha(int alpha) { paint.setAlpha(alpha); }
    public void setColorFilter(ColorFilter filter) { paint.setColorFilter(filter); }
    public int getOpacity() { return PixelFormat.TRANSLUCENT; }
  }

  static Drawable submit(MainActivity a, boolean enabled, boolean stop) {
    GradientDrawable center = a.shape(!enabled ? a.well : stop ? a.INK : a.BLUE, 24);
    if (!enabled || stop) return new InsetDrawable(center, a.dp(4));
    GradientDrawable rim = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
        new int[] {0xff9aaec9, 0xffeefbff, 0xff6a8aa9, 0xffbbf2ff});
    rim.setCornerRadius(a.dp(24));
    LayerDrawable layers = new LayerDrawable(new Drawable[] {rim, center});
    int d = a.dp(2);
    layers.setLayerInset(1, d, d, d, d);
    return new InsetDrawable(layers, d);
  }

  // Driven by the current SpeechRecognizer. No separate capture or draw loop.
  static final class VoiceRing extends View {
    final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    float level;

    VoiceRing(MainActivity a) {
      super(a);
      setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
      setLayoutParams(new LinearLayout.LayoutParams(a.dp(34), a.dp(34)));
      paint.setShader(new SweepGradient(a.dp(17), a.dp(17),
          new int[] {a.BLUE, 0xff42bfce, 0xff9a91ff, a.BLUE}, null));
      paint.setStyle(Paint.Style.STROKE);
    }

    void sample(float db) {
      float next = motion(getContext()) ? Math.min(1, Math.max(0, db / 10)) : 0;
      level += (next - level) * (next > level ? .6f : .25f);
      invalidate();
    }

    protected void onDraw(Canvas canvas) {
      float r = getWidth() / 2f;
      for (int i = 3; i >= 0; --i) {
        paint.setStrokeWidth(r * (.12f + i * .06f));
        paint.setAlpha(i == 0 ? 255 : (int) (50 * level));
        canvas.drawCircle(r, r, r * (.55f + level * .25f), paint);
      }
    }
  }

  static View portrait(MainActivity a, JSONObject bot, int size) {
    String avatar = bot.optString("avatar", "");
    if (avatar.startsWith("agent:")) return a.pc.avatar(avatar.substring(6), size);
    if ("local-agent".equals(bot.optString("source"))) return a.pc.avatar(bot.optString("id"), size);
    if (!avatar.isEmpty()) return a.pc.avatar(bot.optString("name"), size);
    int[] colors = {0xff65c9b5, 0xffada2fa, 0xff8ac7f4, 0xfffac475};
    int color = colors[Math.floorMod(bot.optString("id").hashCode(), colors.length)];
    View face = new View(a) {
      final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);

      protected void onDraw(Canvas canvas) {
        float r = getWidth() / 2f;
        paint.setColor(color);
        canvas.drawCircle(r, r, r * .91f, paint);
        paint.setColor(0xff192d38);
        for (int i = -1; i <= 1; i += 2) {
          float x = r + i * r * .29f;
          canvas.drawOval(x - r * .09f, r * .8f, x + r * .09f, r * 1.16f, paint);
        }
      }
    };
    face.setLayoutParams(new LinearLayout.LayoutParams(a.dp(size), a.dp(size)));
    face.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
    return face;
  }

  // The message list is rebuilt on selection. Animate only the new
  // highlight, keeping both buttons in their final positions throughout.
  static void slide(View highlight, int from, int to) {
    if (from == to || !motion(highlight.getContext())) return;
    highlight.addOnLayoutChangeListener(new View.OnLayoutChangeListener() {
      public void onLayoutChange(View v, int l, int t, int r, int b, int ol, int ot, int or, int ob) {
        v.removeOnLayoutChangeListener(this);
        int direction = v.getLayoutDirection() == View.LAYOUT_DIRECTION_RTL ? -1 : 1;
        v.setTranslationX(direction * (from - to) * (r - l));
        v.animate().translationX(0).setDuration(300).setUpdateListener(anim -> {
          float p = anim.getAnimatedFraction();
          v.setScaleX(1 + 1.2f * p * (1 - p));
        }).start();
      }
    });
  }

  static void reveal(ImageView image, MainActivity a) {
    if (!motion(a)) return;
    image.setForeground(new Drawable() {
      final Paint paint = new Paint();
      long start;

      public void draw(Canvas canvas) {
        if (start == 0) start = image.getDrawingTime();
        float p = (image.getDrawingTime() - start) / 360f;
        if (p >= 1) return;
        int step = Math.max(a.dp(16), image.getWidth() / 18);
        paint.setColor(a.WHITE);
        Rect clip = canvas.getClipBounds();
        for (int y = clip.top / step; y * step < clip.bottom; y++)
          for (int x = 0; x * step < clip.right; x++) {
            float phase = (x * 73 + y * 31 + x * y * 17) % 101 / 101f;
            if (phase > p) {
              paint.setAlpha((int) (150 + 90 * phase));
              canvas.drawRect(x * step, y * step, (x + 1) * step, (y + 1) * step, paint);
            }
          }
        image.postInvalidateOnAnimation();
      }

      public void setAlpha(int alpha) { paint.setAlpha(alpha); }
      public void setColorFilter(ColorFilter filter) { paint.setColorFilter(filter); }
      public int getOpacity() { return PixelFormat.TRANSLUCENT; }
    });
  }
}
