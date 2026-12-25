package cloud.precinct.alcovego;

import java.util.*;
import org.json.JSONObject;

// What an input method does to the text it believes it is editing, as keys and text for the
// computer. Letters still being spelled out, such as pinyin, stay on the phone until a word is
// chosen.
final class ScreenTyping {
  private final ScreenKeys keys;
  String composing = "";

  ScreenTyping(ScreenKeys keys) {
    this.keys = keys;
  }

  void compose(String text) {
    composing = text;
  }

  // The chosen word replaces the letters that spelled it.
  List<JSONObject> commit(String text) {
    composing = "";
    return keys.type(text.replace("\r\n", "\n"));
  }

  // Settles on the letters as they are.
  List<JSONObject> finish() {
    return commit(composing);
  }

  // The computer's text is unknown here, so an input method deletes by count.
  List<JSONObject> delete(int before, int after) {
    if (!composing.isEmpty()) return Collections.emptyList();
    List<JSONObject> out = new ArrayList<>();
    for (int i = 0; i < Math.min(before, 200); i++) out.addAll(keys.press(ScreenKeys.DELETE));
    for (int i = 0; i < Math.min(after, 200); i++)
      out.addAll(keys.press(ScreenKeys.FORWARD_DELETE));
    return out;
  }
}
