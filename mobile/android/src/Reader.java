package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;
import static java.nio.charset.StandardCharsets.UTF_8;

import android.app.*;
import android.content.*;
import android.text.*;
import android.view.*;
import android.webkit.*;
import android.widget.*;
import java.io.*;
import java.util.*;
import java.util.function.Supplier;
import org.json.*;

final class Reader {
  final MainActivity a;

  Reader(MainActivity a) {
    this.a = a;
  }

  private static final String BASE = "https://alcove.invalid/";

  private String asset(String path) throws Exception {
    try (InputStream in = a.getAssets().open(path);
        ByteArrayOutputStream out = new ByteArrayOutputStream()) {
      byte[] b = new byte[16384];
      int n;
      while ((n = in.read(b)) != -1) out.write(b, 0, n);
      return new String(out.toByteArray(), UTF_8);
    }
  }

  String notices() {
    try {
      return asset("THIRD_PARTY_NOTICES.txt");
    } catch (Exception e) {
      return "";
    }
  }

  void prompt() {
    a.controls.select(
        tr("可视化回复"),
        Arrays.asList(tr("智能界面"), tr("柱状图"), tr("折线图"), tr("饼图"), tr("流程图"), tr("交互页面")),
        i -> {
          String spec;
          try {
            spec =
                i == 0
                    ? tr("/intelligent-ui 请用 Intelligent UI 直接画在回复里。")
                    : i <= 3
                        ? tr("使用 chart 代码块，JSON 包含 type、title、labels、values，type 为 ")
                            + new String[] {"", "bar", "line", "pie"}[i]
                        : i == 4
                            ? tr("请使用 mermaid 代码块和 flowchart 语法绘制流程。")
                            : tr("请使用 html 代码块给出自包含交互页面，内联样式和脚本，不依赖网络。");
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
    a.toast(tr("已复制"));
  }

  private final List<WebView> embedded = new ArrayList<>();

  void clear() {
    release(null);
  }

  // The web pages in a view that is taken away, or all of them.
  void release(View gone) {
    for (WebView w : new ArrayList<>(embedded)) {
      Object up = w;
      while (up != null && up != gone) up = up instanceof View ? ((View) up).getParent() : null;
      if (gone != null && up == null) continue;
      if (w.getParent() instanceof ViewGroup) ((ViewGroup) w.getParent()).removeView(w);
      w.destroy();
      embedded.remove(w);
    }
  }

  // One row of a conversation. was is the view it takes the place of, if any.
  View row(Turns.Row r, View was) {
    LinearLayout v = a.column();
    switch (r.type) {
      case Turns.USER:
        user(v, r.text);
        break;
      case Turns.TOOLS:
        tools(v, r, was != null && was.getTag() instanceof Boolean && (Boolean) was.getTag());
        break;
      case Turns.REPLY:
        v.setTag(new Reply());
        update(v, r);
        break;
      case Turns.ACTIONS:
        LinearLayout actions = a.row();
        actions.addView(
            a.pc.control(R.drawable.ic_copy, tr("复制回复"), a.subtle, () -> copy(r.text)));
        actions.addView(
            a.pc.control(
                R.drawable.ic_file, tr("排版阅读"), a.subtle, () -> view("markdown", r.text)));
        a.fill(v, actions);
        a.gap(v, 11);
        break;
      case Turns.NOTE:
        boolean bad = r.entries.get(0).optBoolean("isError");
        TextView t = a.text(r.text, 14, bad ? a.RED : a.MUTED, false);
        t.setTextIsSelectable(true);
        a.fill(v, t);
        a.gap(v, 11);
        break;
      default:
        a.label(v, r.text);
    }
    return v;
  }

  // Draws a reply that went on into the view it has. False for other rows.
  boolean update(View v, Turns.Row r) {
    if (r.type != Turns.REPLY || !(v.getTag() instanceof Reply)) return false;
    Reply reply = (Reply) v.getTag();
    LinearLayout box = (LinearLayout) v;
    List<Blocks.Block> now = reply.blocks.update(r.text, r.live);
    List<String> prints = new ArrayList<>();
    for (Blocks.Block b : now) prints.add(b.print);
    Rows d = Rows.diff(reply.prints, prints);
    for (int i = 0; i < Math.max(d.removed, d.added); i++) {
      int at = d.same + i;
      if (i >= d.added) {
        View gone = box.getChildAt(d.same + d.added);
        release(gone);
        box.removeViewAt(d.same + d.added);
        continue;
      }
      View old = i < d.removed ? box.getChildAt(at) : null;
      if (old != null && grow(old, now.get(at), r.live)) {
        // Words being selected stay as they are for now.
        if (old.getTag() instanceof String) prints.set(at, (String) old.getTag());
        continue;
      }
      if (old != null) {
        release(old);
        box.removeViewAt(at);
      }
      box.addView(block(now.get(at)), at, new LinearLayout.LayoutParams(-1, -2));
    }
    reply.prints = prints;
    return true;
  }

  private static final class Reply {
    final Blocks blocks = new Blocks();
    List<String> prints = new ArrayList<>();
  }

  // The views of a block that may still grow.
  private static final class Part extends LinearLayout {
    boolean code;
    String lang = "", source = "";
    TextView text;

    Part(MainActivity a) {
      super(a);
      setOrientation(VERTICAL);
    }
  }

  private static boolean drawn(Blocks.Block b) {
    return !b.open && b.lang.matches("chart|mermaid|ui|intelligent-ui|html");
  }

  private int below(Blocks.Block b) {
    // Where long prose was cut there was an empty line.
    if (!b.cut) return b.code() ? 9 : 8;
    float scale = a.getResources().getConfiguration().fontScale;
    return Math.round(a.prefs.chatSize() * 1.2f * scale) + a.prefs.lineGap(5);
  }

  private View block(Blocks.Block b) {
    Part part = new Part(a);
    part.setPadding(0, 0, 0, a.dp(below(b)));
    if (!b.code()) {
      part.text = body();
      style(part.text, b.text);
      a.fill(part, part.text);
      return part;
    }
    if (drawn(b)) {
      if (b.lang.equals("html"))
        a.fill(
            part,
            a.button(tr("预览 HTML · 隔离运行页面脚本"), a.well, a.BLUE, () -> view(b.lang, b.text)));
      else visual(part, b.lang, b.text);
      return part;
    }
    part.code = true;
    part.lang = b.lang;
    part.source = b.text;
    part.text = code(part, b.lang, () -> part.source, b.text);
    return part;
  }

  private boolean grow(View v, Blocks.Block b, boolean live) {
    if (!(v instanceof Part)) return false;
    Part part = (Part) v;
    if (part.text == null || part.code != b.code()) return false;
    if (b.code() && (drawn(b) || !part.lang.equals(b.lang))) return false;
    part.setTag(null);
    if (live && part.text.hasSelection()) {
      part.setTag("selected");
      return true;
    }
    if (b.code()) {
      part.source = b.text;
      part.text.setText(b.text);
    } else style(part.text, b.text);
    part.setPadding(0, 0, 0, a.dp(below(b)));
    return true;
  }

  void user(LinearLayout v, String text) {
    TextView bubble = a.text(text, a.prefs.chatSize(), a.INK, false);
    if (!WebLinks.find(text).isEmpty()) {
      bubble.setText(linked(text));
      bubble.setMovementMethod(android.text.method.LinkMovementMethod.getInstance());
    } else bubble.setContentDescription(tr("你") + "\n" + text);
    bubble.setLineSpacing(a.dp(a.prefs.lineGap(4)), 1);
    bubble.setBackground(a.shape(a.well, 18));
    bubble.setMaxWidth((int) (a.getResources().getDisplayMetrics().widthPixels * .76));
    bubble.setOnLongClickListener(
        x -> {
          copy(text);
          return true;
        });
    a.pad(bubble, 15, 11);
    LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-2, -2);
    lp.gravity = Gravity.END;
    lp.bottomMargin = a.dp(17);
    lp.topMargin = a.dp(8);
    v.addView(bubble, lp);
  }

  private void tools(LinearLayout v, Turns.Row r, boolean open) {
    LinearLayout tools = a.column();
    tools.setBackground(a.shape(a.well, 12));
    a.pad(tools, 9, 4);
    boolean done = true, failed = false;
    Map<String, Integer> counts = new LinkedHashMap<>();
    for (JSONObject e : r.entries) {
      done &= e.optBoolean("done");
      failed |= e.optBoolean("isError");
      String name = Turns.toolLabel(e.optString("toolName", tr("工具")));
      counts.put(name, counts.getOrDefault(name, 0) + 1);
    }
    v.setTag(open);
    if (done && r.entries.size() > 1) {
      LinearLayout toggle = a.row();
      toggle.setMinimumHeight(a.dp(48));
      List<String> names = new ArrayList<>();
      for (Map.Entry<String, Integer> count : counts.entrySet())
        names.add(count.getKey() + (count.getValue() > 1 ? " ×" + count.getValue() : ""));
      TextView summary = a.pc.line(String.join(" · ", names), 14, a.MUTED, false);
      a.grow(toggle, summary);
      if (failed) toggle.addView(a.pc.line(tr("有失败"), 12, a.RED, true));
      ImageView arrow = a.pc.icon(R.drawable.ic_expand, 18, a.MUTED);
      toggle.addView(arrow);
      Runnable draw = () -> {
        boolean now = (Boolean) v.getTag();
        if (now && tools.getChildCount() == 0) for (JSONObject e : r.entries) tool(tools, e);
        tools.setVisibility(now ? View.VISIBLE : View.GONE);
        arrow.setRotation(now ? 180 : 0);
        a.pc.state(summary, now ? tr("已展开") : tr("已收起"));
      };
      a.action(toggle, 0, () -> {
        v.setTag(!(Boolean) v.getTag());
        draw.run();
      });
      draw.run();
      a.fill(v, toggle);
    } else for (JSONObject e : r.entries) tool(tools, e);
    a.fill(v, tools);
    a.gap(v, 10);
  }

  void tool(LinearLayout box, JSONObject e) {
    String name = e.optString("toolName", tr("工具")),
        args = e.optString("args"),
        result = e.optString("result");
    String detail = args.replace('\n', ' ');
    try {
      JSONObject fields = new JSONObject(args);
      detail =
          fields.optString(
              "path", fields.optString("file_path", fields.optString("command", detail)));
    } catch (Exception ignored) {
    }
    LinearLayout row = a.row();
    row.setMinimumHeight(a.dp(48));
    boolean edit = name.toLowerCase(Locale.ROOT).matches(".*(edit|patch|write|修改).*");
    if (!e.optBoolean("done") && !e.optBoolean("isError") && a.running(a.session)) {
      FrameLayout mark = new FrameLayout(a);
      mark.setBackground(a.shape(a.WHITE, 16));
      a.pad(mark, 2, 2);
      mark.addView(new Orb(a, Orb.running(e), a.dark), a.dp(20), a.dp(20));
      row.addView(mark, a.dp(24), a.dp(24));
    } else {
      ImageView icon = a.pc.icon(edit ? R.drawable.ic_edit : R.drawable.ic_file, 24, a.MUTED);
      icon.setBackground(a.shape(a.WHITE, 16));
      a.pad(icon, 5, 5);
      row.addView(icon);
    }
    a.pc.gap(row, 9);
    a.grow(
        row,
        a.pc.line(Turns.toolLabel(name) + "   " + detail, 13, e.optBoolean("isError") ? a.RED : a.MUTED, false));
    row.addView(a.pc.icon(R.drawable.ic_chevron, 15, a.subtle));
    a.fill(box, row);
    a.action(
        row,
        0,
        () -> {
          LinearLayout v = a.column();
          if (!args.isEmpty()) code(v, tr("参数"), args);
          if (!result.isEmpty()) code(v, tr("结果"), result);
          a.controls.sheet(name, v);
        });
  }

  // A private character: no message has a reason to contain it.
  private static final char MARK = '\uE0A7';

  private android.text.style.ClickableSpan link(WebLinks.Found f) {
    return new android.text.style.ClickableSpan() {
      @Override
      public void onClick(View v) {
        a.links.tapped(f.text, f.url);
      }

      @Override
      public void updateDrawState(TextPaint p) {
        p.setColor(a.BLUE);
        p.setUnderlineText(true);
      }
    };
  }

  // The text as written, with its bare web addresses tappable.
  private CharSequence linked(String text) {
    SpannableString out = new SpannableString(text);
    for (WebLinks.Found f : WebLinks.find(text))
      out.setSpan(link(f), f.from, f.to, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    return out;
  }

  private TextView body() {
    TextView body = a.text("", a.prefs.chatSize(), a.INK, false);
    body.setLineSpacing(a.dp(a.prefs.lineGap(5)), 1);
    body.setTextIsSelectable(true);
    return body;
  }

  void prose(LinearLayout box, String raw) {
    String text = raw.trim();
    if (text.isEmpty()) return;
    TextView body = body();
    style(body, text);
    a.fill(box, body);
    a.gap(box, 8);
  }

  private void style(TextView body, String text) {
    boolean links = false;
    if (text.length() <= 32768) {
      List<WebLinks.Found> found = WebLinks.find(text);
      links = !found.isEmpty();
      StringBuilder plain = new StringBuilder();
      int at = 0;
      // Marks stand in for the links while the rest becomes HTML.
      for (int i = 0; i < found.size(); i++) {
        WebLinks.Found f = found.get(i);
        plain.append(text, at, f.from).append(MARK).append(i).append(MARK);
        at = f.to;
      }
      plain.append(text, at, text.length());
      String html =
          TextUtils.htmlEncode(plain.toString())
              .replaceAll("(?m)^#{1,6} (.+)$", "<big><b>$1</b></big>")
              .replaceAll("(?m)^([ ]*)[-*+] ", "$1•　")
              .replaceAll("(?m)^&gt; (.*)$", "┃　<i>$1</i>")
              .replaceAll("\\*\\*([^*\\n]+)\\*\\*", "<b>$1</b>")
              .replaceAll("\u0060([^\u0060\\n]+)\u0060", "<tt>$1</tt>")
              .replace("\n", "<br>");
      SpannableStringBuilder shown =
          new SpannableStringBuilder(Html.fromHtml(html, Html.FROM_HTML_MODE_COMPACT));
      for (int i = 0; i < found.size(); i++) {
        WebLinks.Found f = found.get(i);
        String mark = "" + MARK + i + MARK;
        int from = TextUtils.indexOf(shown, mark);
        if (from < 0) continue;
        shown.replace(from, from + mark.length(), f.text);
        shown.setSpan(link(f), from, from + f.text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
      }
      body.setText(shown);
    } else body.setText(text);
    if (links && !(body.getMovementMethod() instanceof android.text.method.LinkMovementMethod))
      body.setMovementMethod(android.text.method.LinkMovementMethod.getInstance());
  }

  void code(LinearLayout v, String lang, String source) {
    code(v, lang, () -> source, source);
  }

  private TextView code(LinearLayout v, String lang, Supplier<String> copied, String source) {
    LinearLayout box = a.column(), bar = a.row();
    box.setBackground(a.shape(a.well, 9));
    a.pad(box, 12, 7);
    a.grow(bar, a.pc.line(lang.isEmpty() ? tr("代码") : lang, 13, a.subtle, true));
    bar.addView(a.pc.control(R.drawable.ic_copy, tr("复制代码"), a.MUTED, () -> copy(copied.get())));
    a.fill(box, bar);
    TextView t = a.text(source, a.prefs.codeSize(), a.INK, false);
    t.setTextIsSelectable(true);
    t.setTypeface(android.graphics.Typeface.MONOSPACE);
    HorizontalScrollView sc = new HorizontalScrollView(a);
    sc.addView(t);
    a.fill(box, sc);
    a.fill(v, box);
    return t;
  }

  // Intelligent UI: internal/iui, the same page and compiler as on iOS.
  private static boolean isUI(String lang) {
    return lang.equals("ui") || lang.equals("intelligent-ui");
  }

  void visual(LinearLayout v, String lang, String source) {
    boolean open = isUI(lang);
    String title = open ? tr("交互界面") : lang.equals("chart") ? tr("图表") : tr("流程图");
    LinearLayout box = a.column(), bar = a.row(), raw = a.column();
    box.setBackground(a.pc.surface(a.WHITE, 13));
    a.pad(box, 9, 6);
    a.grow(bar, a.pc.line(title, 15, a.INK, true));
    if (a.full())
      bar.addView(
          a.button(
              tr("追问"),
              0,
              a.BLUE,
              () -> {
                if (a.input != null) {
                  a.input.append(tr("请进一步解释上面的") + title + "。");
                  a.input.requestFocus();
                }
              }));
    TextView toggle = a.button(tr("查看源码"), 0, a.BLUE, () -> {});
    bar.addView(toggle);
    a.fill(box, bar);
    View figure;
    if (embedded.size() < 4 && source.getBytes(UTF_8).length <= (open ? 65536 : 32768)) {
      WebView content = content(null, lang, source);
      embedded.add(content);
      figure = content;
      box.addView(figure, -1, a.dp(open ? 345 : lang.equals("chart") ? 338 : 140));
      load(content, null, lang, source);
    } else {
      figure = a.button(tr("查看") + title, a.well, a.BLUE, () -> view(lang, source));
      a.fill(box, figure);
    }
    raw.setVisibility(View.GONE);
    a.fill(box, raw);
    toggle.setOnClickListener(
        x -> {
          if (raw.getChildCount() == 0) code(raw, lang, source);
          boolean show = raw.getVisibility() != View.VISIBLE;
          raw.setVisibility(show ? View.VISIBLE : View.GONE);
          figure.setVisibility(show ? View.GONE : View.VISIBLE);
          toggle.setText(show ? tr("查看图形") : tr("查看源码"));
        });
    if (figure instanceof WebView)
      a.fill(box, a.button(tr("全屏查看"), 0, a.BLUE, () -> view(lang, source)));
    a.fill(v, box);
  }

  // Only immutable packaged assets may load. The preview has no Java bridge,
  // no files, content providers, cookies or network, and cannot navigate out.
  WebView web(Set<String> assets, Runnable ready) {
    WebView w = new WebView(a);
    w.setBackgroundColor(a.WHITE);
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

  void terminalPage(WebView w, String look) throws Exception {
    w.loadDataWithBaseURL(
        BASE,
        "<meta name='viewport' content='width=device-width'><link rel='stylesheet'"
            + " href='xterm.css'><body style='background:#000;margin:0'><div"
            + " id='term'></div><script src='xterm.js'></script><script>"
            + "const t=new Terminal({disableStdin:true});let blink;"
            // Nothing is typed here, so the terminal never has the focus and its
            // unfocused cursor is the one on screen.
            + "function look(o){const x=t.options;x.fontSize=o.fontSize;x.fontFamily=o.fontFamily;"
            + "x.lineHeight=o.lineHeight;x.scrollback=o.scrollback;x.cursorInactiveStyle=o.cursor;"
            + "clearInterval(blink);let on=true;if(o.blink)blink=setInterval(()=>{on=!on;"
            + "x.cursorInactiveStyle=on?o.cursor:'none'},600)}"
            + "look("
            + look
            + ");t.open(document.getElementById('term'));"
            + "t.textarea.addEventListener('focus',()=>t.blur());"
            // xterm hides its cursor until the first focus. Leaving the alternate
            // screen, where it is not, shows it.
            + "t.write('\\x1b[?1047l');"
            + "function frame(c,r,data){if(t.cols!==c||t.rows!==r)t.resize(c,r);if(data)"
            + "t.write(Uint8Array.from(atob(data),x=>x.charCodeAt(0)))}</script>",
        "text/html",
        "utf-8",
        null);
  }

  void view(String kind, String content) {
    boolean open = isUI(kind), html = kind.equals("html");
    if (content.getBytes(UTF_8).length
        > (html ? 524288 : open ? 65536 : kind.equals("markdown") ? 1048576 : 32768)) {
      a.toast(tr("内容过长，请查看源码"));
      return;
    }
    Dialog d =
        new Dialog(
            a,
            a.dark
                ? android.R.style.Theme_Material_NoActionBar
                : android.R.style.Theme_Material_Light_NoActionBar);
    LinearLayout root = a.column(), bar = a.row();
    root.setBackgroundColor(a.BG);
    a.fill(root, bar);
    a.grow(bar, a.button(tr("返回"), a.BG, a.BLUE, d::dismiss));
    a.grow(bar, a.button(tr("复制源码"), a.BG, a.BLUE, () -> copy(content)));
    WebView w = content(d, kind, content);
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
    load(w, d, kind, content);
  }

  private WebView content(Dialog d, String kind, String content) {
    boolean open = isUI(kind), html = kind.equals("html");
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
              if (!(d == null ? embedded.contains(ref[0]) : d.isShowing()) || html) return;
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
                              a.dark)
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
              if (title == null || !title.startsWith("alcove-ui-")) return;
              v.evaluateJavascript(
                  "JSON.parse(window.alcoveDrain())",
                  raw -> {
                    if (!(d == null ? embedded.contains(ref[0]) : d.isShowing())
                        || !Objects.equals(sid, a.session)
                        || !Objects.equals(wid, a.project)) return;
                    try {
                      JSONArray events = new JSONArray(raw);
                      for (int i = 0; i < events.length(); i++) {
                        JSONObject e = events.getJSONObject(i);
                        String draft = e.optString("draft"), url = e.optString("link");
                        int height = e.optInt("height");
                        // In the reply it is as tall as what it shows.
                        if (d == null && height > 0) {
                          ViewGroup.LayoutParams box = v.getLayoutParams();
                          box.height = a.dp(Math.min(16384, Math.max(24, height)));
                          v.setLayoutParams(box);
                        }
                        if (!draft.isEmpty()
                            && draft.length() <= 16384
                            && a.full()
                            && a.input != null) {
                          a.input.append("\n" + draft);
                          if (d != null) d.dismiss();
                          return;
                        }
                        if (url.startsWith("https://") && WebLinks.web(url))
                          a.controls.confirm(tr("打开链接？"), url, () -> a.links.open(url));
                      }
                    } catch (Exception ignored) {
                    }
                  });
            }
          });
    return w;
  }

  private void load(WebView w, Dialog d, String kind, String content) {
    boolean open = isUI(kind), html = kind.equals("html");
    try {
      String page;
      if (open) page = asset("index.html").replace("__CORE__", asset("core.js"));
      else if (html) {
        // Such a page brings its own colors and expects white behind them.
        w.setBackgroundColor(android.graphics.Color.WHITE);
        page =
            "<meta name='viewport' content='width=device-width'><meta"
                + " http-equiv='Content-Security-Policy' content=\"default-src 'none'; frame-src"
                + " 'self' about:; script-src 'unsafe-inline';style-src 'unsafe-inline';img-src"
                + " data:;base-uri 'none';form-action 'none'\"><iframe"
                + " style='position:fixed;inset:0;border:0;width:100%;height:100%'"
                + " sandbox='allow-scripts' srcdoc=\""
                + TextUtils.htmlEncode(content)
                + "\"></iframe>";
      } else
        page =
            asset("reader.html")
                .replace("__THEME__", a.dark ? "dark" : "light")
                .replace("__SIZE__", String.valueOf(a.prefs.chatSize()))
                .replace("__LINE__", a.prefs.lineHeight())
                .replace("__CODE__", String.valueOf(a.prefs.codeSize()));
      w.loadDataWithBaseURL(BASE, page, "text/html", "utf-8", null);
    } catch (Exception e) {
      if (d != null) d.dismiss();
      a.toast(a.error(e));
    }
  }
}
