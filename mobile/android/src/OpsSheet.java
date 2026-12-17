package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.graphics.*;
import android.view.*;
import android.widget.*;
import java.util.*;
import org.json.*;

// Automations list/toggle, Usage dashboard, and Bot settings (settings.bots + SOUL.md).
final class OpsSheet {
  private final MainActivity a;

  OpsSheet(MainActivity a) {
    this.a = a;
  }

  // 1. Automations list & enable/pause toggle
  void openAutomations() {
    if (!a.capabilities.supports(Capabilities.AUTOMATIONS_LIST)) return;
    LinearLayout root = a.column();
    LinearLayout content = a.column();
    a.fill(root, content);

    Runnable[] reload = new Runnable[1];
    reload[0] =
        () -> {
          content.removeAllViews();
          a.label(content, a.tr("正在读取自动化列表…", "Loading automations…"));
          a.queryOptional(
              Capabilities.AUTOMATIONS_LIST,
              obj(),
              res -> renderAutomations(content, res, reload[0]),
              null);
        };

    a.controls.sheet(a.tr("自动化", "Automations"), root);
    reload[0].run();
  }

  private void renderAutomations(LinearLayout box, JSONObject res, Runnable reload) {
    box.removeAllViews();
    JSONArray arr = res.optJSONArray("automations");
    if (arr == null) arr = res.optJSONArray("items");
    List<JSONObject> list = new ArrayList<>();
    if (arr != null) {
      for (int i = 0; i < arr.length(); i++) {
        JSONObject o = arr.optJSONObject(i);
        if (o != null) list.add(o);
      }
    }
    if (list.isEmpty()) {
      a.label(box, a.tr("暂无自动化任务", "No automations configured"));
      return;
    }
    boolean canToggle = a.full() && a.capabilities.supports(Capabilities.AUTOMATIONS_SET);
    for (JSONObject item : list) {
      String id = item.optString("id");
      String bot = item.optString("bot", "index");
      String botName = item.optString("botName", a.pc.agentName(bot));
      String name = item.optString("name", id);
      String cron = item.optString("cron");
      String wsName = item.optString("workspaceName");
      boolean paused = item.has("paused") ? item.optBoolean("paused") : !item.optBoolean("enabled", true);
      JSONObject failed = item.optJSONObject("failed");

      LinearLayout card = a.card(box);
      LinearLayout row = a.row();
      row.addView(a.pc.avatar(bot, 38));
      a.pc.gap(row, 10);
      LinearLayout info = a.column();
      info.addView(a.pc.line(name, 16, a.INK, true));
      String detail = botName + (cron.isEmpty() ? "" : " · " + cron) + (wsName.isEmpty() ? "" : " · " + wsName);
      info.addView(a.pc.line(detail, 13, a.subtle, false));
      a.grow(row, info);

      if (canToggle) {
        Switch sw = new Switch(a);
        sw.setChecked(!paused);
        sw.setContentDescription(name);
        sw.setOnClickListener(
            v -> {
              boolean nextPaused = !paused;
              sw.setChecked(!paused);
              a.writeOptional(
                  Capabilities.AUTOMATIONS_SET,
                  obj("id", id, "bot", bot, "paused", nextPaused, "enabled", !nextPaused),
                  r -> {
                    a.toast(
                        nextPaused
                            ? a.tr("已暂停自动化", "Automation paused")
                            : a.tr("已启用自动化", "Automation enabled"));
                    reload.run();
                  });
            });
        row.addView(sw);
      } else {
        row.addView(
            a.pc.line(
                paused ? a.tr("已暂停", "Paused") : a.tr("运行中", "Active"),
                12,
                paused ? a.subtle : a.GREEN,
                true));
      }
      a.fill(card, row);
      if (failed != null) {
        a.gap(card, 6);
        a.fill(
            card,
            a.pc.line(
                a.tr("上次失败：", "Last failure: ") + failed.optString("remark", failed.optString("state")),
                13,
                a.RED,
                false));
      } else if (!item.optString("next").isEmpty() && !paused) {
        a.gap(card, 4);
        a.fill(
            card,
            a.pc.line(a.tr("下次执行：", "Next run: ") + item.optString("next"), 12, a.subtle, false));
      }
      a.action(card, a.WHITE, () -> showAutomationDetail(item));
    }
  }

