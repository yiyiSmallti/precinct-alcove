package cloud.precinct.alcovego;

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

  static boolean isEnglish(Context c) {
    String pref = c.getSharedPreferences("options", 0).getString("lang", Strings.LANG_SYSTEM);
    return Strings.isEnglish(pref, java.util.Locale.getDefault());
  }

  static void alert(Context c, String title, String message, int id) {
    if (!enabled(c)) return;
    boolean en = isEnglish(c);
    NotificationManager m = c.getSystemService(NotificationManager.class);
    m.createNotificationChannel(
        new NotificationChannel(
            "alerts", Strings.tr(en, "任务提醒", "Task alerts"), NotificationManager.IMPORTANCE_DEFAULT));
    m.notify("tasks", id, notification(c, "alerts", title, message));
  }

  public void onCreate() {
    super.onCreate();
    boolean en = isEnglish(this);
    getSystemService(NotificationManager.class)
        .createNotificationChannel(
            new NotificationChannel(
                "link", Strings.tr(en, "电脑连接", "Computer link"), NotificationManager.IMPORTANCE_LOW));
    startForeground(
        1,
        notification(
            this,
            "link",
            Strings.tr(en, "AlcoveGO 已连接", "AlcoveGO connected"),
            Strings.tr(en, "正在接收电脑上的任务提醒，点按返回应用", "Receiving task alerts from your computer")));
  }

  public IBinder onBind(Intent i) {
    return null;
  }

  public int onStartCommand(Intent i, int flags, int id) {
    return START_NOT_STICKY;
  }
}
