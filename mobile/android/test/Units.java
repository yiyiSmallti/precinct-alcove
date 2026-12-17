package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.nio.charset.StandardCharsets;
import java.util.*;
import org.json.*;

// Everything that decides without Android: what is sent, when, and to whom.
public class Units {
  private static void same(Object want, Object got) {
    if (!Objects.equals(want, got))
      throw new AssertionError("want <" + want + "> got <" + got + ">");
  }

  public static void main(String[] args) throws Exception {
    Strings.use(Strings.ZH);
    capabilities();
    outbox();
    rules();
    log();
    keys();
    updates();
    words();
  }

  private static void capabilities() throws Exception {
    List<String> asked = new ArrayList<>();
    Capabilities old =
        Capabilities.probe(
            (m, p) -> {
              asked.add(m);
              same("", p.getString("workspaceId"));
              throw new Remote.RpcException(-32601, "unknown");
            },
            true);
    same(6, asked.size());
    for (String m :
        new String[] {
          Capabilities.FILES_WRITE,
          Capabilities.GIT_PUSH,
          Capabilities.PR_MERGE,
          Capabilities.BOT_SAVE,
          Capabilities.USAGE,
          Capabilities.SEND_FILES,
          Capabilities.TERMINAL
        }) same(false, old.supports(m));

    Capabilities now =
        Capabilities.probe(
            (m, p) -> {
              if (m.equals(Capabilities.GIT_UNSTAGE))
                throw new Remote.RpcException(-32601, "unknown");
              if (m.equals(Capabilities.AUTOMATIONS)) return obj();
              throw new Remote.RpcException(-32602, "workspace");
            },
            true);
    for (String m :
        new String[] {
          Capabilities.FILES_SEARCH, Capabilities.GIT_COMMIT, Capabilities.PR_LIST,
          Capabilities.AUTOMATION_PAUSE, Capabilities.USAGE, Capabilities.SEND_FILES
        }) same(true, now.supports(m));
    same(false, now.supports(Capabilities.GIT_UNSTAGE));
    now.missing(Capabilities.SEND_FILES);
    same(false, now.supports(Capabilities.SEND_FILES));
    same(true, now.supports(Capabilities.FILES_LIST));

    // A read-only old desktop rejects unknown methods with -32041 too.
    Capabilities oldReadOnly =
        Capabilities.probe(
            (m, p) -> {
              throw new Remote.RpcException(-32041, "read-only");
            },
            false);
    for (String m :
        new String[] {
          Capabilities.FILES_LIST,
          Capabilities.FILES_SEARCH,
          Capabilities.FILES_READ,
          Capabilities.FILES_WRITE,
          Capabilities.GIT_STATUS,
          Capabilities.GIT_STAGE,
          Capabilities.GIT_COMMIT,
          Capabilities.GIT_PUSH,
          Capabilities.PR_LIST,
          Capabilities.PR_MERGE,
          Capabilities.AUTOMATIONS,
          Capabilities.AUTOMATION_PAUSE,
          Capabilities.USAGE,
          Capabilities.SEND_FILES,
          Capabilities.TERMINAL
        }) same(false, oldReadOnly.supports(m));

    // A read-only phone never asks for what needs control.
    asked.clear();
    Capabilities.probe(
        (m, p) -> {
          asked.add(m);
          return obj();
        },
        false);
    same(false, asked.contains(Capabilities.BOTS));
    try {
      Capabilities.probe(
          (m, p) -> {
            throw new java.io.IOException("gone");
          },
          true);
      throw new AssertionError("a lost connection is not an old desktop");
    } catch (java.io.IOException expected) {
      same("gone", expected.getMessage());
    }
  }

  private static Outbox.Item item(String id, String computer, String pub, String session) {
    return new Outbox.Item(
        id, computer, pub, "w", session, "codex", "ask", "text " + id, new JSONArray(), 1);
  }

