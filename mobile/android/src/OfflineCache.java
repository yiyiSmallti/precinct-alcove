package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static java.nio.charset.StandardCharsets.UTF_8;

import java.io.*;
import java.nio.file.*;
import java.util.*;
import org.json.*;

// The last project list of each computer, so a new conversation can be written
// when the app opens without it. It belongs to the key the computer was paired
// with: another key under the same id never sees it.
final class OfflineCache {
  interface Seal {
    byte[] apply(byte[] data) throws Exception;
  }

  // In a state read from here: when the computer last gave it.
  static final String AT = "offlineAt";

  private final File dir;
  private final Seal seal, open;
  private final Map<String, String> written = new HashMap<>();

  OfflineCache(File dir, Seal seal, Seal open) {
    this.dir = dir;
    this.seal = seal;
    this.open = open;
  }

  private static JSONArray copy(JSONObject from, String field, String... keys) {
    JSONArray out = new JSONArray();
    for (JSONObject o : Rules.rows(from, field)) {
      JSONObject kept = obj();
      for (String k : keys)
        if (o.has(k))
          try {
            kept.put(k, o.get(k));
          } catch (JSONException e) {
            throw new IllegalStateException(e);
          }
      out.put(kept);
    }
    return out;
  }

  // Projects and who can work in them. No conversations, keys or models.
  static JSONObject keep(JSONObject snapshot) {
    JSONObject settings = snapshot.optJSONObject("settings");
    if (settings == null) settings = obj();
    return obj(
        "role",
        snapshot.optString("role"),
        "scratchId",
        snapshot.optString("scratchId"),
        "workspaces",
        copy(snapshot, "workspaces", "id", "name", "dir", "owner"),
        "availableRuntimes",
        copy(snapshot, "availableRuntimes", "kind", "title", "ready", "readOnly"),
        "settings",
        obj(
            "defaultRuntime",
            settings.optString("defaultRuntime"),
            "defaultPermission",
            settings.optString("defaultPermission")));
  }

  private File file(String computer) {
    try {
      byte[] h =
          java.security.MessageDigest.getInstance("SHA-256").digest(computer.getBytes(UTF_8));
      StringBuilder b = new StringBuilder();
      for (int i = 0; i < 16; i++) b.append(String.format("%02x", h[i]));
      return new File(dir, b.toString());
    } catch (java.security.NoSuchAlgorithmException e) {
      throw new IllegalStateException(e);
    }
  }

  synchronized void save(JSONObject computer, JSONObject kept, long now) throws Exception {
    String id = computer.optString("id"), pub = computer.optString("pub");
    if (id.isEmpty() || pub.isEmpty()) return;
    // The computer is read every few seconds. Ten minutes is fresh enough for the time.
    String same = pub + now / 600_000 + kept;
    if (same.equals(written.get(id))) return;
    if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException("offline cache");
    byte[] data = obj("id", id, "pub", pub, "at", now, "state", kept).toString().getBytes(UTF_8);
    File to = file(id), tmp = new File(dir, to.getName() + ".tmp");
    Files.write(tmp.toPath(), seal.apply(data));
    Files.move(
        tmp.toPath(),
        to.toPath(),
        StandardCopyOption.ATOMIC_MOVE,
        StandardCopyOption.REPLACE_EXISTING);
    written.put(id, same);
  }

  // Null without a list for exactly this computer and key.
  synchronized JSONObject load(JSONObject computer) {
    String id = computer.optString("id"), pub = computer.optString("pub");
    File from = file(id);
    if (id.isEmpty() || pub.isEmpty() || !from.exists()) return null;
    try {
      JSONObject saved =
          new JSONObject(new String(open.apply(Files.readAllBytes(from.toPath())), UTF_8));
      if (!id.equals(saved.getString("id")) || !pub.equals(saved.getString("pub"))) {
        forget(id);
        return null;
      }
      JSONObject state = saved.getJSONObject("state");
      if (state.optString("role").isEmpty()) return null;
      return state.put(AT, saved.getLong("at"));
    } catch (Exception e) {
      forget(id);
      return null;
    }
  }

  synchronized void forget(String computer) {
    written.remove(computer);
    File f = file(computer);
    f.delete();
    new File(dir, f.getName() + ".tmp").delete();
  }
}
