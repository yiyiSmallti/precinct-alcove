package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.graphics.Typeface;
import android.widget.*;
import java.util.*;
import java.util.regex.*;
import org.json.*;

final class Review {
  private final MainActivity a;
  private final Controls c;
  private final JSONObject target;
  private final JSONArray drafts = new JSONArray();
  private TextView submit;
  private final LinearLayout body;
  private static final Pattern HUNK =
      Pattern.compile("^@@ -(\\d+)(?:,\\d+)? \\+(\\d+)(?:,\\d+)? @@.*");

  Review(MainActivity a, Controls c, JSONObject target) {
    this.a = a;
    this.c = c;
    this.target = target;
    body = a.column();
  }

  void load() {
    a.query(
        "diff.get",
        target,
        r -> {
          if (a.full()) {
            submit = a.button(tr("选择改动行添加评论"), a.TINT, a.BLUE, this::send);
            a.fill(body, submit);
          }
          a.query(
              "review.list",
              target,
              history -> {
                boolean unsent = false;
                for (JSONObject m : rows(history, "comments")) {
                  unsent |= !m.has("sentAt");
                  a.label(
                      body,
                      m.optString("file") + ":" + m.optInt("from") + " · " + m.optString("text"));
                }
                if (unsent && submit != null) submit.setText(tr("发送待提交评论"));
              });
          List<JSONObject> files = rows(r, "files");
          if (files.isEmpty()) a.label(body, tr("没有文件改动"));
          for (JSONObject f : files)
            c.option(
                body,
                f.optString("path") + "   +" + f.optInt("added") + "  −" + f.optInt("removed"),
                () -> file(f));
          c.sheet(tr("改动与评论"), body);
        });
  }

  void send() {
    if (drafts.length() == 0 && !submit.getText().toString().equals(tr("发送待提交评论"))) {
      a.toast(tr("请先打开文件，选择要评论的行"));
      return;
    }
    try {
      JSONObject req = new JSONObject(target.toString());
      req.put("add", drafts);
      a.write(
          "review.send",
          req,
          r -> {
            c.close();
            a.toast(tr("评论已发送"));
          });
    } catch (Exception e) {
      a.toast(a.error(e));
    }
  }

  void file(JSONObject f) {
    String path = f.optString("path"), patch = f.optString("text");
    LinearLayout box = a.column();
    if (patch.isEmpty()) a.label(box, f.optBoolean("binary") ? tr("二进制文件") : tr("文件过大或无可显示文本"));
    ArrayList<Integer> numbers = new ArrayList<>();
    ArrayList<String> lines = new ArrayList<>();
    int old = 0, current = 0;
    for (String line : patch.split("\n")) {
      Matcher m = HUNK.matcher(line);
      int n = 0;
      if (m.matches()) {
        try {
          old = Integer.parseInt(m.group(1));
          current = Integer.parseInt(m.group(2));
        } catch (NumberFormatException ignored) {
          old = current = 0;
        }
      } else if (old + current > 0 && !line.isEmpty()) {
        if (line.startsWith("-")) n = old++;
        else if (line.startsWith("+")) n = current++;
        else if (line.startsWith(" ")) {
          n = current++;
          old++;
        }
      }
      numbers.add(n);
      lines.add(line);
    }
    class Page {
      int index;

      void more() {
        int end = Math.min(index + 200, lines.size());
        while (index < end) {
          int i = index++, n = numbers.get(i);
          String line = lines.get(i);
          TextView t = a.text((n == 0 ? "" : n + "  ") + line, 13, a.INK, false);
          t.setTypeface(Typeface.MONOSPACE);
          int color =
              line.startsWith("+") ? a.positive : line.startsWith("-") ? a.negative : a.WHITE;
          if (n > 0 && a.full())
            a.action(
                t,
                color,
                () -> {
                  LinearLayout form = a.column();
                  EditText text = a.editor(tr("给助手的评论"));
                  Spinner range = new Spinner(a);
                  ArrayList<String> choices = new ArrayList<>();
                  for (int k = i; k < Math.min(i + 20, lines.size()) && numbers.get(k) > 0; k++) {
                    if (k > i && numbers.get(k) != numbers.get(k - 1) + 1) break;
                    choices.add(n + " – " + numbers.get(k) + "  " + lines.get(k));
                  }
                  range.setAdapter(
                      new ArrayAdapter<>(
                          a, android.R.layout.simple_spinner_dropdown_item, choices));
                  a.fill(form, range);
                  a.fill(form, text);
                  android.app.Dialog dialog = c.sheet(path + tr(" · 选择结束行"), form);
                  c.option(
                      form,
                      tr("加入评论"),
                      () -> {
                        String msg = text.getText().toString().trim();
                        if (msg.isEmpty()) return;
                        int to = i + Math.max(0, range.getSelectedItemPosition());
                        drafts.put(
                            obj(
                                "id",
                                UUID.randomUUID().toString(),
                                "file",
                                path,
                                "from",
                                n,
                                "to",
                                numbers.get(to),
                                "lines",
                                new JSONArray(lines.subList(i, to + 1)),
                                "text",
                                msg));
                        submit.setText(tr("发送评论 (") + drafts.length() + ")");
                        t.setBackgroundColor(a.TINT);
                        dialog.dismiss();
                        a.toast(tr("已加入，返回文件列表后统一发送"));
                      });
                });
          else t.setBackgroundColor(color);
          a.pad(t, 5, 6);
          a.fill(box, t);
        }
        if (index < lines.size()) {
          TextView next =
              a.button(
                  tr("加载更多"),
                  a.TINT,
                  a.BLUE,
                  () -> {
                    box.removeViewAt(box.getChildCount() - 1);
                    more();
                  });
          a.fill(box, next);
        }
      }
    }
    new Page().more();
    c.sheet(path, box);
  }
}
