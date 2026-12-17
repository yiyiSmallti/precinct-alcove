package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.app.Dialog;
import android.graphics.*;
import android.text.TextUtils;
import android.view.*;
import android.widget.*;
import java.util.*;
import org.json.*;

// File browser, search, preview, and editor backed by remote.files.{list,read,write,search}.
final class FilesSheet {
  private final MainActivity a;

  FilesSheet(MainActivity a) {
    this.a = a;
  }

  void open(String wid, String initialPath) {
    if (!a.capabilities.supports(Capabilities.FILES_LIST)) return;
    LinearLayout root = a.column();
    LinearLayout headerBar = a.row();
    TextView pathLabel = a.pc.line("", 13, a.subtle, false);
    pathLabel.setTypeface(Typeface.MONOSPACE);
    pathLabel.setEllipsize(TextUtils.TruncateAt.START);
    a.grow(headerBar, pathLabel);
    TextView upBtn = a.button(a.tr("↑ 上一级", "↑ Up"), a.well, a.BLUE, () -> {});
    headerBar.addView(upBtn);
    a.fill(root, headerBar);
    a.gap(root, 8);

    LinearLayout searchRow = a.row();
    EditText searchBox = a.editor(a.tr("搜索文件名或内容…", "Search files or content…"));
    searchBox.setSingleLine();
    searchBox.setTextSize(14);
    a.grow(searchRow, searchBox);
    a.pc.gap(searchRow, 6);
    TextView searchBtn = a.button(a.tr("搜索", "Search"), a.TINT, a.BLUE, () -> {});
    searchRow.addView(searchBtn);
    a.fill(root, searchRow);
    a.gap(root, 8);

    LinearLayout listBox = a.column();
    a.fill(root, listBox);

    final String[] currentPath = {initialPath == null ? "" : initialPath};
    final List<JSONObject> currentEntries = new ArrayList<>();

    Runnable[] loadDir = new Runnable[1];
    loadDir[0] =
        () -> {
          String p = currentPath[0];
          pathLabel.setText(p.isEmpty() ? "/" : "/" + p);
          upBtn.setVisibility(p.isEmpty() ? View.GONE : View.VISIBLE);
          listBox.removeAllViews();
          a.label(listBox, a.tr("正在加载文件…", "Loading files…"));
          a.queryOptional(
              Capabilities.FILES_LIST,
              obj("workspaceId", wid, "path", p),
              res -> {
                currentEntries.clear();
                JSONArray arr = res.optJSONArray("entries");
                if (arr == null) arr = res.optJSONArray("files");
                if (arr == null) arr = res.optJSONArray("items");
                if (arr != null) {
                  for (int i = 0; i < arr.length(); i++) {
                    JSONObject item = arr.optJSONObject(i);
                    if (item != null) currentEntries.add(item);
                  }
                }
                currentEntries.sort(
                    (x, y) -> {
                      boolean xd = isDir(x), yd = isDir(y);
                      if (xd != yd) return xd ? -1 : 1;
                      return x.optString("name")
                          .compareToIgnoreCase(y.optString("name"));
                    });
                renderEntries(listBox, wid, currentEntries, dir -> {
                  currentPath[0] = dir;
                  searchBox.setText("");
                  loadDir[0].run();
                });
              },
              null);
        };

    upBtn.setOnClickListener(
        v -> {
          String p = currentPath[0];
          int slash = p.lastIndexOf('/');
          currentPath[0] = slash > 0 ? p.substring(0, slash) : "";
          searchBox.setText("");
          loadDir[0].run();
        });

    Runnable runSearch =
        () -> {
          String q = searchBox.getText().toString().trim();
          if (q.isEmpty()) {
            renderEntries(
                listBox,
                wid,
                currentEntries,
                dir -> {
                  currentPath[0] = dir;
                  loadDir[0].run();
                });
            return;
          }
          if (a.capabilities.supports(Capabilities.FILES_SEARCH)) {
            listBox.removeAllViews();
            a.label(listBox, a.tr("正在搜索…", "Searching…"));
            a.queryOptional(
                Capabilities.FILES_SEARCH,
                obj("workspaceId", wid, "query", q, "path", currentPath[0]),
                res -> renderSearchMatches(listBox, wid, res),
                () -> filterLocal(listBox, wid, currentEntries, q, dir -> {
                  currentPath[0] = dir;
                  searchBox.setText("");
                  loadDir[0].run();
                }));
          } else {
            filterLocal(
                listBox,
                wid,
                currentEntries,
                q,
                dir -> {
                  currentPath[0] = dir;
                  searchBox.setText("");
                  loadDir[0].run();
                });
          }
        };
    searchBtn.setOnClickListener(v -> runSearch.run());

    a.controls.sheet(a.name(wid) + " · " + a.tr("文件", "Files"), root);
    loadDir[0].run();
  }

