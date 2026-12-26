package cloud.precinct.alcovego;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import org.json.*;

// The same package name is distributed with two different signing keys. Only
// offer releases the installed build can upgrade to without losing pairings.
final class AppUpdater {
  private static final String REPO = "yiyiSmallti/precinct-alcove";
  static final String REPO_API = "https://api.github.com/repos/" + REPO;
  private static final String RELEASES = "https://github.com/" + REPO + "/releases/";

  enum Channel {
    OFFICIAL("alcovego-android-v"),
    PREVIEW("v"),
    LOCAL("");

    final String prefix;

    Channel(String prefix) {
      this.prefix = prefix;
    }

    static Channel forSigner(String sha256) {
      if ("67056a5aa0295b93340e3f65ea92622c052647cfaaf5694d6aaacebee950786f".equals(sha256))
        return OFFICIAL;
      if ("0efee1233339f0dc3bbb3d4c6f6767e98158a63d29965aa8c1e1169e7099ab5b".equals(sha256))
        return PREVIEW;
      return LOCAL;
    }

    String page(String version) {
      return RELEASES + "tag/" + prefix + version;
    }

    String apk(String version) {
      return "AlcoveGO-" + version + (this == OFFICIAL ? "-official.apk" : ".apk");
    }
  }

  static final long CHECK_INTERVAL_MS = 24L * 60 * 60 * 1000;
  static final long RETRY_INTERVAL_MS = 60L * 60 * 1000;
  static final int HTTP_TIMEOUT_MS = 8000;
  private static final int MAX_PROBES = 3;

  static final class ReleaseInfo {
    final String version;
    final String pageUrl;

    ReleaseInfo(String version, String pageUrl) {
      this.version = version;
      this.pageUrl = pageUrl;
    }
  }

  static final class State {
    long lastCheckedAt;
    String latestVersion = "";
    String dismissedVersion = "";

    ReleaseInfo undismissed(Channel channel, String installedVersion) {
      if (channel == Channel.LOCAL || !validVersion(latestVersion)) return null;
      if (!isNewer(latestVersion, installedVersion)) return null;
      if (latestVersion.equals(dismissedVersion)) return null;
      return new ReleaseInfo(latestVersion, channel.page(latestVersion));
    }

    // When this run last failed to ask, so a failure is not repeated at once.
    long failedAt;

    boolean isDue(long nowMs) {
      if (failedAt > 0 && failedAt <= nowMs && nowMs - failedAt < RETRY_INTERVAL_MS) return false;
      return lastCheckedAt <= 0
          || lastCheckedAt > nowMs
          || nowMs - lastCheckedAt >= CHECK_INTERVAL_MS;
    }

    JSONObject toJson() {
      return Remote.obj(
          "lastCheckedAt",
          lastCheckedAt,
          "latestVersion",
          latestVersion,
          "dismissedVersion",
          dismissedVersion);
    }

    static State fromJson(String raw) {
      State s = new State();
      if (raw == null || raw.isEmpty()) return s;
      try {
        JSONObject o = new JSONObject(raw);
        s.lastCheckedAt = o.optLong("lastCheckedAt");
        s.latestVersion = o.optString("latestVersion");
        s.dismissedVersion = o.optString("dismissedVersion");
      } catch (JSONException ignored) {
      }
      return s;
    }
  }

  private static boolean validVersion(String v) {
    return v != null && v.matches("[0-9]+\\.[0-9]+\\.[0-9]+");
  }

  static int compareVersions(String a, String b) {
    String[] pa = splitCoreAndPre(a);
    String[] pb = splitCoreAndPre(b);
    String[] na = pa[0].split("\\.");
    String[] nb = pb[0].split("\\.");
    int max = Math.max(na.length, nb.length);
    for (int i = 0; i < max; i++) {
      int va = i < na.length ? parseIntSafe(na[i]) : 0;
      int vb = i < nb.length ? parseIntSafe(nb[i]) : 0;
      if (va != vb) return Integer.compare(va, vb);
    }
    boolean aPre = !pa[1].isEmpty(), bPre = !pb[1].isEmpty();
    if (!aPre && bPre) return 1;
    if (aPre && !bPre) return -1;
    return pa[1].compareTo(pb[1]);
  }

