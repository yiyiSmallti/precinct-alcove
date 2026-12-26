package cloud.precinct.alcovego;

import android.content.SharedPreferences;
import java.util.*;

// The choices kept on this phone and what each one means. Nothing saved is the
// default, and a value this version does not know counts as nothing saved.
final class Prefs {
  static final String LIGHT = "light", DARK = "dark", SYSTEM = "system";
  static final int CHAT_MIN = 12, CHAT_MAX = 28, CHAT_SIZE = 17;
  static final int CODE_MIN = 10, CODE_MAX = 24, CODE_SIZE = 14;
  static final List<String> THEMES = Arrays.asList(SYSTEM, LIGHT, DARK),
      LANGUAGES = Arrays.asList(SYSTEM, Strings.ZH, Strings.EN),
      SPACINGS = Arrays.asList("compact", "default", "relaxed"),
      VOICE_LANGUAGES =
          Arrays.asList("", "zh-CN", "zh-TW", "yue-Hant-HK", "en-US", "ja-JP", "ko-KR"),
      ALERTS = Arrays.asList("approval", "question", "done", "failed", "progress", "other"),
      FONTS = Arrays.asList("typewriter", "mono"),
      CURSORS = Arrays.asList("outline", "block", "bar", "underline");
  static final List<Integer> LINE_HEIGHTS = Arrays.asList(100, 120, 140),
      HISTORY = Arrays.asList(500, 2000, 10000);

  private final SharedPreferences store;

  Prefs(SharedPreferences store) {
    this.store = store;
  }

  private String choice(String key, List<String> known) {
    String v = store.getString(key, "");
    return known.contains(v) ? v : known.get(0);
  }

  void choose(String key, String value) {
    store.edit().putString(key, value).apply();
  }

  private int number(String key, List<Integer> known) {
    int v = store.getInt(key, known.get(0));
    return known.contains(v) ? v : known.get(0);
  }

  void number(String key, int value) {
    store.edit().putInt(key, value).apply();
  }

  void turn(String key, boolean on) {
    store.edit().putBoolean(key, on).apply();
  }

  boolean recentChats() {
    return store.getBoolean("messages.recent", false);
  }

  // Look.

  String theme() {
    return choice("theme", THEMES);
  }

  boolean dark(boolean system) {
    return theme().equals(SYSTEM) ? system : theme().equals(DARK);
  }

  String language() {
    return choice("lang", LANGUAGES);
  }

  // Chat.

  private int clamp(int v, int min, int max) {
    return Math.max(min, Math.min(max, v));
  }

  int chatSize() {
    return clamp(store.getInt("chatSize", CHAT_SIZE), CHAT_MIN, CHAT_MAX);
  }

  int codeSize() {
    return clamp(store.getInt("codeSize", CODE_SIZE), CODE_MIN, CODE_MAX);
  }

  String spacing() {
    String v = store.getString("chatSpacing", "");
    return SPACINGS.contains(v) ? v : "default";
  }

  // Extra space between lines, in dp, on top of what the text had before.
  int lineGap(int normal) {
    switch (spacing()) {
      case "compact":
        return Math.max(0, normal - 4);
      case "relaxed":
        return normal + 5;
      default:
        return normal;
    }
  }

  // The same choice for the pages drawn in a web view.
  String lineHeight() {
    switch (spacing()) {
      case "compact":
        return "1.4";
      case "relaxed":
        return "1.95";
      default:
        return "1.65";
    }
  }

  boolean terminalFirst() {
    return store.getBoolean("terminalFirst", false);
  }

  // Watching a terminal needs the computer, so offline always shows the chat.
  boolean opensTerminal(boolean terminal, boolean connected) {
    return terminalFirst() && terminal && connected;
  }

  // Recent conversations are kept on this phone, for reading without the computer.
  boolean keepsChats() {
    return store.getBoolean("keepChats", true);
  }

  boolean enterSends() {
    return store.getBoolean("enterSends", false);
  }

  // Alerts. Every kind is on until it is turned off.

  static String alert(String method, String kind) {
    if (method.equals("remote.approval.new") || method.equals("approval.new")) return "approval";
    if (method.equals("remote.question.new") || method.equals("question.new")) return "question";
    switch (kind) {
      case "approval":
      case "question":
      case "done":
      case "failed":
        return kind;
      case "stopped":
        return "failed";
      case "started":
      case "followUp":
        return "progress";
      default:
        return "other";
    }
  }

  boolean alerts(String type) {
    return store.getBoolean("alert." + type, true);
  }

  // Voice.

  String voiceLanguage() {
    return choice("voiceLang", VOICE_LANGUAGES);
  }

  String heardIn(boolean english) {
    String v = voiceLanguage();
    return !v.isEmpty() ? v : english ? "en-US" : "zh-CN";
  }

  boolean voiceHold() {
    return store.getBoolean("voiceHold", false);
  }

  boolean voiceStops() {
    return store.getBoolean("voiceStops", true);
  }

  // Links.

  boolean linksInApp() {
    return store.getBoolean("linksInApp", false);
  }

  // Terminal. Its text size and keys are in TerminalPrefs.

  String font() {
    return choice("termFamily", FONTS);
  }

  String cursor() {
    return choice("termCursor", CURSORS);
  }

  boolean cursorBlinks() {
    return store.getBoolean("termBlink", false);
  }

  int termLine() {
    return number("termLine", LINE_HEIGHTS);
  }

  int termHistory() {
    return number("termHistory", HISTORY);
  }

  // What xterm is given, as JSON.
  String terminal(int size) {
    return Remote.obj(
            "fontSize",
            size,
            "fontFamily",
            font().equals("mono") ? "monospace" : "courier-new, courier, monospace",
            "lineHeight",
            termLine() / 100.0,
            "scrollback",
            termHistory(),
            "cursor",
            cursor(),
            "blink",
            cursorBlinks())
        .toString();
  }
}
