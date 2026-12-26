package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.view.KeyEvent;
import java.util.*;
import org.json.JSONObject;

// Key codes of a US Mac keyboard, and what the phone's keys and letters are on it. The iPhone's
// MacKey (ScreenTouch.swift) holds the same codes. Needs no running Android.
final class ScreenKeys {
  static final int SHIFT = 1, CONTROL = 2, OPTION = 4, COMMAND = 8;
  static final int RETURN = 36, TAB = 48, SPACE = 49, DELETE = 51, ESCAPE = 53;
  static final int LEFT = 123, RIGHT = 124, DOWN = 125, UP = 126;
  static final int HOME = 115, PAGE_UP = 116, FORWARD_DELETE = 117, END = 119, PAGE_DOWN = 121;
  private static final int COMMAND_KEY = 55;
  // F1 to F12.
  static final int[] F = {122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111};

  // The computer reports only the category of the active application.
  static final class Quick {
    final String label;
    final int code, modifiers;

    Quick(String label, int code, int modifiers) {
      this.label = label;
      this.code = code;
      this.modifiers = modifiers;
    }
  }

  static Quick[] quick(String layout) {
    if ("browser".equals(layout))
      return new Quick[] {
        new Quick(tr("后退"), 33, COMMAND), new Quick(tr("前进"), 30, COMMAND),
        new Quick(tr("地址栏"), 37, COMMAND), new Quick(tr("刷新"), 15, COMMAND)
      };
    if ("terminal".equals(layout))
      return new Quick[] {
        new Quick("⌃C", 8, CONTROL), new Quick("⌃A", 0, CONTROL), new Quick("⌃E", 14, CONTROL), new Quick("⌃L", 37, CONTROL)
      };
    return new Quick[0];
  }

  // The shortcuts offered by name, the same on both phones: key, modifiers.
  static final int[][] SHORTCUTS = {
    {8, COMMAND}, {9, COMMAND}, {6, COMMAND}, {0, COMMAND},
    {TAB, COMMAND}, {SPACE, COMMAND}, {13, COMMAND}, {20, COMMAND | SHIFT}
  };
  static final String[] SHORTCUT_KEYS = {"⌘C", "⌘V", "⌘Z", "⌘A", "⌘Tab", "⌘␣", "⌘W", "⇧⌘3"};

  static String[] shortcuts() {
    return new String[] {
      tr("复制"), tr("粘贴"), tr("撤销"), tr("全选"), tr("切换应用"), tr("聚焦搜索"), tr("关闭窗口"), tr("截图")
    };
  }

  private static final String PLAIN = "asdfhgzxcv\0bqweryt123465=97-80]ou[ip\0lj'k;\\,/nm.\0\0`",
      SHIFTED = "ASDFHGZXCV\0BQWERYT!@#$^%+(&_*)}OU{IP\0LJ\"K:|<?NM>\0\0~";

  // The key a character is on, with SHIFT in the upper half when it needs it, or -1.
  static int code(char c) {
    if (c == ' ') return SPACE;
    if (c == 0) return -1;
    int i = PLAIN.indexOf(c);
    if (i >= 0) return i;
    i = SHIFTED.indexOf(c);
    return i < 0 ? -1 : i | SHIFT << 16;
  }

