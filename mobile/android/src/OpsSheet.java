package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.Dialog;
import android.widget.*;
import java.text.NumberFormat;
import java.time.*;
import java.time.format.*;
import java.util.*;
import org.json.*;

// The computer's automations, the user's own bots, and token usage.
final class OpsSheet {
  private final MainActivity a;
  private final LinearLayout box;

  OpsSheet(MainActivity a) {
    this.a = a;
    box = a.column();
  }

  private void load(String method, java.util.function.Consumer<JSONObject> show) {
    if (box.getChildCount() == 0) a.label(box, tr("正在读取…"));
    a.query(
        method,
        obj(),
        r -> {
          box.removeAllViews();
          show.accept(r);
        },
        problem -> {
          box.removeAllViews();
          a.label(box, problem);
          a.fill(box, a.button(tr("重试"), a.TINT, a.BLUE, () -> load(method, show)));
        });
  }

  void automations() {
    load(Capabilities.AUTOMATIONS, this::automations);
    a.controls.page(tr("自动化"), box, null);
  }

  private static String when(String at) {
    try {
      return DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT)
          .withLocale(Strings.locale())
          .format(Instant.parse(at).atZone(ZoneId.systemDefault()));
    } catch (DateTimeException e) {
      try {
        return when(OffsetDateTime.parse(at).toInstant().toString());
      } catch (DateTimeException again) {
        return "";
      }
    }
  }

  private void automations(JSONObject r) {
    List<JSONObject> list = rows(r, "automations");
    if (list.isEmpty()) a.label(box, tr("还没有自动化，可在电脑上新建"));
    for (JSONObject t : list) {
      boolean paused = t.optBoolean("paused");
      LinearLayout card = a.card(box), head = a.row();
      a.grow(head, a.pc.line(t.optString("name"), 17, a.INK, true));
      Switch on = new Switch(a);
      on.setContentDescription(t.optString("name"));
      on.setChecked(!paused);
      on.setEnabled(a.full());
      on.setOnCheckedChangeListener(
          (v, checked) -> {
            if (checked != paused) return;
            // Show what the computer says, not what was tapped.
            on.setChecked(!paused);
            a.write(
                Capabilities.AUTOMATION_PAUSE,
                obj("bot", t.optString("bot"), "id", t.optString("id"), "paused", !paused),
                done -> {
                  a.toast(paused ? tr("已启用") : tr("已暂停"));
                  load(Capabilities.AUTOMATIONS, this::automations);
                });
          });
      head.addView(on);
      a.fill(card, head);
      StringBuilder line = new StringBuilder(t.optString("botName"));
      for (String k : new String[] {"workspaceName", "cron", "tz"})
        if (!t.optString(k).isEmpty()) line.append(" · ").append(t.optString(k));
      a.label(card, line.toString());
      String next = when(t.optString("next")), last = when(t.optString("last"));
      if (!paused && !next.isEmpty()) a.label(card, tr("下次运行 %s", next));
      if (!last.isEmpty()) a.label(card, tr("上次运行 %s", last));
      JSONObject failed = t.optJSONObject("failed");
      if (failed != null)
        a.fill(card, a.text(tr("上次没有成功：%s", failed.optString("remark")), 14, a.RED, false));
      TextView prompt = a.text(t.optString("prompt"), 15, a.INK, false);
      prompt.setTextIsSelectable(true);
      a.fill(card, prompt);
    }
  }

  void usage() {
    load(Capabilities.USAGE, this::usage);
    a.controls.page(tr("用量"), box, null);
  }

  private static String count(long n) {
    return NumberFormat.getIntegerInstance(Strings.locale()).format(n);
  }

  private void line(LinearLayout card, String name, long n) {
    LinearLayout row = a.row();
    a.pad(row, 0, 5);
    a.grow(row, a.pc.line(name, 15, a.INK, false));
    row.addView(a.pc.line(count(n), 15, a.MUTED, false));
    a.fill(card, row);
  }

  private void usage(JSONObject r) {
    String[] parts = {"Token", tr("回复"), tr("输入"), tr("输出"), tr("读取缓存"), tr("写入缓存")};
    for (String k : new String[] {"Month", "Total"}) {
      a.pc.section(box, k.equals("Month") ? tr("本月") : tr("累计"));
      LinearLayout card = a.card(box);
      long[] n = Rules.usage(r.optJSONObject(k));
      for (int i = 0; i < parts.length; i++) line(card, parts[i], n[i]);
    }
    List<JSONObject> projects = rows(r, "Workspaces"), days = rows(r, "Days");
    if (!projects.isEmpty()) {
      a.pc.section(box, tr("按项目"));
      LinearLayout card = a.card(box);
      for (JSONObject w : projects) line(card, w.optString("Name"), w.optLong("Total"));
    }
    if (!days.isEmpty()) {
      a.pc.section(box, tr("每日用量"));
      LinearLayout card = a.card(box);
      for (int i = days.size() - 1; i >= Math.max(0, days.size() - 60); i--)
        line(card, days.get(i).optString("Day"), days.get(i).optLong("Total"));
    }
    a.label(box, tr("由电脑按保存的会话统计"));
  }

  void bots() {
    load(Capabilities.BOTS, this::bots);
    a.controls.page(tr("助手设置"), box, null);
  }

  private void bots(JSONObject r) {
    a.fill(box, a.button(tr("新建助手"), a.TINT, a.BLUE, () -> edit(obj())));
    a.pc.section(box, tr("自建助手"));
    List<JSONObject> list = rows(r, "bots");
    if (list.isEmpty()) a.label(box, tr("还没有自建助手"));
    for (JSONObject b : list) {
      a.pc.listRow(
          box,
          MobileEffects.portrait(a, a.workspace.contact(b.optString("id"), b), 40),
          b.optString("name"),
          b.optString("signature"),
          "",
          "",
          false,
          () -> edit(b));
      a.pc.rule(box, 52);
    }
  }

  // From a bot's own chat: only a bot made by the user can be changed here.
  void bot(String id) {
    a.query(
        Capabilities.BOTS,
        obj(),
        r -> {
          for (JSONObject b : rows(r, "bots"))
            if (id.equals(b.optString("id"))) {
              edit(b);
              return;
            }
          a.toast(tr("这不是自建助手，请在电脑上设置"));
        });
  }

  // Like the other fields, changes belong to the editor until Save.
  private void skills(String id, Map<String, Boolean> changes) {
    LinearLayout page = a.column();
    a.label(page, tr("选中的技能说明会随对话发给此助手。返回助手设置后点保存。"));
    a.controls.page(tr("管理技能"), page, null);
    a.query(
        Capabilities.BOT_SKILLS,
        obj("id", id),
        reply -> {
          if (!page.isAttachedToWindow()) return;
          EditText search = a.editor(tr("搜索技能"));
          search.setSingleLine();
          a.fill(page, search);
          List<JSONObject> options = rows(reply, "skills");
          LinearLayout list = a.column();
          a.fill(page, list);
          a.pc.watch(search, query -> skillRows(list, options, changes, query));
          skillRows(list, options, changes, "");
        });
  }

  private void skillRows(
      LinearLayout list, List<JSONObject> options, Map<String, Boolean> changes, String query) {
    list.removeAllViews();
    String filter = query.trim().toLowerCase(Locale.ROOT);
    for (JSONObject sk : options) {
      String name = sk.optString("name"), desc = sk.optString("description");
      String scope = sk.optString("scope");
      String source =
          "plugin".equals(scope)
              ? tr("插件") + " · " + sk.optString("plugin")
              : "bot".equals(scope) ? tr("助手自带") : tr("个人");
      if (!sk.optBoolean("available")) source = tr("技能不可用，可取消选择");
      if (!(name + " " + desc + " " + source).toLowerCase(Locale.ROOT).contains(filter)) continue;
      LinearLayout card = a.card(list);
      boolean selected = sk.optBoolean("selected");
      Switch on = new Switch(a);
      on.setText(name);
      on.setTextColor(a.INK);
      on.setChecked(changes.getOrDefault(name, selected));
      on.setOnCheckedChangeListener(
          (v, checked) -> {
            if (checked == selected) changes.remove(name);
            else changes.put(name, checked);
          });
      a.fill(card, on);
      a.label(card, source);
      if (!desc.isEmpty()) a.label(card, desc);
    }
    if (list.getChildCount() == 0) a.label(list, tr("没有匹配的技能"));
  }

  private void edit(JSONObject bot) {
    String id = bot.optString("id");
    LinearLayout form = a.column();
    Map<String, Boolean> changes = new HashMap<>();
    if (bot.optBoolean("canManageSkills"))
      a.fill(form, a.button(tr("管理技能"), a.TINT, a.BLUE, () -> skills(id, changes)));
    String[] keys = {"name", "signature", "soul"}, labels = {tr("名字"), tr("简介"), tr("助手指令")};
    EditText[] fields = new EditText[3];
    for (int i = 0; i < 3; i++) {
      a.label(form, labels[i]);
      fields[i] = a.editor(labels[i]);
      fields[i].setText(bot.optString(keys[i]));
      a.fill(form, fields[i]);
      a.gap(form, 10);
    }
    fields[0].setSingleLine();
    fields[2].setMinLines(8);
    fields[2].setMaxLines(Integer.MAX_VALUE);
    fields[2].setGravity(android.view.Gravity.TOP | android.view.Gravity.START);
    if (id.isEmpty()) a.label(form, tr("使用电脑的默认模型，仅在本机运行，不授予项目访问权限。"));
    Dialog[] d = new Dialog[1];
    a.fill(
        form,
        a.button(
            tr("保存"),
            a.BLUE,
            a.WHITE,
            () -> {
              JSONObject p = obj("id", id, "revision", bot.optString("revision"));
              for (int i = 0; i < 3; i++)
                try {
                  p.put(keys[i], fields[i].getText().toString());
                } catch (JSONException e) {
                  throw new IllegalStateException(e);
                }
              if (p.optString("name").trim().isEmpty() || p.optString("soul").trim().isEmpty()) {
                a.toast(tr("请填写名字和助手指令"));
                return;
              }
              if (!changes.isEmpty()) {
                try {
                  p.put("skillChanges", new JSONObject(changes));
                } catch (JSONException e) {
                  throw new IllegalStateException(e);
                }
              }
              a.write(
                  Capabilities.BOT_SAVE,
                  p,
                  r -> {
                    d[0].dismiss();
                    a.toast(tr("已保存到电脑"));
                    if (box.isAttachedToWindow()) load(Capabilities.BOTS, this::bots);
                  });
            }));
    java.util.function.BooleanSupplier changed =
        () -> {
          if (!changes.isEmpty()) return true;
          for (int i = 0; i < 3; i++)
            if (!fields[i].getText().toString().equals(bot.optString(keys[i]))) return true;
          return false;
        };
    d[0] =
        a.controls.page(
            id.isEmpty() ? tr("新建助手") : bot.optString("name"),
            form,
            () -> {
              if (changed.getAsBoolean())
                a.controls.confirm(tr("放弃未保存的修改？"), "", () -> d[0].dismiss());
              else d[0].dismiss();
            },
            changed);
  }
}
