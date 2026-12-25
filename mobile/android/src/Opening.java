package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.rows;
import static cloud.precinct.alcovego.Strings.tr;

import android.content.Intent;
import android.os.SystemClock;
import org.json.JSONObject;

// Where a tapped notification leads: its computer, then its conversation, as
// soon as the phone knows it.
final class Opening {
  // After this the person is busy with something else.
  private static final long LATE = 30_000;

  private final MainActivity a;
  private AlertPlan plan;
  private String typed = "";
  private long until;
  private boolean called;

  Opening(MainActivity a) {
    this.a = a;
  }

  // True when the intent leads somewhere. It does so once.
  boolean take(Intent i) {
    String saved = i == null ? null : i.getStringExtra(Alerts.OPEN);
    if (saved == null) return false;
    AlertPlan to = AlertPlan.restore(saved);
    String reply = Alerts.unsent(i);
    i.removeExtra(Alerts.OPEN);
    if ((i.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0) return false;
    if (to.computer.isEmpty()) return false;
    if (a.computers.optJSONObject(to.computer) == null) {
      a.toast(tr("这台电脑的配对已从手机移除"));
      return false;
    }
    plan = to;
    typed = reply;
    called = false;
    until = SystemClock.elapsedRealtime() + LATE;
    return true;
  }

  // The computer to call first, when the app starts from a notification.
  JSONObject computer() {
    return plan == null ? null : a.computers.optJSONObject(plan.computer);
  }

  // Goes on when a state has come in or a write has ended.
  void go() {
    if (plan == null) return;
    if (SystemClock.elapsedRealtime() > until) {
      plan = null;
      return;
    }
    if (a.demo() || !a.computer().equals(plan.computer)) {
      JSONObject to = computer();
      // Asked once: the person may want to stay with an unsaved edit.
      if (to == null || called) plan = null;
      else {
        called = true;
        a.selectComputer(to);
      }
      return;
    }
    if (!a.state.has("role") || a.writing()) return;
    JSONObject known = AlertPlan.task(a.state, plan.workspace, plan.session);
    // The list on this phone may be older than the conversation.
    if (known == null && !a.synced()) return;
    AlertPlan to = plan;
    plan = null;
    Runnable show =
        () -> {
          a.controls.discard();
          a.mirror.close();
          a.remoteDesktop.close();
          show(to, known);
        };
    if (!a.controls.leave(show)) show.run();
  }

  private void show(AlertPlan to, JSONObject known) {
    if (known != null) {
      String wid = known.optString("workspace"), sid = to.session;
      JSONObject task = known.optJSONObject("task");
      if (!typed.isEmpty()) {
        String key = Outbox.key(a.computer(), wid, sid), draft = a.mail.draft(key);
        a.mail.draft(key, draft.isEmpty() ? typed : draft + "\n" + typed);
        typed = "";
        // Drawn again with the words in the box.
        a.conversation.leave();
      }
      if (sid.equals(a.session) && wid.equals(a.project) && a.conversation.transcript != null)
        a.scroll.post(() -> a.scroll.fullScroll(android.view.View.FOCUS_DOWN));
      else {
        a.workspace.searching = false;
        a.tab = 0;
        a.openSession(wid, sid, task.optString("title"));
      }
      return;
    }
    if (to.asks()) a.workspace.group = 0;
    a.switchTab(to.asks() ? 2 : 0);
    for (JSONObject bot : rows(a.state, "bots"))
      if (!to.bot.isEmpty() && to.bot.equals(bot.optString("id"))) a.workspace.bot(bot);
    // A notification about Index's own conversation opens it.
    if (RuntimeNames.BUTLER_BOT.equals(to.bot) && RuntimeNames.butler(a.state))
      a.workspace.butler(RuntimeNames.BUTLER_BOT);
  }
}
