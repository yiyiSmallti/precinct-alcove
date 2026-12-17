package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;

import android.content.Intent;
import android.graphics.*;
import android.net.Uri;
import android.view.*;
import android.widget.*;
import java.util.*;
import org.json.*;

// Source control (stage/unstage/commit/push) and Pull Request viewer/merge sheets.
final class GitSheet {
  private final MainActivity a;

  GitSheet(MainActivity a) {
    this.a = a;
  }

  void openGit(String wid) {
    if (!a.capabilities.supports(Capabilities.GIT_STATUS)) return;
    LinearLayout root = a.column();
    LinearLayout content = a.column();
    a.fill(root, content);

    Runnable[] reload = new Runnable[1];
    reload[0] =
        () -> {
          content.removeAllViews();
          a.label(content, a.tr("正在读取 Git 状态…", "Loading Git status…"));
          a.queryOptional(
              Capabilities.GIT_STATUS,
              obj("workspaceId", wid),
              res -> renderGit(content, wid, res, reload[0]),
              null);
        };

    a.controls.sheet(a.name(wid) + " · Git", root);
    reload[0].run();
  }

  private void renderGit(LinearLayout box, String wid, JSONObject res, Runnable reload) {
    box.removeAllViews();
    String branch = res.optString("branch", "HEAD");
    String upstream = res.optString("upstream");
    int ahead = res.optInt("ahead", 0);
    int behind = res.optInt("behind", 0);

    LinearLayout summary = a.card(box);
    LinearLayout topRow = a.row();
    topRow.addView(a.pc.icon(R.drawable.ic_git, 22, a.BLUE));
    a.pc.gap(topRow, 8);
    a.grow(topRow, a.pc.line(branch, 17, a.INK, true));
    topRow.addView(a.button(a.tr("刷新", "Refresh"), a.well, a.BLUE, reload));
    a.fill(summary, topRow);
    StringBuilder meta = new StringBuilder();
    if (!upstream.isEmpty()) meta.append(upstream);
    if (ahead > 0 || behind > 0) {
      if (meta.length() > 0) meta.append(" · ");
      meta.append("↑").append(ahead).append(" ↓").append(behind);
    }
    if (meta.length() > 0) a.label(summary, meta.toString());

    LinearLayout quickBar = a.row();
    if (a.full() && a.capabilities.supports(Capabilities.GIT_PUSH)) {
      String pushLabel =
          ahead > 0
              ? a.tr("推送 (↑" + ahead + ")", "Push (↑" + ahead + ")")
              : a.tr("推送", "Push");
      quickBar.addView(
          a.button(
              pushLabel,
              a.TINT,
              a.BLUE,
              () ->
                  a.controls.confirm(
                      a.tr("推送到远端？", "Push to remote?"),
                      branch + (upstream.isEmpty() ? "" : " → " + upstream),
                      () ->
                          a.writeOptional(
                              Capabilities.GIT_PUSH,
                              obj("workspaceId", wid, "force", false),
                              r -> {
                                a.toast(a.tr("推送成功", "Pushed"));
                                reload.run();
                              }))));
      a.pc.gap(quickBar, 8);
    }
    if (a.capabilities.supports(Capabilities.PR_GET)) {
      quickBar.addView(
          a.button(a.tr("查看 PR", "Pull Request"), a.well, a.BLUE, () -> openPr(wid)));
    }
    if (quickBar.getChildCount() > 0) {
      a.gap(summary, 6);
      a.fill(summary, quickBar);
    }

    List<JSONObject> staged = extractChanges(res, true);
    List<JSONObject> unstaged = extractChanges(res, false);

    // Commit box
    if (a.full() && a.capabilities.supports(Capabilities.GIT_COMMIT)) {
      a.pc.section(box, a.tr("提交", "Commit"));
      EditText msg = a.editor(a.tr("输入提交说明…", "Commit message…"));
      String draftKey = "git:" + wid;
      String compId = a.computerId();
      msg.setText(a.outbox.getDraft(compId, draftKey, ""));
      a.pc.watch(
          msg,
          s -> {
            a.outbox.setDraft(compId, draftKey, "", s);
            a.saveOutbox();
          });
      a.fill(box, msg);
      a.gap(box, 8);
      TextView commitBtn =
          a.button(
              a.tr("提交已暂存 (" + staged.size() + ")", "Commit staged (" + staged.size() + ")"),
              staged.isEmpty() ? a.well : a.BLUE,
              staged.isEmpty() ? a.subtle : a.WHITE,
              () -> {
                String text = msg.getText().toString().trim();
                if (staged.isEmpty()) {
                  a.toast(a.tr("请先暂存要提交的文件", "Stage files before committing"));
                  return;
                }
                if (text.isEmpty()) {
                  a.toast(a.tr("请输入提交说明", "Enter a commit message"));
                  return;
                }
                a.writeOptional(
                    Capabilities.GIT_COMMIT,
                    obj("workspaceId", wid, "message", text),
                    r -> {
                      a.outbox.clearDraft(compId, draftKey, "");
                      a.saveOutbox();
                      msg.setText("");
                      a.toast(a.tr("提交成功", "Committed"));
                      reload.run();
                    });
              });
      a.fill(box, commitBtn);
    }

    // Staged section
    LinearLayout stagedHeader = a.row();
    a.grow(
        stagedHeader,
        a.pc.line(
            a.tr("已暂存  " + staged.size(), "Staged  " + staged.size()), 13, a.subtle, true));
    if (a.full() && !staged.isEmpty() && a.capabilities.supports(Capabilities.GIT_UNSTAGE)) {
      stagedHeader.addView(
          a.button(
              a.tr("全部取消暂存", "Unstage all"),
              Color.TRANSPARENT,
              a.BLUE,
              () -> {
                JSONArray paths = pathsOf(staged);
                a.writeOptional(
                    Capabilities.GIT_UNSTAGE,
                    obj("workspaceId", wid, "all", true, "paths", paths),
                    r -> reload.run());
              }));
    }
    a.gap(box, 14);
    a.fill(box, stagedHeader);
    if (staged.isEmpty()) {
      a.label(box, a.tr("暂无已暂存的改动", "No staged changes"));
    } else {
      for (JSONObject f : staged) {
        String path = f.optString("path");
        String st = f.optString("status", "M");
        LinearLayout row = a.row();
        a.pad(row, 4, 8);
        TextView badge = a.pc.center(st, 12, a.GREEN, true);
        badge.setBackground(a.shape(a.positive, 6));
        a.pad(badge, 6, 3);
        row.addView(badge);
        a.pc.gap(row, 8);
        TextView pathView = a.pc.line(path, 14, a.INK, false);
        pathView.setTypeface(Typeface.MONOSPACE);
        a.grow(row, pathView);
        if (a.full() && a.capabilities.supports(Capabilities.GIT_UNSTAGE)) {
          row.addView(
              a.button(
                  a.tr("取消", "Unstage"),
                  a.well,
                  a.MUTED,
                  () ->
                      a.writeOptional(
                          Capabilities.GIT_UNSTAGE,
                          obj("workspaceId", wid, "paths", new JSONArray().put(path)),
                          r -> reload.run())));
        }
        a.fill(box, row);
        a.pc.rule(box, 4);
      }
    }

    // Unstaged section
    LinearLayout unstagedHeader = a.row();
    a.grow(
        unstagedHeader,
        a.pc.line(
            a.tr("未暂存  " + unstaged.size(), "Changes  " + unstaged.size()), 13, a.subtle, true));
    if (a.full() && !unstaged.isEmpty() && a.capabilities.supports(Capabilities.GIT_STAGE)) {
      unstagedHeader.addView(
          a.button(
              a.tr("全部暂存", "Stage all"),
              Color.TRANSPARENT,
              a.BLUE,
              () -> {
                JSONArray paths = pathsOf(unstaged);
                a.writeOptional(
                    Capabilities.GIT_STAGE,
                    obj("workspaceId", wid, "all", true, "paths", paths),
                    r -> reload.run());
              }));
    }
    a.gap(box, 14);
    a.fill(box, unstagedHeader);
    if (unstaged.isEmpty()) {
      a.label(box, a.tr("工作区干净", "Working tree clean"));
    } else {
      for (JSONObject f : unstaged) {
        String path = f.optString("path");
        String st = f.optString("status", "M");
        LinearLayout row = a.row();
        a.pad(row, 4, 8);
        int c = "D".equals(st) ? a.RED : a.waitColor;
        TextView badge = a.pc.center(st, 12, c, true);
        badge.setBackground(a.shape(a.pc.tint(c), 6));
        a.pad(badge, 6, 3);
        row.addView(badge);
        a.pc.gap(row, 8);
        TextView pathView = a.pc.line(path, 14, a.INK, false);
        pathView.setTypeface(Typeface.MONOSPACE);
        a.grow(row, pathView);
        if (a.full() && a.capabilities.supports(Capabilities.GIT_STAGE)) {
          row.addView(
              a.button(
                  a.tr("暂存", "Stage"),
                  a.TINT,
                  a.BLUE,
                  () ->
                      a.writeOptional(
                          Capabilities.GIT_STAGE,
                          obj("workspaceId", wid, "paths", new JSONArray().put(path)),
                          r -> reload.run())));
        }
        a.fill(box, row);
        a.pc.rule(box, 4);
      }
    }
  }