  private static void outbox() throws Exception {
    Outbox box = new Outbox();
    box.add(item("1", "pc", "key", "s"));
    box.add(item("2", "pc", "key", "s"));
    box.add(item("3", "pc", "key", ""));
    box.add(item("4", "other", "key2", "s"));
    same("1", box.next("pc", "key").id);
    // The same device id with another key, as after a new pairing, gets nothing.
    same(null, box.next("pc", "changed"));
    same(null, box.next("nobody", "key"));

    // Order holds inside a conversation and does not block the others.
    box.pause("1", Outbox.UNSURE);
    same("3", box.next("pc", "key").id);
    box.remove("3");
    same(null, box.next("pc", "key"));
    box.resume("1");
    same("1", box.next("pc", "key").id);
    box.find("1").saving = true;
    same(null, box.next("pc", "key"));
    box.find("1").saving = false;
    same(true, box.holds("pc", "w", "s"));
    same(false, box.holds("pc", "w", ""));

    // A new conversation carries the agent and permission it was written with.
    JSONObject p = item("n", "pc", "key", "").params(new JSONArray());
    same("ask", p.getString("permission"));
    same("codex", p.getString("runtimeKind"));
    same(false, p.has("sessionId") || p.has("attachments"));
    p = item("n", "pc", "key", "s").params(new JSONArray().put(obj("name", "a", "data", "")));
    same("s", p.getString("sessionId"));
    same(false, p.has("permission") || p.has("runtimeKind"));
    same(1, p.getJSONArray("attachments").length());

    String here = Outbox.key("pc", "w", "s"), there = Outbox.key("pc2", "w", "s");
    box.draft(here, "half");
    box.draft(there, "other");
    box.draft(Outbox.key("pc", "w", null), "new");
    same(2, box.draftCount("pc"));

    // After a restart nothing goes out by itself.
    Outbox back = new Outbox();
    back.restore(new JSONObject(box.save().toString()));
    same("half", back.draft(here));
    same(3, back.queue.size());
    same(null, back.next("pc", "key"));
    same(Outbox.RESTARTED, back.find("1").problem);
    same("ask", back.find("1").permission);
    same("key", back.find("1").pub);
    back.resume("1");
    same("1", back.next("pc", "key").id);

    // A message saved as sending stays unsure after a kill and asks first.
    Outbox sending = new Outbox();
    sending.add(item("s1", "pc", "key", "s"));
    sending.uncertain("s1");
    Outbox killed = new Outbox();
    killed.restore(new JSONObject(sending.save().toString()));
    same(true, killed.find("s1").paused);
    same(Outbox.UNSURE, killed.find("s1").problem);
    same(null, killed.next("pc", "key"));
    killed.resume("s1");
    same("s1", killed.next("pc", "key").id);
    killed.clear();
    same(0, killed.queue.size());
    same(0, killed.draftCount("pc"));

    same(Arrays.asList("1", "2"), back.forget("pc"));
    same("", back.draft(here));
    same("other", back.draft(there));
    same(1, back.count("other"));

    back.draft(there, "  ");
    same(0, back.draftCount("pc2"));
    for (int i = back.queue.size(); i < Outbox.MAX_QUEUE; i++)
      back.add(item("m" + i, "pc", "k", ""));
    try {
      back.add(item("over", "pc", "k", ""));
      throw new AssertionError("queue limit");
    } catch (IllegalStateException expected) {
      same(null, back.find("over"));
    }
  }

