package cloud.precinct.alcovego;

import java.util.*;
import org.json.*;

// Tracks host support for optional remote.* RPC methods so unsupported entries stay hidden.
final class Capabilities {
  static final String FILES_LIST = "files.list";
  static final String FILES_READ = "files.read";
  static final String FILES_WRITE = "files.write";
  static final String FILES_SEARCH = "files.search";
  static final String GIT_STATUS = "git.status";
  static final String GIT_STAGE = "git.stage";
  static final String GIT_UNSTAGE = "git.unstage";
  static final String GIT_COMMIT = "git.commit";
  static final String GIT_PUSH = "git.push";
  static final String PR_GET = "pr.get";
  static final String PR_MERGE = "pr.merge";
  static final String AUTOMATIONS_LIST = "automations.list";
  static final String AUTOMATIONS_SET = "automations.set";
  static final String USAGE_GET = "usage.get";
  static final String ATTACH_PUT = "attach.put";
  static final String TERMINAL_OPEN = "terminal.open";

  static final String[] ALL_OPTIONAL = {
    FILES_LIST,
    FILES_READ,
    FILES_WRITE,
    FILES_SEARCH,
    GIT_STATUS,
    GIT_STAGE,
    GIT_UNSTAGE,
    GIT_COMMIT,
    GIT_PUSH,
    PR_GET,
    PR_MERGE,
    AUTOMATIONS_LIST,
    AUTOMATIONS_SET,
    USAGE_GET,
    ATTACH_PUT,
    TERMINAL_OPEN
  };

  private static final int UNKNOWN = 0;
  private static final int SUPPORTED = 1;
  private static final int UNSUPPORTED = 2;

  private final Map<String, Integer> states = new HashMap<>();
  private boolean explicitManifest;
  private boolean demoMode;

  synchronized void reset(boolean demo) {
    states.clear();
    explicitManifest = false;
    demoMode = demo;
    if (demo) {
      for (String m : ALL_OPTIONAL) states.put(m, SUPPORTED);
      explicitManifest = true;
    }
  }

  synchronized boolean hasManifest() {
    return explicitManifest;
  }

  // Reads optional `methods` (array of method names) or `capabilities` (array or boolean map)
  // from remote.snapshot if the host advertises them.
  synchronized void applySnapshot(JSONObject snapshot) {
    if (snapshot == null || demoMode) return;
    JSONArray methods = snapshot.optJSONArray("methods");
    if (methods != null) {
      Set<String> advertised = new HashSet<>();
      for (int i = 0; i < methods.length(); i++) {
        String raw = methods.optString(i);
        if (raw != null && !raw.isEmpty()) advertised.add(normalize(raw));
      }
      for (String m : ALL_OPTIONAL) {
        states.put(m, advertised.contains(m) ? SUPPORTED : UNSUPPORTED);
      }
      explicitManifest = true;
      return;
    }
    JSONArray capList = snapshot.optJSONArray("capabilities");
    if (capList != null) {
      Set<String> caps = new HashSet<>();
      for (int i = 0; i < capList.length(); i++) {
        String raw = capList.optString(i);
        if (raw != null && !raw.isEmpty()) caps.add(normalize(raw));
      }
      applyCapabilitySet(caps);
      explicitManifest = true;
      return;
    }
    JSONObject capMap = snapshot.optJSONObject("capabilities");
    if (capMap != null) {
      Set<String> caps = new HashSet<>();
      for (Iterator<String> it = capMap.keys(); it.hasNext(); ) {
        String k = it.next();
        if (capMap.optBoolean(k)) caps.add(normalize(k));
      }
      applyCapabilitySet(caps);
      explicitManifest = true;
    }
  }

  private void applyCapabilitySet(Set<String> caps) {
    for (String m : ALL_OPTIONAL) {
      String group = groupOf(m);
      boolean ok = caps.contains(m) || caps.contains(group);
      states.put(m, ok ? SUPPORTED : UNSUPPORTED);
    }
  }

  synchronized void markSupported(String method) {
    String key = normalize(method);
    states.put(key, SUPPORTED);
    String group = groupOf(key);
    // When a read probe succeeds, enable sibling methods in the same group unless individually
    // marked unsupported later.
    if (key.equals(FILES_LIST)) {
      putIfUnknown(FILES_READ, SUPPORTED);
      putIfUnknown(FILES_WRITE, SUPPORTED);
      putIfUnknown(FILES_SEARCH, SUPPORTED);
    } else if (key.equals(GIT_STATUS)) {
      putIfUnknown(GIT_STAGE, SUPPORTED);
      putIfUnknown(GIT_UNSTAGE, SUPPORTED);
      putIfUnknown(GIT_COMMIT, SUPPORTED);
      putIfUnknown(GIT_PUSH, SUPPORTED);
    } else if (key.equals(PR_GET)) {
      putIfUnknown(PR_MERGE, SUPPORTED);
    } else if (key.equals(AUTOMATIONS_LIST)) {
      putIfUnknown(AUTOMATIONS_SET, SUPPORTED);
    }
    // If any probed task-39 group is supported on a host without an explicit manifest,
    // expose write-only methods (attach.put, terminal.open) until/unless they return -32601.
    if (!explicitManifest && !group.isEmpty()) {
      putIfUnknown(ATTACH_PUT, SUPPORTED);
      putIfUnknown(TERMINAL_OPEN, SUPPORTED);
    }
  }

  synchronized void markUnsupported(String method) {
    String key = normalize(method);
    states.put(key, UNSUPPORTED);
    if (key.equals(FILES_LIST)) {
      states.put(FILES_READ, UNSUPPORTED);
      states.put(FILES_WRITE, UNSUPPORTED);
      states.put(FILES_SEARCH, UNSUPPORTED);
    } else if (key.equals(GIT_STATUS)) {
      states.put(GIT_STAGE, UNSUPPORTED);
      states.put(GIT_UNSTAGE, UNSUPPORTED);
      states.put(GIT_COMMIT, UNSUPPORTED);
      states.put(GIT_PUSH, UNSUPPORTED);
    } else if (key.equals(PR_GET)) {
      states.put(PR_MERGE, UNSUPPORTED);
    } else if (key.equals(AUTOMATIONS_LIST)) {
      states.put(AUTOMATIONS_SET, UNSUPPORTED);
    }
  }

  synchronized void finishProbing() {
    // Any method still unknown after probing stays hidden.
    for (String m : ALL_OPTIONAL) putIfUnknown(m, UNSUPPORTED);
  }

  synchronized boolean supports(String method) {
    Integer st = states.get(normalize(method));
    return st != null && st == SUPPORTED;
  }

  synchronized boolean isKnown(String method) {
    Integer st = states.get(normalize(method));
    return st != null && st != UNKNOWN;
  }

  private void putIfUnknown(String method, int value) {
    Integer cur = states.get(method);
    if (cur == null || cur == UNKNOWN) states.put(method, value);
  }

  static String normalize(String method) {
    if (method == null) return "";
    String m = method.trim();
    return m.startsWith("remote.") ? m.substring(7) : m;
  }

  private static String groupOf(String method) {
    int dot = method.indexOf('.');
    return dot > 0 ? method.substring(0, dot) : method;
  }
}
