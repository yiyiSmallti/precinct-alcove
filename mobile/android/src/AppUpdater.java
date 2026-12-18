package cloud.precinct.alcovego;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import org.json.*;

// Checks the desktop releases (tags v<version>) for a newer Android APK: each
// one carries AlcoveGO-<version>.apk, signed with the preview key. Builds
// signed with the original release key looked under alcovego-android-v.
final class AppUpdater {
  static final String REPO_API = "https://api.github.com/repos/yiyiSmallti/precinct-alcove";
  static final String TAG_PREFIX = "v";
  static final String DOWNLOAD_PAGE = "https://alcove.precinct.cloud/download/#android";
  static final long CHECK_INTERVAL_MS = 24L * 60 * 60 * 1000;
  static final long RETRY_INTERVAL_MS = 60L * 60 * 1000;
  static final int HTTP_TIMEOUT_MS = 8000;
  private static final int MAX_PROBES = 3;

  static final class ReleaseInfo {
    final String version;
    final String pageUrl;
    final String apkUrl;

    ReleaseInfo(String version, String pageUrl, String apkUrl) {
      this.version = version;
      this.pageUrl = pageUrl;
      this.apkUrl = apkUrl;
    }
  }

  static final class State {
    long lastCheckedAt;
    String latestVersion = "";
    String latestUrl = "";
    String dismissedVersion = "";

    ReleaseInfo undismissed(String installedVersion) {
      if (latestVersion.isEmpty() || !isNewer(latestVersion, installedVersion)) return null;
      if (latestVersion.equals(dismissedVersion)) return null;
      String url = isSafeHttpsUrl(latestUrl) ? latestUrl : DOWNLOAD_PAGE;
      return new ReleaseInfo(latestVersion, url, null);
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
          "latestUrl",
          latestUrl,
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
        s.latestUrl = o.optString("latestUrl");
        s.dismissedVersion = o.optString("dismissedVersion");
      } catch (JSONException ignored) {
      }
      return s;
    }
  }

  static boolean isSafeHttpsUrl(String url) {
    if (url == null || !url.startsWith("https://")) return false;
    try {
      URI uri = URI.create(url);
      return "https".equals(uri.getScheme()) && uri.getHost() != null && uri.getUserInfo() == null;
    } catch (Exception e) {
      return false;
    }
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
        if (!ver.isEmpty()) versions.add(ver);
      }
    }
    versions.sort((x, y) -> compareVersions(y, x));
    return versions;
  }

  static ReleaseInfo parseInstallableRelease(String version, String releaseJson)
      throws JSONException {
    JSONObject o = new JSONObject(releaseJson);
    if (o.optBoolean("draft", true)) return null;
    String htmlUrl = o.optString("html_url");
    if (!isSafeHttpsUrl(htmlUrl)) return null;
    JSONArray assets = o.optJSONArray("assets");
    if (assets == null) return null;
    for (int i = 0; i < assets.length(); i++) {
      JSONObject asset = assets.optJSONObject(i);
      if (asset == null) continue;
      String name = asset.optString("name");
      if (name.endsWith(".apk")) {
        String dl = asset.optString("browser_download_url");
        return new ReleaseInfo(version, htmlUrl, isSafeHttpsUrl(dl) ? dl : null);
      }
    }
    return null;
  }

  static ReleaseInfo fetchLatest(String installedVersion) throws Exception {
    return fetchLatestFrom(REPO_API, TAG_PREFIX, installedVersion);
  }

  static ReleaseInfo fetchLatestFrom(String apiBase, String tagPrefix, String installedVersion)
      throws Exception {
    String refsBody = httpGet(apiBase + "/git/matching-refs/tags/" + tagPrefix);
    List<String> candidates = parseTagVersions(refsBody, tagPrefix);
    int probed = 0;
    for (String ver : candidates) {
      if (!isNewer(ver, installedVersion)) continue;
      if (probed++ >= MAX_PROBES) break;
      String tag = URLEncoder.encode(tagPrefix + ver, "UTF-8");
      try {
        String relBody = httpGet(apiBase + "/releases/tags/" + tag);
        ReleaseInfo info = parseInstallableRelease(ver, relBody);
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
