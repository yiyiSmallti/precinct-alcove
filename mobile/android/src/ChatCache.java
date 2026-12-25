package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static java.nio.charset.StandardCharsets.UTF_8;

import java.io.*;
import java.nio.file.*;
import java.security.MessageDigest;
import java.util.*;
import org.json.*;

// The conversations last read on this phone, for reading without the computer.
// A list with their titles and one file each, sealed, and only for the key the
// computer was paired with.
final class ChatCache {
  static final int MAX_CHATS = 20, MAX_ENTRIES = 40, MAX_BYTES = 256 << 10;
  private static final int MAX_TEXT = 32 << 10, MAX_RESULT = 4 << 10;

  private final File dir;
  private final OfflineCache.Seal seal, open;

  ChatCache(File dir, OfflineCache.Seal seal, OfflineCache.Seal open) {
    this.dir = dir;
    this.seal = seal;
    this.open = open;
  }

  private static String hash(String s) {
    try {
      byte[] h = MessageDigest.getInstance("SHA-256").digest(s.getBytes(UTF_8));
      StringBuilder b = new StringBuilder();
      for (int i = 0; i < 12; i++) b.append(String.format("%02x", h[i]));
      return b.toString();
    } catch (java.security.NoSuchAlgorithmException e) {
      throw new IllegalStateException(e);
    }
  }

  private static String list(String computer) {
    return hash(computer) + "-list";
  }

  private static String chat(String computer, String wid, String sid) {
    return hash(computer) + "-" + hash(wid + "|" + sid);
  }

  private static String cut(String s, int max) {
    return s.length() <= max ? s : s.substring(0, max) + "…";
  }

  // The newest entries, shortened. Nothing of a subagent's own conversation.
  static JSONArray keep(List<JSONObject> entries) {
    LinkedList<JSONObject> kept = new LinkedList<>();
    int bytes = 0;
    for (int i = entries.size() - 1; i >= 0 && kept.size() < MAX_ENTRIES; i--) {
      JSONObject e = entries.get(i), out = obj("kind", e.optString("kind"));
      try {
        if (e.has("text")) out.put("text", cut(e.optString("text"), MAX_TEXT));
        for (String k : new String[] {"toolName", "agentStatus"})
          if (e.has(k)) out.put(k, e.optString(k));
        for (String k : new String[] {"args", "result"})
          if (e.has(k)) out.put(k, cut(e.optString(k), MAX_RESULT));
        for (String k : new String[] {"done", "isError"}) if (e.optBoolean(k)) out.put(k, true);
      } catch (JSONException x) {
        throw new IllegalStateException(x);
      }
      bytes += out.toString().getBytes(UTF_8).length;
      if (bytes > MAX_BYTES) break;
      kept.addFirst(out);
    }
    return new JSONArray(kept);
  }

  private void write(String name, JSONObject data) throws Exception {
    if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException("offline chats");
    File tmp = new File(dir, name + ".tmp");
    Files.write(tmp.toPath(), seal.apply(data.toString().getBytes(UTF_8)));
    Files.move(
        tmp.toPath(),
        new File(dir, name).toPath(),
        StandardCopyOption.ATOMIC_MOVE,
        StandardCopyOption.REPLACE_EXISTING);
  }

  // Null, and gone, when it cannot be read or belongs to another key.
  private JSONObject read(String name, JSONObject computer) {
    File from = new File(dir, name);
    if (!from.exists()) return null;
    try {
      JSONObject o = new JSONObject(new String(open.apply(Files.readAllBytes(from.toPath())), UTF_8));
      if (o.getString("id").equals(computer.optString("id"))
          && o.getString("pub").equals(computer.optString("pub"))
          && !computer.optString("pub").isEmpty()) return o;
    } catch (Exception e) {
      // Another key would not change that.
    }
    from.delete();
    return null;
  }

  private List<JSONObject> index(JSONObject computer) {
    String id = computer.optString("id");
    boolean had = new File(dir, list(id)).exists();
    JSONObject list = read(list(id), computer);
    if (had && list == null) forget(id);
    return Rules.rows(list, "chats");
  }

  // task is the conversation's own record: its title, agent and time.
  synchronized void save(
      JSONObject computer, String wid, JSONObject task, JSONArray entries, long now)
      throws Exception {
    String id = computer.optString("id"), pub = computer.optString("pub"), sid = task.optString("id");
    if (id.isEmpty() || pub.isEmpty() || sid.isEmpty() || entries.length() == 0) return;
    List<JSONObject> chats = index(computer);
    chats.removeIf(c -> c.optString("workspace").equals(wid) && c.optString("id").equals(sid));
    JSONObject own = obj("workspace", wid, "at", now);
    for (String k : new String[] {"id", "title", "runtime", "createdAt", "updatedAt", "handedTo"})
      if (task.has(k)) own.put(k, task.optString(k));
    JSONObject terminal = task.optJSONObject("terminal");
    if (terminal != null) own.put("terminal", obj("program", terminal.optString("program")));
    chats.add(0, own);
    write(
        chat(id, wid, sid), obj("id", id, "pub", pub, "at", now, "entries", entries));
    while (chats.size() > MAX_CHATS) {
      JSONObject old = chats.remove(chats.size() - 1);
      new File(dir, chat(id, old.optString("workspace"), old.optString("id"))).delete();
    }
    write(list(id), obj("id", id, "pub", pub, "chats", new JSONArray(chats)));
  }

  // As a snapshot has them: by project.
  synchronized JSONObject tasks(JSONObject computer) {
    JSONObject out = obj();
    try {
      for (JSONObject c : index(computer)) {
        String wid = c.optString("workspace");
        if (out.optJSONArray(wid) == null) out.put(wid, new JSONArray());
        out.optJSONArray(wid).put(c);
      }
    } catch (JSONException e) {
      return obj();
    }
    return out;
  }

  synchronized JSONObject load(JSONObject computer, String wid, String sid) {
    return read(chat(computer.optString("id"), wid, sid), computer);
  }

  // Conversations the computer no longer has.
  synchronized void prune(JSONObject computer, Set<String> alive) throws Exception {
    String id = computer.optString("id");
    List<JSONObject> chats = index(computer);
    boolean any = false;
    for (Iterator<JSONObject> it = chats.iterator(); it.hasNext(); ) {
      JSONObject c = it.next();
      if (alive.contains(c.optString("workspace") + "|" + c.optString("id"))) continue;
      new File(dir, chat(id, c.optString("workspace"), c.optString("id"))).delete();
      it.remove();
      any = true;
    }
    if (any)
      write(
          list(id),
          obj("id", id, "pub", computer.optString("pub"), "chats", new JSONArray(chats)));
  }

  private void delete(String prefix) {
    File[] files = dir.listFiles();
    if (files != null) for (File f : files) if (f.getName().startsWith(prefix)) f.delete();
  }

  synchronized void forget(String computer) {
    delete(hash(computer) + "-");
  }

  synchronized void clear() {
    delete("");
  }
}