  private void filterLocal(
      LinearLayout listBox,
      String wid,
      List<JSONObject> entries,
      String query,
      java.util.function.Consumer<String> onOpenDir) {
    String q = query.toLowerCase(Locale.ROOT);
    List<JSONObject> filtered = new ArrayList<>();
    for (JSONObject e : entries) {
      if (e.optString("name").toLowerCase(Locale.ROOT).contains(q)
          || e.optString("path").toLowerCase(Locale.ROOT).contains(q)) filtered.add(e);
    }
    renderEntries(listBox, wid, filtered, onOpenDir);
  }

  private void renderEntries(
      LinearLayout box,
      String wid,
      List<JSONObject> entries,
      java.util.function.Consumer<String> onOpenDir) {
    box.removeAllViews();
    if (entries.isEmpty()) {
      a.label(box, a.tr("此目录为空", "No files in this directory"));
      return;
    }
    for (JSONObject item : entries) {
      boolean dir = isDir(item);
      String name = item.optString("name");
      String path = item.optString("path", name);
      long size = item.optLong("size", 0);
      String detail = dir ? a.tr("文件夹", "Folder") : Attachments.formatBytes(size);
      if (box.getChildCount() > 0) a.pc.rule(box, 38);
      a.pc.listRow(
          box,
          a.pc.icon(dir ? R.drawable.ic_folder : R.drawable.ic_file, 26, dir ? a.BLUE : a.MUTED),
          name,
          detail,
          dir ? "〉" : "",
          "",
          false,
          () -> {
            if (dir) onOpenDir.accept(path);
            else openFile(wid, path);
          });
    }
  }

  private void renderSearchMatches(LinearLayout box, String wid, JSONObject res) {
    box.removeAllViews();
    JSONArray arr = res.optJSONArray("matches");
    if (arr == null) arr = res.optJSONArray("results");
    if (arr == null) arr = res.optJSONArray("files");
    if (arr == null || arr.length() == 0) {
      a.label(box, a.tr("没有找到匹配的文件或内容", "No matching files or lines"));
      return;
    }
    for (int i = 0; i < arr.length(); i++) {
      JSONObject m = arr.optJSONObject(i);
      if (m == null) {
        String p = arr.optString(i);
        if (!p.isEmpty()) m = obj("path", p);
        else continue;
      }
      String path = m.optString("path", m.optString("file"));
      int line = m.optInt("line", 0);
      String preview = m.optString("text", m.optString("preview", ""));
      String title = line > 0 ? path + ":" + line : path;
      if (box.getChildCount() > 0) a.pc.rule(box, 38);
      a.pc.listRow(
          box,
          a.pc.icon(R.drawable.ic_file, 24, a.MUTED),
          title,
          preview,
          "〉",
          "",
          false,
          () -> openFile(wid, path));
    }
  }

  void openFile(String wid, String path) {
    if (!a.capabilities.supports(Capabilities.FILES_READ)) return;
    a.queryOptional(
        Capabilities.FILES_READ,
        obj("workspaceId", wid, "path", path),
        res -> showFileSheet(wid, path, res),
        null);
  }

