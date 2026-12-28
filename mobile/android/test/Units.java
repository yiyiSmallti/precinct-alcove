package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import android.content.SharedPreferences;
import java.io.*;
import java.lang.reflect.Proxy;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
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
    names();
    contactFaces();
    rooms();
    keys();
    updates();
    words();
    prefs();
    links();
    dictation();
    checkup();
    offline();
    screenTouch();
    ChatUnits.run();
    ScreenUnits.main(args);
  }

  private static void contactFaces() throws Exception {
    JSONObject index = new JSONObject(Files.readString(Paths.get("../../ios/AlcoveMobile/ContactFaces.json")));
    JSONObject cli = obj("id", "claude", "source", "local-agent", "avatar", "agent:claude");
    same("claude", ContactFaces.agent(cli));
    same(index.getInt("plush:ochre"), ContactFaces.portrait(index, cli, false));
    cli.put("avatar", "flat:drop/jade");
    same(index.getInt("dark:flat:drop/jade"), ContactFaces.portrait(index, cli, true));
    same("claude", ContactFaces.agent(cli));
    same(index.getInt("plush:amber"), ContactFaces.portrait(index, obj("id", "index"), true));
    same(index.getInt("plush:amethyst"), ContactFaces.portrait(index, obj("id", "org:maker"), true));
    same(index.getInt("plush:rose"), ContactFaces.portrait(index, obj("avatar", "stone:drop/rose"), true));
    same(index.getInt("plush:granite"), ContactFaces.portrait(index, obj("avatar", "mason"), false));
    same(index.getInt("plush:aqua"), ContactFaces.portrait(index, obj("id", "daily-helper", "avatar", "columns"), false));
    same("", ContactFaces.agent(obj("avatar", "agent:claude")));
    JSONObject photo = obj("id", "helper", "home", "desktop", "avatarTag", "first", "avatarPNG", "AQID");
    JSONObject device = obj("deviceId", "desktop");
    JSONObject old = obj("device", device, "bots", new JSONArray().put(photo));
    ContactFaces.Photos saved = new ContactFaces.Photos(old, "desktop");
    same("first", saved.request().getJSONObject("avatarTags").getString("helper"));
    same(0, new ContactFaces.Photos(old, "another").request().getJSONObject("avatarTags").length());
    JSONObject next = obj("id", "helper", "home", "desktop", "avatarTag", "first");
    JSONObject fresh = obj("device", device, "bots", new JSONArray().put(next));
    saved.restore(fresh);
    same("AQID", next.remove("avatarPNG"));
    next.put("avatarTag", "second");
    saved.restore(fresh);
    same(false, next.has("avatarPNG"));
    next.remove("avatarTag");
    saved.restore(fresh);
    same(false, next.has("avatarPNG"));
    next.put("avatarTag", "first");
    fresh.put("device", obj("deviceId", "another"));
    saved.restore(fresh);
    same(false, next.has("avatarPNG"));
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
    // Four roots for every phone, group chats for every phone too, and two
    // more for one that may write.
    same(7, asked.size());
    same(false, old.supports(Capabilities.ROOM_LIST));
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
    sending.uncertain("s1", false);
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

  // What a group chat's row, header and @ picker say.
  private static void rooms() throws Exception {
    // A reply under way is the preview, whatever was said last; otherwise
    // who said what, folded to one line.
    same(
        "成员正在回复",
        Rooms.preview(obj("replying", true, "last", obj("sender", "写手", "text", "好"))));
    same(
        "审稿：第一行",
        Rooms.preview(obj("last", obj("sender", "审稿", "text", "第一行\n第二行"))));
    same("还没有消息", Rooms.preview(obj()));
    // The badge: a waiting key point first, then a reply, then a pause.
    same("等你看过了", Rooms.badge(obj("waitingPoint", "初稿", "replying", true, "paused", true)));
    same("回复中", Rooms.badge(obj("replying", true)));
    same("已暂停", Rooms.badge(obj("paused", true)));
    same("", Rooms.badge(obj()));
    // Counts, and nothing when the group has no cards.
    same(
        "2 张进行中 · 5 张完成 · 1 张排队",
        Rooms.counts(obj("activeCards", 2, "doneCards", 5, "queuedCards", 1, "totalCards", 8)));
    same("", Rooms.counts(obj()));
    // The @ picker: the members matching what follows the @, 所有人 last.
    List<JSONObject> members =
        Arrays.asList(obj("id", "a", "name", "写手"), obj("id", "b", "name", "审稿"), obj("id", "c", "name", "Mason"));
    same(4, Rooms.mentions(members, "").size());
    same("写手", Rooms.mentions(members, "写").get(0).getString("name"));
    same("Mason", Rooms.mentions(members, "ma").get(0).getString("name"));
    same("所有人", Rooms.mentions(members, "所").get(0).getString("name"));
    same(0, Rooms.mentions(members, "zzz").size());
    // Only an @ at the end of the text, not one inside a word or followed
    // by a space (a finished mention), is one being typed.
    same("写", Rooms.mentionWord("请 @写"));
    same(null, Rooms.mentionWord("请 @写手 看"));
    same(null, Rooms.mentionWord("a@b.com"));
    same("请 @写手 ", Rooms.insertMention("请 @写", members.get(0)));
    same("请 @所有人 ", Rooms.insertMention("请 @所", Rooms.mentions(members, "所").get(0)));
    // What the desktop refuses before posting.
    same(null, Rooms.problem("你好"));
    same("消息不能为空", Rooms.problem("  "));
    same(
        "消息不能为空或超过 16 KiB",
        Rooms.problem(String.join("", Collections.nCopies(16384 / 3 + 1, "长"))));
    // A refusal is final; a lost connection is not.
    same(true, Rooms.refused(new Remote.RpcException(-32602, "没有这个群聊")));
    same(false, Rooms.refused(new Remote.RpcException(-32601, "unknown")));
    same(false, Rooms.refused(new java.io.IOException("gone")));
    // After a failure: a refusal keeps the words in the composer and holds
    // no bubble; a lost connection hands them to a bubble and frees the
    // composer.
    boolean[] refused = Rooms.afterFailure(new Remote.RpcException(-32602, "没有这个群聊"));
    same(true, refused[0]);
    same(false, refused[1]);
    boolean[] lost = Rooms.afterFailure(new java.io.IOException("gone"));
    same(false, lost[0]);
    same(true, lost[1]);
    // A message that failed on the way is held with the id it was given,
    // and a retry sends that same id: it goes in once. 放弃 drops it.
    Rooms.forget("r-a", "x");
    Rooms.forget("r-b", "x");
    same(0, Rooms.pending("r-a").size());
    Rooms.hold("r-a", "id-1", "继续");
    Rooms.hold("r-a", "id-2", "第二条");
    // A retry that failed again is the same bubble, not a second one.
    Rooms.hold("r-a", "id-1", "继续");
    same(2, Rooms.pending("r-a").size());
    same("id-1", Rooms.pending("r-a").get(0).id);
    same("继续", Rooms.pending("r-a").get(0).text);
    same(0, Rooms.pending("r-b").size()); // another room's bubbles are its own
    Rooms.forget("r-a", "id-1");
    same(1, Rooms.pending("r-a").size());
    same("id-2", Rooms.pending("r-a").get(0).id);
    Rooms.forget("r-a", "id-2");
    same(0, Rooms.pending("r-a").size());
    // Follow the newest message only when the page was at the bottom, or
    // the phone's own message just went in: reading older ones is not
    // interrupted by a reply arriving.
    same(true, Rooms.follow(true, false));
    same(true, Rooms.follow(false, true));
    same(true, Rooms.follow(true, true));
    same(false, Rooms.follow(false, false));
    // A new snapshot of the same computer carries its rooms along; one of
    // another computer, or before any was read, carries none.
    JSONObject was = obj("device", obj("deviceId", "pc"), "rooms", new JSONArray().put(obj("id", "r")));
    same(1, Rooms.carryRooms(was, obj("device", obj("deviceId", "pc"))).length());
    same(null, Rooms.carryRooms(was, obj("device", obj("deviceId", "other"))));
    same(null, Rooms.carryRooms(obj("device", obj("deviceId", "pc")), obj("device", obj("deviceId", "pc"))));
    same(null, Rooms.carryRooms(null, obj("device", obj("deviceId", "pc"))));
    same(null, Rooms.carryRooms(was, null));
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
    AppUpdater.Channel official = AppUpdater.Channel.OFFICIAL;
    AppUpdater.Channel preview = AppUpdater.Channel.PREVIEW;
    AppUpdater.Channel local = AppUpdater.Channel.LOCAL;
    same(official, AppUpdater.Channel.forSigner(
        "67056a5aa0295b93340e3f65ea92622c052647cfaaf5694d6aaacebee950786f"));
    same(preview, AppUpdater.Channel.forSigner(
        "0efee1233339f0dc3bbb3d4c6f6767e98158a63d29965aa8c1e1169e7099ab5b"));
    same(local, AppUpdater.Channel.forSigner("unknown"));
    same(null, AppUpdater.fetchLatest(local, "0.1.1"));

    String refs =
        new JSONArray()
            .put(obj("ref", "refs/tags/v0.1.2"))
            .put(obj("ref", "refs/tags/alcovego-android-v0.1.291"))
            .put(obj("ref", "refs/tags/alcovego-android-v0.1.500-rc1"))
            .put(obj("ref", "refs/tags/alcovego-android-vbroken"))
            .put(obj("ref", "refs/tags/v0.1.10"))
            .toString();
    same(Arrays.asList("0.1.10", "0.1.2"), AppUpdater.parseTagVersions(refs, preview.prefix));
    same(Collections.singletonList("0.1.291"), AppUpdater.parseTagVersions(refs, official.prefix));
    String ver = "0.1.291";
    same("AlcoveGO-0.1.291-official.apk", official.apk(ver));
    same("AlcoveGO-0.1.291.apk", preview.apk(ver));
    for (AppUpdater.Channel channel : Arrays.asList(official, preview)) {
      AppUpdater.Channel other = channel == official ? preview : official;
      JSONObject asset = obj("name", channel.apk(ver), "state", "uploaded", "size", 1024);
      JSONObject release =
          obj(
              "draft", false,
              "tag_name", channel.prefix + ver,
              "html_url", channel.page(ver),
              "assets", new JSONArray().put(asset));
      same(channel.page(ver), AppUpdater.parseInstallableRelease(channel, ver, release + "").pageUrl);
      same(null, AppUpdater.parseInstallableRelease(other, ver, release + ""));
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release.put("draft", true) + ""));
      release.put("draft", false).put("prerelease", true);
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release + ""));
      release.put("prerelease", false).put("html_url", other.page(ver));
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release + ""));
      release.put("html_url", channel.page(ver));
      asset.put("state", "starter");
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release + ""));
      asset.put("state", "uploaded").put("name", other.apk(ver));
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release + ""));
      release.put("assets", new JSONArray());
      same(null, AppUpdater.parseInstallableRelease(channel, ver, release + ""));
    }

    AppUpdater.State s = new AppUpdater.State();
    long now = 10 * AppUpdater.CHECK_INTERVAL_MS;
    same(true, s.isDue(now));
    s.lastCheckedAt = now - 1;
    same(false, s.isDue(now));
    s.lastCheckedAt = 0;
    s.failedAt = now - 1;
    same(false, s.isDue(now));
    s.latestVersion = "0.2.0";
    s = AppUpdater.State.fromJson(s.toJson().put("latestUrl", preview.page("0.2.0")).toString());
    same(official.page("0.2.0"), s.undismissed(official, "0.1.1").pageUrl);
    same(preview.page("0.2.0"), s.undismissed(preview, "0.1.1").pageUrl);
    same(null, s.undismissed(local, "0.1.1"));
    same(null, s.undismissed(official, "0.2.0"));
    s.dismissedVersion = "0.2.0";
    same(null, s.undismissed(official, "0.1.1"));
    s.latestVersion = "9.0.0/../../v9.9.9";
    same(null, s.undismissed(official, "0.1.1"));
  }

  private static void names() {
    same("内置执行者", RuntimeNames.runtimeName("index", "Index"));
    same("内置执行者", RuntimeNames.runtimeName("dsh", "Index"));
    same("内置执行者", RuntimeNames.runtimeName("", "Index"));
    same("Claude Code", RuntimeNames.runtimeName("claude-code", "Claude Code"));
    same("Codex", RuntimeNames.runtimeName("codex", "Codex"));
    same(true, RuntimeNames.builtin("index") && RuntimeNames.builtin("dsh"));
    same(false, RuntimeNames.builtin("codex"));
    same("Index", RuntimeNames.indexName());
    // 消息's composer writes to Index where the computer has her
    // conversation (by the computer's name for her), with none of a task's
    // options; without her it starts a task on the built-in executor, named
    // as that, with the options. Nothing points at an Index who is not.
    RuntimeNames.ComposerTarget her = RuntimeNames.composer(obj("assistant", true), "阿青");
    same(true, her.butler);
    same("给 阿青 发消息…", her.hint());
    same(false, her.showsTaskOptions());
    same("index", RuntimeNames.botId(her));
    RuntimeNames.ComposerTarget task = RuntimeNames.composer(obj(), "阿青");
    same(false, task.butler);
    same("给 内置执行者 发消息…", task.hint());
    same(true, task.showsTaskOptions());
    same(null, RuntimeNames.botId(task));
    same(RuntimeNames.composer(obj("assistant", false), "阿青"), task);
    // A line with files but no text names them; with text, after it.
    same("你：图片：截图.png", RuntimeNames.lineOf(obj("from", "me", "text", "", "files", new JSONArray().put("截图.png"))));
    same("你：文件：a.pdf、文件：b.md", RuntimeNames.lineOf(obj("from", "me", "files", new JSONArray().put("a.pdf").put("b.md"))));
    same("你：看看这个 · 文件：笔记.md", RuntimeNames.lineOf(obj("from", "me", "text", "看看这个", "files", new JSONArray().put("笔记.md"))));
    same("图片：截图.png", RuntimeNames.lineOf(obj("from", "bot", "text", "", "files", new JSONArray().put("截图.png"))));
    // Its bubble has 你 above it already.
    same("图片：截图.png", RuntimeNames.shown(obj("from", "me", "files", new JSONArray().put("截图.png"))));
    same("你好", RuntimeNames.shown(obj("from", "me", "text", "你好")));
    same("你：你好", RuntimeNames.lineOf(obj("from", "me", "text", "你好")));
    same("你好", RuntimeNames.lineOf(obj("from", "bot", "text", "你好")));
    same("（卡片消息）", RuntimeNames.lineOf(obj("from", "bot")));
    same("方案 · 选一个", RuntimeNames.lineOf(obj("from", "bot", "text", "选一个", "card", obj("title", "方案"))));
    // Only a computer that says so in its snapshot has Index's own
    // conversation; an older one, or one without the assistant, has none.
    same(false, RuntimeNames.butler(null));
    same(false, RuntimeNames.butler(obj()));
    same(false, RuntimeNames.butler(obj("assistant", false)));
    same(true, RuntimeNames.butler(obj("assistant", true)));
    same(List.of("task-a", "task-b"), RuntimeNames.butlerSessions(obj("assistantSessions", new JSONArray().put("task-a").put("task-b"))));
    same(List.of(), RuntimeNames.butlerSessions(obj("assistant", true)));
    same(List.of(), RuntimeNames.butlerSessions(null));
    same("index", RuntimeNames.BUTLER_BOT);
    JSONArray runtimes =
        new JSONArray()
            .put(obj("kind", "claude-code", "title", "Claude Code", "ready", true))
            .put(obj("kind", "codex", "title", "Codex", "ready", false));
    JSONObject cli = obj("id", "claude", "source", "local-agent", "avatar", "flat:drop/rose");
    same("", RuntimeNames.directAgent(cli, runtimes));
    same("claude", RuntimeNames.directAgent(cli, new JSONArray()));
    same("claude", RuntimeNames.directAgent(cli,
        new JSONArray().put(obj("kind", "claude-code", "ready", true, "readOnly", true))));
    same("", RuntimeNames.directAgent(obj("id", "claude", "source", "self"), new JSONArray()));
    same(
        true,
        RuntimeNames.hideLocalAgentBot(obj("id", "claude", "source", "local-agent"), runtimes));
    same(
        false,
        RuntimeNames.hideLocalAgentBot(obj("id", "codex", "source", "local-agent"), runtimes));
    same(
        false,
        RuntimeNames.hideLocalAgentBot(obj("id", "helper", "source", "self"), runtimes));
    same(
        false,
        RuntimeNames.hideLocalAgentBot(
            obj("id", "claude", "source", "local-agent"), new JSONArray()));
    Strings.use(Strings.EN);
    same("Built-in", Strings.tr("内置执行者"));
    Strings.use(Strings.ZH);
  }

  private static void words() {
    same("取消", Strings.tr("取消"));
    same("自动（272K）", Strings.contextSize(0, 272000, 872000));
    same("128K", Strings.contextSize(128000, 272000, 872000));
    same("500K", Strings.contextSize(500000, 272000, 872000));
    same("872K（最大）", Strings.contextSize(872000, 272000, 872000));
    same("872K（大于窗口）", Strings.contextSize(872000, 272000, 500000));
    same("1M", Strings.tokens(1 << 20));
    same("1M", Strings.tokens(1000000));
    same("1.05M", Strings.tokens(1050000));
    Strings.use(Strings.EN);
    same("Auto (272K)", Strings.contextSize(0, 272000, 872000));
    same("872K (max)", Strings.contextSize(872000, 272000, 872000));
    same("Cancel", Strings.tr("取消"));
    same("终端画面", Strings.source(Strings.tr("终端画面")));
    same("3 chats", Strings.tr("%d 个会话", 3));
    same("2h ago", Strings.ago(130));
    // What has no English is shown as it came, percent signs included.
    same("100% 我的项目", Strings.tr("100% 我的项目"));
    Strings.use(Strings.ZH);
    same("2小时前", Strings.ago(130));
  }

  // Preferences kept in a file, as on the phone: opening it again is a restart.
  private static SharedPreferences store(File file) throws Exception {
    JSONObject all =
        file.exists()
            ? new JSONObject(new String(Files.readAllBytes(file.toPath()), StandardCharsets.UTF_8))
            : obj();
    Object[] editor = new Object[1];
    ClassLoader loader = Units.class.getClassLoader();
    editor[0] =
        Proxy.newProxyInstance(
            loader,
            new Class<?>[] {SharedPreferences.Editor.class},
            (p, m, args) -> {
              if (m.getName().startsWith("put")) all.put((String) args[0], args[1]);
              else if (m.getName().equals("apply"))
                Files.write(file.toPath(), all.toString().getBytes(StandardCharsets.UTF_8));
              else throw new AssertionError(m.getName());
              return m.getReturnType() == void.class ? null : editor[0];
            });
    return (SharedPreferences)
        Proxy.newProxyInstance(
            loader,
            new Class<?>[] {SharedPreferences.class},
            (p, m, args) -> {
              if (m.getName().equals("edit")) return editor[0];
              if (!m.getName().startsWith("get")) throw new AssertionError(m.getName());
              return all.has((String) args[0]) ? all.get((String) args[0]) : args[1];
            });
  }

  private static void prefs() throws Exception {
    File file = File.createTempFile("prefs", ".json");
    file.delete();
    Prefs p = new Prefs(store(file));
    // Untouched, everything is as it was before there were settings.
    same(true, p.dark(true));
    same(false, p.dark(false));
    same(Strings.SYSTEM, p.language());
    same("17 14 5", p.chatSize() + " " + p.codeSize() + " " + p.lineGap(5));
    same(false, p.enterSends() || p.terminalFirst() || p.linksInApp() || p.voiceHold());
    same(true, p.voiceStops());
    same("zh-CN en-US", p.heardIn(false) + " " + p.heardIn(true));
    for (String type : Prefs.ALERTS) same(true, p.alerts(type));
    JSONObject look = new JSONObject(p.terminal(13));
    same(500, look.getInt("scrollback"));
    same("outline", look.getString("cursor"));
    same(1.0, look.getDouble("lineHeight"));

    p.choose("theme", Prefs.DARK);
    p.choose("lang", Strings.EN);
    p.number("chatSize", 20);
    p.number("codeSize", 99);
    p.choose("chatSpacing", "relaxed");
    p.turn("terminalFirst", true);
    p.turn("enterSends", true);
    p.turn("alert.done", false);
    p.choose("voiceLang", "ja-JP");
    p.turn("voiceHold", true);
    p.turn("voiceStops", false);
    p.turn("linksInApp", true);
    p.choose("termFamily", "mono");
    p.choose("termCursor", "bar");
    p.turn("termBlink", true);
    p.number("termLine", 140);
    p.number("termHistory", 10000);

    p = new Prefs(store(file));
    same(true, p.dark(false));
    same(Strings.EN, p.language());
    same("20 " + Prefs.CODE_MAX, p.chatSize() + " " + p.codeSize());
    same(true, p.lineGap(5) > 5 && !p.lineHeight().equals("1.65"));
    same(true, p.enterSends());
    // Only a terminal, and only with the computer there.
    same(true, p.opensTerminal(true, true));
    same(false, p.opensTerminal(false, true) || p.opensTerminal(true, false));
    same(false, p.alerts("done"));
    same(true, p.alerts("failed"));
    same("ja-JP", p.heardIn(true));
    same(true, p.voiceHold() && !p.voiceStops() && p.linksInApp());
    look = new JSONObject(p.terminal(16));
    same(
        "16 monospace 1.4 10000 bar true",
        look.get("fontSize")
            + " "
            + look.get("fontFamily")
            + " "
            + look.get("lineHeight")
            + " "
            + look.get("scrollback")
            + " "
            + look.get("cursor")
            + " "
            + look.get("blink"));

    // Something a later version saved is not a reason to break.
    p.choose("theme", "sepia");
    p.choose("termCursor", "'});alert(1);({x:'");
    p.number("termLine", 7);
    same(false, p.dark(false));
    same("outline", p.cursor());
    same(100, p.termLine());
    file.delete();

    same("approval", Prefs.alert("remote.approval.new", ""));
    same("question", Prefs.alert("remote.question.new", ""));
    same("approval", Prefs.alert("remote.taskAlert", "approval"));
    same("failed", Prefs.alert("remote.taskAlert", "stopped"));
    same("progress", Prefs.alert("remote.taskAlert", "followUp"));
    same("other", Prefs.alert("remote.taskAlert", ""));
    for (String kind : new String[] {"approval", "question", "done", "failed", "started", "new"})
      same(true, Prefs.ALERTS.contains(Prefs.alert("remote.taskAlert", kind)));
  }

  private static void links() {
    List<WebLinks.Found> found =
        WebLinks.find(
            "见 [说明](https://a.example/x_(y))，或 https://b.example/p?q=1. (https://c.example/z)"
                + " [坏](javascript:alert) https://me@evil.example");
    same(3, found.size());
    same("说明 https://a.example/x_(y)", found.get(0).text + " " + found.get(0).url);
    same("https://b.example/p?q=1", found.get(1).url);
    same("https://c.example/z", found.get(2).url);
    same("https://d.example", WebLinks.find("看https://d.example，好").get(0).url);

    same(true, WebLinks.inApp("https://a.example", true));
    same(false, WebLinks.inApp("https://a.example", false));
    same(false, WebLinks.inApp("http://a.example", true));
    same(false, WebLinks.web("intent://a.example") || WebLinks.web("https://me:pw@a.example"));
  }

  private static void dictation() {
    Dictation normal = new Dictation(false, true);
    same(false, normal.again(true));
    for (Dictation d : new Dictation[] {new Dictation(false, false), new Dictation(true, true)}) {
      same(true, d.again(false));
      same(false, d.heard());
      same(true, d.again(true));
      d.finish();
      same(false, d.again(true));
      same(true, d.heard());
    }
    // Left on by mistake, it ends by itself. A word starts the count again.
    Dictation left = new Dictation(false, false);
    for (int i = 1; i < Dictation.QUIET; i++) same(true, left.again(false));
    same(true, left.again(true));
    for (int i = 1; i < Dictation.QUIET; i++) same(true, left.again(false));
    same(false, left.again(false));
  }

  private static void checkup() {
    same(Arrays.asList(Checkup.NETWORK), Checkup.causes(false, false, false, 0, 2, 0));
    same(0, Checkup.causes(true, true, false, 2, 0, 0).size());
    same(Arrays.asList(Checkup.REPAIR), Checkup.causes(true, true, false, 1, 0, 1));
    same(Checkup.COMPUTER, Checkup.causes(true, true, false, 0, 1, 0).get(0));
    same(true, Checkup.causes(true, false, false, 0, 1, 0).contains(Checkup.SAME_NETWORK));
    same(true, Checkup.causes(true, false, true, 0, 1, 0).contains(Checkup.VPN));
    same(false, Checkup.causes(true, true, true, 1, 1, 0).contains(Checkup.VPN));
    for (String cause : Checkup.ALL) same(false, Checkup.steps(cause).isEmpty());
  }

  private static String kinds(List<JSONObject> events) {
    StringBuilder all = new StringBuilder();
    for (JSONObject e : events) all.append(e.optString("kind")).append(' ');
    return all.toString().trim();
  }

  private static double[] at(double... f) {
    return f;
  }

  private static void screenTouch() {
    ScreenTouch t = new ScreenTouch();
    // Sideways shows the whole picture: 600 wide, centred, at a scale of 0.4.
    t.resize(1500, 1000, 700, 400);
    same(50d, t.left);
    t.began(at(350, 200), 1000);
    List<JSONObject> out = t.ended(0, 1100);
    same("move leftDown leftUp", kinds(out));
    same(.5, out.get(1).optDouble("x"));
    // The second tap of a double click lands a little off.
    t.began(at(360, 205), 1200);
    out = t.ended(0, 1280);
    same("leftDown leftUp", kinds(out));
    same(.5, out.get(0).optDouble("x"));

    t.began(at(350, 200), 3000);
    same("", kinds(t.tick(3200)));
    same("move", kinds(t.tick(3500)));
    same("rightDown rightUp", kinds(t.ended(0, 3600)));
    t.began(at(350, 200), 5000);
    t.tick(5500);
    same("move leftDown leftDrag", kinds(t.moved(at(410, 200), 5600)));
    same("leftUp", kinds(t.cancelled()));

    t.began(at(300, 200), 7000);
    t.began(at(300, 200, 400, 200), 7030);
    same("move rightDown rightUp", kinds(t.ended(1, 7100)));
    same("", kinds(t.ended(0, 7120)));
    t.began(at(300, 200, 400, 200), 8000);
    t.moved(at(285, 200, 415, 200), 8020);
    same("", kinds(t.moved(at(220, 200, 480, 200), 8040)));
    same(true, Math.abs(t.scale - .8) < 1e-9);
    t.ended(0, 9000);
    t.toggle();
    same(t.wholeScale(), t.scale);

    // When zoomed to fill: sideways pans, up and down scrolls.
    t.resize(1500, 1000, 400, 700);
    same(true, t.whole);
    t.toggle();
    same(.7, t.scale);
    double left = t.left;
    t.began(at(200, 400), 10000);
    t.moved(at(180, 400), 10020);
    same("", kinds(t.moved(at(150, 400), 10040)));
    same(true, Math.abs(t.left - left + 30) < 1e-9);
    t.ended(0, 11000);
    t.began(at(200, 400), 12000);
    same("move", kinds(t.moved(at(200, 380), 12020)));
    out = t.moved(at(200, 345), 12040);
    same("scroll", kinds(out));
    same(-50L, Math.round(out.get(0).optDouble("deltaY")));
    t.ended(0, 12045);
    same("scroll", kinds(t.tick(12060)));
    // A finger that stops the glide does not click.
    t.began(at(200, 300), 12100);
    same("", kinds(t.ended(0, 12150)));
    same(false, t.needsTick());

    ScreenTouch.Pacer p = new ScreenTouch.Pacer();
    same("move", kinds(p.push(obj("kind", "move", "x", .1), 1000)));
    same("", kinds(p.push(obj("kind", "move", "x", .2), 1001)));
    same("move leftDown", kinds(p.push(obj("kind", "leftDown", "x", .2), 1002)));
    same(false, p.waiting());
    long total = 0;
    for (int i = 0; i < 100; i++)
      for (JSONObject e : p.push(obj("kind", "scroll", "deltaY", .3), 2000 + 4 * i))
        total += e.optLong("deltaY");
    for (JSONObject e : p.flush(5000)) total += e.optLong("deltaY");
    same(true, total >= 29 && total <= 30);
  }

  private static byte[] flip(byte[] data) {
    byte[] out = data.clone();
    for (int i = 0; i < out.length; i++) out[i] ^= 0x5a;
    return out;
  }

  private static void offline() throws Exception {
    File dir = new File(Files.createTempDirectory("alcove").toFile(), "offline");
    JSONObject pc = obj("id", "pc", "pub", "key"), other = obj("id", "pc2", "pub", "key2");
    JSONObject snap =
        obj(
            "role",
            "full",
            "scratchId",
            "w0",
            "workspaces",
            new JSONArray().put(obj("id", "w", "name", "Site", "dir", "/site", "note", "private")),
            "tasks",
            obj("w", new JSONArray().put(obj("id", "s", "title", "secret plan"))),
            "credentials",
            new JSONArray().put(obj("id", "c", "key", "sk-1")),
            "availableRuntimes",
            new JSONArray().put(obj("kind", "codex", "title", "Codex", "ready", true)),
            "settings",
            obj("defaultRuntime", "codex", "defaultPermission", "ask", "token", "t0p"));
    OfflineCache cache = new OfflineCache(dir, Units::flip, Units::flip);
    same(null, cache.load(pc));
    cache.save(pc, OfflineCache.keep(snap), 5_000);
    cache.save(other, OfflineCache.keep(snap), 6_000);

    // Cold start without the computer.
    cache = new OfflineCache(dir, Units::flip, Units::flip);
    JSONObject state = cache.load(pc);
    same("Site", Rules.rows(state, "workspaces").get(0).getString("name"));
    same("full w0", state.getString("role") + " " + state.getString("scratchId"));
    same(5000L, state.getLong(OfflineCache.AT));
    same("ask", state.getJSONObject("settings").getString("defaultPermission"));
    same("codex", Rules.rows(state, "availableRuntimes").get(0).getString("kind"));
    for (String gone : new String[] {"secret", "sk-1", "t0p", "private", "tasks"})
      same(false, state.toString().contains(gone));
    for (File f : dir.listFiles()) {
      same(false, f.getName().contains("pc"));
      same(false, new String(Files.readAllBytes(f.toPath()), "UTF-8").contains("Site"));
    }

    // The same id with another key sees nothing, and what was there is gone.
    same(null, cache.load(obj("id", "pc", "pub", "changed")));
    same(null, cache.load(pc));
    same(1, dir.listFiles().length);

    // Forgetting one computer leaves the others. A later save works again.
    cache.save(pc, OfflineCache.keep(snap), 7_000);
    cache.forget("pc");
    same(null, cache.load(pc));
    same(6000L, cache.load(other).getLong(OfflineCache.AT));
    cache.save(pc, OfflineCache.keep(snap), 7_000);
    same(7000L, cache.load(pc).getLong(OfflineCache.AT));

    // What cannot be read is dropped rather than shown.
    for (File f : dir.listFiles()) Files.write(f.toPath(), new byte[] {1, 2});
    same(null, cache.load(pc));
    same(null, cache.load(other));
    same(0, dir.listFiles().length);
  }
}