  private static List<JSONObject> extractChanges(JSONObject res, boolean wantStaged) {
    List<JSONObject> out = new ArrayList<>();
    JSONArray direct = res.optJSONArray(wantStaged ? "staged" : "unstaged");
    if (direct == null && !wantStaged) direct = res.optJSONArray("changes");
    if (direct != null) {
      for (int i = 0; i < direct.length(); i++) {
        JSONObject o = direct.optJSONObject(i);
        if (o != null) out.add(o);
        else {
          String p = direct.optString(i);
          if (!p.isEmpty()) out.add(obj("path", p, "status", "M"));
        }
      }
    }
    if (!wantStaged) {
      JSONArray untracked = res.optJSONArray("untracked");
      if (untracked != null) {
        for (int i = 0; i < untracked.length(); i++) {
          JSONObject o = untracked.optJSONObject(i);
          if (o != null) out.add(obj("path", o.optString("path"), "status", "?"));
          else {
            String p = untracked.optString(i);
            if (!p.isEmpty()) out.add(obj("path", p, "status", "?"));
          }
        }
      }
    }
    // Fallback if host uses a unified `files` array with `staged: bool`.
    if (out.isEmpty()) {
      JSONArray all = res.optJSONArray("files");
      if (all != null) {
        for (int i = 0; i < all.length(); i++) {
          JSONObject o = all.optJSONObject(i);
          if (o != null && o.optBoolean("staged") == wantStaged) out.add(o);
        }
      }
    }
    return out;
  }

