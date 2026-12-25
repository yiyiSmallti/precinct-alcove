package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.content.*;
import android.net.Uri;
import android.os.*;
import android.service.notification.StatusBarNotification;
import java.util.*;
import org.json.JSONObject;

// The notifications about tasks: one for each request and one for the latest
// word on each conversation.
final class Alerts {
  // What a tap opens: an AlertPlan. And the reply that did not go out, by a
  // number, so that no other app can put words into the message box.
  static final String OPEN = "open", UNSENT = "unsent";
  private static final Map<String, String> unsent = new HashMap<>();

  private final Context app;

  Alerts(Context app) {
    this.app = app;
  }

  private NotificationManager manager() {
    return app.getSystemService(NotificationManager.class);
  }

  // Whether the system would show an alert: the permission, the app's switch and
  // the channel's own.
  static boolean allowed(Context c) {
    NotificationManager m = c.getSystemService(NotificationManager.class);
    if (!m.areNotificationsEnabled()) return false;
    NotificationChannel channel = m.getNotificationChannel("alerts");
    return channel == null || channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
  }

  // The system may start the service before the screen.
  static void language(Context c) {
    Strings.use(new Prefs(c.getSharedPreferences("options", 0)).language());
  }

  private Notification.Builder builder(String title, String text) {
    language(app);
    manager()
        .createNotificationChannel(
            new NotificationChannel(
                "alerts", tr("任务提醒"), NotificationManager.IMPORTANCE_DEFAULT));
    return new Notification.Builder(app, "alerts")
        .setSmallIcon(android.R.drawable.stat_notify_chat)
        .setContentTitle(title)
        .setContentText(text)
        .setAutoCancel(true)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setPublicVersion(
            new Notification.Builder(app, "alerts")
                .setSmallIcon(android.R.drawable.stat_notify_chat)
                .setContentTitle("AlcoveGO")
                .setContentText(tr("有新的待处理事项"))
                .build());
  }

  // Two of these differ by their address, or the system would take the later
  // one for the earlier.
  private static Uri address(AlertPlan plan, String what) {
    return new Uri.Builder().scheme("alcovego").authority(what).appendPath(plan.key()).build();
  }