  private void showAutomationDetail(JSONObject item) {
    LinearLayout box = a.column();
    a.label(box, a.tr("触发规则：", "Schedule: ") + item.optString("cron") + " " + item.optString("tz"));
    if (!item.optString("workspaceName").isEmpty()) {
      a.label(box, a.tr("项目：", "Project: ") + item.optString("workspaceName"));
    }
    if (!item.optString("prompt").isEmpty()) {
      a.pc.section(box, a.tr("提示词", "Prompt"));
      LinearLayout pCard = a.card(box);
      TextView pt = a.text(item.optString("prompt"), 14, a.INK, false);
      pt.setTextIsSelectable(true);
      a.fill(pCard, pt);
    }
    List<JSONObject> runs = rows(item, "runs");
    a.pc.section(box, a.tr("最近运行  " + runs.size(), "Recent runs  " + runs.size()));
    if (runs.isEmpty()) {
      a.label(box, a.tr("暂无运行记录", "No recent runs"));
    } else {
      for (int i = runs.size() - 1; i >= 0; i--) {
        JSONObject r = runs.get(i);
        boolean ok = r.optBoolean("ok", "done".equals(r.optString("state")));
        LinearLayout rCard = a.card(box);
        LinearLayout top = a.row();
        a.grow(top, a.pc.line(r.optString("state"), 14, ok ? a.GREEN : a.RED, true));
        top.addView(a.pc.line(a.pc.time(r.optString("at")), 12, a.subtle, false));
        a.fill(rCard, top);
        if (!r.optString("remark").isEmpty()) a.label(rCard, r.optString("remark"));
      }
    }
    a.controls.sheet(item.optString("name", a.tr("自动化详情", "Automation")), box);
  }

  // 2. Usage dashboard
  void openUsage() {
    if (!a.capabilities.supports(Capabilities.USAGE_GET)) return;
    LinearLayout root = a.column();
    LinearLayout content = a.column();
    a.fill(root, content);

    Runnable[] reload = new Runnable[1];
    reload[0] =
        () -> {
          content.removeAllViews();
          a.label(content, a.tr("正在读取用量…", "Loading usage…"));
          a.queryOptional(
              Capabilities.USAGE_GET,
              obj(),
              res -> renderUsage(content, res, reload[0]),
              null);
        };

    a.controls.sheet(a.tr("用量", "Usage"), root);
    reload[0].run();
  }

  private void renderUsage(LinearLayout box, JSONObject res, Runnable reload) {
    box.removeAllViews();
    LinearLayout bar = a.row();
    String updated = res.optString("updatedAt");
    a.grow(
        bar,
        a.pc.line(
            updated.isEmpty() ? a.tr("当前电脑用量", "Host usage") : a.tr("更新于 ", "Updated ") + a.pc.time(updated),
            13,
            a.subtle,
            false));
    bar.addView(a.button(a.tr("刷新", "Refresh"), a.well, a.BLUE, reload));
    a.fill(box, bar);

    boolean renderedAnything = false;

    // Provider rate-limit quota windows
    List<JSONObject> providers = rows(res, "providers");
    if (!providers.isEmpty()) {
      renderedAnything = true;
      a.pc.section(box, a.tr("配额窗口", "Quota windows"));
      for (JSONObject p : providers) {
        LinearLayout card = a.card(box);
        String name = p.optString("name", p.optString("provider", "Provider"));
        String acct = p.optString("account", p.optString("email"));
        a.fill(card, a.text(name, 16, a.INK, true));
        if (!acct.isEmpty()) a.label(card, acct);
        if (!p.optString("error").isEmpty()) {
          a.fill(card, a.text(p.optString("error"), 13, a.RED, false));
        }
        for (JSONObject w : rows(p, "windows")) {
          double pct = Math.max(0, Math.min(100, w.optDouble("usedPercent", w.optDouble("percent", 0))));
          int color = pct >= 90 ? a.RED : pct >= 70 ? a.waitColor : a.GREEN;
          a.gap(card, 8);
          LinearLayout hdr = a.row();
          a.grow(hdr, a.pc.line(w.optString("label", "Window"), 13, a.INK, true));
          hdr.addView(a.pc.line(Math.round(pct) + "%", 13, color, true));
          a.fill(card, hdr);
          a.gap(card, 4);
          LinearLayout track = a.row();
          track.setBackground(a.shape(a.well, 5));
          int filled = (int) Math.round(pct);
          if (filled > 0) {
            View barView = new View(a);
            barView.setBackground(a.shape(color, 5));
            track.addView(barView, new LinearLayout.LayoutParams(0, a.dp(7), filled));
          }
          if (filled < 100) {
            track.addView(new Space(a), new LinearLayout.LayoutParams(0, a.dp(7), 100 - filled));
          }
          a.fill(card, track);
          if (!w.optString("resetAt").isEmpty()) {
            a.fill(
                card,
                a.pc.line(
                    a.tr("重置：", "Resets: ") + w.optString("resetAt"), 11, a.subtle, false));
          }
        }
      }
    }

    // Period totals (today / week / month / total)
    String[][] periods = {
      {"today", a.tr("今天", "Today")},
      {"week", a.tr("近 7 天", "Last 7 days")},
      {"month", a.tr("近 30 天", "Last 30 days")},
      {"total", a.tr("总计", "Total")}
    };
    List<String[]> present = new ArrayList<>();
    for (String[] pair : periods) {
      if (res.optJSONObject(pair[0]) != null) present.add(pair);
    }
    if (!present.isEmpty()) {
      renderedAnything = true;
      a.pc.section(box, a.tr("Token 与费用", "Tokens & Cost"));
      for (String[] pair : present) {
        JSONObject p = res.optJSONObject(pair[0]);
        renderTokenCard(box, pair[1], p);
      }
    }

    List<JSONObject> byModel = rows(res, "byModel");
    if (!byModel.isEmpty()) {
      renderedAnything = true;
      a.pc.section(box, a.tr("按模型统计", "By model"));
      for (JSONObject m : byModel) {
        renderTokenCard(box, m.optString("model", m.optString("name", "Model")), m);
      }
    }

    if (!renderedAnything) {
      a.label(box, a.tr("暂无用量记录", "No usage data available"));
    }
  }

