package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static java.nio.charset.StandardCharsets.UTF_8;

import java.util.*;
import org.json.*;

// The atlas and its index are generated from the desktop's resting faces.
// Only known desktop avatar names can choose a tile. Never treat one as a path.
final class ContactFaces {
  private ContactFaces() {}

  static String agent(JSONObject bot) {
    if (bot == null || !"local-agent".equals(bot.optString("source"))) return "";
    String avatar = bot.optString("avatar");
    return avatar.startsWith("agent:") && avatar.length() > 6
        ? avatar.substring(6) : bot.optString("id");
  }

  static int tile(JSONObject index, String key, boolean dark) {
    return dark && index.has("dark:" + key)
        ? index.optInt("dark:" + key, -1) : index.optInt(key, -1);
  }

  static int portrait(JSONObject index, JSONObject bot, boolean dark) {
    String id = bot.optString("id"), raw = bot.optString("avatar").trim();
    if (raw.startsWith("flat:") || raw.startsWith("stone:") || raw.equals("bloub:plush/nexo")
        || raw.startsWith("builtin:") || !raw.contains(":")) {
      int face = tile(index, raw.contains(":") ? raw : "builtin:" + raw, dark);
      if (face >= 0) return face;
    }
    if (id.equals("index")) return tile(index, "id:index", dark);
    String agent = agent(bot);
    if (!agent.isEmpty() && index.has("agent:" + agent)) return tile(index, "agent:" + agent, dark);
    String name = id.startsWith("org:") ? id.substring(4) : id;
    if (name.equals("code") || name.equals("maker")) return tile(index, "id:" + name, dark);
    // stoneface.ForID uses unsigned FNV-1a over UTF-8. The first tiles are
    // the dyed plush pictures in the order of stoneface.Colours.
    int hash = 0x811c9dc5;
    for (byte b : id.getBytes(UTF_8)) hash = (hash ^ (b & 255)) * 0x01000193;
    int colors = index.optInt("colours");
    return colors > 0 ? (int) ((hash & 0xffffffffL) / 7 % colors) : -1;
  }

  // Each foreground refresh retains its own immutable copy of the photos it
  // advertised. A replacement, removal or computer switch invalidates them.
  static final class Photos {
    private final String desktop;
    private final Map<String, String> images = new HashMap<>();
    private final JSONObject tags = new JSONObject();

    Photos(JSONObject previous, String desktop) {
      this.desktop = desktop;
      if (!matches(previous)) return;
      for (JSONObject bot : Rules.rows(previous, "bots")) {
        String tag = bot.optString("avatarTag"), png = bot.optString("avatarPNG");
        if (!desktop.equals(bot.optString("home")) || tag.isEmpty() || png.isEmpty()
            || png.length() > 56000) continue;
        String id = bot.optString("id");
        images.put(id, png);
        try {
          tags.put(id, tag);
        } catch (JSONException e) {
          throw new IllegalStateException(e);
        }
      }
    }

    private boolean matches(JSONObject state) {
      JSONObject device = state == null ? null : state.optJSONObject("device");
      return device != null && !desktop.isEmpty() && desktop.equals(device.optString("deviceId"));
    }

    JSONObject request() { return obj("avatarTags", tags); }

    void restore(JSONObject state) throws JSONException {
      if (!matches(state)) return;
      for (JSONObject bot : Rules.rows(state, "bots")) {
        String id = bot.optString("id");
        if (bot.isNull("avatarPNG") && images.containsKey(id) && desktop.equals(bot.optString("home"))
            && tags.optString(id).equals(bot.optString("avatarTag"))) bot.put("avatarPNG", images.get(id));
      }
    }
  }
}
