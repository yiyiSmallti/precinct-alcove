package cloud.precinct.alcovego;

import java.util.*;
import org.json.*;

// Durable per-conversation drafts and FIFO offline message queue, scoped by computer ID.
final class Outbox {
  private static final int MAX_DRAFTS = 60;
  private static final int MAX_DRAFT_CHARS = 32768;
  private static final int MAX_QUEUED = 100;

  static final class QueuedMessage {
    final String id;
    final String computerId;
    final String workspaceId;
    final String sessionId; // empty for new session
    final String runtimeKind;
    final String permission;
    final String text;
    final JSONArray attachments; // optional [{name, mime, data, path}]
    final long createdAt;

    QueuedMessage(
        String id,
        String computerId,
        String workspaceId,
        String sessionId,
        String runtimeKind,
        String permission,
        String text,
        JSONArray attachments,
        long createdAt) {
      this.id = id;
      this.computerId = computerId == null ? "" : computerId;
      this.workspaceId = workspaceId == null ? "" : workspaceId;
      this.sessionId = sessionId == null ? "" : sessionId;
      this.runtimeKind = runtimeKind == null ? "" : runtimeKind;
      this.permission = permission == null ? "" : permission;
      this.text = text == null ? "" : text;
      this.attachments = attachments == null ? new JSONArray() : attachments;
      this.createdAt = createdAt;
    }

    JSONObject toJson() {
      return Remote.obj(
          "id",
          id,
          "computerId",
          computerId,
          "workspaceId",
          workspaceId,
          "sessionId",
          sessionId,
          "runtimeKind",
          runtimeKind,
          "permission",
          permission,
          "text",
          text,
          "attachments",
          attachments,
          "createdAt",
          createdAt);
    }

    static QueuedMessage fromJson(JSONObject o) {
      JSONArray att = o.optJSONArray("attachments");
      return new QueuedMessage(
          o.optString("id", UUID.randomUUID().toString()),
          o.optString("computerId"),
          o.optString("workspaceId"),
          o.optString("sessionId"),
          o.optString("runtimeKind"),
          o.optString("permission"),
          o.optString("text"),
          att != null ? att : new JSONArray(),
          o.optLong("createdAt"));
    }
  }

  private final LinkedHashMap<String, String> drafts = new LinkedHashMap<>();
  private final List<QueuedMessage> queue = new ArrayList<>();

  static String draftKey(String computerId, String workspaceId, String sessionId) {
    return (computerId == null ? "" : computerId)
        + "|"
        + (workspaceId == null ? "" : workspaceId)
        + "|"
        + (sessionId == null ? "" : sessionId);
  }

  synchronized void setDraft(String computerId, String workspaceId, String sessionId, String text) {
    String key = draftKey(computerId, workspaceId, sessionId);
    if (text == null || text.isEmpty()) {
      drafts.remove(key);
      return;
    }
    if (text.length() > MAX_DRAFT_CHARS) text = text.substring(0, MAX_DRAFT_CHARS);
    drafts.remove(key);
    drafts.put(key, text);
    while (drafts.size() > MAX_DRAFTS) {
      Iterator<String> it = drafts.keySet().iterator();
      if (it.hasNext()) {
        it.next();
        it.remove();
      } else break;
    }
  }

  synchronized String getDraft(String computerId, String workspaceId, String sessionId) {
    String v = drafts.get(draftKey(computerId, workspaceId, sessionId));
    return v == null ? "" : v;
  }

  synchronized void clearDraft(String computerId, String workspaceId, String sessionId) {
    drafts.remove(draftKey(computerId, workspaceId, sessionId));
  }

  synchronized QueuedMessage enqueue(
      String computerId,
      String workspaceId,
      String sessionId,
      String runtimeKind,
      String permission,
      String text,
      JSONArray attachments) {
    if (queue.size() >= MAX_QUEUED) queue.remove(0);
    QueuedMessage item =
        new QueuedMessage(
            UUID.randomUUID().toString(),
            computerId,
            workspaceId,
            sessionId,
            runtimeKind,
            permission,
            text,
            attachments,
            System.currentTimeMillis());
    queue.add(item);
    clearDraft(computerId, workspaceId, sessionId);
    return item;
  }

  synchronized List<QueuedMessage> forComputer(String computerId) {
    List<QueuedMessage> out = new ArrayList<>();
    for (QueuedMessage m : queue) {
      if (computerId == null || computerId.isEmpty() || computerId.equals(m.computerId)) out.add(m);
    }
    return out;
  }

  synchronized List<QueuedMessage> forSession(
      String computerId, String workspaceId, String sessionId) {
    List<QueuedMessage> out = new ArrayList<>();
    for (QueuedMessage m : queue) {
      if (Objects.equals(computerId, m.computerId)
          && Objects.equals(workspaceId, m.workspaceId)
          && Objects.equals(sessionId == null ? "" : sessionId, m.sessionId)) out.add(m);
    }
    return out;
  }

  synchronized int count(String computerId) {
    int n = 0;
    for (QueuedMessage m : queue) {
      if (computerId == null || computerId.isEmpty() || computerId.equals(m.computerId)) n++;
    }
    return n;
  }

  synchronized boolean remove(String id) {
    for (int i = 0; i < queue.size(); i++) {
      if (queue.get(i).id.equals(id)) {
        queue.remove(i);
        return true;
      }
    }
    return false;
  }

  synchronized void clearComputer(String computerId) {
    if (computerId == null || computerId.isEmpty()) {
      queue.clear();
      drafts.clear();
      return;
    }
    queue.removeIf(m -> computerId.equals(m.computerId));
    String prefix = computerId + "|";
    drafts.keySet().removeIf(k -> k.startsWith(prefix));
  }

  synchronized String serialize() {
    JSONObject draftObj = new JSONObject();
    JSONArray qArr = new JSONArray();
    try {
      for (Map.Entry<String, String> e : drafts.entrySet()) draftObj.put(e.getKey(), e.getValue());
      for (QueuedMessage m : queue) qArr.put(m.toJson());
    } catch (JSONException ignored) {
    }
    return Remote.obj("drafts", draftObj, "queue", qArr).toString();
  }

  synchronized void load(String raw) {
    drafts.clear();
    queue.clear();
    if (raw == null || raw.isEmpty()) return;
    try {
      JSONObject root = new JSONObject(raw);
      JSONObject d = root.optJSONObject("drafts");
      if (d != null) {
        for (Iterator<String> it = d.keys(); it.hasNext(); ) {
          String k = it.next();
          String v = d.optString(k);
          if (!v.isEmpty()) drafts.put(k, v);
        }
      }
      JSONArray q = root.optJSONArray("queue");
      if (q != null) {
        for (int i = 0; i < q.length() && queue.size() < MAX_QUEUED; i++) {
          JSONObject o = q.optJSONObject(i);
          if (o != null) queue.add(QueuedMessage.fromJson(o));
        }
      }
    } catch (JSONException ignored) {
    }
  }
}
