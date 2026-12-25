package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.view.*;
import android.webkit.WebView;
import android.widget.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import org.json.*;

// Terminal watch IDs and frame numbers are scoped to a single subscription.
// All state belongs to the UI thread.
final class Mirror {
  final MainActivity a;

  Mirror(MainActivity a) {
    this.a = a;
  }

  WebView term;
  Dialog window;
  String sid, wid;
  long watch, seq;
  boolean answered;
  final ArrayDeque<JSONObject> early = new ArrayDeque<>();

  void close() {
    if (window != null) window.dismiss();
  }

  void frame(Remote owner, JSONObject p) {
    a.ui.post(
        () -> {
          if (owner != a.remote
              || term == null
              || !sid.equals(p.optString("sessionId"))
              || !wid.equals(p.optString("workspaceId"))) return;
          if (!answered) {
            if (early.size() == 512) early.removeFirst();
            early.add(p);
          } else if (p.optLong("watch") == watch && p.optLong("seq") > seq) draw(p);
        });
  }

  void draw(JSONObject p) {
    seq = p.optLong("seq");
    int cols = Math.max(1, Math.min(512, p.optInt("cols", 80))),
        rows = Math.max(1, Math.min(256, p.optInt("rows", 24)));
    term.evaluateJavascript(
        "frame(" + cols + "," + rows + "," + JSONObject.quote(p.optString("data")) + ")", null);
  }

  Dialog window(LinearLayout root, String title) {
    Dialog d =
        new Dialog(
            a,
            a.dark
                ? android.R.style.Theme_Material_NoActionBar
                : android.R.style.Theme_Material_Light_NoActionBar);
    root.setBackgroundColor(a.BG);
    LinearLayout top = a.row();
    a.pad(top, 8, 4);
    a.grow(top, a.text(title, 17, a.INK, true));
    top.addView(a.button(tr("返回"), a.BG, a.BLUE, d::dismiss));
    a.fill(root, top);
    a.fitInsets(root);
    d.setContentView(root);
    window = d;
    d.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    return d;
  }

  void start(String project) {
    a.write(
        Capabilities.TERMINAL,
        obj("workspaceId", project, "program", "shell"),
        r -> {
          String id = r.optString("sessionId");
          if (id.isEmpty()) {
            a.toast(tr("电脑没有返回会话，请刷新确认"));
            return;
          }
          a.controls.close();
          a.chat(project, id, tr("终端"));
          terminal();
        });
  }

  void restyle() {
    if (term != null)
      term.evaluateJavascript("look(" + a.prefs.terminal(a.terminalSettings.size()) + ")", null);
  }

  private LinearLayout ownKeys;

  void drawKeys() {
    if (ownKeys == null) return;
    ownKeys.removeAllViews();
    for (TerminalPrefs.CustomKey k : a.terminalSettings.keys())
      ownKeys.addView(
          a.button(
              k.label,
              a.well,
              a.INK,
              () -> {
                if (k.runs())
                  a.controls.confirm(
                      tr("在当前终端执行？"), TerminalPrefs.display(k.bytes), () -> input(k.payload()));
                else input(k.payload());
              }));
  }

  private void watch(Dialog d) {
    a.query(
        "terminal.watch",
        obj("workspaceId", wid, "sessionId", sid, "watch", true),
        r -> {
          if (window != d) return;
          answered = true;
          watch = r.optLong("watch");
          draw(r);
          while (!early.isEmpty()) {
            JSONObject f = early.remove();
            if (f.optLong("watch") == watch && f.optLong("seq") > seq) draw(f);
          }
        });
  }

  // Another connection took over: an open terminal goes on over it.
  void moved() {
    if (term == null || window == null || !answered) return;
    answered = false;
    early.clear();
    watch(window);
  }

  void terminal() {
    if (window != null) return;
    sid = a.session;
    wid = a.project;
    answered = false;
    early.clear();
    LinearLayout root = a.column();
    Dialog d = window(root, tr("终端画面"));
    LinearLayout bar = (LinearLayout) root.getChildAt(0);
    int at = bar.getChildCount() - 1;
    for (int by : new int[] {-1, 1}) {
      TextView b = a.button(by < 0 ? "A−" : "A+", a.BG, a.INK, () -> a.terminalSettings.resize(by));
      b.setContentDescription(by < 0 ? tr("缩小字号") : tr("放大字号"));
      bar.addView(b, at++);
    }
    bar.addView(
        a.pc.control(R.drawable.ic_options, tr("终端设置"), a.MUTED, a.terminalSettings::open), at);
    JSONObject stop = obj("workspaceId", wid, "sessionId", sid, "watch", false);
    term =
        a.reader.web(
            new HashSet<>(Arrays.asList("xterm.js", "xterm.css")),
            () -> {
              if (window != d) return;
              restyle();
              watch(d);
            });
    term.getSettings().setSupportZoom(true);
    term.getSettings().setBuiltInZoomControls(true);
    term.getSettings().setDisplayZoomControls(false);
    a.grow(root, term);
    if (a.full()) {
      HorizontalScrollView sc = new HorizontalScrollView(a);
      LinearLayout keys = a.row();
      String[] labels = {
        tr("回车"), "Esc", "Tab", "↑", "↓", "←", "→", tr("退格"), "Ctrl+C", tr("继续运行")
      };
      String[] data = {"\r", "\033", "\t", "\033[A", "\033[B", "\033[D", "\033[C", "\177", "\003"};
      for (int i = 0; i < labels.length; i++) {
        int k = i;
        keys.addView(
            a.button(
                labels[i],
                a.TINT,
                a.BLUE,
                () -> {
                  if (k < data.length) input(data[k]);
                  else
                    a.query(
                        "terminal.resume",
                        obj("workspaceId", wid, "sessionId", sid),
                        r -> a.toast(tr("已请求继续")));
                }));
      }
      ownKeys = a.row();
      keys.addView(ownKeys);
      drawKeys();
      sc.addView(keys);
      a.fill(root, sc);
      LinearLayout row = a.row();
      EditText value = a.editor(tr("输入内容，回车单独发送"));
      a.grow(row, value);
      row.addView(
          a.button(
              tr("发送"),
              a.BLUE,
              a.WHITE,
              () -> {
                input(value.getText().toString());
                value.setText("");
              }));
      a.fill(root, row);
    }
    d.setOnDismissListener(
        x -> {
          if (window == d) {
            window = null;
            term.destroy();
            term = null;
            ownKeys = null;
            early.clear();
            a.query("terminal.watch", stop, r -> {});
          }
        });
    d.show();
    try {
      a.reader.terminalPage(term, a.prefs.terminal(a.terminalSettings.size()));
    } catch (Exception e) {
      d.dismiss();
      a.toast(a.error(e));
    }
  }

  void input(String s) {
    if (!a.full() || s.isEmpty() || !answered) return;
    a.query(
        "terminal.input",
        obj(
            "workspaceId",
            wid,
            "sessionId",
            sid,
            "data",
            Base64.getEncoder().encodeToString(s.getBytes(StandardCharsets.UTF_8))),
        r -> {
          if (a.demo() && term != null)
            a.query(
                "terminal.watch",
                obj("sessionId", sid, "workspaceId", wid, "watch", true),
                f -> {
                  if (term != null) draw(f);
                });
        });
  }

  // Until MainActivity calls it itself.
}
