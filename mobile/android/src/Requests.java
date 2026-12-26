package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.rows;
import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.AlertDialog;
import android.graphics.Typeface;
import android.widget.*;
import java.util.*;
import org.json.*;

// The cards of what waits for the person: approvals and questions, in the open
// conversation or all of them on the list of things to do.
final class Requests {
  private static final String[] FIELDS = {"pendingApprovals", "pendingQuestions"};
  private final MainActivity a;
  private AlertDialog dialog;

  Requests(MainActivity a) {
    this.a = a;
  }

  void close() {
    if (dialog != null) dialog.dismiss();
    dialog = null;
  }

  private static boolean of(JSONObject pending, String wid, String sid) {
    JSONObject req = pending.optJSONObject("request");
    return req != null
        && pending.optString("workspaceId").equals(wid)
        && req.optString("sessionId").equals(sid);
  }

  // What the cards of one conversation show.
  String print(String wid, String sid) {
    StringBuilder all = new StringBuilder();
    for (String field : FIELDS)
      for (JSONObject p : rows(a.state, field)) if (of(p, wid, sid)) all.append(field).append(p);
    return Rows.print(all.toString());
  }

  void show(LinearLayout target) {
    show(target, null);
  }

  void show(LinearLayout target, String bot) {
    for (String field : FIELDS) {
      boolean approval = field.equals(FIELDS[0]);
      List<JSONObject> list = rows(a.state, field);
      if (bot == null && a.session == null && !list.isEmpty())
        a.pc.section(target, (approval ? tr("审批  ") : tr("要你回答  ")) + list.size());
      for (JSONObject pending : list) {
        JSONObject req = pending.optJSONObject("request");
        if (req == null) continue;
        if (bot != null) {
          if (!RuntimeNames.ownsRequest(a.state, bot, pending)) continue;
        } else if (a.session != null && !of(pending, a.project, a.session)) continue;
        LinearLayout box = a.card(target);
        box.setBackground(a.shape(a.pc.tint(a.waitColor), 18));
        head(box, pending.optString("workspaceId"), req, approval, bot);
        a.gap(box, 7);
        if (approval) approval(box, req);
        else question(box, req);
      }
    }
  }

  private void head(LinearLayout box, String wid, JSONObject req, boolean approval, String bot) {
    String sid = req.optString("sessionId"), tool = req.optString("toolName", tr("操作"));
    LinearLayout head = a.row();
    String verb = tool.equals("bash") || tool.equals("shell") ? tr("运行命令") : tr("执行 ") + tool;
    boolean butler = RuntimeNames.BUTLER_BOT.equals(bot);
    String agent = butler ? a.pc.indexName() : a.pc.agentName(a.pc.agent(wid, sid));
    TextView title =
        a.text(
            approval ? tr("等你确认 · %s 想%s", agent, verb) : tr("等你回答"),
            15,
            a.INK,
            true);
    head.addView(a.pc.icon(R.drawable.ic_diamond, 12, a.waitColor));
    a.pc.gap(head, 6);
    a.pc.heading(title);
    a.grow(head, title);
    if (a.session == null && !butler) {
      String name = a.name(wid), caption = name;
      for (JSONObject task : a.tasks(wid))
        if (sid.equals(task.optString("id"))) caption = task.optString("title", name);
      String opened = caption;
      TextView which = a.pc.line(name + " 〉", 12, a.subtle, false);
      which.setContentDescription(name);
      which.setMaxWidth(a.dp(94));
      head.addView(which);
      head.setMinimumHeight(a.dp(48));
      a.action(head, 0, () -> {
        if (bot != null) a.controls.close();
        a.openSession(wid, sid, opened);
      });
    }
    a.fill(box, head);
  }

  private void approval(LinearLayout box, JSONObject req) {
    String id = req.optString("requestId"), reason = req.optString("reason");
    // The command after the colon has a box of its own.
    String command = AlertPlan.command(reason);
    a.label(box, command.isEmpty() ? reason : AlertPlan.before(reason));
    if (!command.isEmpty()) {
      TextView shown = a.text(command, 14, a.INK, false);
      shown.setTypeface(Typeface.MONOSPACE);
      a.pad(shown, 10, 9);
      shown.setBackground(a.shape(a.WHITE, 8));
      shown.setTextIsSelectable(true);
      a.fill(box, shown);
    }
    a.gap(box, 12);
    if (!a.full()) return;
    LinearLayout actions = a.row();
    a.grow(
        actions, a.button(tr("拒绝"), a.pc.tint(a.subtle), a.INK, () -> answer(id, "rejected")));
    a.pc.gap(actions, 8);
    // The whole command is on the card: one tap. Otherwise say that it is not.
    a.grow(
        actions,
        a.button(
            tr("允许一次"),
            a.BLUE,
            a.WHITE,
            () -> {
              if (AlertPlan.whole(req)) answer(id, "allowed-once");
              else
                a.controls.show(
                    new AlertDialog.Builder(a)
                        .setTitle(tr("允许一次 · ") + req.optString("toolName", tr("操作")))
                        .setMessage(reason + "\n\n" + tr("这里没有显示完整的命令，请先在电脑上核对。"))
                        .setNegativeButton(tr("取消"), null)
                        .setPositiveButton(tr("允许一次"), (d, w) -> answer(id, "allowed-once")));
            }));
    a.fill(box, actions);
  }

