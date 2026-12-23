package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.Dialog;
import android.graphics.*;
import android.graphics.pdf.PdfRenderer;
import android.os.ParcelFileDescriptor;
import android.text.*;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.nio.file.Files;
import java.util.*;
import org.json.*;

// A project's files on the computer: browse, search, preview and edit text.
final class FilesSheet {
  private static final int SHOWN = 120_000;
  private final MainActivity a;
  private final String wid;
  private final LinearLayout bar, list;
  private EditText search;
  private String folder = "";
  private int turn;

  FilesSheet(MainActivity a, String wid) {
    this.a = a;
    this.wid = wid;
    bar = a.row();
    list = a.column();
  }

  void open() {
    LinearLayout root = a.column();
    search = a.editor(tr("搜索文件名和内容"));
    search.setSingleLine();
    search.setBackground(a.shape(a.well, 24));
    search.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH);
    Runnable later = this::load;
    a.pc.watch(
        search,
        s -> {
          search.removeCallbacks(later);
          search.postDelayed(later, 400);
        });
    a.fill(root, search);
    a.gap(root, 6);
    a.fill(root, bar);
    a.fill(root, list);
    load();
    a.controls.page(a.name(wid) + " · " + tr("文件"), root, null);
  }

  private void show(String path) {
    folder = path;
    if (search.length() > 0) search.setText("");
    load();
  }

  private void load() {
    int mine = ++turn;
    String query = search.getText().toString().trim();
    bar.removeAllViews();
    if (!folder.isEmpty())
      bar.addView(
          a.button(
              tr("↑ 上一级"),
              Color.TRANSPARENT,
              a.BLUE,
              () ->
                  show(folder.contains("/") ? folder.substring(0, folder.lastIndexOf('/')) : "")));
    TextView where = a.pc.line("/" + folder, 13, a.subtle, false);
    where.setTypeface(Typeface.MONOSPACE);
    where.setEllipsize(TextUtils.TruncateAt.START);
    a.grow(bar, where);
    list.removeAllViews();
    a.label(list, query.isEmpty() ? tr("正在读取…") : tr("正在搜索…"));
    JSONObject params = obj("workspaceId", wid, "path", folder);
    if (!query.isEmpty())
      try {
        params.put("query", query);
      } catch (JSONException e) {
        throw new IllegalStateException(e);
      }
    a.query(
        query.isEmpty() ? Capabilities.FILES_LIST : Capabilities.FILES_SEARCH,
        params,
        r -> {
          if (mine == turn) entries(r, !query.isEmpty());
        },
        problem -> {
          if (mine != turn) return;
          list.removeAllViews();
          a.label(list, problem);
          a.fill(list, a.button(tr("重试"), a.TINT, a.BLUE, this::load));
        });
  }

  private void entries(JSONObject r, boolean searched) {
    list.removeAllViews();
    if (r.optBoolean("truncated")) a.label(list, tr("只显示部分结果，请缩小搜索范围"));
    List<JSONObject> rows = rows(r, "entries");
    if (rows.isEmpty()) a.label(list, searched ? tr("没有匹配的文件") : tr("没有文件"));
    rows.sort(
        Comparator.comparing((JSONObject f) -> !f.optBoolean("directory"))
            .thenComparing(f -> f.optString("path").toLowerCase(Locale.ROOT)));
    for (JSONObject f : rows) {
      String path = f.optString("path");
      boolean dir = f.optBoolean("directory");
      String detail =
          f.has("line")
              ? tr("第 %d 行", f.optInt("line"))
              : dir ? tr("文件夹") : Rules.size(f.optLong("size"));
      a.pc.listRow(
          list,
          a.pc.icon(dir ? R.drawable.ic_folder : R.drawable.ic_file, 24, dir ? a.BLUE : a.MUTED),
          searched ? path : leaf(path),
          detail,
          "",
          "",
          false,
          () -> {
            if (dir) show(path);
            else read(path, f.optInt("line"));
          });
      a.pc.rule(list, 36);
    }
  }

  private static String leaf(String path) {
    return path.substring(path.lastIndexOf('/') + 1);
  }

  private void read(String path, int line) {
    a.toast(tr("正在打开 %s", leaf(path)));
    a.query(
        Capabilities.FILES_READ,
        obj("workspaceId", wid, "path", path),
        r -> {
          if (r.has("text"))
            new Source(path, r.optString("text"), r.optString("revision"), line).open();
          else binary(path, r);
        });
  }

  private void binary(String path, JSONObject r) {
    String mime = r.optString("mime");
    byte[] data;
    try {
      data = Base64.getDecoder().decode(r.optString("data"));
    } catch (IllegalArgumentException e) {
      a.toast(tr("无法预览这个文件"));
      return;
    }
    if (mime.equals("application/pdf")) {
      pdf(path, data);
      return;
    }
    Bitmap picture = Attachments.decode(data, 2048);
    if (picture == null) {
      a.toast(tr("手机不支持这种图片格式"));
      return;
    }
    LinearLayout box = a.column();
    ImageView view = new ImageView(a);
    view.setAdjustViewBounds(true);
    view.setImageBitmap(picture);
    MobileEffects.reveal(view, a);
    view.setContentDescription(leaf(path));
    a.fill(box, view);
    a.label(box, Rules.size(data.length));
    a.controls.page(leaf(path), box, null);
  }

  // The renderer needs a real file. It is unlinked as soon as it is open.
  private void pdf(String path, byte[] data) {
    a.disk.execute(
        () -> {
          try {
            File tmp = File.createTempFile("preview", ".pdf", a.getCacheDir());
            ParcelFileDescriptor fd;
            try {
              Files.write(tmp.toPath(), data);
              fd = ParcelFileDescriptor.open(tmp, ParcelFileDescriptor.MODE_READ_ONLY);
            } finally {
              tmp.delete();
            }
            PdfRenderer doc = new PdfRenderer(fd);
            a.ui.post(() -> pages(path, doc));
          } catch (Exception e) {
            a.ui.post(() -> a.toast(tr("无法预览这个 PDF")));
          }
        });
  }

  private void pages(String path, PdfRenderer doc) {
    if (a.isDestroyed()) {
      doc.close();
      return;
    }
    LinearLayout box = a.column(), nav = a.row();
    ImageView view = new ImageView(a);
    view.setAdjustViewBounds(true);
    TextView where = a.pc.center("", 14, a.MUTED, false);
    int[] at = {0};
    Runnable draw =
        () -> {
          int width = Math.min(1600, a.getResources().getDisplayMetrics().widthPixels);
          try (PdfRenderer.Page page = doc.openPage(at[0])) {
            int height =
                (int)
                    Math.min(4000, (long) width * page.getHeight() / Math.max(1, page.getWidth()));
            Bitmap b = Bitmap.createBitmap(width, Math.max(1, height), Bitmap.Config.ARGB_8888);
            b.eraseColor(Color.WHITE);
            page.render(b, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY);
            view.setImageBitmap(b);
          }
          where.setText((at[0] + 1) + " / " + doc.getPageCount());
        };
    for (int by : new int[] {-1, 1}) {
      if (by > 0) a.grow(nav, where);
      nav.addView(
          a.button(
              by < 0 ? tr("上一页") : tr("下一页"),
              a.well,
              a.BLUE,
              () -> {
                if (at[0] + by < 0 || at[0] + by >= doc.getPageCount()) return;
                at[0] += by;
                draw.run();
              }));
    }
    a.fill(box, nav);
    a.gap(box, 8);
    a.fill(box, view);
    draw.run();
    Dialog d = a.controls.page(leaf(path), box, null);
    d.setOnDismissListener(
        x -> {
          a.controls.dialogs.remove(d);
          doc.close();
        });
  }

  // One text file. The computer refuses a save when the file changed since it
  // was read, and the edit stays on screen.
  private final class Source {
    final String path;
    String text, revision;
    final int line;
    boolean editing;
    final LinearLayout actions = a.row(), body = a.column();
    EditText edit;
    Dialog dialog;

    Source(String path, String text, String revision, int line) {
      this.path = path;
      this.text = text;
      this.revision = revision;
      this.line = line;
    }

    void open() {
      LinearLayout root = a.column();
      HorizontalScrollView bar = new HorizontalScrollView(a);
      bar.setHorizontalScrollBarEnabled(false);
      bar.addView(actions);
      a.fill(root, bar);
      a.gap(root, 8);
      a.fill(root, body);
      draw();
      dialog =
          a.controls.page(
              leaf(path), root, () -> leave(() -> dialog.dismiss()), () -> changed());
    }

    boolean changed() {
      return editing && !edit.getText().toString().equals(text);
    }

    void leave(Runnable go) {
      if (changed()) a.controls.confirm(tr("放弃未保存的修改？"), path, go);
      else go.run();
    }

    void action(String label, int color, Runnable run) {
      if (actions.getChildCount() > 0) a.pc.gap(actions, 8);
      actions.addView(a.button(label, a.well, color, run));
    }

    void draw() {
      actions.removeAllViews();
      body.removeAllViews();
      if (editing) {
        edit = a.editor("");
        edit.setTypeface(Typeface.MONOSPACE);
        edit.setTextSize(13);
        edit.setMaxLines(Integer.MAX_VALUE);
        edit.setGravity(Gravity.TOP | Gravity.START);
        edit.setInputType(
            InputType.TYPE_CLASS_TEXT
                | InputType.TYPE_TEXT_FLAG_MULTI_LINE
                | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        edit.setText(text);
        a.fill(body, edit);
        action(tr("保存"), a.BLUE, this::save);
        action(
            tr("取消"),
            a.MUTED,
            () ->
                leave(
                    () -> {
                      editing = false;
                      draw();
                    }));
        return;
      }
      if (a.full() && a.offers(Capabilities.FILES_WRITE, wid) && text.length() <= SHOWN)
        action(
            tr("编辑"),
            a.BLUE,
            () -> {
              editing = true;
              draw();
            });
      action(tr("复制"), a.BLUE, () -> a.reader.copy(text));
      String lower = path.toLowerCase(Locale.ROOT);
      if (lower.endsWith(".md") || lower.endsWith(".markdown"))
        action(tr("排版阅读"), a.BLUE, () -> a.reader.view("markdown", text));
      if (a.full() && a.input != null && wid.equals(a.project))
        action(
            tr("在会话里提到"),
            a.BLUE,
            () -> {
              a.input.append((a.input.length() > 0 ? " " : "") + "@" + path + " ");
              a.controls.close();
            });
      if (text.isEmpty()) {
        a.label(body, tr("空文件"));
        return;
      }
      // Start a little above a search hit, and never lay out a huge file whole.
      int from = 0, first = 1;
      for (int n = Math.max(1, line - 3); first < n; first++) {
        int next = text.indexOf('\n', from);
        if (next < 0) break;
        from = next + 1;
      }
      int to = Math.min(text.length(), from + SHOWN);
      if (from > 0 || to < text.length()) {
        a.label(
            body,
            text.length() > SHOWN
                ? tr("从第 %d 行开始显示，文件较大，暂时不能在手机上编辑", first)
                : tr("从第 %d 行开始显示，编辑时会打开整个文件", first));
        if (from > 0) {
          a.fill(
              body,
              a.button(
                  tr("从头查看"),
                  Color.TRANSPARENT,
                  a.BLUE,
                  () -> new Source(path, text, revision, 0).open()));
        }
      }
      StringBuilder out = new StringBuilder();
      int n = first;
      for (String l : text.substring(from, to).split("\n", -1))
        out.append(String.format(Locale.US, "%4d  ", n++)).append(l).append('\n');
      TextView code = a.text(out.toString(), 13, a.INK, false);
      code.setTypeface(Typeface.MONOSPACE);
      code.setTextIsSelectable(true);
      HorizontalScrollView wide = new HorizontalScrollView(a);
      wide.addView(code);
      a.fill(body, wide);
    }

    void save() {
      String wanted = edit.getText().toString();
      if (wanted.equals(text)) {
        editing = false;
        draw();
        return;
      }
      a.write(
          Capabilities.FILES_WRITE,
          obj("workspaceId", wid, "path", path, "revision", revision, "text", wanted),
          r -> {
            text = wanted;
            revision = r.optString("revision");
            a.toast(tr("已保存到电脑"));
            // Typing may have gone on while it was saved.
            if (changed()) return;
            editing = false;
            draw();
          });
    }
  }
}
