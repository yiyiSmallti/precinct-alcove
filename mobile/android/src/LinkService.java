package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.IBinder;

// Keep the user's active computer connection alive while notifications are on.
// The desktop sends remote.taskAlert over the existing encrypted connection.
public final class LinkService extends Service {
  static boolean enabled(Context c) {
    return c.getSharedPreferences("options", 0).getBoolean("notify", false)
        && (Build.VERSION.SDK_INT < 33
            || c.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                == PackageManager.PERMISSION_GRANTED);
  }

  static void start(Context c) {
    if (enabled(c)) c.startForegroundService(new Intent(c, LinkService.class));
  }

  static void stop(Context c) {
    c.stopService(new Intent(c, LinkService.class));
  }

  static Notification notification(Context c, String channel, String title, String message) {
    PendingIntent open =
        PendingIntent.getActivity(
            c,
            0,
            new Intent(c, MainActivity.class)
                .setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    return new Notification.Builder(c, channel)
        .setSmallIcon(android.R.drawable.stat_notify_chat)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentTitle(title)
        .setContentText(message)
        .setContentIntent(open)
        .setOngoing(channel.equals("link"))
        .setAutoCancel(channel.equals("alerts"))
        .build();
  }

  // The system may start the service before the activity.
  private static void language(Context c) {
    Strings.use(c.getSharedPreferences("options", 0).getString("lang", Strings.SYSTEM));
  }

  // Whether the system would show an alert: the permission, the app's switch and
  // the channel's own.
  static boolean allowed(Context c) {
    NotificationManager m = c.getSystemService(NotificationManager.class);
    if (!m.areNotificationsEnabled()) return false;
    NotificationChannel channel = m.getNotificationChannel("alerts");
    return channel == null || channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
  }

  static void alert(Context c, String title, String message, int id) {
    if (enabled(c)) show(c, title, message, id);
  }

  static void show(Context c, String title, String message, int id) {
    language(c);
    NotificationManager m = c.getSystemService(NotificationManager.class);
    m.createNotificationChannel(
        new NotificationChannel("alerts", tr("任务提醒"), NotificationManager.IMPORTANCE_DEFAULT));
    m.notify("tasks", id, notification(c, "alerts", title, message));
  }

  public void onCreate() {
    super.onCreate();
    language(this);
    getSystemService(NotificationManager.class)
        .createNotificationChannel(
            new NotificationChannel("link", tr("电脑连接"), NotificationManager.IMPORTANCE_LOW));
    startForeground(1, notification(this, "link", tr("AlcoveGO 已连接"), tr("正在接收电脑上的任务提醒，点按返回应用")));
  }

  public IBinder onBind(Intent i) {
    return null;
  }

  public int onStartCommand(Intent i, int flags, int id) {
    return START_NOT_STICKY;
  }
}