  private static JSONArray pathsOf(List<JSONObject> list) {
    JSONArray arr = new JSONArray();
    for (JSONObject o : list) arr.put(o.optString("path"));
    return arr;
  }

  // Pull Request Viewer & Merge
  void openPr(String wid) {
    if (!a.capabilities.supports(Capabilities.PR_GET)) return;
    LinearLayout root = a.column();
    LinearLayout content = a.column();
    a.fill(root, content);

    Runnable[] reload = new Runnable[1];
    reload[0] =
        () -> {
          content.removeAllViews();
          a.label(content, a.tr("正在读取 PR 信息…", "Loading Pull Request…"));
          a.queryOptional(
              Capabilities.PR_GET,
              obj("workspaceId", wid),
              res -> renderPr(content, wid, res, reload[0]),
              null);
        };

    a.controls.sheet(a.name(wid) + " · PR", root);
    reload[0].run();
  }

  private void renderPr(LinearLayout box, String wid, JSONObject res, Runnable reload) {
    box.removeAllViews();
    boolean found =
        res.optBoolean("found", res.optInt("number", 0) > 0 || !res.optString("title").isEmpty());
    if (!found) {
      a.label(box, a.tr("当前分支暂无关联的 Pull Request", "No Pull Request found for this branch"));
      a.fill(box, a.button(a.tr("刷新", "Refresh"), a.well, a.BLUE, reload));
      return;
    }
    int number = res.optInt("number", 0);
    String title = res.optString("title");
    String state = res.optString("state", "OPEN").toUpperCase(Locale.ROOT);
    boolean draft = res.optBoolean("draft");
    String head = res.optString("head", res.optString("headBranch"));
    String base = res.optString("base", res.optString("baseBranch"));
    String author = res.optString("author");
    String body = res.optString("body", res.optString("description"));
    String url = res.optString("url");
    int additions = res.optInt("additions", 0);
    int deletions = res.optInt("deletions", 0);
    int changedFiles = res.optInt("changedFiles", 0);

    LinearLayout card = a.card(box);
    LinearLayout statusRow = a.row();
    int stateColor =
        "MERGED".equals(state)
            ? a.BLUE
            : "CLOSED".equals(state) ? a.RED : draft ? a.MUTED : a.GREEN;
    String stateLabel =
        draft
            ? a.tr("草稿", "Draft")
            : "MERGED".equals(state)
                ? a.tr("已合并", "Merged")
                : "CLOSED".equals(state) ? a.tr("已关闭", "Closed") : a.tr("开放中", "Open");
    TextView pill = a.pc.line(stateLabel, 12, stateColor, true);
    pill.setBackground(a.shape(a.pc.tint(stateColor), 12));
    a.pad(pill, 8, 4);
    statusRow.addView(pill);
    a.pc.gap(statusRow, 8);
    if (number > 0) statusRow.addView(a.pc.line("#" + number, 14, a.subtle, true));
    a.grow(statusRow, new Space(a));
    statusRow.addView(a.button(a.tr("刷新", "Refresh"), a.well, a.BLUE, reload));
    a.fill(card, statusRow);
    a.gap(card, 8);
    a.fill(card, a.text(title, 18, a.INK, true));
    a.gap(card, 6);
    if (!head.isEmpty() || !base.isEmpty()) {
      TextView branches = a.pc.line(head + " → " + base, 13, a.subtle, false);
      branches.setTypeface(Typeface.MONOSPACE);
      a.fill(card, branches);
    }
    StringBuilder stats = new StringBuilder();
    if (!author.isEmpty()) stats.append("@").append(author);
    if (changedFiles > 0 || additions > 0 || deletions > 0) {
      if (stats.length() > 0) stats.append(" · ");
      stats
          .append(changedFiles)
          .append(a.tr(" 个文件 ", " files "))
          .append("+")
          .append(additions)
          .append(" −")
          .append(deletions);
    }
    if (stats.length() > 0) a.label(card, stats.toString());

    LinearLayout actions = a.row();
    if (AppUpdater.isSafeHttpsUrl(url)) {
      actions.addView(
          a.button(
              a.tr("在浏览器打开", "Open in browser"),
              a.well,
              a.BLUE,
              () -> {
                try {
                  a.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
                } catch (Exception e) {
                  a.toast(a.tr("无法打开链接", "Cannot open link"));
                }
              }));
      a.pc.gap(actions, 8);
    }
    boolean canMerge =
        a.full()
            && "OPEN".equals(state)
            && !draft
            && a.capabilities.supports(Capabilities.PR_MERGE);
    if (canMerge) {
      actions.addView(
          a.button(
              a.tr("合并 PR", "Merge PR"),
              a.BLUE,
              a.WHITE,
              () ->
                  a.controls.select(
                      a.tr("选择合并方式", "Merge method"),
                      Arrays.asList(
                          a.tr("合并提交 (Merge)", "Create a merge commit"),
                          a.tr("压缩合并 (Squash)", "Squash and merge"),
                          a.tr("变基合并 (Rebase)", "Rebase and merge")),
                      idx -> {
                        String method = idx == 1 ? "squash" : idx == 2 ? "rebase" : "merge";
                        a.controls.confirm(
                            a.tr("确认合并 PR #" + number + "？", "Merge PR #" + number + "?"),
                            title + " (" + method + ")",
                            () ->
                                a.writeOptional(
                                    Capabilities.PR_MERGE,
                                    obj(
                                        "workspaceId",
                                        wid,
                                        "number",
                                        number,
                                        "method",
                                        method),
                                    r -> {
                                      a.toast(a.tr("PR 已合并", "PR merged"));
                                      reload.run();
                                    }));
                      })));
    }
    if (actions.getChildCount() > 0) {
      a.gap(card, 8);
      a.fill(card, actions);
    }

    if (!body.isEmpty()) {
      a.pc.section(box, a.tr("说明", "Description"));
      LinearLayout descCard = a.card(box);
      a.reader.prose(descCard, body);
    }

    List<JSONObject> checks = rows(res, "checks");
    if (!checks.isEmpty()) {
      a.pc.section(box, a.tr("检查  " + checks.size(), "Checks  " + checks.size()));
      LinearLayout cCard = a.card(box);
      for (JSONObject c : checks) {
        String conclusion = c.optString("conclusion", c.optString("status", "")).toLowerCase(Locale.ROOT);
        int dotColor =
            conclusion.matches("success|pass|passed")
                ? a.GREEN
                : conclusion.matches("failure|failed|error|cancelled|timed_out")
                    ? a.RED
                    : a.waitColor;
        LinearLayout row = a.row();
        a.pad(row, 2, 6);
        row.addView(a.pc.line("●", 12, dotColor, true));
        a.pc.gap(row, 8);
        a.grow(row, a.pc.line(c.optString("name"), 14, a.INK, false));
        row.addView(a.pc.line(conclusion, 12, a.subtle, false));
        a.fill(cCard, row);
      }
    }

    List<JSONObject> reviews = rows(res, "reviews");
    if (!reviews.isEmpty()) {
      a.pc.section(box, a.tr("评审  " + reviews.size(), "Reviews  " + reviews.size()));
      LinearLayout rCard = a.card(box);
      for (JSONObject r : reviews) {
        a.fill(
            rCard,
            a.text(
                r.optString("author") + " · " + r.optString("state"),
                14,
                a.INK,
                true));
        if (!r.optString("body").isEmpty()) a.label(rCard, r.optString("body"));
      }
    }
  }
}
