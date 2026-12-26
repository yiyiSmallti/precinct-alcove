package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.content.SharedPreferences;
import org.json.*;

// What the remote desktop remembers for each computer, and what each choice asks of it.
final class ScreenOptions {
  static final String AUTO = "auto", SHARP = "sharp", SAVER = "saver";
  static final String[] QUALITIES = {AUTO, SHARP, SAVER};

  private final SharedPreferences store;
  private final String computer;

  ScreenOptions(SharedPreferences store, String computer) {
    this.store = store;
    this.computer = computer;
  }

  private String key(String name) {
    return "screen." + name + "." + computer;
  }

  long display() {
    return store.getLong(key("display"), 0);
  }

  void display(long id) {
    store.edit().putLong(key("display"), id).apply();
  }

  String quality() {
    String v = store.getString(key("quality"), AUTO);
    return v.equals(SHARP) || v.equals(SAVER) ? v : AUTO;
  }

  void quality(String v) {
    store.edit().putString(key("quality"), v).apply();
  }

  boolean sound() {
    return store.getBoolean(key("sound"), true);
  }

  void sound(boolean on) {
    store.edit().putBoolean(key("sound"), on).apply();
  }

  boolean trackpad() {
    return store.getBoolean(key("trackpad"), false);
  }

  void trackpad(boolean on) {
    store.edit().putBoolean(key("trackpad"), on).apply();
  }

  // A window resize must not enable a virtual display on the next connection.
  boolean fit(long window) {
    return store.getBoolean(key(window == 0 ? "fit" : "fitWindow"), false);
  }

  void fit(long window, boolean on) {
    store.edit().putBoolean(key(window == 0 ? "fit" : "fitWindow"), on).apply();
  }

  void forget() {
    SharedPreferences.Editor e = store.edit();
    for (String name : new String[] {"display", "quality", "sound", "trackpad", "fit", "fitWindow"})
      e.remove(key(name));
    e.apply();
  }

  static String label(String quality) {
    return quality.equals(SHARP) ? tr("清晰") : quality.equals(SAVER) ? tr("省流量") : tr("自动");
  }

  static String about(String quality) {
    return quality.equals(SHARP)
        ? tr("按显示器原本的清晰度，每秒 30 帧")
        : quality.equals(SAVER) ? tr("画面较小，每秒 20 帧，最多约 0.7 GB/小时") : tr("跟着网络调整，最高每秒 60 帧");
  }

  // The computer writes Chinese; some of its notes end in macOS' own words.
  static String note(String s) {
    String known = tr(s);
    int colon = s.indexOf('：') + 1;
    if (!known.equals(s) || colon == 0) return known;
    return tr(s.substring(0, colon)) + tr(s.substring(colon));
  }

  // The display last used if it is still there, else the main one.
  static JSONObject pick(JSONArray displays, long last) {
    JSONObject main = null;
    for (int i = 0; displays != null && i < displays.length(); i++) {
      JSONObject d = displays.optJSONObject(i);
      if (d == null) continue;
      if (last != 0 && d.optLong("id") == last) return d;
      if (main == null || d.optBoolean("main") && !main.optBoolean("main")) main = d;
    }
    return main;
  }

  // The computer's points for one dp. At one to one hardly any Mac app fits the width of a phone.
  static final double FIT = 1.3;

  // Older hosts silently ignore the preview flag. Only request a picture
  // from them after the user explicitly chooses to open the desktop.
  static boolean canPreview(JSONObject list) {
    return Boolean.TRUE.equals(list.opt("canPreview"));
  }

  static JSONObject preview(long display) {
    return obj(
        "displayId", display, "maxWidth", 800, "fps", 10,
        "bitrateKbps", 650, "maxKbps", 650, "audio", false,
        "localCursor", false, "preview", true, "frameFeedback", true, "pulse", true);
  }

  // The request for remote.screen.start. The phone's decoder may not take a display's own width.
  static JSONObject start(String quality, long display, boolean sound, int widest) {
    boolean sharp = quality.equals(SHARP), saver = quality.equals(SAVER);
    JSONObject r =
        obj(
            "displayId",
            display,
            "maxWidth",
            saver ? 1280 : sharp ? Math.max(0, widest) : 1920,
            "fps",
            saver ? 20 : sharp ? 30 : 60,
            "audio",
            sound,
            "localCursor",
            false,
            // Above 4000 the computer does not follow what the phone acknowledges.
            "bitrateKbps",
            saver ? 1500 : 4000,
            "frameFeedback",
            true,
            "pulse",
            true);
    // It starts at bitrateKbps and rises to this while the connection is clear.
    if (saver || sharp)
      try {
        r.put("maxKbps", saver ? 1500 : 12_000);
      } catch (JSONException e) {
        throw new IllegalStateException(e);
      }
    return r;
  }
}
