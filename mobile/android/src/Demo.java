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
  final JSONArray bots = new JSONArray();
  final JSONArray automations = new JSONArray();
  final java.util.Map<String, String> demoFiles = new java.util.LinkedHashMap<>();
  final java.util.Set<String> stagedFiles = new java.util.LinkedHashSet<>();
  final java.util.Set<String> unstagedFiles = new java.util.LinkedHashSet<>();
  int gitAhead = 1;
  String prState = "OPEN";
  JSONObject soul =
      obj(
          "name",
          "Index",
          "raw",
          "---\nname: Index\n---\n\n我是你的个人开发助手，直接、简洁、先做后说。",
          "custom",
          false);
  JSONObject settings =
      obj(
          "defaultRuntime",
          "index",
          "defaultPermission",
          "ask",
          "compaction",
          obj("threshold", 80),
          "bots",
          obj("allow", "on", "manualReview", false, "memory", "", "labels", new JSONArray()));

  final JSONArray questions = new JSONArray();
  private String input = "", screen = "AlcoveGO demo\r\n$ ";
  private long seq = 1;

  Demo() throws Exception {
    spaces.put(obj("id", "sample", "dir", "/Users/demo/Projects/sample-app", "name", "示例项目"));
    spaces.put(obj("id", "home", "dir", "/Users/demo", "name", "默认文件夹"));
    spaces.put(obj("id", "site", "dir", "/Users/demo/Projects/my-site", "name", "个人网站"));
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
    add("home", "intro", "这台演示电脑能做什么", "在这里可以体验**会话、审批、待办、终端和图表**。所有操作都在手机本地完成。");
    add("site", "blog", "写一篇周末徒步的博客草稿", "**周末，去山里走走**\n\n周六早上七点，闹钟还没响我就醒了。");
    add("site", "palette", "给个人网站换一套配色", "现在是很基础的蓝白配色。动手之前想先确认一下你的偏好。");
    add("sample", "docs", "整理 README 的安装步骤", "## 安装步骤\n\n- 准备环境\n- 安装依赖\n- 配置\n- 启动");
    add("sample", "terminal", "终端", "选择会话信息中的终端画面，输入 help 体验演示终端。");
    add("sample", "login", "修复登录页的邮箱校验", "我先看看现在的校验逻辑。");
    JSONArray login = history.getJSONArray("login");
    login.getJSONObject(0).put("text", "登录页输入 a@b 这种邮箱也能通过校验，帮我修一下。");
    login.put(
        obj(
            "kind",
            "tool",
            "toolName",
            "读取文件",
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
            "修改文件",
            "done",
            true,
            "args",
            "src/login.ts",
            "result",
            "已修改 src/login.ts（+4 −1）"));
    login.put(obj("kind", "assistant", "text", "改好了：现在要求 @ 前后都有内容，并且域名里有点号。我想运行一下测试，确认没有影响别的功能。"));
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
                "运行测试，确认修改没有影响别的功能：npm test")));
    JSONArray choices =
        new JSONArray()
            .put(obj("label", "深色", "description", "深灰背景，亮色文字，适合夜间阅读"))
            .put(obj("label", "浅色", "description", "米白背景，柔和的强调色"))
            .put(obj("label", "跟随系统", "description", "两套都做，按系统设置切换"));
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
                    .put(obj("id", "palette", "question", "你想要哪种配色？", "options", choices)))));
    bots.put(
        obj(
            "id",
            "index",
            "name",
            "Index",
            "signature",
            "个人主助手",
            "status",
            "online",
            "busy",
            0));
    demoFiles.put("README.md", "# Sample App\n\n演示项目说明。\n\n- 安装依赖：`npm install`\n- 启动：`npm run dev`\n");
    demoFiles.put(
        "src/login.ts",
        "const EMAIL = /^[^\\s@]+@[^\\s@]+\\.[^\\s@]+$/;\n\nexport function validateEmail(v: string): boolean {\n  return EMAIL.test(v.trim());\n}\n");
    demoFiles.put(
        "package.json",
        "{\n  \"name\": \"sample-app\",\n  \"version\": \"1.0.0\",\n  \"scripts\": {\n    \"test\": \"vitest run\"\n  }\n}\n");
    unstagedFiles.add("src/login.ts");
    unstagedFiles.add("README.md");
    automations.put(
        obj(
            "id",
            "auto-daily",
            "bot",
            "index",
            "botName",
            "Index",
            "name",
            "每日构建巡检",
            "prompt",
            "检查最新提交并汇报失败的测试。",
            "workspace",
            "sample",
            "workspaceName",
            "示例项目",
            "cron",
            "0 9 * * 1-5",
            "tz",
            "Asia/Shanghai",
            "paused",
            false,
            "next",
            Instant.now().plusSeconds(3600 * 6).toString(),
            "last",
            Instant.now().minusSeconds(3600 * 18).toString(),
            "runs",
            new JSONArray()
                .put(
                    obj(
                        "cardId",
                        "run-1",
                        "at",
                        Instant.now().minusSeconds(3600 * 18).toString(),
                        "state",
                        "done",
                        "ok",
                        true,
                        "remark",
                        "全部 12 项测试通过"))));
    automations.put(
        obj(
            "id",
            "auto-deps",
            "bot",
            "index",
            "botName",
            "Index",
            "name",
            "每周依赖安全检查",
            "prompt",
            "扫描过期的依赖包并生成升级建议。",
            "workspace",
            "site",
            "workspaceName",
            "个人网站",
            "cron",
            "0 10 * * 1",
            "tz",
            "Asia/Shanghai",
            "paused",
            true,
            "runs",
            new JSONArray()));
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
            "bots",
            bots,
            "soul",
            soul,
            "credentials",
            new JSONArray().put(obj("id", "demo", "label", "演示模型")),
            "availableRuntimes",
            new JSONArray()
                .put(obj("kind", "index", "title", "Index", "ready", true))
                .put(obj("kind", "claude-code", "title", "Claude Code", "ready", true)));
      case "transcript.get":
        return obj(
            "found", true, "snapshot", obj("entries", history.getJSONArray(p.getString("taskId"))));
      case "task.send":
        if (sid.isEmpty()) {
          sid = UUID.randomUUID().toString();
          add(wid, sid, text, "演示电脑已收到消息。");
          JSONArray sessions = tasks.getJSONArray(wid);
          JSONObject task = sessions.getJSONObject(sessions.length() - 1);
          if (p.has("runtimeKind")) task.put("runtime", p.getString("runtimeKind"));
          if (p.has("permission")) task.put("permission", p.getString("permission"));
        } else
          history
              .getJSONArray(sid)
              .put(obj("kind", "user", "text", text))
              .put(obj("kind", "assistant", "text", "演示电脑已收到追问。"));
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
        history.getJSONArray("palette").put(obj("kind", "assistant", "text", "好的，已按你选择的配色更新示例。"));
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
                    "allowed-once".equals(p.optString("outcome")) ? "测试通过。" : "好的，这次先不运行测试。"));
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
      case "soul.save":
        soul.put("raw", p.optString("text"));
        soul.put("custom", true);
        break;
      case "bot.history":
        return obj(
            "botId",
            p.optString("botId"),
            "messages",
            new JSONArray()
                .put(obj("id", "m1", "from", "bot", "text", "你好！这是演示模式下的助手对话。")));
      case "bot.send":
        break;
      case "files.list":
        {
          String dir = p.optString("path").replaceAll("^/+|/+$", "");
          JSONArray entries = new JSONArray();
          java.util.Set<String> seenDirs = new java.util.LinkedHashSet<>();
          for (java.util.Map.Entry<String, String> e : demoFiles.entrySet()) {
            String k = e.getKey();
            if (!dir.isEmpty()) {
              if (!k.startsWith(dir + "/")) continue;
              k = k.substring(dir.length() + 1);
            }
            int slash = k.indexOf('/');
            if (slash > 0) {
              String sub = k.substring(0, slash);
              if (seenDirs.add(sub)) {
                String full = dir.isEmpty() ? sub : dir + "/" + sub;
                entries.put(obj("name", sub, "path", full, "isDir", true, "size", 0));
              }
            } else {
              entries.put(
                  obj(
                      "name",
                      k,
                      "path",
                      e.getKey(),
                      "isDir",
                      false,
                      "size",
                      e.getValue().getBytes(java.nio.charset.StandardCharsets.UTF_8).length));
            }
          }
          return obj("path", dir, "entries", entries);
        }
      case "files.read":
        {
          String path = p.optString("path");
          String content = demoFiles.get(path);
          if (content == null) throw new java.io.IOException("文件不存在：" + path);
          return obj("path", path, "content", content, "binary", false, "size", content.length());
        }
      case "files.write":
        demoFiles.put(p.optString("path"), p.optString("content"));
        unstagedFiles.add(p.optString("path"));
        return obj("ok", true);
      case "files.search":
        {
          String q = p.optString("query").toLowerCase(java.util.Locale.ROOT);
          JSONArray matches = new JSONArray();
          for (java.util.Map.Entry<String, String> e : demoFiles.entrySet()) {
            String[] lines = e.getValue().split("\n");
            for (int i = 0; i < lines.length; i++) {
              if (lines[i].toLowerCase(java.util.Locale.ROOT).contains(q)
                  || e.getKey().toLowerCase(java.util.Locale.ROOT).contains(q)) {
                matches.put(obj("path", e.getKey(), "line", i + 1, "text", lines[i].trim()));
                break;
              }
            }
          }
          return obj("matches", matches);
        }
      case "git.status":
        {
          JSONArray staged = new JSONArray(), unstaged = new JSONArray();
          for (String f : stagedFiles) staged.put(obj("path", f, "status", "M"));
          for (String f : unstagedFiles) unstaged.put(obj("path", f, "status", "M"));
          return obj(
              "branch",
              "feat/email-validation",
              "upstream",
              "origin/feat/email-validation",
              "ahead",
              gitAhead,
              "behind",
              0,
              "staged",
              staged,
              "unstaged",
              unstaged,
              "untracked",
              new JSONArray());
        }
      case "git.stage":
        {
          JSONArray paths = p.optJSONArray("paths");
          if (p.optBoolean("all") || paths == null) {
            stagedFiles.addAll(unstagedFiles);
            unstagedFiles.clear();
          } else {
            for (int i = 0; i < paths.length(); i++) {
              String path = paths.optString(i);
              if (unstagedFiles.remove(path)) stagedFiles.add(path);
            }
          }
          return obj("ok", true);
        }
      case "git.unstage":
        {
          JSONArray paths = p.optJSONArray("paths");
          if (p.optBoolean("all") || paths == null) {
            unstagedFiles.addAll(stagedFiles);
            stagedFiles.clear();
          } else {
            for (int i = 0; i < paths.length(); i++) {
              String path = paths.optString(i);
              if (stagedFiles.remove(path)) unstagedFiles.add(path);
            }
          }
          return obj("ok", true);
        }
      case "git.commit":
        if (stagedFiles.isEmpty()) throw new java.io.IOException("没有已暂存的改动");
        stagedFiles.clear();
        gitAhead++;
        return obj("ok", true, "sha", "demo9a8b7c");
      case "git.push":
        gitAhead = 0;
        return obj("ok", true);
      case "pr.get":
        return obj(
            "found",
            true,
            "number",
            42,
            "title",
            "修复登录页邮箱正则校验",
            "body",
            "修复了形如 `a@b` 的无效邮箱通过校验的问题，并补充了单元测试。",
            "state",
            prState,
            "draft",
            false,
            "author",
            "demo",
            "head",
            "feat/email-validation",
            "base",
            "main",
            "additions",
            14,
            "deletions",
            3,
            "changedFiles",
            2,
            "url",
            "https://github.com/yiyiSmallti/precinct-alcove",
            "checks",
            new JSONArray()
                .put(obj("name", "Unit Tests", "status", "completed", "conclusion", "success"))
                .put(obj("name", "Lint", "status", "completed", "conclusion", "success")),
            "reviews",
            new JSONArray()
                .put(obj("author", "reviewer", "state", "APPROVED", "body", "LGTM")));
      case "pr.merge":
        prState = "MERGED";
        return obj("ok", true, "merged", true);
      case "automations.list":
        return obj("automations", automations);
      case "automations.set":
        {
          String aid = p.optString("id");
          boolean paused = p.has("paused") ? p.optBoolean("paused") : !p.optBoolean("enabled", true);
          for (int i = 0; i < automations.length(); i++) {
            JSONObject item = automations.getJSONObject(i);
            if (aid.equals(item.optString("id"))) item.put("paused", paused);
          }
          return obj("ok", true);
        }
      case "usage.get":
        return obj(
            "updatedAt",
            Instant.now().toString(),
            "providers",
            new JSONArray()
                .put(
                    obj(
                        "provider",
                        "claude",
                        "name",
                        "Claude",
                        "account",
                        "demo@example.com",
                        "windows",
                        new JSONArray()
                            .put(
                                obj(
                                    "label",
                                    "5h",
                                    "usedPercent",
                                    32,
                                    "resetAt",
                                    Instant.now().plusSeconds(7200).toString()))
                            .put(
                                obj(
                                    "label",
                                    "7d",
                                    "usedPercent",
                                    18,
                                    "resetAt",
                                    Instant.now().plusSeconds(86400 * 4).toString())))),
            "today",
            obj("inputTokens", 48200, "outputTokens", 12450, "cost", 0.24),
            "week",
            obj("inputTokens", 312000, "outputTokens", 84100, "cost", 1.62),
            "byModel",
            new JSONArray()
                .put(obj("model", "deepseek-chat", "inputTokens", 312000, "outputTokens", 84100, "cost", 1.62)));
      case "attach.put":
        return obj(
            "path",
            "/Users/demo/.alcove/attachments/" + p.optString("name", "file"),
            "name",
            p.optString("name", "file"));
      case "terminal.open":
        {
          String tsid = "term-" + UUID.randomUUID().toString().substring(0, 6);
          String prog = p.optString("program", "shell");
          String targetWid = wid.isEmpty() ? "sample" : wid;
          tasks
              .getJSONArray(targetWid)
              .put(
                  obj(
                      "id",
                      tsid,
                      "title",
                      "终端 (" + prog + ")",
                      "runtime",
                      "terminal",
                      "terminal",
                      obj("program", prog),
                      "updatedAt",
                      Instant.now().toString()));
          history.put(
              tsid,
              new JSONArray().put(obj("kind", "assistant", "text", "演示终端已打开。")));
          return obj("workspaceId", targetWid, "sessionId", tsid);
        }
      default:
        throw new java.io.IOException("请连接真实电脑使用此功能");
    }
    return obj();
  }
}
