package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.app.AlertDialog;
import android.widget.*;
import java.util.*;

// Text size and the user's own keys for the terminal screen, kept on the phone.
final class TerminalSettings {
  private final MainActivity a;

  TerminalSettings(MainActivity a) {
    this.a = a;
  }

  int size() {
    return TerminalPrefs.clampFontPx(
        a.getSharedPreferences("options", 0).getInt("termFont", TerminalPrefs.DEFAULT_FONT_PX));
  }

  void resize(int by) {
    int to = TerminalPrefs.clampFontPx(size() + by);
    a.getSharedPreferences("options", 0).edit().putInt("termFont", to).apply();
    a.mirror.restyle();
  }

  List<TerminalPrefs.CustomKey> keys() {
    return TerminalPrefs.parseKeys(a.getSharedPreferences("options", 0).getString("termKeys", ""));
  }

  private void save(List<TerminalPrefs.CustomKey> keys) {
    a.getSharedPreferences("options", 0)
        .edit()
        .putString("termKeys", TerminalPrefs.serializeKeys(keys))
        .apply();
    a.mirror.drawKeys();
  }

  void open() {
    open(null);
  }

  void open(Runnable closed) {
    LinearLayout root = a.column(), list = a.column();
    LinearLayout row = a.row();
    TextView now = a.pc.center(size() + " px", 16, a.INK, true);
    for (int by : new int[] {-1, 1}) {
      if (by > 0) a.grow(row, now);
      TextView b =
          a.button(
              by < 0 ? "A−" : "A+",
              a.well,
              a.INK,
              () -> {
                resize(by);
                now.setText(size() + " px");
              });
      b.setContentDescription(by < 0 ? tr("缩小字号") : tr("放大字号"));
      row.addView(b);
    }
    a.pc.section(root, tr("字号"));
    a.fill(root, row);
    Settings s = a.settings;
    s.segment(
        root,
        tr("字体"),
        new String[] {tr("打字机"), tr("等宽")},
        () -> Prefs.FONTS.indexOf(a.prefs.font()),
        i -> {
          a.prefs.choose("termFamily", Prefs.FONTS.get(i));
          a.mirror.restyle();
        });
    s.segment(
        root,
        tr("行距"),
        new String[] {tr("紧凑"), tr("适中"), tr("宽松")},
        () -> Prefs.LINE_HEIGHTS.indexOf(a.prefs.termLine()),
        i -> {
          a.prefs.number("termLine", Prefs.LINE_HEIGHTS.get(i));
          a.mirror.restyle();
        });
    s.segment(
        root,
        tr("光标"),
        new String[] {tr("空心"), tr("方块"), tr("竖线"), tr("下划线")},
        () -> Prefs.CURSORS.indexOf(a.prefs.cursor()),
        i -> {
          a.prefs.choose("termCursor", Prefs.CURSORS.get(i));
          a.mirror.restyle();
        });
    s.toggle(
        root,
        tr("光标闪烁"),
        "",
        a.prefs::cursorBlinks,
        on -> {
          a.prefs.turn("termBlink", on);
          a.mirror.restyle();
        });
    s.segment(
        root,
        tr("往回看的行数"),
        new String[] {"500", "2000", "10000"},
        () -> Prefs.HISTORY.indexOf(a.prefs.termHistory()),
        i -> {
          a.prefs.number("termHistory", Prefs.HISTORY.get(i));
          a.mirror.restyle();
        });
    a.pc.section(root, tr("自定义键和快捷命令"));
    a.fill(root, list);
    Runnable[] draw = new Runnable[1];
    draw[0] =
        () -> {
          list.removeAllViews();
          List<TerminalPrefs.CustomKey> keys = keys();
          if (keys.isEmpty()) a.label(list, tr("还没有自定义键"));
          for (TerminalPrefs.CustomKey k : keys) {
            LinearLayout line = a.row();
            LinearLayout name = a.column();
            a.fill(name, a.pc.line(k.label, 16, a.INK, true));
            a.fill(
                name,
                a.pc.line(
                    TerminalPrefs.display(k.bytes) + (k.enter ? " ⏎" : ""), 12, a.subtle, false));
            a.action(name, android.graphics.Color.TRANSPARENT, () -> edit(k, draw[0]));
            a.grow(line, name);
            line.addView(
                a.button(
                    tr("移除"),
                    android.graphics.Color.TRANSPARENT,
                    a.RED,
                    () ->
                        a.controls.confirm(
                            tr("移除「%s」？", k.label),
                            "",
                            () -> {
                              List<TerminalPrefs.CustomKey> left = keys();
                              left.removeIf(x -> x.id.equals(k.id));
                              save(left);
                              draw[0].run();
                            })));
            a.fill(list, line);
            a.pc.rule(list, 0);
          }
        };
    draw[0].run();
    a.gap(root, 10);
    LinearLayout add = a.row();
    a.grow(add, a.button(tr("新建"), a.TINT, a.BLUE, () -> edit(null, draw[0])));
    a.pc.gap(add, 8);
    a.grow(
        add,
        a.button(
            tr("添加常用键"),
            a.well,
            a.BLUE,
            () -> {
              List<TerminalPrefs.CustomKey> presets = TerminalPrefs.presets();
              List<String> names = new ArrayList<>();
              for (TerminalPrefs.CustomKey p : presets) names.add(p.label);
              a.controls.select(
                  tr("添加常用键"),
                  names,
                  i -> {
                    List<TerminalPrefs.CustomKey> keys = keys();
                    TerminalPrefs.CustomKey p = presets.get(i);
                    keys.removeIf(x -> x.id.equals(p.id));
                    keys.add(p);
                    save(keys);
                    draw[0].run();
                  });
            }));
    a.fill(root, add);
    a.label(root, tr("带回车的快捷命令点按后会先确认。请勿在这里保存密码或密钥。"));
    a.controls.screen(tr("终端设置"), root, closed);
  }