  static boolean isNewer(String candidate, String installed) {
    if (candidate == null || candidate.isEmpty() || installed == null || installed.isEmpty())
      return false;
    return compareVersions(candidate, installed) > 0;
  }

  private static String[] splitCoreAndPre(String v) {
    if (v == null) return new String[] {"0", ""};
    String s = v.trim();
    if (s.startsWith("v") || s.startsWith("V")) s = s.substring(1);
    int plus = s.indexOf('+');
    if (plus >= 0) s = s.substring(0, plus);
    int dash = s.indexOf('-');
    if (dash >= 0) return new String[] {s.substring(0, dash), s.substring(dash + 1)};
    return new String[] {s, ""};
  }

  private static int parseIntSafe(String s) {
    try {
      return Integer.parseInt(s.trim());
    } catch (NumberFormatException e) {
      return 0;
    }
  }

  static List<String> parseTagVersions(String refsJson, String tagPrefix) throws JSONException {
    JSONArray arr = new JSONArray(refsJson);
    String fullPrefix = "refs/tags/" + tagPrefix;
    List<String> versions = new ArrayList<>();
    for (int i = 0; i < arr.length(); i++) {
      JSONObject item = arr.optJSONObject(i);
      if (item == null) continue;
      String ref = item.optString("ref");
      if (ref.startsWith(fullPrefix)) {
        String ver = ref.substring(fullPrefix.length());
        if (validVersion(ver)) versions.add(ver);
      }
    }
    versions.sort((x, y) -> compareVersions(y, x));
    return versions;
  }

  static ReleaseInfo parseInstallableRelease(Channel channel, String version, String releaseJson)
      throws JSONException {
    if (channel == Channel.LOCAL || !validVersion(version)) return null;
    JSONObject o = new JSONObject(releaseJson);
    if (o.optBoolean("draft", true) || o.optBoolean("prerelease")) return null;
    if (!(channel.prefix + version).equals(o.optString("tag_name"))) return null;
    String page = channel.page(version);
    if (!page.equals(o.optString("html_url"))) return null;
    JSONArray assets = o.optJSONArray("assets");
    if (assets == null) return null;
    String apk = channel.apk(version);
    for (int i = 0; i < assets.length(); i++) {
      JSONObject asset = assets.optJSONObject(i);
      if (asset != null
          && apk.equals(asset.optString("name"))
          && "uploaded".equals(asset.optString("state"))
          && asset.optLong("size") > 0) return new ReleaseInfo(version, page);
    }
    return null;
  }

  static ReleaseInfo fetchLatest(Channel channel, String installedVersion) throws Exception {
    if (channel == Channel.LOCAL) return null;
    String refsBody = httpGet(REPO_API + "/git/matching-refs/tags/" + channel.prefix);
    List<String> candidates = parseTagVersions(refsBody, channel.prefix);
    int probed = 0;
    for (String ver : candidates) {
      if (!isNewer(ver, installedVersion)) continue;
      if (probed++ >= MAX_PROBES) break;
      String tag = channel.prefix + ver;
      try {
        String relBody = httpGet(REPO_API + "/releases/tags/" + tag);
        ReleaseInfo info = parseInstallableRelease(channel, ver, relBody);
        if (info != null) return info;
      } catch (FileNotFoundException ignored) {
        // Tag exists without a published release yet; probe older candidate.
      }
    }
    return null;
  }

  private static String httpGet(String urlStr) throws IOException {
    HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
    conn.setConnectTimeout(HTTP_TIMEOUT_MS);
    conn.setReadTimeout(HTTP_TIMEOUT_MS);
    conn.setRequestProperty("Accept", "application/vnd.github+json");
    conn.setRequestProperty("User-Agent", "AlcoveGO-Android");
    try {
      int code = conn.getResponseCode();
      if (code == 404) throw new FileNotFoundException(urlStr);
      if (code < 200 || code >= 300) throw new IOException("HTTP " + code);
      try (InputStream in = conn.getInputStream();
          ByteArrayOutputStream out = new ByteArrayOutputStream()) {
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) != -1) {
          if (out.size() + n > 1024 * 1024) throw new IOException("Response too large");
          out.write(buf, 0, n);
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
      }
    } finally {
      conn.disconnect();
    }
  }
}
