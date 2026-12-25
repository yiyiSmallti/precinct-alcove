package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.os.*;
import java.util.UUID;

// Keeps the process while background alerts are on, with or without a screen.
// Link has the connection. The type is connectedDevice, which Android gives no
// time limit, unlike dataSync.
public final class LinkService extends Service {
  static final String WAKE = "wake", ALLOW = "allow", REJECT = "reject", REPLY = "reply";
  static final String TEXT = "text";
  private static final int ID = 1;
  private static boolean running, online = true;

  static boolean enabled(Context c) {
    return c.getSharedPreferences("options", 0).getBoolean("notify", false)
        && (Build.VERSION.SDK_INT < 33
            || c.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                == PackageManager.PERMISSION_GRANTED);
  }

  static void start(Context c) {
    if (running || !enabled(c)) return;
    try {
      c.startForegroundService(new Intent(c, LinkService.class));
    } catch (IllegalStateException e) {
      // Not from the background. The next time the app is opened starts it.
    }
  }

  static void stop(Context c) {
    c.stopService(new Intent(c, LinkService.class));
  }

  // What the lasting notification says about the connection.
  static void connected(Context c, boolean yes) {
    if (online == yes) return;
    online = yes;
    if (running) c.getSystemService(NotificationManager.class).notify(ID, status(c));
  }

  private static Notification status(Context c) {
    Alerts.language(c);
    c.getSystemService(NotificationManager.class)
        .createNotificationChannel(
            new NotificationChannel("link", tr("电脑连接"), NotificationManager.IMPORTANCE_LOW));
    PendingIntent open =
        PendingIntent.getActivity(
            c,
            0,
            new Intent(c, MainActivity.class)
                .setFlags(
                    Intent.FLAG_ACTIVITY_NEW_TASK
                        | Intent.FLAG_ACTIVITY_SINGLE_TOP
                        | Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    return new Notification.Builder(c, "link")
        .setSmallIcon(android.R.drawable.stat_notify_chat)
        .setContentTitle(online ? tr("AlcoveGO 已连接") : tr("AlcoveGO 正在重新连接"))
        .setContentText(
            online ? tr("正在接收电脑上的任务提醒，点按返回应用") : tr("电脑暂时连不上，连上后继续接收提醒"))
        .setContentIntent(open)
        .setOngoing(true)
        .setOnlyAlertOnce(true)
        .build();
  }

  @Override
  public IBinder onBind(Intent i) {
    return null;
  }

  @Override
  public int onStartCommand(Intent i, int flags, int id) {
    try {
      if (Build.VERSION.SDK_INT >= 29)
        startForeground(ID, status(this), ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE);
      else startForeground(ID, status(this));
    } catch (RuntimeException e) {
      // The system restarted the process but does not let it stay.
      stopSelf();
      return START_NOT_STICKY;
    }
    running = true;
    if (!enabled(this)) {
      stopSelf();
      return START_NOT_STICKY;
    }
    Link link = Link.get(this);
    link.serve();
    String what = i == null ? null : i.getAction();
    if (ALLOW.equals(what) || REJECT.equals(what) || REPLY.equals(what)) answer(link, what, i);
    return START_STICKY;
  }

  private void answer(Link link, String what, Intent i) {
    AlertPlan plan = AlertPlan.restore(String.valueOf(i.getStringExtra(Alerts.OPEN)));
    String text = "";
    if (what.equals(REPLY)) {
      Bundle typed = RemoteInput.getResultsFromIntent(i);
      CharSequence said = typed == null ? null : typed.getCharSequence(TEXT);
      text = said == null ? "" : said.toString().trim();
      if (text.isEmpty()) {
        link.alerts.show(plan);
        return;
      }
    }
    link.answer(plan, what, text, UUID.randomUUID().toString());
  }

  @Override
  public void onDestroy() {
    running = false;
    Link.get(this).unserve();
    super.onDestroy();
  }
}