  private void edit(TerminalPrefs.CustomKey old, Runnable done) {
    LinearLayout form = a.column();
    a.pad(form, 18, 12);
    EditText name = a.editor(tr("按钮名称"));
    EditText value = a.editor(tr("输入内容，如 git status 或 ^D"));
    name.setSingleLine();
    value.setSingleLine();
    CheckBox enter = new CheckBox(a);
    enter.setText(tr("快捷命令，发送后自动回车"));
    enter.setTextColor(a.INK);
    if (old != null) {
      name.setText(old.label);
      value.setText(TerminalPrefs.display(old.bytes));
      enter.setChecked(old.enter);
    }
    a.fill(form, name);
    a.gap(form, 8);
    a.fill(form, value);
    a.label(form, tr("控制键写作 ^C，其他可用 \\e、\\t、\\x1b。"));
    a.fill(form, enter);
    AlertDialog d =
        a.controls.show(
            new AlertDialog.Builder(a)
                .setTitle(old == null ? tr("新建自定义键") : tr("修改自定义键"))
                .setView(form)
                .setNegativeButton(tr("取消"), null)
                .setPositiveButton(tr("保存"), null));
    d.getButton(AlertDialog.BUTTON_POSITIVE)
        .setOnClickListener(
            v -> {
              String label = name.getText().toString().trim(),
                  bytes = TerminalPrefs.decodeKeySpec(value.getText().toString());
              if (label.isEmpty() || bytes.isEmpty()) {
                a.toast(tr("请填写按钮名称和输入内容"));
                return;
              }
              TerminalPrefs.CustomKey k =
                  new TerminalPrefs.CustomKey(
                      old == null ? "" : old.id, label, bytes, enter.isChecked());
              List<TerminalPrefs.CustomKey> keys = keys();
              int at = -1;
              for (int i = 0; i < keys.size(); i++) if (keys.get(i).id.equals(k.id)) at = i;
              if (at < 0) keys.add(k);
              else keys.set(at, k);
              save(keys);
              d.dismiss();
              done.run();
            });
  }
}