  private static void rules() {
    same("a_b.txt", Rules.fileName("a/b.txt"));
    same("env", Rules.fileName("..env"));
    same("file", Rules.fileName(null));
    String longName = Rules.fileName(new String(new char[300]).replace("\0", "测") + ".png");
    same(true, longName.endsWith(".png"));
    same(true, longName.getBytes(StandardCharsets.UTF_8).length <= 200);

    same(true, Rules.staged("M ") && Rules.staged("MM") && Rules.unstaged("MM"));
    same(false, Rules.staged("??") || Rules.staged(" M") || Rules.unstaged("A "));
    same(true, Rules.unstaged("??") && Rules.conflicted("UU") && Rules.conflicted("AA"));

    JSONObject shown = status("main", "r1", "M ", "a", " M", "b");
    same(
        Rules.stagedKey(shown),
        Rules.stagedKey(status("main", "r1", "M ", "a", "??", "untracked")));
    for (JSONObject other :
        new JSONObject[] {
          status("topic", "r1", "M ", "a"),
          status("main", "r2", "M ", "a"),
          status("main", "r1", "M ", "a", "A ", "b")
        }) same(false, Rules.stagedKey(shown).equals(Rules.stagedKey(other)));

    JSONObject pr = pr("head", "main", false);
    same(true, Rules.samePR(pr, new JSONArray().put(pr("head", "main", false))));
    for (JSONObject other :
        new JSONObject[] {
          pr("pushed", "main", false), pr("head", "release", false), pr("head", "main", true)
        }) same(false, Rules.samePR(pr, new JSONArray().put(other)));
    same(false, Rules.samePR(pr, new JSONArray()));

    JSONObject snap =
        obj(
            "workspaces",
            new JSONArray().put(obj("id", "w")),
            "tasks",
            obj("w", new JSONArray().put(obj("id", "1")).put(obj("id", "2"))),
            "runningRuntimes",
            new JSONArray().put(obj("Running", new JSONArray().put("1"))),
            "pendingApprovals",
            new JSONArray().put(obj()),
            "terminalSessions",
            new JSONArray().put(obj("needsTerminal", true)).put(obj("needsTerminal", false)),
            "panelTasks",
            new JSONArray()
                .put(obj("actions", new JSONArray().put(obj())))
                .put(obj("actions", new JSONArray().put(obj()), "offline", true)));
    JSONObject sum = Rules.summary(snap);
    same(
        "1 2 1 3",
        sum.optInt("projects")
            + " "
            + sum.optInt("sessions")
            + " "
            + sum.optInt("running")
            + " "
            + sum.optInt("waiting"));
    same(0, Rules.summary(obj()).optInt("waiting"));
  }

  private static JSONObject status(String branch, String revision, String... files) {
    JSONArray list = new JSONArray();
    for (int i = 0; i < files.length; i += 2)
      list.put(obj("status", files[i], "path", files[i + 1]));
    return obj("branch", branch, "revision", revision, "files", list);
  }

  private static JSONObject pr(String head, String base, boolean draft) {
    return obj("number", 7, "headRefOid", head, "baseRefName", base, "isDraft", draft);
  }

  private static void log() {
    ConnectionLog log = new ConnectionLog();
    for (int i = 0; i < 3; i++) {
      log.add(i, "pc", "Office", ConnectionLog.DIRECT_FAILED, "10.0.0.2:1 timeout");
      log.add(i, "pc", "Office", ConnectionLog.FAILED, "offline");
    }
    same(2, log.list(false).size());
    same(3, log.list(false).get(0).times);
    log.add(9, "pc", "Office", ConnectionLog.CONNECTED, "direct");
    log.add(10, "pc", "Office", ConnectionLog.FAILED, "offline");
    same(4, log.list(false).size());
    same(3, log.list(true).size());

    log.add(
        11,
        "pc",
        "Office",
        ConnectionLog.LOST,
        "alcove-pair:v1:c2VjcmV0 https://me:pass@host/x token=abc {\"seed\":\"def\"}");
    String report = log.report("1");
    for (String secret : new String[] {"c2VjcmV0", "pass", "abc", "def"})
      same(false, report.contains(secret));
    same(true, report.contains("10.0.0.2:1"));
    for (int i = 0; i < 2 * ConnectionLog.MAX; i++)
      log.add(20 + i, "pc", "Office", ConnectionLog.LOST, "n" + i);
    same(ConnectionLog.MAX, log.list(false).size());
  }

