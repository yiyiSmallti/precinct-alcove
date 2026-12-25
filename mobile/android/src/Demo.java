package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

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

  final JSONArray questions = new JSONArray();
  private String input = "", screen = "AlcoveGO demo\r\n$ ";
  private long seq = 1;

  Demo() throws Exception {
    spaces.put(obj("id", "sample", "dir", "/Users/demo/Projects/sample-app", "name", tr("示例项目")));
    spaces.put(obj("id", "home", "dir", "/Users/demo", "name", tr("默认文件夹")));
    spaces.put(obj("id", "site", "dir", "/Users/demo/Projects/my-site", "name", tr("个人网站")));
    tasks.put("home", new JSONArray());
    tasks.put("site", new JSONArray());
    tasks.put("sample", new JSONArray());
    models.put(
        obj(
            "credential",
            "demo",
            "model",
            "deepseek-chat",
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
        tr("查看访问量和发布流程"),
        tr("近四周访问量逐周增加。\n\n")
            + "\u0060\u0060\u0060chart\n"
            + tr(
                "{\"type\":\"line\",\"title\":\"每周访问量\",\"labels\":[\"第一周\",\"第二周\",\"第三周\",\"第四周\"],\"values\":[120,145,160,215]}\n")
            + "\u0060\u0060\u0060\n\n"
            + "\u0060\u0060\u0060mermaid\n"
            + "flowchart LR\n"
            + tr("A[提交] --> B[测试] --> C[发布]\n")
            + "\u0060\u0060\u0060");
    add(
        "sample",
        "ui",
        tr("每周访问量交互报告"),
        "\u0060\u0060\u0060ui\n"
            + "<script>\n"
            + tr("const weeks = [\"第一周\", \"第二周\", \"第三周\", \"第四周\"]") + "\n"
            + "const visits = [120, 145, 160, 215]\n"
            + "const [focus, setFocus] = useState(\"\")\n"
            + "</script>\n"
            + "\n"
            + tr("## 每周访问量") + "\n"
            + "\n"
            + tr("第四周 **215 次**，比第三周多 {215 - 160} 次。") + "\n"
            + "\n"
            + "<Tabs>\n"
            + tr("  <Tab label=\"趋势\"><Chart type=\"bar\" labels={weeks} values={visits} unit=\" 次\" height={180} /></Tab>") + "\n"
            + tr("  <Tab label=\"数据表\"><Table columns={[\"周次\", \"访问量\"]} rows={weeks.map((w, i) => [w, visits[i]])} /></Tab>") + "\n"
            + "</Tabs>\n"
            + "\n"
            + tr("<Input label=\"分析重点\" placeholder=\"例如，第四周的增长原因\" value={focus} onChange={setFocus} />") + "\n"
            + tr("<Button tone=\"primary\" onClick={() => ask(\u0060请继续分析每周访问量，重点是：${focus || \"增长原因\"}\u0060)}>继续分析</Button>") + "\n"
            + "\u0060\u0060\u0060");
    add("home", "intro", tr("这台演示电脑能做什么"), tr("在这里可以体验**会话、审批、待办、终端和图表**。所有操作都在手机本地完成。"));
    add("site", "blog", tr("写一篇周末徒步的博客草稿"), tr("**周末，去山里走走**\n\n周六早上七点，闹钟还没响我就醒了。"));
    add("site", "palette", tr("给个人网站换一套配色"), tr("现在是很基础的蓝白配色。动手之前想先确认一下你的偏好。"));
    add("sample", "docs", tr("整理 README 的安装步骤"), tr("## 安装步骤\n\n- 准备环境\n- 安装依赖\n- 配置\n- 启动"));
    add("sample", "terminal", tr("终端"), tr("选择会话信息中的终端画面，输入 help 体验演示终端。"));
    add("sample", "login", tr("修复登录页的邮箱校验"), tr("我先看看现在的校验逻辑。"));
    JSONArray login = history.getJSONArray("login");
    login.getJSONObject(0).put("text", tr("登录页输入 a@b 这种邮箱也能通过校验，帮我修一下。"));
    login.put(
        obj(
            "kind",
            "tool",
            "toolName",
            tr("读取文件"),
            "done",
            true,
            "args",
            "src/login.ts",
            "result",
            "const EMAIL = /@/"));
    login.put(
        obj(
            "kind",
            "tool",
            "toolName",
            tr("修改文件"),
            "done",
            true,
            "args",
            "src/login.ts",
            "result",
            tr("已修改 src/login.ts（+4 −1）")));
    login.put(
        obj("kind", "assistant", "text", tr("改好了：现在要求 @ 前后都有内容，并且域名里有点号。我想运行一下测试，确认没有影响别的功能。")));
    for (String wid : new String[] {"sample", "home", "site"}) {
      JSONArray list = tasks.getJSONArray(wid);
      for (int i = 0; i < list.length(); i++) {
        JSONObject t = list.getJSONObject(i);
        String key = t.getString("id");
        if (key.equals("terminal"))
          t.put("runtime", "terminal").put("terminal", obj("program", "shell"));
        if (key.equals("blog")) t.put("runtime", "claude-code");
        int min =
            key.equals("login")
                ? 1
                : key.equals("palette")
                    ? 5
                    : key.equals("intro")
                        ? 12
                        : key.equals("terminal")
                            ? 20
                            : key.equals("ui")
                                ? 150
                                : key.equals("docs") ? 180 : key.equals("chart") ? 240 : 1560;
        t.put("updatedAt", Instant.now().minusSeconds(min * 60).toString());
      }
    }
    pending.put(
        obj(
            "workspaceId",
            "sample",
            "request",
            obj(
                "requestId",
                "demo",
                "sessionId",
                "login",
                "toolName",
                "bash",
                "reason",
                tr("运行测试，确认修改没有影响别的功能：npm test"))));
    JSONArray choices =
        new JSONArray()
            .put(obj("label", tr("深色"), "description", tr("深灰背景，亮色文字，适合夜间阅读")))
            .put(obj("label", tr("浅色"), "description", tr("米白背景，柔和的强调色")))
            .put(obj("label", tr("跟随系统"), "description", tr("两套都做，按系统设置切换")));
    questions.put(
        obj(
            "workspaceId",
            "site",
            "request",
            obj(
                "requestId",
                "colors",
                "sessionId",
                "palette",
                "questions",
                new JSONArray()
                    .put(obj("id", "palette", "question", tr("你想要哪种配色？"), "options", choices)))));
  }

  JSONArray running() {
    JSONArray r = new JSONArray();
    if (pending.length() > 0)
      r.put(
          obj(
              "Kind",
              "index",
              "Cwd",
              "/Users/demo/Projects/sample-app",
              "Busy",
              true,
              "Running",
              new JSONArray().put("login")));
    if (questions.length() > 0)
      r.put(
          obj(
              "Kind",
              "index",
              "Cwd",
              "/Users/demo/Projects/my-site",
              "Busy",
              true,
              "Running",
              new JSONArray().put("palette")));
    return r;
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
            "scratchId",
            "home",
            "pendingQuestions",
            questions,
            "runningRuntimes",
            running(),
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
            new JSONArray().put(obj("id", "demo", "label", tr("演示模型"))),
            "availableRuntimes",
            new JSONArray()
                .put(obj("kind", "index", "title", tr("内置执行者"), "ready", true))
                .put(obj("kind", "claude-code", "title", "Claude Code", "ready", true)),
            // The demo computer has Index's conversation, as a desktop with
            // the daily assistant does.
            "assistant",
            true);
      case "bot.history":
        // Her conversation, read-only in the demo like its other answers.
        if (RuntimeNames.BUTLER_BOT.equals(p.getString("botId")))
          return obj(
              "botId",
              RuntimeNames.BUTLER_BOT,
              "messages",
              new JSONArray()
                  .put(obj("id", "butler-1", "from", "bot", "kind", "message", "text",
                      tr("我是 Index。在演示电脑上，把要做的事告诉我就行。"))));
        throw new Remote.RpcException(-32602, "unknown bot");
      case "bot.send":
      case "bot.action":
        throw new Remote.RpcException(-32602, tr("演示电脑的 Index 不处理消息"));
      case "transcript.get":
        return obj(
            "found", true, "snapshot", obj("entries", history.getJSONArray(p.getString("taskId"))));
      case "task.send":
        if (sid.isEmpty()) {
          sid = UUID.randomUUID().toString();
          add(wid, sid, text, tr("演示电脑已收到消息。"));
          JSONArray sessions = tasks.getJSONArray(wid);
          JSONObject task = sessions.getJSONObject(sessions.length() - 1);
          if (p.has("runtimeKind")) task.put("runtime", p.getString("runtimeKind"));
          if (p.has("permission")) task.put("permission", p.getString("permission"));
        } else
          history
              .getJSONArray(sid)
              .put(obj("kind", "user", "text", text))
              .put(obj("kind", "assistant", "text", tr("演示电脑已收到追问。")));
        return obj("sessionId", sid);
      case "terminal.watch":
        return obj(
            "data",
            java.util.Base64.getEncoder()
                .encodeToString(screen.getBytes(java.nio.charset.StandardCharsets.UTF_8)),
            "watch",
            1,
            "seq",
            seq,
            "cols",
            42,
            "rows",
            20);
      case "terminal.input":
        String data =
            new String(
                java.util.Base64.getDecoder().decode(p.getString("data")),
                java.nio.charset.StandardCharsets.UTF_8);
        if (data.equals("\r")) {
          screen +=
              input
                  + "\r\n"
                  + (input.equals("help")
                      ? "help · npm test · clear"
                      : input.equals("npm test") ? "2 tests passed" : "demo · help")
                  + "\r\n$ ";
          if (input.equals("clear")) screen = "$ ";
          input = "";
          seq++;
        } else if (data.equals("\177")) {
          if (!input.isEmpty()) input = input.substring(0, input.length() - 1);
        } else if (input.length() < 2048) input += data;
        break;
      case "terminal.resume":
        break;
      case "runtime.stop":
        sid = p.getJSONObject("key").getJSONArray("Running").getString(0);
      case "task.cancel":
        if ("login".equals(sid)) pending.remove(0);
        if ("palette".equals(sid)) questions.remove(0);
        return obj("cancelled", true);
      case "question.answer":
        questions.remove(0);
        history
            .getJSONArray("palette")
            .put(obj("kind", "assistant", "text", tr("好的，已按你选择的配色更新示例。")));
        break;
      case "approval.answer":
        pending.remove(0);
        history
            .getJSONArray("login")
            .put(
                obj(
                    "kind",
                    "assistant",
                    "text",
                    "allowed-once".equals(p.optString("outcome"))
                        ? tr("测试通过。")
                        : tr("好的，这次先不运行测试。")));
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
        throw new java.io.IOException(tr("请连接真实电脑使用此功能"));
    }
    return obj();
  }
}
