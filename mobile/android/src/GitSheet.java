package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.graphics.Color;
import android.view.Gravity;
import android.widget.*;
import java.util.*;
import org.json.*;

// Stage, commit and push a project's changes, and read and merge its pull requests.
final class GitSheet {
  private final MainActivity a;
  private final String wid;
  private final LinearLayout box;
  private String message = "";

  GitSheet(MainActivity a, String wid) {
    this.a = a;
    this.wid = wid;
    box = a.column();
  }

  private void failed(String problem, Runnable again) {
    box.removeAllViews();
    a.label(box, problem);
    a.fill(box, a.button(tr("重试"), a.TINT, a.BLUE, again));
  }

  void openGit() {
    status();
    a.controls.page(a.name(wid) + " · Git", box, null);
  }

  private void status() {
    if (box.getChildCount() == 0) a.label(box, tr("正在读取…"));
    a.query(
        Capabilities.GIT_STATUS, obj("workspaceId", wid), this::git, p -> failed(p, this::status));
  }

  private void git(JSONObject s) {
    box.removeAllViews();
    String branch = s.optString("branch");
    boolean full = a.full();
    LinearLayout top = a.card(box), head = a.row();
    head.addView(a.pc.icon(R.drawable.ic_git, 22, a.BLUE));
    a.pc.gap(head, 8);
    a.grow(head, a.pc.line(branch.isEmpty() ? tr("未在分支上") : branch, 17, a.INK, true));
    head.addView(a.button(tr("刷新"), a.well, a.BLUE, this::status));
    a.fill(top, head);
    if (full && !branch.isEmpty()) {
      a.gap(top, 8);
      a.fill(
          top,
          a.button(
              tr("推送到 origin"),
              a.TINT,
              a.BLUE,
              () ->
                  a.controls.confirm(
                      tr("推送到 origin/%s？", branch),
                      tr("普通推送，不会强制覆盖远端。"),
                      () ->
                          a.write(
                              Capabilities.GIT_PUSH,
                              obj("workspaceId", wid, "head", branch, "confirmed", true),
                              r -> done(tr("已推送"))))));
    }
    List<JSONObject> staged = new ArrayList<>(), unstaged = new ArrayList<>();
    for (JSONObject f : rows(s, "files")) {
      if (Rules.staged(f.optString("status"))) staged.add(f);
      if (Rules.unstaged(f.optString("status"))) unstaged.add(f);
    }
    a.pc.section(box, tr("未暂存") + "  " + unstaged.size());
    if (unstaged.isEmpty()) a.label(box, tr("没有未暂存的改动"));
    for (JSONObject f : unstaged) file(f, full ? tr("暂存") : "", Capabilities.GIT_STAGE);
    if (full && unstaged.size() > 1)
      a.fill(
          box,
          a.button(
              unstaged.size() > Rules.MAX_STAGE ? tr("暂存前 %d 个", Rules.MAX_STAGE) : tr("全部暂存"),
              a.TINT,
              a.BLUE,
              () -> change(Capabilities.GIT_STAGE, unstaged)));
    a.pc.section(box, tr("已暂存") + "  " + staged.size());
    if (staged.isEmpty()) a.label(box, tr("没有已暂存的改动"));
    boolean back = full && a.offers(Capabilities.GIT_UNSTAGE, wid);
    for (JSONObject f : staged) file(f, back ? tr("取消暂存") : "", Capabilities.GIT_UNSTAGE);
    // The computer checks the commit against this, so nothing unseen goes in.
    if (!full || staged.isEmpty() || s.optString("revision").isEmpty()) return;
    a.gap(box, 10);
    EditText text = a.editor(tr("提交说明"));
    text.setText(message);
    a.pc.watch(text, m -> message = m);
    a.fill(box, text);
    a.gap(box, 8);
    a.fill(
        box,
        a.button(
            tr("提交已暂存的 %d 个文件", staged.size()),
            a.BLUE,
            a.WHITE,
            () -> {
              if (message.trim().isEmpty()) a.toast(tr("请填写提交说明"));
              else commit(s);
            }));
  }

  // Show what changed rather than only have the computer refuse.
  private void commit(JSONObject shown) {
    a.query(
        Capabilities.GIT_STATUS,
        obj("workspaceId", wid),
        now -> {
          if (!Rules.stagedKey(now).equals(Rules.stagedKey(shown))) {
            git(now);
            a.toast(tr("电脑上的暂存内容或分支变了，请看过再提交"));
            return;
          }
          a.write(
              Capabilities.GIT_COMMIT,
              obj(
                  "workspaceId",
                  wid,
                  "message",
                  message.trim(),
                  "branch",
                  shown.optString("branch"),
                  "revision",
                  shown.optString("revision")),
              r -> {
                message = "";
                done(tr("已提交"));
              });
        });
  }

  private void file(JSONObject f, String label, String method) {
    String path = f.optString("path"), state = f.optString("status");
    LinearLayout row = a.row(), text = a.column();
    a.pad(row, 2, 7);
    int slash = path.lastIndexOf('/');
    a.fill(text, a.pc.line(path.substring(slash + 1), 15, a.INK, true));
    String kind =
        Rules.conflicted(state)
            ? tr("有冲突")
            : state.equals("??")
                ? tr("新文件")
                : state.indexOf('D') >= 0
                    ? tr("删除")
                    : state.indexOf('A') >= 0 ? tr("新增") : tr("修改");
    a.fill(
        text,
        a.pc.line(kind + (slash > 0 ? " · " + path.substring(0, slash) : ""), 12, a.subtle, false));
    a.grow(row, text);
    if (!label.isEmpty()) {
      TextView b =
          a.button(
              label, Color.TRANSPARENT, a.BLUE, () -> change(method, Collections.singletonList(f)));
      b.setContentDescription(label + " " + path);
      row.addView(b);
    }
    a.fill(box, row);
    a.pc.rule(box, 0);
  }