  private PendingIntent open(AlertPlan plan, String reply) {
    Intent i =
        new Intent(app, MainActivity.class)
            .setData(address(plan, "open"))
            .setFlags(
                Intent.FLAG_ACTIVITY_NEW_TASK
                    | Intent.FLAG_ACTIVITY_SINGLE_TOP
                    | Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(OPEN, plan.save().toString());
    if (!reply.isEmpty()) {
      String id = UUID.randomUUID().toString();
      unsent.put(id, reply);
      i.putExtra(UNSENT, id);
    }
    return PendingIntent.getActivity(
        app, 0, i, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
  }

  static String unsent(Intent i) {
    String text = unsent.remove(String.valueOf(i.getStringExtra(UNSENT)));
    return text == null ? "" : text;
  }

  private Notification.Action answer(AlertPlan plan, String what, String label) {
    boolean reply = what.equals(LinkService.REPLY);
    PendingIntent send =
        PendingIntent.getForegroundService(
            app,
            0,
            new Intent(app, LinkService.class)
                .setAction(what)
                .setData(address(plan, what))
                .putExtra(OPEN, plan.save().toString()),
            PendingIntent.FLAG_UPDATE_CURRENT
                // The system writes the reply into it.
                | (reply ? PendingIntent.FLAG_MUTABLE : PendingIntent.FLAG_IMMUTABLE));
    Notification.Action.Builder b =
        new Notification.Action.Builder(null, label, send).setAuthenticationRequired(true);
    if (reply) {
      b.addRemoteInput(
          new RemoteInput.Builder(LinkService.TEXT)
              .setLabel(plan.asks() ? tr("填写回答") : tr("继续说…"))
              .build());
      b.setAllowGeneratedReplies(false);
    }
    return b.build();
  }

  void show(AlertPlan plan) {
    if (plan.asks()) asked.add(plan.key());
    Notification.Builder b =
        builder(plan.title, plan.text)
            .setSubText(plan.name)
            .setStyle(new Notification.BigTextStyle().bigText(plan.text))
            .setContentIntent(open(plan, ""))
            // A request is told twice, as itself and as an alert.
            .setOnlyAlertOnce(plan.asks());
    // Before Android 12 the system does not ask for the phone to be unlocked
    // first, so there the answer is given in the app.
    if (Build.VERSION.SDK_INT >= 31) {
      if (plan.allow) b.addAction(answer(plan, LinkService.ALLOW, tr("允许一次")));
      if (plan.reject) b.addAction(answer(plan, LinkService.REJECT, tr("拒绝")));
      if (plan.reply)
        b.addAction(answer(plan, LinkService.REPLY, plan.asks() ? tr("回答") : tr("回复")));
    }
    if (plan.asks() && !plan.allow && !plan.reply)
      b.addAction(new Notification.Action.Builder(null, tr("查看"), open(plan, "")).build());
    manager().notify(plan.key(), 1, b.build());
  }

  // The request is over, or the message is in.
  void done(AlertPlan plan) {
    manager().cancel(plan.key(), 1);
  }

  // The conversation is open: its finished turn needs no telling any more.
  void read(String computer, String session) {
    AlertPlan plan = new AlertPlan();
    plan.computer = computer;
    plan.session = session;
    done(plan);
  }

  void failed(AlertPlan plan, String reply, String why) {
    String text = why + (reply.isEmpty() ? "" : "\n" + tr("没有发出：") + reply);
    manager()
        .notify(
            plan.key(),
            1,
            builder(tr("没有完成，点按打开会话处理"), text)
                .setStyle(new Notification.BigTextStyle().bigText(text))
                .setContentIntent(open(plan, reply))
                .build());
  }

  void refused(JSONObject computer, String why) {
    AlertPlan plan = new AlertPlan();
    plan.computer = computer.optString("id");
    manager()
        .notify(
            "refused",
            1,
            builder(tr("后台提醒已停止"), computer.optString("name") + " · " + why)
                .setContentIntent(open(plan, ""))
                .build());
  }

  void resolved(JSONObject computer, String request) {
    if (request.isEmpty()) return;
    AlertPlan plan = new AlertPlan();
    plan.computer = computer.optString("id");
    plan.request = request;
    done(plan);
  }

  void test() {
    manager()
        .notify(
            "test",
            1,
            builder("AlcoveGO", tr("这是一条测试通知。看到它就说明通知可用。"))
                .setContentIntent(open(new AlertPlan(), ""))
                .build());
  }

  // The time of the last alert that was heard, so that the ones that came
  // without a connection are told afterwards.
  private SharedPreferences marks() {
    return app.getSharedPreferences("alerts", 0);
  }

  void seen(JSONObject computer, long at) {
    String id = computer.optString("id");
    if (at > marks().getLong(id, 0)) marks().edit().putLong(id, at).apply();
  }

  void forget(String computer) {
    marks().edit().remove(computer).apply();
    for (StatusBarNotification n : manager().getActiveNotifications())
      if (n.getTag() != null && n.getTag().contains(":" + computer + ":"))
        manager().cancel(n.getTag(), n.getId());
  }

  void missed(JSONObject state, JSONObject computer, Prefs prefs) {
    long since = marks().getLong(computer.optString("id"), 0);
    seen(computer, AlertPlan.newest(state));
    List<AlertPlan> plans = AlertPlan.missed(state, computer, since);
    Set<String> open = new HashSet<>(), shown = new HashSet<>();
    for (AlertPlan p : plans) open.add(p.key());
    String mine = "request:" + computer.optString("id") + ":";
    for (StatusBarNotification n : manager().getActiveNotifications()) {
      String tag = n.getTag();
      if (tag == null) continue;
      shown.add(tag);
      // Answered elsewhere while there was no connection.
      if (tag.startsWith(mine) && !open.contains(tag)) manager().cancel(tag, n.getId());
    }
    for (AlertPlan p : plans)
      if (prefs.alerts(p.type) && !(p.asks() && (shown.contains(p.key()) || asked.contains(p.key()))))
        show(p);
  }

  // Requests told about already. One that was swiped away does not come back.
  private final Set<String> asked = new HashSet<>();
}
