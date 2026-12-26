package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.view.*;
import android.widget.*;

// The chat stays open below a silent video. Only the separate takeover
// button can enable input. No snapshot is saved in the conversation.
final class RemoteDesktopPeek {
  private final RemoteDesktop desk;
  private final MainActivity a;
  private final LinearLayout row;
  private final TextView state, take, retry;
  final Window owner;
  private final View bar;
  private final boolean alreadySecure;

  RemoteDesktopPeek(RemoteDesktop desk, Window owner, View bar) {
    this.desk = desk;
    this.owner = owner;
    this.bar = bar;
    a = desk.a;
    alreadySecure = (owner.getAttributes().flags & WindowManager.LayoutParams.FLAG_SECURE) != 0;
    row = a.row();
    row.setGravity(Gravity.CENTER_VERTICAL);
    a.pad(row, 12, 8);
    row.setBackgroundColor(a.pc.tint(a.BLUE));
    LinearLayout text = a.column();
    text.setPadding(a.dp(10), 0, 0, 0);
    TextView name = a.pc.line(a.desktop.optString("name"), 14, a.INK, true);
    name.setSingleLine();
    name.setEllipsize(android.text.TextUtils.TruncateAt.END);
    a.fill(text, name);
    state = a.pc.line("", 12, a.MUTED, false);
    a.fill(text, state);
    take = a.button(tr("接管"), a.BLUE, a.WHITE, desk::takeOver);
    text.addView(take);
    retry = a.button(tr("重新连接"), a.BLUE, a.WHITE, desk::restart);
    text.addView(retry);
    a.grow(row, text);
    row.addView(a.pc.circle(R.drawable.ic_screen_close, tr("关闭预览"), desk::close));
    update(false, false, false);
  }

  void attach(RemoteDesktopStage stage) {
    // The Index and group chat headers belong to a dialog. Protect the
    // window that actually contains the picture, not the one behind it.
    owner.addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    row.addView(stage, 0, new LinearLayout.LayoutParams(0, a.dp(94), 1.25f));
    ViewGroup parent = (ViewGroup) bar.getParent();
    parent.addView(row, parent.indexOfChild(bar) + 1, new LinearLayout.LayoutParams(-1, -2));
  }

  void update(boolean ready, boolean failed, boolean waiting) {
    retry.setVisibility(waiting ? View.VISIBLE : View.GONE);
    take.setVisibility(waiting ? View.GONE : View.VISIBLE);
    String status = failed ? tr("预览暂不可用") : waiting ? tr("还没有画面")
        : !ready ? tr("连接中…") : desk.stuck() ? tr("画面卡住") : tr("只看画面");
    if (!status.contentEquals(state.getText())) state.setText(status);
    String label = failed ? tr("查看原因") : desk.mayControl ? tr("接管") : tr("全屏查看");
    if (!label.contentEquals(take.getText())) take.setText(label);
    take.setEnabled(ready || failed);
    take.setAlpha(take.isEnabled() ? 1 : .45f);
  }

  void fullScreenOnly(RemoteDesktopStage stage) {
    row.removeView(stage);
    TextView note = a.text(tr("全屏连接可能中断其他设备的画面"), 13, a.INK, false);
    row.addView(note, 0, new LinearLayout.LayoutParams(0, -2, 1.25f));
    state.setSingleLine(false);
    state.setText(tr("更新电脑端可预览"));
    retry.setVisibility(View.GONE);
    take.setVisibility(View.VISIBLE);
    take.setText(tr("全屏连接"));
    take.setEnabled(true);
    take.setAlpha(1);
  }

  void detach(RemoteDesktopStage stage) {
    row.removeView(stage);
    if (row.getParent() instanceof ViewGroup) ((ViewGroup) row.getParent()).removeView(row);
    if (!alreadySecure) owner.clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
  }
}