  // Keys of a keyboard plugged into the phone, and the few an input method presses itself.
  static int hardware(int android) {
    if (android >= KeyEvent.KEYCODE_A && android <= KeyEvent.KEYCODE_Z)
      return code((char) ('a' + android - KeyEvent.KEYCODE_A));
    if (android >= KeyEvent.KEYCODE_0 && android <= KeyEvent.KEYCODE_9)
      return code((char) ('0' + android - KeyEvent.KEYCODE_0));
    if (android >= KeyEvent.KEYCODE_F1 && android <= KeyEvent.KEYCODE_F12)
      return F[android - KeyEvent.KEYCODE_F1];
    switch (android) {
      case KeyEvent.KEYCODE_ENTER:
      case KeyEvent.KEYCODE_NUMPAD_ENTER:
        return RETURN;
      case KeyEvent.KEYCODE_TAB:
        return TAB;
      case KeyEvent.KEYCODE_SPACE:
        return SPACE;
      case KeyEvent.KEYCODE_DEL:
        return DELETE;
      case KeyEvent.KEYCODE_FORWARD_DEL:
        return FORWARD_DELETE;
      case KeyEvent.KEYCODE_ESCAPE:
        return ESCAPE;
      case KeyEvent.KEYCODE_DPAD_LEFT:
        return LEFT;
      case KeyEvent.KEYCODE_DPAD_RIGHT:
        return RIGHT;
      case KeyEvent.KEYCODE_DPAD_UP:
        return UP;
      case KeyEvent.KEYCODE_DPAD_DOWN:
        return DOWN;
      case KeyEvent.KEYCODE_MOVE_HOME:
        return HOME;
      case KeyEvent.KEYCODE_MOVE_END:
        return END;
      case KeyEvent.KEYCODE_PAGE_UP:
        return PAGE_UP;
      case KeyEvent.KEYCODE_PAGE_DOWN:
        return PAGE_DOWN;
      case KeyEvent.KEYCODE_MINUS:
        return code('-');
      case KeyEvent.KEYCODE_EQUALS:
        return code('=');
      case KeyEvent.KEYCODE_LEFT_BRACKET:
        return code('[');
      case KeyEvent.KEYCODE_RIGHT_BRACKET:
        return code(']');
      case KeyEvent.KEYCODE_BACKSLASH:
        return code('\\');
      case KeyEvent.KEYCODE_SEMICOLON:
        return code(';');
      case KeyEvent.KEYCODE_APOSTROPHE:
        return code('\'');
      case KeyEvent.KEYCODE_GRAVE:
        return code('`');
      case KeyEvent.KEYCODE_COMMA:
        return code(',');
      case KeyEvent.KEYCODE_PERIOD:
        return code('.');
      case KeyEvent.KEYCODE_SLASH:
        return code('/');
      default:
        return -1;
    }
  }

  static int modifiers(int meta) {
    return ((meta & KeyEvent.META_SHIFT_ON) != 0 ? SHIFT : 0)
        | ((meta & KeyEvent.META_CTRL_ON) != 0 ? CONTROL : 0)
        | ((meta & KeyEvent.META_ALT_ON) != 0 ? OPTION : 0)
        | ((meta & KeyEvent.META_META_ON) != 0 ? COMMAND : 0);
  }

  // The modifiers held on the key bar, for the next key or click.
  int held;

  void toggle(int modifier) {
    held ^= modifier;
  }

  List<JSONObject> press(int code) {
    return press(code, 0);
  }

  List<JSONObject> press(int code, int with) {
    int m = held | with;
    held = 0;
    List<JSONObject> out = new ArrayList<>();
    // The app switcher stays up until the command key itself is let go of.
    boolean switcher = code == TAB && (m & COMMAND) != 0;
    if (switcher) out.add(key("keyDown", COMMAND_KEY, m));
    out.add(key("keyDown", code, m));
    out.add(key("keyUp", code, m));
    if (switcher) out.add(key("keyUp", COMMAND_KEY, m & ~COMMAND));
    return out;
  }

  private static JSONObject key(String kind, int code, int modifiers) {
    return obj("kind", kind, "keyCode", code, "modifiers", modifiers);
  }

  // Text goes as it is, so any language works; with a modifier held it is a shortcut.
  List<JSONObject> type(String text) {
    if (text.isEmpty()) return Collections.emptyList();
    if (text.equals("\n")) return press(RETURN);
    if (held != 0 && text.length() == 1) {
      int key = code(text.charAt(0));
      if (key >= 0) return press(key & 0xffff, key >> 16);
    }
    return Collections.singletonList(obj("kind", "text", "text", text));
  }

  // A click takes the held modifiers with it; they are let go with the button.
  JSONObject click(JSONObject e) {
    String kind = e.optString("kind");
    if (held == 0 || !kind.startsWith("left") && !kind.startsWith("right")) return e;
    JSONObject with = obj("kind", kind, "x", e.opt("x"), "y", e.opt("y"), "modifiers", held);
    if (kind.endsWith("Up")) held = 0;
    return with;
  }
}
