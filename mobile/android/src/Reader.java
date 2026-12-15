package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static java.nio.charset.StandardCharsets.UTF_8;

import android.app.*;
import android.content.*;
import android.net.Uri;
import android.text.*;
import android.util.Base64;
import android.view.*;
import android.webkit.*;
import android.widget.*;
import java.io.*;
import java.util.*;
import java.util.regex.*;
import org.json.*;

final class Reader {
  final MainActivity a;

  Reader(MainActivity a) {
    this.a = a;
  }

  private static final String BASE = "https://alcove.invalid/";
  private static final Pattern block =
      Pattern.compile(
          "(?ms)^\u0060\u0060\u0060([a-zA-Z0-9_-]*)[ \\t]*\\r?\\n(.*?)^\u0060\u0060\u0060[ \\t]*$");

  private String asset(String path) throws Exception {
    try (InputStream in = a.getAssets().open(path);
        ByteArrayOutputStream out = new ByteArrayOutputStream()) {
      byte[] b = new byte[16384];
      int n;
      while ((n = in.read(b)) != -1) out.write(b, 0, n);
      return path.endsWith(".gz")
          ? Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP)
          : new String(out.toByteArray(), UTF_8);
    }
  }

  void prompt() {
    a.controls.select(
        "可视化回复",
        Arrays.asList("OpenUI 交互界面", "柱状图", "折线图", "饼图", "流程图", "交互页面"),
        i -> {
          String spec;
          try {
            spec =
                i == 0
                    ? asset("prompt.txt")
                    : i <= 3
                        ? "使用 chart 代码块，JSON 包含 type、title、labels、values，type 为 "
                            + new String[] {"", "bar", "line", "pie"}[i]
                        : i == 4
                            ? "请使用 mermaid 代码块和 flowchart 语法绘制流程。"
                            : "请使用 html 代码块给出自包含交互页面，内联样式和脚本，不依赖网络。";
          } catch (Exception e) {
            a.toast(a.error(e));
            return;
          }
          a.input.append("\n" + spec);
        });
  }

  void copy(String text) {
    a.getSystemService(android.content.ClipboardManager.class)
        .setPrimaryClip(ClipData.newPlainText("AlcoveGO", text));
    a.toast("已复制");
  }

  void enrich(LinearLayout box, TextView msg, String original) {
    final String text = original;
    LinearLayout row = a.row();
    a.grow(row, a.button("复制回复", WHITE, BLUE, () -> copy(text)));
    a.grow(row, a.button("排版阅读", WHITE, BLUE, () -> view("markdown", text)));
    a.fill(box, row);
    if (text.trim().startsWith("root = Card("))
      a.controls.option(box, "查看交互界面", () -> view("openui", text));
    Matcher m = block.matcher(text);
    int count = 0;
    while (m.find() && count++ < 20) {
      String lang = m.group(1).toLowerCase(Locale.ROOT), code = m.group(2);
      String name =
          lang.equals("html")
              ? "预览 HTML"
              : lang.startsWith("openui")
                  ? "查看交互界面"
                  : lang.equals("mermaid") ? "查看流程图" : lang.equals("chart") ? "查看图表" : "";
      if (!name.isEmpty()) a.controls.option(box, name, () -> view(lang, code));
      a.controls.option(box, "复制代码 · " + (lang.isEmpty() ? count : lang), () -> copy(code));
    }
    if (text.length() < 16000) {
      String without = count > 0 ? block.matcher(text).replaceAll("").trim() : text;
      String html =
          TextUtils.htmlEncode(without.isEmpty() ? text : without)
              .replaceAll("(?m)^#{1,6} (.*)$", "<b>$1</b>")
              .replaceAll("\\*\\*([^*\\n]+)\\*\\*", "<b>$1</b>")
              .replaceAll("\u0060([^\u0060\\n]+)\u0060", "<tt>$1</tt>")
              .replace("\n", "<br>");
      msg.setText(Html.fromHtml(html, Html.FROM_HTML_MODE_COMPACT));
    }
  }

  // Only immutable packaged assets may load. The preview has no Java bridge,
  // no files, content providers, cookies or network, and cannot navigate out.
  WebView web(Set<String> assets, Runnable ready) {
    WebView w = new WebView(a);
    WebSettings settings = w.getSettings();
    settings.setAllowFileAccess(false);
    settings.setAllowContentAccess(false);
    settings.setBlockNetworkLoads(true);
    settings.setJavaScriptEnabled(true);
    settings.setCacheMode(WebSettings.LOAD_NO_CACHE);
    settings.setDomStorageEnabled(false);
    settings.setSupportMultipleWindows(true);
    w.setWebViewClient(
        new WebViewClient() {
          @Override
          public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
            return true;
          }

          @Override
          public WebResourceResponse shouldInterceptRequest(WebView v, WebResourceRequest req) {
            String url = req.getUrl().toString();
            if (url.startsWith(BASE) && assets.contains(url.substring(BASE.length())))
              try {
                return new WebResourceResponse(
                    url.endsWith(".css") ? "text/css" : "application/javascript",
                    "UTF-8",
                    a.getAssets().open(url.substring(BASE.length())));
              } catch (Exception ignored) {
              }
            return new WebResourceResponse(
                "text/plain", "UTF-8", new ByteArrayInputStream(new byte[0]));
          }

          @Override
          public void onPageFinished(WebView v, String url) {
            ready.run();
          }
        });
    return w;
  }

  void terminalPage(WebView w) throws Exception {
    w.loadDataWithBaseURL(
        BASE,
        "<meta name='viewport' content='width=device-width'><link rel='stylesheet'"
            + " href='xterm.css'><body style='background:#000;margin:0'><div"
            + " id='term'></div><script src='xterm.js'></script><script>const t=new"
            + " Terminal({fontSize:12,scrollback:500,disableStdin:true});t.open(document.getElementById('term'));function"
            + " frame(c,r,data){if(t.cols!==c||t.rows!==r)t.resize(c,r);if(data)t.write(Uint8Array.from(atob(data),x=>x.charCodeAt(0)))}</script>",
        "text/html",
        "utf-8",
        null);
  }

  void view(String kind, String content) {
    boolean open = kind.startsWith("openui"), html = kind.equals("html");
    if (content.getBytes(UTF_8).length
        > (html ? 524288 : open ? 262144 : kind.equals("markdown") ? 1048576 : 32768)) {
      a.toast("内容过长，请查看源码");
      return;
    }
    Dialog d = new Dialog(a, android.R.style.Theme_Material_Light_NoActionBar);
    LinearLayout root = a.column(), bar = a.row();
    a.fill(root, bar);
    a.grow(bar, a.button("返回", BG, BLUE, d::dismiss));
    a.grow(bar, a.button("复制源码", BG, BLUE, () -> copy(content)));
    String sid = a.session, wid = a.project;
    Set<String> files = new HashSet<>();
    if (!open && !html)
      Collections.addAll(
          files,
          "reader.js",
          "marked.min.js",
          "purify.min.js",
          "chart.umd.min.js",
          "mermaid.min.js");
    WebView[] ref = new WebView[1];
    WebView w =
        web(
            files,
            () -> {
              if (!d.isShowing() || html) return;
              String script =
                  open
                      ? "window.alcoveRender("
                          + obj(
                              "code",
                              content,
                              "streaming",
                              false,
                              "writable",
                              a.full(),
                              "dark",
                              false)
                          + ")"
                      : "render(" + JSONObject.quote(kind) + "," + JSONObject.quote(content) + ")";
              ref[0].evaluateJavascript(script, null);
            });
    ref[0] = w;
    if (open)
      w.setWebChromeClient(
          new WebChromeClient() {
            @Override
            public void onReceivedTitle(WebView v, String title) {
              if (title == null || !title.startsWith("alcove-openui-")) return;
              v.evaluateJavascript(
                  "JSON.parse(window.alcoveDrain())",
                  raw -> {
                    if (!d.isShowing()
                        || !Objects.equals(sid, a.session)
                        || !Objects.equals(wid, a.project)) return;
                    try {
                      JSONArray events = new JSONArray(raw);
                      for (int i = 0; i < events.length(); i++) {
                        JSONObject e = events.getJSONObject(i);
                        String draft = e.optString("draft"), url = e.optString("link");
                        if (!draft.isEmpty()
                            && draft.length() <= 16384
                            && a.full()
                            && a.input != null) {
                          a.input.append("\n" + draft);
                          d.dismiss();
                          return;
                        }
                        Uri uri = Uri.parse(url);
                        if ("https".equals(uri.getScheme())
                            && uri.getHost() != null
                            && uri.getUserInfo() == null)
                          a.controls.confirm(
                              "打开链接？",
                              url,
                              () -> {
                                try {
                                  a.startActivity(new Intent(Intent.ACTION_VIEW, uri));
                                } catch (Exception error) {
                                  a.toast("无法打开链接");
                                }
                              });
                      }
                    } catch (Exception ignored) {
                    }
                  });
            }
          });
    a.fitInsets(root);
    a.grow(root, w);
    d.setContentView(root);
    d.setOnDismissListener(
        x -> {
          a.controls.dialogs.remove(d);
          w.destroy();
        });
    a.controls.dialogs.add(d);
    d.show();
    try {
      String page;
      if (open) page = asset("index.html").replace("__RUNTIME_GZIP__", asset("runtime.gz"));
      else if (html) {
        page =
            "<meta name='viewport' content='width=device-width'><meta"
                + " http-equiv='Content-Security-Policy' content=\"default-src 'none'; frame-src"
                + " 'self' about:; script-src 'unsafe-inline';style-src 'unsafe-inline';img-src"
                + " data:;base-uri 'none';form-action 'none'\"><iframe"
                + " style='position:fixed;inset:0;border:0;width:100%;height:100%'"
                + " sandbox='allow-scripts' srcdoc=\""
                + TextUtils.htmlEncode(content)
                + "\"></iframe>";
      } else page = asset("reader.html");
      w.loadDataWithBaseURL(BASE, page, "text/html", "utf-8", null);
    } catch (Exception e) {
      d.dismiss();
      a.toast(a.error(e));
    }
  }
}
