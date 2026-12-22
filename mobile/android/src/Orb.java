package cloud.precinct.alcovego;

import android.animation.ValueAnimator;
import android.content.Context;
import android.graphics.*;
import android.view.View;
import java.util.*;
import org.json.JSONObject;

// The thinking orb: where a turn is at work, a small sphere of dots whose
// motion says the kind of work. The desktop's internal/orb computes it.
final class Orb extends View {
  static {
    System.loadLibrary("alcovemesh");
  }

  // Numbered as in internal/orb.
  static final int WORKING = 0,
      SEARCHING = 1,
      SOLVING = 2,
      LISTENING = 3,
      CONNECTING = 4,
      WEAVING = 5,
      COMPOSING = 6,
      BREATHING = 7,
      SHAPING = 8;

  private static native float[] frame(int state, boolean still, boolean dark);

  private final int state;
  private final boolean dark;
  private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);

  Orb(Context c, int state, boolean dark) {
    super(c);
    this.state = state;
    this.dark = dark;
    // The words beside it say what is being done.
    setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
  }

  // While a call runs: reading and searching search, writing composes, a
  // command solves, a subagent connects, anything else works.
  static int running(JSONObject e) {
    if (!e.optString("agent").isEmpty()) return CONNECTING;
    switch (e.optString("toolName").toLowerCase(Locale.ROOT)) {
      case "read":
      case "read_file":
      case "view":
      case "ls":
      case "list":
      case "glob":
      case "grep":
      case "search":
      case "fetch":
      case "webfetch":
      case "web_fetch":
      case "browser_open":
      case "browser_snapshot":
        return SEARCHING;
      case "write":
      case "write_file":
      case "create":
      case "edit":
      case "edit_file":
      case "str_replace":
      case "multiedit":
      case "apply_patch":
        return COMPOSING;
      case "bash":
      case "shell":
      case "exec":
      case "sh":
      case "zsh":
      case "command":
      case "terminal":
      case "exec_command":
      case "run_command":
      case "shell_command":
      case "execute_command":
        return SOLVING;
      case "subagent":
        return CONNECTING;
      default:
        return WORKING;
    }
  }

  // What the turn does now: the call that runs, else thinking, each stretch
  // of which takes the next of the states no tool has, counted by the
  // turn's calls before it, as the desktop counts.
  static int now(List<JSONObject> entries) {
    int[] thinking = {BREATHING, WEAVING, SHAPING, LISTENING};
    int calls = 0;
    for (int i = entries.size() - 1; i >= 0; i--) {
      JSONObject e = entries.get(i);
      if ("user".equals(e.optString("kind"))) break;
      if (!"tool".equals(e.optString("kind"))) continue;
      if (!e.optBoolean("done")) return running(e);
      calls++;
    }
    return thinking[calls % thinking.length];
  }

  @Override
  protected void onDraw(Canvas c) {
    boolean still = !ValueAnimator.areAnimatorsEnabled();
    float[] f = frame(state, still, dark);
    float z = Math.min(getWidth(), getHeight()) / 20f;
    int at = 1;
    // Lines first, so the dots sit on their edges.
    paint.setStyle(Paint.Style.STROKE);
    for (int n = (int) f[0]; n > 0; n--, at += 7) {
      paint.setStrokeWidth(f[at + 4] * z);
      ink(f[at + 5], f[at + 6]);
      c.drawLine(f[at] * z, f[at + 1] * z, f[at + 2] * z, f[at + 3] * z, paint);
    }
    paint.setStyle(Paint.Style.FILL);
    for (; at < f.length; at += 5) {
      ink(f[at + 3], f[at + 4]);
      c.drawCircle(f[at] * z, f[at + 1] * z, f[at + 2] * z, paint);
    }
    if (!still) postInvalidateOnAnimation();
  }

  private void ink(float grey, float alpha) {
    int g = (int) grey;
    paint.setColor(Color.argb(Math.round(alpha * 255), g, g, g));
  }
}
