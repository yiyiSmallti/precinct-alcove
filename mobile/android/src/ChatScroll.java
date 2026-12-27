package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.view.*;
import android.widget.*;

// Follow the newest message on keyboard and composer resizes, but leave
// history alone when the reader has scrolled up. Keep the jump button out
// of the tappable area of approvals.
final class ChatScroll {
  private final ScrollView scroll;
  private final View body;
  private final int threshold;
  private final ImageView jump;

  ChatScroll(MainActivity a, ScrollView scroll, View body, LinearLayout footer) {
    this.scroll = scroll;
    this.body = body;
    threshold = a.dp(64);
    jump = a.pc.circle(R.drawable.ic_expand, tr("回到最新"), this::latest);
    LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(a.dp(48), a.dp(48));
    at.gravity = Gravity.END;
    at.rightMargin = a.dp(16);
    footer.addView(jump, at);
    jump.setVisibility(View.GONE);
    scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> update());
    scroll.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> {
      int before = ob - ot;
      if (before > 0 && b - t < before && remaining(before) <= threshold) latest();
      else update();
    });
  }

  private int remaining(int height) {
    return body.getHeight() - height - scroll.getScrollY();
  }

  boolean atBottom() {
    return remaining(scroll.getHeight()) <= threshold;
  }

  void latest() {
    scroll.post(() -> {
      if (!scroll.isAttachedToWindow()) return;
      scroll.scrollTo(0, body.getHeight());
      update();
    });
  }

  private void update() {
    // The button itself takes one row. Let it disappear only after that
    // distance has also been scrolled, so the layout cannot oscillate.
    int space = jump.getVisibility() == View.VISIBLE ? jump.getHeight() : 0;
    int below = remaining(scroll.getHeight()) - space;
    jump.setVisibility(below > threshold ? View.VISIBLE : View.GONE);
  }
}