  private void renderTokenCard(LinearLayout box, String title, JSONObject o) {
    LinearLayout card = a.card(box);
    LinearLayout top = a.row();
    a.grow(top, a.pc.line(title, 15, a.INK, true));
    double cost = o.optDouble("cost", o.optDouble("costUsd", -1));
    if (cost >= 0) {
      top.addView(a.pc.line(String.format(Locale.US, "$%.2f", cost), 15, a.BLUE, true));
    }
    a.fill(card, top);
    long inTok = o.optLong("inputTokens", o.optLong("input", 0));
    long outTok = o.optLong("outputTokens", o.optLong("output", 0));
    long totalTok = o.optLong("totalTokens", inTok + outTok);
    a.label(
        card,
        a.tr("输入 ", "In ")
            + formatTokens(inTok)
            + " · "
            + a.tr("输出 ", "Out ")
            + formatTokens(outTok)
            + " · "
            + a.tr("总计 ", "Total ")
            + formatTokens(totalTok));
  }

  static String formatTokens(long n) {
    if (n < 1000) return String.valueOf(n);
    if (n < 1_000_000) return String.format(Locale.US, "%.1fK", n / 1000.0);
    return String.format(Locale.US, "%.2fM", n / 1_000_000.0);
  }

  // 3. Bot settings (settings.bots + per-bot models + Index SOUL.md via remote.soul.save)
  void openBotSettings(String focusBotId) {
    LinearLayout v = a.column();
    JSONObject settings = a.state.optJSONObject("settings");
    JSONObject botsCfg = settings == null ? null : settings.optJSONObject("bots");
    if (botsCfg == null) botsCfg = obj();

    a.pc.section(v, a.tr("电脑上的 Bot 运行策略", "Host Bot Policy"));
    LinearLayout policyCard = a.card(v);

    String allow = botsCfg.optString("allow", "");
    String allowLabel =
        "on".equals(allow)
            ? a.tr("开启", "On")
            : "off".equals(allow) ? a.tr("关闭", "Off") : a.tr("默认", "Default");
    if (a.full()) {
      a.controls.row(
          policyCard,
          a.tr("允许 Bot 在此运行", "Allow bots on host"),
          "",
          allowLabel,
          () ->
              a.controls.select(
                  a.tr("允许 Bot 在此电脑运行", "Allow bots on this computer"),
                  Arrays.asList(
                      a.tr("默认（同账号允许）", "Default (same account)"),
                      a.tr("始终开启", "Always on"),
                      a.tr("关闭", "Off")),
                  i -> a.controls.patch("bots.allow", i == 1 ? "on" : i == 2 ? "off" : "")));
    } else {
      a.label(policyCard, a.tr("允许 Bot 在此运行 · ", "Allow bots · ") + allowLabel);
    }

    boolean manualReview = botsCfg.optBoolean("manualReview", false);
    if (a.full()) {
      LinearLayout mrRow = a.row();
      mrRow.setMinimumHeight(a.dp(50));
      a.pad(mrRow, 6, 7);
      a.grow(mrRow, a.pc.line(a.tr("开工前人工确认", "Manual review before run"), 15, a.INK, true));
      Switch mrSw = new Switch(a);
      mrSw.setChecked(manualReview);
      mrSw.setOnClickListener(
          x -> {
            mrSw.setChecked(manualReview);
            a.controls.patch("bots.manualReview", !manualReview);
          });
      mrRow.addView(mrSw);
      a.fill(policyCard, mrRow);
      a.pc.rule(policyCard, 6);
    }

    boolean sharedMem = "shared".equals(botsCfg.optString("memory"));
    if (a.full()) {
      LinearLayout memRow = a.row();
      memRow.setMinimumHeight(a.dp(50));
      a.pad(memRow, 6, 7);
      a.grow(memRow, a.pc.line(a.tr("Bot 记忆互通", "Shared bot memory"), 15, a.INK, true));
      Switch memSw = new Switch(a);
      memSw.setChecked(sharedMem);
      memSw.setOnClickListener(
          x -> {
            memSw.setChecked(sharedMem);
            a.controls.patch("bots.memory", sharedMem ? "" : "shared");
          });
      memRow.addView(memSw);
      a.fill(policyCard, memRow);
      a.pc.rule(policyCard, 6);
    }

    JSONArray labelsArr = botsCfg.optJSONArray("labels");
    List<String> labelsList = new ArrayList<>();
    if (labelsArr != null) {
      for (int i = 0; i < labelsArr.length(); i++) {
        String s = labelsArr.optString(i).trim();
        if (!s.isEmpty()) labelsList.add(s);
      }
    }
    String labelsText = String.join(", ", labelsList);
    if (a.full()) {
      a.controls.row(
          policyCard,
          a.tr("设备标签", "Device labels"),
          "",
          labelsText.isEmpty() ? a.tr("无", "None") : labelsText,
          () ->
              a.controls.ask(
                  a.tr("设备标签（逗号分隔）", "Device labels (comma-separated)"),
                  "gpu, mac, office",
                  labelsText,
                  raw -> {
                    JSONArray next = new JSONArray();
                    for (String part : raw.split("[,，]")) {
                      String trimmed = part.trim();
                      if (!trimmed.isEmpty()) next.put(trimmed);
                    }
                    a.controls.patch("bots.labels", next);
                  }));
    }

    // Per-bot model assignment
    List<JSONObject> bots = rows(a.state, "bots");
    List<JSONObject> models = rows(a.state, "models");
    JSONObject botModels = botsCfg.optJSONObject("models");
    if (!bots.isEmpty()) {
      a.pc.section(v, a.tr("助手模型", "Bot Models"));
      LinearLayout bmCard = a.card(v);
      for (JSONObject b : bots) {
        String bid = b.optString("id");
        if (focusBotId != null && !focusBotId.isEmpty() && !focusBotId.equals(bid)) continue;
        String bName = b.optString("name", bid);
        JSONObject cur = botModels == null ? null : botModels.optJSONObject(bid);
        String curLabel =
            cur == null || cur.optString("model").isEmpty()
                ? a.tr("跟随默认", "Follow default")
                : cur.optString("model");
        if (a.full() && !models.isEmpty()) {
          a.controls.row(
              bmCard,
              bName,
              b.optString("signature"),
              curLabel,
              () -> {
                List<String> opts = new ArrayList<>();
                opts.add(a.tr("跟随默认模型", "Follow default model"));
                for (JSONObject m : models) {
                  opts.add(m.optString("model") + " (" + m.optString("credential") + ")");
                }
                a.controls.select(
                    bName + " · " + a.tr("模型", "Model"),
                    opts,
                    idx -> {
                      if (idx == 0) {
                        a.controls.patch("bots.models." + bid, JSONObject.NULL);
                      } else {
                        JSONObject picked = models.get(idx - 1);
                        a.controls.patch(
                            "bots.models." + bid,
                            obj(
                                "credential",
                                picked.optString("credential"),
                                "model",
                                picked.optString("model")));
                      }
                    });
              });
        } else {
          a.label(bmCard, bName + " · " + curLabel);
        }
      }
    }

    // Index persona (SOUL.md) via remote.soul.save
    JSONObject soul = a.state.optJSONObject("soul");
    if (soul != null) {
      a.pc.section(v, a.tr("助手人格 (SOUL.md)", "Persona (SOUL.md)"));
      LinearLayout soulCard = a.card(v);
      String rawSoul = soul.optString("raw", soul.optString("text"));
      a.label(
          soulCard,
          soul.optString("name", "Index")
              + " · "
              + (soul.optBoolean("custom") ? a.tr("已自定义", "Custom") : a.tr("默认", "Default")));
      if (a.full()) {
        EditText soulEdit = a.editor(a.tr("编辑 SOUL.md…", "Edit SOUL.md…"));
        soulEdit.setMaxLines(14);
        soulEdit.setTextSize(13);
        soulEdit.setTypeface(Typeface.MONOSPACE);
        soulEdit.setText(rawSoul);
        a.fill(soulCard, soulEdit);
        a.gap(soulCard, 8);
        a.fill(
            soulCard,
            a.button(
                a.tr("保存人格设定", "Save Persona"),
                a.BLUE,
                a.WHITE,
                () ->
                    a.write(
                        "soul.save",
                        obj("text", soulEdit.getText().toString()),
                        r -> {
                          a.controls.close();
                          a.toast(a.tr("已保存 SOUL.md", "SOUL.md saved"));
                        })));
      }
    }

    a.controls.sheet(a.tr("Bot 设置", "Bot Settings"), v);
  }
}