  private static void keys() {
    for (TerminalPrefs.CustomKey k : TerminalPrefs.presets()) {
      same(k.bytes, TerminalPrefs.decodeKeySpec(TerminalPrefs.display(k.bytes)));
      same(false, k.runs());
      same(k.bytes, k.payload());
    }
    same("\003", TerminalPrefs.decodeKeySpec("^C"));
    same("a\\b\u001b", TerminalPrefs.decodeKeySpec("a\\\\b\\x1b"));
    same("测试\t", TerminalPrefs.decodeKeySpec(TerminalPrefs.display("测试\t")));

    TerminalPrefs.CustomKey run = new TerminalPrefs.CustomKey("", "status", "git status", true);
    same("git status\r", run.payload());
    same(true, run.runs());
    // A command may not skip the confirmation by carrying its own Enter.
    same(true, new TerminalPrefs.CustomKey("", "yes", "y\r", false).runs());
    same(false, new TerminalPrefs.CustomKey("", "enter", "\r", false).runs());

    List<TerminalPrefs.CustomKey> back =
        TerminalPrefs.parseKeys(TerminalPrefs.serializeKeys(Collections.singletonList(run)));
    same(run.id, back.get(0).id);
    same(run.payload(), back.get(0).payload());
    same(0, TerminalPrefs.parseKeys("not json").size());
    same(TerminalPrefs.MIN_FONT_PX, TerminalPrefs.clampFontPx(1));
    same(TerminalPrefs.MAX_FONT_PX, TerminalPrefs.clampFontPx(99));
  }

  private static void updates() throws Exception {
    same(true, AppUpdater.isNewer("0.1.10", "0.1.9"));
    same(false, AppUpdater.isNewer("0.1.1", "0.1.1"));
    same(false, AppUpdater.isNewer("0.2.0-rc1", "0.2.0"));
    same(
        Arrays.asList("0.1.10", "0.1.2"),
        AppUpdater.parseTagVersions(
            "[{\"ref\":\"refs/tags/alcovego-android-v0.1.2\"},{\"ref\":\"refs/tags/v9\"},"
                + "{\"ref\":\"refs/tags/alcovego-android-v0.1.10\"}]",
            AppUpdater.TAG_PREFIX));
    JSONObject release =
        obj(
            "draft",
            false,
            "html_url",
            "https://github.com/x",
            "assets",
            new JSONArray().put(obj("name", "AlcoveGO.apk")));
    same("https://github.com/x", AppUpdater.parseInstallableRelease("1", release + "").pageUrl);
    same(null, AppUpdater.parseInstallableRelease("1", release.put("draft", true) + ""));
    release.put("draft", false).put("html_url", "http://github.com/x");
    same(null, AppUpdater.parseInstallableRelease("1", release + ""));

    AppUpdater.State s = new AppUpdater.State();
    long now = 10 * AppUpdater.CHECK_INTERVAL_MS;
    same(true, s.isDue(now));
    s.lastCheckedAt = now - 1;
    same(false, s.isDue(now));
    s.lastCheckedAt = 0;
    s.failedAt = now - 1;
    same(false, s.isDue(now));
    s.latestVersion = "0.2.0";
    s.latestUrl = "javascript:alert(1)";
    s = AppUpdater.State.fromJson(s.toJson().toString());
    same(AppUpdater.DOWNLOAD_PAGE, s.undismissed("0.1.1").pageUrl);
    same(null, s.undismissed("0.2.0"));
    s.dismissedVersion = "0.2.0";
    same(null, s.undismissed("0.1.1"));
  }

  private static void words() {
    same("取消", Strings.tr("取消"));
    Strings.use(Strings.EN);
    same("Cancel", Strings.tr("取消"));
    same("终端画面", Strings.source(Strings.tr("终端画面")));
    same("3 chats", Strings.tr("%d 个会话", 3));
    same("2h ago", Strings.ago(130));
    // What has no English is shown as it came, percent signs included.
    same("100% 我的项目", Strings.tr("100% 我的项目"));
    Strings.use(Strings.ZH);
    same("2小时前", Strings.ago(130));
  }
}
