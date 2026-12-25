package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.util.*;
import org.json.JSONObject;

// Which of the optional methods in mobile/remote-tools.md this computer answers.
// An older desktop replies -32601 to every one of them, and its entries stay hidden.
final class Capabilities {
  static final String FILES_LIST = "files.list", FILES_SEARCH = "files.search";
  static final String FILES_READ = "files.read", FILES_WRITE = "files.write";
  static final String GIT_STATUS = "git.status", GIT_STAGE = "git.stage";
  static final String GIT_UNSTAGE = "git.unstage";
  static final String GIT_COMMIT = "git.commit", GIT_PUSH = "git.push";
  static final String PR_LIST = "pr.list", PR_MERGE = "pr.merge";
  static final String AUTOMATIONS = "automation.list", AUTOMATION_PAUSE = "automation.setPaused";
  static final String BOTS = "bot.list", BOT_SKILLS = "bot.skills", BOT_SAVE = "bot.save";
  static final String USAGE = "usage";
  // Group chats (remote.room.*). An older desktop answers -32601 to the
  // list; its entries stay hidden and nothing is asked again.
  static final String ROOM_LIST = "room.list", ROOM_HISTORY = "room.history", ROOM_SEND = "room.send",
      ROOM_STOP = "room.stop", ROOM_PAUSE = "room.setPaused", ROOM_CONFIRM = "room.confirmPoint";
  static final String SEND_FILES = "task.sendFiles";
  // Older desktops know terminal.start too, but their window refuses it.
  static final String TERMINAL = "terminal.start";

  interface Caller {
    JSONObject call(String method, JSONObject params) throws Exception;
  }

  private final Set<String> roots = new HashSet<>(), missing = new HashSet<>();

  // A request without a project changes nothing on any desktop: one that knows
  // the method refuses it, one that does not says so.
  static Capabilities probe(Caller host, boolean full) throws Exception {
    Capabilities c = new Capabilities();
    List<String> methods =
        new ArrayList<>(Arrays.asList(FILES_LIST, GIT_STATUS, PR_LIST, AUTOMATIONS, ROOM_LIST));
    if (full) methods.addAll(Arrays.asList(GIT_UNSTAGE, BOTS));
    for (String m : methods)
      try {
        host.call(m, obj("workspaceId", ""));
        c.roots.add(m);
      } catch (Remote.RpcException e) {
        // An old desktop checks the read-only role before looking up a method,
        // so an unknown method can come back as -32041 instead of -32601.
        if (!e.methodNotFound() && e.code != -32041) c.roots.add(m);
      }
    return c;
  }

  // Methods that came in the same desktop release as the one probed for them.
  private static String root(String method) {
    switch (method) {
      case GIT_UNSTAGE:
        return method;
      case USAGE:
        return AUTOMATIONS;
      case ROOM_LIST:
      case ROOM_HISTORY:
      case ROOM_SEND:
      case ROOM_STOP:
      case ROOM_PAUSE:
      case ROOM_CONFIRM:
        // Group chats are asked of every desktop, read-only or not (a
        // read-only phone sees them); their other methods came in the same
        // release, so the list is their root.
        return ROOM_LIST;
      case SEND_FILES:
      case TERMINAL:
        return FILES_LIST;
      default:
        String group = method.substring(0, method.indexOf('.') + 1);
        for (String r : new String[] {FILES_LIST, GIT_STATUS, PR_LIST, AUTOMATIONS, BOTS})
          if (r.startsWith(group)) return r;
        return method;
    }
  }

  synchronized boolean supports(String method) {
    return roots.contains(root(method)) && !missing.contains(method);
  }

  synchronized void missing(String method) {
    missing.add(method);
  }
}