  private void answer(String id, String outcome) {
    a.write(
        "approval.answer",
        obj("requestId", id, "outcome", outcome),
        result -> a.toast(tr("已提交审批结果")));
  }

  private void question(LinearLayout box, JSONObject req) {
    String id = req.optString("requestId");
    List<JSONObject> questions = rows(req, "questions");
    for (JSONObject q : questions) a.fill(box, a.text(q.optString("question"), 16, a.INK, true));
    if (!a.full() || questions.isEmpty()) return;
    JSONObject q = questions.get(0);
    boolean simple =
        questions.size() == 1
            && !q.optBoolean("multiSelect")
            && q.optString("detail").isEmpty()
            && !rows(q, "options").isEmpty();
    if (simple)
      for (JSONObject option : rows(q, "options")) {
        String label = option.optString("label");
        LinearLayout choice = a.column();
        choice.setGravity(android.view.Gravity.CENTER_VERTICAL);
        choice.setMinimumHeight(a.dp(48));
        a.action(
            choice,
            a.WHITE,
            () -> {
              JSONObject answer =
                  obj("id", q.optString("id"), "selected", new JSONArray().put(label), "custom", "");
              a.write(
                  "question.answer",
                  obj("requestId", id, "answers", new JSONArray().put(answer)),
                  r -> a.toast(tr("已提交回答")));
            });
        a.pad(choice, 11, 8);
        a.fill(choice, a.text(label, 15, a.INK, true));
        if (!option.optString("description").isEmpty())
          a.fill(choice, a.text(option.optString("description"), 13, a.subtle, false));
        a.gap(box, 6);
        a.fill(box, choice);
      }
    a.fill(
        box,
        a.button(simple ? tr("其他回答…") : tr("回答问题"), 0, a.MUTED, () -> form(id, questions)));
  }

  private void form(String id, List<JSONObject> questions) {
    ScrollView list = new ScrollView(a);
    LinearLayout form = a.column();
    a.pad(form, 18, 14);
    list.addView(form);
    List<EditText> custom = new ArrayList<>();
    List<List<CheckBox>> options = new ArrayList<>();
    for (JSONObject q : questions) {
      TextView asked = a.text(q.optString("question"), 17, a.INK, true);
      a.pc.heading(asked);
      a.fill(form, asked);
      if (!q.optString("detail").isEmpty()) a.reader.prose(form, q.optString("detail"));
      List<CheckBox> choices = new ArrayList<>();
      options.add(choices);
      for (JSONObject option : rows(q, "options")) {
        CheckBox box = new CheckBox(a);
        box.setText(option.optString("label"));
        box.setMinHeight(a.dp(48));
        choices.add(box);
        a.fill(form, box);
        if (!option.optString("description").isEmpty())
          a.label(form, option.optString("description"));
        if (!q.optBoolean("multiSelect"))
          box.setOnCheckedChangeListener(
              (b, checked) -> {
                if (checked) for (CheckBox other : choices) if (other != b) other.setChecked(false);
              });
      }
      EditText e = a.editor(tr("填写回答"));
      custom.add(e);
      a.fill(form, e);
      a.gap(form, 14);
    }
    AlertDialog current =
        new AlertDialog.Builder(a)
            .setTitle(tr("回答问题"))
            .setView(list)
            .setNegativeButton(tr("取消"), null)
            .setPositiveButton(tr("提交"), null)
            .show();
    dialog = current;
    current.setOnDismissListener(
        d -> {
          if (dialog == current) dialog = null;
        });
    current
        .getButton(AlertDialog.BUTTON_POSITIVE)
        .setOnClickListener(
            v -> {
              JSONArray answers = answers(questions, options, custom);
              if (answers == null) {
                a.toast(tr("请回答每个问题"));
                return;
              }
              a.write(
                  "question.answer",
                  obj("requestId", id, "answers", answers),
                  res -> {
                    current.dismiss();
                    a.toast(tr("已提交回答"));
                  });
            });
  }

  // Null while one has no answer.
  private static JSONArray answers(
      List<JSONObject> questions, List<List<CheckBox>> options, List<EditText> custom) {
    JSONArray answers = new JSONArray();
    for (int i = 0; i < questions.size(); i++) {
      JSONArray selected = new JSONArray();
      for (CheckBox box : options.get(i)) if (box.isChecked()) selected.put(box.getText().toString());
      String own = custom.get(i).getText().toString().trim();
      if (selected.length() == 0 && own.isEmpty()) return null;
      answers.put(
          obj("id", questions.get(i).optString("id"), "selected", selected, "custom", own));
    }
    return answers;
  }
}