  private void showFileSheet(String wid, String path, JSONObject res) {
    LinearLayout box = a.column();
    boolean binary = res.optBoolean("binary");
    boolean truncated = res.optBoolean("truncated");
    String mime = res.optString("mime");
    String b64 = res.optString("base64");
    String content = res.has("content") ? res.optString("content") : res.optString("text");
    String lower = path.toLowerCase(Locale.ROOT);
    boolean isImage =
        mime.startsWith("image/")
            || lower.endsWith(".png")
            || lower.endsWith(".jpg")
            || lower.endsWith(".jpeg")
            || lower.endsWith(".gif")
            || lower.endsWith(".webp");

    if (isImage && !b64.isEmpty()) {
      try {
        byte[] bytes = Base64.getDecoder().decode(b64);
        Bitmap bmp = BitmapFactory.decodeByteArray(bytes, 0, bytes.length);
        if (bmp != null) {
          ImageView iv = new ImageView(a);
          iv.setImageBitmap(bmp);
          iv.setAdjustViewBounds(true);
          iv.setScaleType(ImageView.ScaleType.FIT_CENTER);
          a.fill(box, iv);
          a.controls.sheet(path, box);
          return;
        }
      } catch (Exception ignored) {
      }
    }

    if (binary) {
      a.label(
          box,
          a.tr(
              "二进制文件，暂不支持文本预览（大小：" + Attachments.formatBytes(res.optLong("size")) + "）",
              "Binary file cannot be previewed as text ("
                  + Attachments.formatBytes(res.optLong("size"))
                  + ")"));
      a.controls.sheet(path, box);
      return;
    }

    if (truncated) {
      a.label(box, a.tr("文件较大，当前仅显示部分内容（不可编辑）", "File truncated; editing disabled"));
    }

    LinearLayout actions = a.row();
    actions.addView(a.button(a.tr("复制", "Copy"), a.well, a.BLUE, () -> a.reader.copy(content)));
    if (lower.endsWith(".md") || lower.endsWith(".markdown")) {
      a.pc.gap(actions, 6);
      actions.addView(
          a.button(
              a.tr("排版阅读", "Formatted"),
              a.well,
              a.BLUE,
              () -> a.reader.view("markdown", content)));
    } else if (lower.endsWith(".html") || lower.endsWith(".htm")) {
      a.pc.gap(actions, 6);
      actions.addView(
          a.button(a.tr("预览 HTML", "Preview HTML"), a.well, a.BLUE, () -> a.reader.view("html", content)));
    }
    if (a.session != null && a.input != null && a.full()) {
      a.pc.gap(actions, 6);
      actions.addView(
          a.button(
              a.tr("引用", "Mention"),
              a.well,
              a.BLUE,
              () -> {
                a.input.append((a.input.length() > 0 ? " " : "") + "@" + path + " ");
                a.controls.close();
              }));
    }

    boolean canEdit =
        a.full() && !truncated && a.capabilities.supports(Capabilities.FILES_WRITE);
    final boolean[] editing = {false};
    final String[] savedText = {content};

    LinearLayout viewContainer = a.column();
    EditText editor = a.editor("");
    editor.setTypeface(Typeface.MONOSPACE);
    editor.setTextSize(13);
    editor.setMaxLines(2000);
    editor.setGravity(Gravity.TOP | Gravity.START);
    editor.setText(content);
    editor.setVisibility(View.GONE);

    TextView saveBtn = a.button(a.tr("保存", "Save"), a.BLUE, a.WHITE, () -> {});
    saveBtn.setVisibility(View.GONE);
    TextView editBtn = a.button(a.tr("编辑", "Edit"), a.TINT, a.BLUE, () -> {});
    if (canEdit) {
      a.pc.gap(actions, 6);
      actions.addView(editBtn);
      a.pc.gap(actions, 6);
      actions.addView(saveBtn);
    }

    HorizontalScrollView actionsScroll = new HorizontalScrollView(a);
    actionsScroll.setHorizontalScrollBarEnabled(false);
    actionsScroll.addView(actions);
    a.fill(box, actionsScroll);
    a.gap(box, 8);

    Runnable renderCode =
        () -> {
          viewContainer.removeAllViews();
          String[] lines = savedText[0].split("\n", -1);
          StringBuilder numbered = new StringBuilder();
          for (int i = 0; i < lines.length; i++) {
            if (i > 0) numbered.append('\n');
            numbered.append(String.format(Locale.US, "%4d  %s", i + 1, lines[i]));
          }
          TextView codeView = a.text(numbered.toString(), 13, a.INK, false);
          codeView.setTypeface(Typeface.MONOSPACE);
          codeView.setTextIsSelectable(true);
          HorizontalScrollView hsv = new HorizontalScrollView(a);
          hsv.addView(codeView);
          a.fill(viewContainer, hsv);
        };
    renderCode.run();
    a.fill(box, viewContainer);
    a.fill(box, editor);

    editBtn.setOnClickListener(
        v -> {
          if (!editing[0]) {
            editing[0] = true;
            editor.setText(savedText[0]);
            viewContainer.setVisibility(View.GONE);
            editor.setVisibility(View.VISIBLE);
            saveBtn.setVisibility(View.VISIBLE);
            editBtn.setText(a.tr("取消编辑", "Cancel edit"));
          } else {
            Runnable cancel =
                () -> {
                  editing[0] = false;
                  editor.setVisibility(View.GONE);
                  saveBtn.setVisibility(View.GONE);
                  viewContainer.setVisibility(View.VISIBLE);
                  editBtn.setText(a.tr("编辑", "Edit"));
                };
            if (!editor.getText().toString().equals(savedText[0])) {
              a.controls.confirm(
                  a.tr("放弃未保存的改动？", "Discard unsaved changes?"), path, cancel);
            } else {
              cancel.run();
            }
          }
        });

    saveBtn.setOnClickListener(
        v -> {
          String updated = editor.getText().toString();
          a.writeOptional(
              Capabilities.FILES_WRITE,
              obj("workspaceId", wid, "path", path, "content", updated),
              r -> {
                savedText[0] = updated;
                editing[0] = false;
                editor.setVisibility(View.GONE);
                saveBtn.setVisibility(View.GONE);
                viewContainer.setVisibility(View.VISIBLE);
                editBtn.setText(a.tr("编辑", "Edit"));
                renderCode.run();
                a.toast(a.tr("文件已保存", "File saved"));
              });
        });

    Dialog d = a.controls.sheet(path, box);
    d.setOnCancelListener(
        x -> {
          if (editing[0] && !editor.getText().toString().equals(savedText[0])) {
            a.toast(a.tr("未保存的编辑已放弃", "Unsaved edits discarded"));
          }
        });
  }

  private static boolean isDir(JSONObject item) {
    if (item.has("isDir")) return item.optBoolean("isDir");
    if (item.has("dir")) return item.optBoolean("dir");
    String type = item.optString("type").toLowerCase(Locale.ROOT);
    return type.equals("dir") || type.equals("directory");
  }
}
