package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.time.Instant;
import java.util.UUID;
import org.json.*;

// A self-contained sample computer. It has no socket or access to the user's trust records.
final class Demo {
  static final String CODE = "alcove-demo:v1:apple-review";
  final JSONArray spaces = new JSONArray(), models = new JSONArray(), pending = new JSONArray();
  final JSONObject tasks = obj(), history = obj();
  JSONObject settings =
      obj(
          "defaultRuntime",
          "index",
          "defaultPermission",
          "ask",
          "compaction",
          obj("threshold", 80));

  Demo() throws Exception {
    spaces.put(obj("id", "sample", "dir", "/demo/sample", "name", "示例项目"));
    tasks.put("sample", new JSONArray());
    models.put(
        obj(
            "credential",
            "demo",
            "model",
            "Index Demo",
            "current",
            true,
            "efforts",
            new JSONArray().put("low").put("high"),
            "sizes",
            new JSONArray().put(8192).put(32768),
            "window",
            32768));
    add(
        "sample",
        "chart",
        "查看访问量和发布流程",
        "近四周访问量逐周增加。\n\n"
            + "\u0060\u0060\u0060chart\n"
            + "{\"type\":\"line\",\"title\":\"每周访问量\",\"labels\":[\"第一周\",\"第二周\",\"第三周\",\"第四周\"],\"values\":[120,145,160,215]}\n"
            + "\u0060\u0060\u0060\n\n"
            + "\u0060\u0060\u0060mermaid\n"
            + "flowchart LR\n"
            + "A[提交] --> B[测试] --> C[发布]\n"
            + "\u0060\u0060\u0060");
    add(
        "sample",
        "ui",
        "OpenUI 交互报告",
        "root = Card([head, chart])\n"
            + "head = CardHeader(\"每周访问量\", \"近四周\")\n"
            + "chart = BarChart([\"一\",\"二\",\"三\",\"四\"], [Series(\"访问量\",[120,145,160,215])],"
            + " \"grouped\", null, null, 180)");
    pending.put(
        obj(
            "workspaceId",
            "sample",
            "request",
            obj(
                "requestId",
                "demo",
                "sessionId",
                "chart",
                "toolName",
                "读取报告",
                "reason",
                "仅演示审批，不会执行真实命令。")));
  }

  void add(String wid, String id, String text, String reply) throws Exception {
    tasks
        .getJSONArray(wid)
        .put(
            obj(
                "id",
                id,
                "title",
                text,
                "runtime",
                "index",
                "updatedAt",
                Instant.now().toString()));
    history.put(
        id,
        new JSONArray()
            .put(obj("kind", "user", "text", text))
            .put(obj("kind", "assistant", "text", reply)));
  }

  JSONObject call(String method, JSONObject p) throws Exception {
    if (p == null) p = obj();
    String wid = p.optString("workspaceId"),
        id = p.optString("id"),
        sid = p.optString("sessionId"),
        text = p.optString("text");
    switch (method) {
      case "snapshot":
        return obj(
            "role",
            "full",
            "workspaces",
            spaces,
            "tasks",
            tasks,
            "pendingApprovals",
            pending,
            "settings",
            settings,
            "models",
            models,
            "credentials",
            new JSONArray().put(obj("id", "demo", "label", "演示模型")),
            "availableRuntimes",
            new JSONArray().put(obj("kind", "index", "title", "Index", "ready", true)));
      case "transcript.get":
        return obj(
            "found", true, "snapshot", obj("entries", history.getJSONArray(p.getString("taskId"))));
      case "task.send":
        if (sid.isEmpty()) {
          sid = UUID.randomUUID().toString();
          add(wid, sid, text, "演示电脑已收到消息。");
        } else
          history
              .getJSONArray(sid)
              .put(obj("kind", "user", "text", text))
              .put(obj("kind", "assistant", "text", "演示电脑已收到追问。"));
        return obj("sessionId", sid);
      case "approval.answer":
        pending.remove(0);
        break;
      case "settings.save":
        settings = p;
        break;
      case "credential.setContext":
        models.getJSONObject(0).put("context", p.getInt("context"));
        break;
      case "credential.setModel":
        break;
      case "fs.dirs":
        return obj("path", "/demo", "dirs", new JSONArray());
      case "workspace.create":
        String key = UUID.randomUUID().toString();
        spaces.put(
            obj(
                "id",
                key,
                "name",
                p.getString("name"),
                "dir",
                "/demo/" + p.optString("newFolder")));
        tasks.put(key, new JSONArray());
        break;
      case "workspace.remove":
      case "workspace.rename":
        for (int i = 0; i < spaces.length(); i++)
          if (id.equals(spaces.getJSONObject(i).getString("id"))) {
            if (method.endsWith("remove")) {
              spaces.remove(i);
              tasks.remove(id);
            } else spaces.getJSONObject(i).put("name", p.getString("name"));
            break;
          }
        break;
      case "task.permission.set":
        JSONArray list = tasks.getJSONArray(wid);
        for (int i = 0; i < list.length(); i++)
          if (p.getString("taskId").equals(list.getJSONObject(i).getString("id")))
            list.getJSONObject(i).put("permission", p.getString("permission"));
        break;
      case "diff.get":
        return obj(
            "files",
            new JSONArray()
                .put(obj("path", "sample.txt", "added", 1, "text", "@@ -0,0 +1,1 @@\n+AlcoveGO")));
      case "review.list":
      case "review.send":
        break;
      default:
        throw new java.io.IOException("请连接真实电脑使用此功能");
    }
    return obj();
  }
}