  private void change(String method, List<JSONObject> files) {
    JSONArray paths = new JSONArray();
    for (JSONObject f : files) if (paths.length() < Rules.MAX_STAGE) paths.put(f.optString("path"));
    a.write(
        method,
        obj("workspaceId", wid, "paths", paths),
        r -> done(method.equals(Capabilities.GIT_STAGE) ? tr("已暂存") : tr("已取消暂存")));
  }

  private void done(String what) {
    a.toast(what);
    status();
  }

  void openPRs() {
    pulls();
    a.controls.page(a.name(wid) + " · PR", box, null);
  }

  private void pulls() {
    if (box.getChildCount() == 0) a.label(box, tr("正在读取…"));
    a.query(
        Capabilities.PR_LIST,
        obj("workspaceId", wid),
        r -> {
          box.removeAllViews();
          List<JSONObject> prs = rows(r, "prs");
          if (prs.isEmpty()) a.label(box, tr("没有打开的 PR"));
          for (JSONObject pr : prs) {
            a.pc.listRow(
                box,
                a.pc.icon(R.drawable.ic_git, 24, pr.optBoolean("isDraft") ? a.subtle : a.GREEN),
                "#" + pr.optInt("number") + " " + pr.optString("title"),
                route(pr),
                pr.optBoolean("isDraft") ? tr("草稿") : "",
                "",
                false,
                () -> pull(pr, r.optBoolean("checksBase")));
            a.pc.rule(box, 36);
          }
          a.gap(box, 8);
          a.fill(box, a.button(tr("刷新"), a.well, a.BLUE, this::pulls));
        },
        p -> failed(p, this::pulls));
  }

  private static String route(JSONObject pr) {
    return pr.optString("headRefName") + " → " + pr.optString("baseRefName");
  }

  private static String checks(JSONObject pr) {
    String review =
        pr.optString("reviewDecision").equals("APPROVED")
            ? tr("审查已通过")
            : pr.optString("reviewDecision").equals("CHANGES_REQUESTED")
                ? tr("审查要求修改")
                : pr.optString("reviewDecision").equals("REVIEW_REQUIRED") ? tr("等待审查") : "";
    String merge =
        pr.optString("mergeable").equals("CONFLICTING")
            ? tr("与目标分支有冲突")
            : pr.optString("mergeable").equals("MERGEABLE") ? tr("没有冲突") : "";
    return review + (review.isEmpty() || merge.isEmpty() ? "" : " · ") + merge;
  }

  private void pull(JSONObject pr, boolean checksBase) {
    LinearLayout v = a.column();
    TextView title = a.text(pr.optString("title"), 20, a.INK, true);
    a.fill(v, title);
    a.label(v, route(pr));
    if (pr.optBoolean("isDraft")) a.label(v, tr("草稿"));
    if (!checks(pr).isEmpty()) a.label(v, checks(pr));
    LinearLayout actions = a.row();
    actions.setGravity(Gravity.START);
    actions.addView(
        a.button(tr("在浏览器中查看"), a.well, a.BLUE, () -> a.diagnostics.open(pr.optString("url"))));
    if (a.full()
        && checksBase
        && !pr.optBoolean("isDraft")
        && !pr.optString("mergeable").equals("CONFLICTING")) {
      a.pc.gap(actions, 8);
      actions.addView(a.button(tr("合并…"), a.TINT, a.BLUE, () -> merge(pr)));
    }
    a.fill(v, actions);
    a.gap(v, 12);
    a.reader.prose(v, pr.optString("body").isEmpty() ? tr("没有说明") : pr.optString("body"));
    a.controls.page("#" + pr.optInt("number"), v, null);
  }

  private void merge(JSONObject pr) {
    List<String> names = Arrays.asList(tr("合并提交"), tr("压缩合并"), tr("变基合并"));
    String[] kinds = {"merge", "squash", "rebase"};
    a.controls.select(
        tr("合并方式"),
        names,
        i ->
            a.controls.confirm(
                tr("合并 #%d？", pr.optInt("number")),
                pr.optString("title")
                    + "\n"
                    + route(pr)
                    + "\n"
                    + names.get(i)
                    + " · "
                    + pr.optString("headRefOid")
                        .substring(0, Math.min(8, pr.optString("headRefOid").length()))
                    + "\n"
                    + tr("合并后无法在手机上撤销。"),
                () -> confirmed(pr, kinds[i])));
  }

  // The computer checks the source commit and the target branch once more.
  private void confirmed(JSONObject pr, String kind) {
    a.query(
        Capabilities.PR_LIST,
        obj("workspaceId", wid),
        r -> {
          if (!Rules.samePR(pr, r.optJSONArray("prs"))) {
            a.controls.close();
            a.toast(tr("PR 有新变化，没有合并。请重新打开查看"));
            return;
          }
          a.write(
              Capabilities.PR_MERGE,
              obj(
                  "workspaceId",
                  wid,
                  "number",
                  pr.optInt("number"),
                  "head",
                  pr.optString("headRefOid"),
                  "base",
                  pr.optString("baseRefName"),
                  "strategy",
                  kind,
                  "confirmed",
                  true),
              done -> {
                a.controls.close();
                a.toast(tr("已合并 #%d", pr.optInt("number")));
              });
        });
  }
}
