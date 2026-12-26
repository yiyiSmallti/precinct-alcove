package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.MainActivity.*;
import static cloud.precinct.alcovego.Strings.tr;

import android.graphics.*;
import android.graphics.drawable.*;
import android.text.*;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.time.*;
import java.util.*;
import java.util.function.*;
import org.json.*;

// Layout and colors follow mobile/ios/AlcoveMobile/{Theme,MainTabs,Agents}.swift.
final class Design {
  final MainActivity a;

  Design(MainActivity a) {
    this.a = a;
  }

  int dp(int n) {
    return a.dp(n);
  }

  int tint(int fg) {
    int bg = a.WHITE;
    float t = a.dark ? .18f : .1f;
    return Color.rgb(
        (int) (Color.red(fg) * t + Color.red(bg) * (1 - t)),
        (int) (Color.green(fg) * t + Color.green(bg) * (1 - t)),
        (int) (Color.blue(fg) * t + Color.blue(bg) * (1 - t)));
  }

  GradientDrawable surface(int color, int radius) {
    GradientDrawable bg = a.shape(color, radius);
    bg.setStroke(1, a.line);
    return bg;
  }

  void pill(View v, Runnable action) {
    a.action(v, Color.TRANSPARENT, action);
    v.setBackground(
        new RippleDrawable(
            android.content.res.ColorStateList.valueOf(a.TINT), surface(a.raised, 32), null));
    v.setElevation(dp(2));
  }

  void gap(LinearLayout box, int n) {
    box.addView(new Space(a), dp(n), 1);
  }

  // For a screen reader: a title to jump to, what a control is at, and what is
  // only there to be seen.
  void heading(TextView v) {
    if (android.os.Build.VERSION.SDK_INT >= 28) v.setAccessibilityHeading(true);
  }

  void state(TextView v, String state) {
    if (android.os.Build.VERSION.SDK_INT >= 30) v.setStateDescription(state);
    else v.setContentDescription(v.getText() + ", " + state);
  }

  <T extends View> T quiet(T v) {
    v.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
    return v;
  }

  void rule(LinearLayout box, int start) {
    View line = quiet(new View(a));
    line.setBackgroundColor(a.line);
    LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-1, 1);
    lp.leftMargin = dp(start);
    box.addView(line, lp);
  }

  TextView line(String title, int sp, int color, boolean bold) {
    TextView label = a.text(title, sp, color, bold);
    label.setSingleLine();
    label.setEllipsize(TextUtils.TruncateAt.END);
    return label;
  }

  TextView center(String title, int sp, int color, boolean bold) {
    TextView label = line(title, sp, color, bold);
    label.setGravity(Gravity.CENTER);
    return label;
  }

  String indexName() {
    return RuntimeNames.indexName();
  }

  ImageView icon(int id, int size, int color) {
    ImageView v = quiet(new ImageView(a));
    v.setImageResource(id);
    v.setColorFilter(color);
    v.setScaleType(ImageView.ScaleType.FIT_CENTER);
    v.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
    return v;
  }

  ImageView control(int id, String label, int color, Runnable action) {
    ImageView v = icon(id, 48, color);
    a.pad(v, 13, 13);
    v.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_YES);
    v.setContentDescription(label);
    v.setAccessibilityDelegate(
        new View.AccessibilityDelegate() {
          public void onInitializeAccessibilityNodeInfo(
              View view, android.view.accessibility.AccessibilityNodeInfo info) {
            super.onInitializeAccessibilityNodeInfo(view, info);
            info.setClassName(Button.class.getName());
          }
        });
    a.action(v, Color.TRANSPARENT, action);
    return v;
  }

  ImageView circle(int id, String label, Runnable action) {
    ImageView v = control(id, label, a.MUTED, action);
    pill(v, action);
    return v;
  }

  final Map<String, Bitmap> logos = new HashMap<>();

  static String key(String kind) {
    return RuntimeNames.key(kind);
  }

  String agentName(String kind) {
    String k = key(kind);
    String title = null;
    if (!k.equals("index") && !k.equals("shell") && !k.equals("terminal"))
      for (JSONObject r : rows(a.state, "availableRuntimes"))
        if (key(r.optString("kind")).equals(k)) {
          title = r.optString("title", kind);
          break;
        }
    return RuntimeNames.runtimeName(kind, title);
  }

  String initial(String name) {
    return name.isEmpty()
        ? "?"
        : name.substring(0, name.offsetByCodePoints(0, 1)).toUpperCase(Locale.ROOT);
  }

  // Index's own portrait, for her contact row, settings card and brand spots.
  View indexAvatar(int size) {
    Bitmap logo = logos.get("index");
    if (logo == null) {
      try (InputStream src = a.getAssets().open("agents/index.png")) {
        logo = BitmapFactory.decodeStream(src);
        if (logo != null) logos.put("index", logo);
      } catch (IOException ignored) {
      }
    }
    View v;
    if (logo != null) {
      ImageView pic = new ImageView(a);
      pic.setScaleType(ImageView.ScaleType.CENTER_CROP);
      pic.setImageBitmap(logo);
      pic.setBackground(a.shape(Color.WHITE, size));
      pic.setClipToOutline(true);
      v = pic;
    } else {
      v = center(indexName().substring(0, 1).toUpperCase(Locale.ROOT), size * 2 / 5, a.MUTED, true);
      v.setBackground(a.shape(a.well, size / 4));
    }
    v.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
    return quiet(v);
  }

  View avatar(String kind, int size) {
    String k = key(kind);
    View v;
    if (k.equals("index")) {
      // The built-in executor as an executor: a neutral mark, not Index's face.
      FrameLayout f = new FrameLayout(a);
      f.setBackground(a.shape(a.well, size / 4));
      int mark = size * 3 / 5;
      f.addView(icon(R.drawable.ic_person, mark, a.MUTED),
                new FrameLayout.LayoutParams(dp(mark), dp(mark), Gravity.CENTER));
      v = f;
    } else if (k.equals("shell") || k.equals("terminal")) {
      v = icon(R.drawable.ic_terminal, size, 0xffe3e9ec);
      a.pad(v, size / 4, size / 4);
      v.setBackground(a.shape(0xff121a1f, size / 4));
    } else {
      if (k.matches("[a-z0-9_-]{1,40}") && !logos.containsKey(k)) {
        try (InputStream src = a.getAssets().open("agents/" + k + ".png")) {
          logos.put(k, BitmapFactory.decodeStream(src));
        } catch (IOException ignored) {
        }
      }
      if (logos.get(k) != null) {
        ImageView pic = new ImageView(a);
        pic.setScaleType(ImageView.ScaleType.CENTER_CROP);
        pic.setImageBitmap(logos.get(k));
        pic.setBackground(a.shape(Color.WHITE, size / 4));
        pic.setClipToOutline(true);
        v = pic;
      } else {
        v = center(initial(kind), size * 2 / 5, a.MUTED, true);
        v.setBackground(a.shape(a.well, size / 4));
      }
    }
    v.setLayoutParams(new LinearLayout.LayoutParams(dp(size), dp(size)));
    return quiet(v);
  }

  View project(String wid, String agent) {
    boolean home = wid.equals(a.state.optString("scratchId"));
    FrameLayout f = new FrameLayout(a);
    View base =
        home
            ? icon(R.drawable.ic_home, 46, a.MUTED)
            : center(initial(a.name(wid)), 20, a.MUTED, true);
    if (home) a.pad(base, 12, 12);
    base.setBackground(a.shape(a.well, 12));
    f.addView(base, dp(46), dp(46));
    if (agent != null)
      f.addView(
          avatar(agent, 18),
          new FrameLayout.LayoutParams(dp(18), dp(18), Gravity.END | Gravity.BOTTOM));
    f.setLayoutParams(new LinearLayout.LayoutParams(dp(48), dp(48)));
    return quiet(f);
  }

  String time(String date) {
    try {
      long min = Math.max(0, Duration.between(Instant.parse(date), Instant.now()).toMinutes());
      return Strings.ago(min);
    } catch (Exception e) {
      return "";
    }
  }

  void banner() {
    LinearLayout row = a.row();
    row.setGravity(Gravity.CENTER);
    a.pad(row, 5, 5);
    row.setBackgroundColor(tint(a.waitColor));
    row.addView(icon(R.drawable.ic_desktop, 15, a.MUTED));
    gap(row, 6);
    row.addView(line(tr("演示模式 · 本机模拟，没有连接真实电脑"), 12, a.MUTED, true));
    a.fill(a.root, row);
  }

  private int lastFilter;

  void conversationFilter(LinearLayout box, boolean recent, Consumer<Boolean> change) {
    FrameLayout track = new FrameLayout(a);
    track.setBackground(a.shape(a.well, 26));
    a.pad(track, 4, 4);
    LinearLayout backdrop = a.row(), controls = a.row();
    track.addView(backdrop, -1, -1);
    track.addView(controls, -1, -2);
    for (int i = 0; i < 2; i++) {
      boolean value = i == 1;
      boolean selected = recent == value;
      View highlight = new View(a);
      if (selected) {
        highlight.setBackground(a.shape(a.raised, 22));
        MobileEffects.slide(highlight, lastFilter, i);
        lastFilter = i;
      }
      backdrop.addView(highlight, new LinearLayout.LayoutParams(0, -1, 1));
      TextView label = center(value ? tr("最近会话") : tr("按助手"), 14, selected ? a.BLUE : a.INK, true);
      label.setSelected(selected);
      label.setMinHeight(dp(48));
      a.action(label, Color.TRANSPARENT, () -> { if (!selected) change.accept(value); });
      a.grow(controls, label);
    }
    a.fill(box, track);
  }

  void segment(LinearLayout box, String[] names, int selected, IntConsumer onSelect) {
    LinearLayout seg = a.row();
    seg.setBackground(a.shape(a.dark ? a.line : 0xffe9ebec, 22));
    a.pad(seg, 2, 2);
    for (int i = 0; i < names.length; i++) {
      int j = i;
      TextView t = center(names[i], 13, a.INK, i == selected);
      t.setMinHeight(dp(48));
      a.action(t, Color.TRANSPARENT, () -> onSelect.accept(j));
      if (i == selected) t.setBackground(a.shape(a.dark ? 0xff424b51 : Color.WHITE, 20));
      t.setSelected(i == selected);
      a.grow(seg, t);
    }
    a.fill(box, seg);
  }

  void navigation(int pending) {
    LinearLayout nav = a.row();
    a.pad(nav, 5, 5);
    nav.setElevation(dp(2));
    nav.setBackground(surface(a.raised, 40));
    int[] icons = {R.drawable.ic_chat, R.drawable.ic_folder, R.drawable.ic_tray};
    for (int i = 0; i < 3; i++) {
      int j = i;
      boolean selected = a.tab == i;
      int color = selected ? a.BLUE : a.INK;
      FrameLayout cell = new FrameLayout(a);
      LinearLayout b = a.column();
      b.setGravity(Gravity.CENTER);
      b.addView(icon(icons[i], 26, color));
      b.addView(center(tr(TABS[i]), 11, color, true));
      a.pad(b, 0, 5);
      cell.addView(b, new FrameLayout.LayoutParams(-1, -2, Gravity.CENTER));
      if (i == 2 && pending > 0) {
        TextView count = center(pending > 99 ? "99+" : "" + pending, 12, Color.WHITE, true);
        count.setMinWidth(dp(20));
        a.pad(count, 4, 0);
        count.setBackground(a.shape(0xffe33532, 14));
        FrameLayout.LayoutParams p =
            new FrameLayout.LayoutParams(-2, dp(20), Gravity.CENTER_HORIZONTAL | Gravity.TOP);
        count.setTranslationX(dp(19));
        cell.addView(count, p);
      }
      a.action(
          cell,
          Color.TRANSPARENT,
          () -> {
            if (a.tab == j) a.scroll.smoothScrollTo(0, 0);
            else a.switchTab(j);
          });
      cell.setSelected(selected);
      if (selected) cell.setBackground(a.shape(a.dark ? a.line : 0xffeaebec, 32));
      cell.setContentDescription(tr(TABS[i]) + (i == 2 && pending > 0 ? " " + pending : ""));
      cell.setMinimumHeight(dp(52));
      nav.addView(cell, new LinearLayout.LayoutParams(0, -2, 1));
    }
    FrameLayout outer = new FrameLayout(a);
    FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(dp(272), -2, Gravity.CENTER);
    lp.setMargins(dp(6), dp(6), dp(6), dp(8));
    outer.addView(nav, lp);
    a.fill(a.bottom, outer);
  }

  void waiting(int pending) {
    LinearLayout row = a.row();
    a.pad(row, 14, 0);
    row.setMinimumHeight(dp(58));
    a.action(
        row,
        a.well,
        () -> {
          a.workspace.group = 0;
          a.switchTab(2);
        });
    row.setBackground(surface(tint(a.waitColor), 18));
    row.addView(icon(R.drawable.ic_tray, 23, a.waitColor));
    gap(row, 10);
    a.grow(row, line(tr("%d 件事等你处理", pending), 15, a.INK, true));
    row.addView(line(tr("去待办"), 13, a.waitColor, true));
    gap(row, 5);
    row.addView(icon(R.drawable.ic_chevron, 14, a.subtle));
    a.fill(a.body, row);
    a.gap(a.body, 12);
  }

  TextView badge(String label) {
    TextView t = line("◆  " + label, 11, a.waitColor, true);
    t.setContentDescription(label);
    a.pad(t, 8, 3);
    t.setBackground(a.shape(tint(a.waitColor), 14));
    return t;
  }

  void section(LinearLayout v, String label) {
    TextView title = line(label, 13, a.subtle, true);
    title.setPadding(0, dp(18), 0, dp(8));
    heading(title);
    a.fill(v, title);
  }

  LinearLayout listRow(
      LinearLayout box,
      View icon,
      String title,
      String detail,
      String time,
      String badge,
      boolean running,
      Runnable onClick) {
    LinearLayout row = a.row();
    row.setMinimumHeight(dp(66));
    a.pad(row, 0, 10);
    row.addView(icon);
    gap(row, 12);
    LinearLayout text = a.column();
    text.addView(line(title, 17, a.INK, true));
    a.gap(text, 4);
    if (!detail.isEmpty()) text.addView(line(detail, 15, a.subtle, false));
    a.grow(row, text);
    gap(row, 6);
    LinearLayout end = a.column();
    end.setGravity(Gravity.END);
    if (running || !time.isEmpty()) {
      TextView when = line(running ? tr("进行中") : time, 12, running ? a.BLUE : a.subtle, false);
      end.addView(time.contains("〉") && !running ? quiet(when) : when, -2, -2);
    }
    if (running && badge.isEmpty()) {
      a.gap(end, 4);
      end.addView(new Orb(a, Orb.WORKING, a.dark), dp(16), dp(16));
    }
    if (!badge.isEmpty()) {
      a.gap(end, 4);
      end.addView(badge(badge), -2, -2);
    }
    row.addView(end, -2, -2);
    a.action(row, Color.TRANSPARENT, onClick);
    a.fill(box, row);
    return row;
  }

  void search(String hint, Consumer<String> update) {
    EditText e = a.editor(hint);
    e.setSingleLine();
    e.setTextSize(15);
    e.setBackground(a.shape(a.well, 24));
    Drawable d = a.getDrawable(R.drawable.ic_search);
    d.setTint(a.subtle);
    e.setCompoundDrawablesWithIntrinsicBounds(d, null, null, null);
    e.setCompoundDrawablePadding(dp(8));
    watch(e, update);
    a.fill(a.body, e);
    a.gap(a.body, 10);
    a.scroll.post(
        () -> {
          e.requestFocus();
          a.getSystemService(android.view.inputmethod.InputMethodManager.class).showSoftInput(e, 0);
        });
  }

  void watch(EditText e, Consumer<String> changed) {
    e.addTextChangedListener(
        new TextWatcher() {
          public void beforeTextChanged(CharSequence s, int start, int count, int after) {}

          public void onTextChanged(CharSequence s, int start, int before, int count) {
            changed.accept(s.toString());
          }

          public void afterTextChanged(Editable e) {}
        });
  }

  void stats(LinearLayout box, int[] amounts, int[] colors, String[] names) {
    LinearLayout track = a.row(), legend = a.row();
    a.gap(box, 12);
    for (int i = 0; i < amounts.length; i++) {
      if (amounts[i] == 0) continue;
      if (track.getChildCount() > 0) {
        gap(track, 2);
        gap(legend, 7);
      }
      View band = new View(a);
      band.setBackground(a.shape(colors[i], 5));
      track.addView(band, new LinearLayout.LayoutParams(0, dp(7), amounts[i]));
      TextView t = line("● " + names[i] + " " + amounts[i], 12, colors[i], false);
      t.setContentDescription(names[i] + " " + amounts[i]);
      t.setBackground(a.shape(tint(colors[i]), 20));
      a.pad(t, 8, 6);
      legend.addView(t);
    }
    a.fill(box, track);
    a.gap(box, 9);
    HorizontalScrollView labels = new HorizontalScrollView(a);
    labels.setHorizontalScrollBarEnabled(false);
    labels.addView(legend);
    a.fill(box, labels);
  }

  String agent(String wid, String sid) {
    if (sid.isEmpty()) return key(a.workspace.runtime == null ? "index" : a.workspace.runtime);
    for (JSONObject t : a.tasks(wid))
      if (sid.equals(t.optString("id"))) {
        JSONObject terminal = t.optJSONObject("terminal");
        return terminal == null
            ? key(t.optString("runtime"))
            : terminal.optString("program", "shell");
      }
    return "index";
  }

  boolean offersDesktop() {
    return a.desktop != null && a.full() && !a.demo();
  }

  void desktopButton(boolean preview) {
    if (!offersDesktop()) return;
    a.header.addView(desktopAction(preview,
        preview ? () -> a.remoteDesktop.open(a.getWindow(), a.header) : a.remoteDesktop::open));
  }

  TextView desktopAction(boolean preview, Runnable action) {
    TextView b = a.button(tr("桌面"), a.WHITE, a.BLUE, action);
    b.setCompoundDrawablesRelativeWithIntrinsicBounds(R.drawable.ic_desktop, 0, 0, 0);
    b.setCompoundDrawableTintList(android.content.res.ColorStateList.valueOf(a.BLUE));
    b.setCompoundDrawablePadding(dp(4));
    b.setSingleLine();
    a.pad(b, 8, 6);
    b.setContentDescription(
        (preview ? tr("预览电脑桌面") : tr("远程桌面")) + " · " + a.desktop.optString("name"));
    return b;
  }

  void chatTitle(String wid, String sid, String caption) {
    String kind = agent(wid, sid);
    // A conversation runs on an executor: the built-in one is shown as
    // that, never as Index (her conversation is its own page).
    boolean butler = key(kind).equals("index");
    a.header.addView(circle(R.drawable.ic_back, tr("返回"), a::back));
    LinearLayout title = a.column(), top = a.row();
    top.setGravity(Gravity.CENTER);
    top.addView(avatar(kind, 19));
    gap(top, 5);
    TextView name = line(agentName(kind), 16, a.INK, true);
    heading(name);
    top.addView(name);
    top.addView(icon(R.drawable.ic_expand, 16, a.subtle));
    a.fill(title, top);
    a.gap(title, 1);
    a.fill(
        title, center((sid.isEmpty() ? "" : caption + " · ") + a.name(wid), 12, a.subtle, false));
    a.action(title, Color.TRANSPARENT, a.controls::chatOptions);
    a.grow(a.header, title);
    if (!sid.isEmpty()) desktopButton(true);
    if (sid.isEmpty()) a.header.addView(new Space(a), dp(48), 1);
    else a.header.addView(circle(R.drawable.ic_options, tr("会话信息"), a.controls::chatOptions));
  }

  void newChat(LinearLayout box, String wid) {
    String kind = agent(wid, "");
    LinearLayout hero = a.column();
    hero.setGravity(Gravity.CENTER);
    a.gap(hero, 60);
    hero.addView(avatar(kind, 72));
    a.gap(hero, 12);
    hero.addView(center(tr("和 %s 开始新会话", agentName(kind)), 21, a.INK, true));
    a.gap(hero, 8);
    hero.addView(center(tr("在「%s」里做", a.name(wid)), 15, a.subtle, false));
    a.fill(box, hero);
  }

  // Return on the phone's or a real keyboard sends, when chosen. Shift+Return is a
  // new line either way.
  void enterSends(EditText field, Runnable send) {
    if (!a.prefs.enterSends()) return;
    field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
    field.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_SEND);
    // Still several lines tall: a single-line input type is what brings the key.
    field.setSingleLine(false);
    field.setHorizontallyScrolling(false);
    field.setMaxLines(5);
    field.setOnEditorActionListener(
        (v, action, e) -> {
          if (action != android.view.inputmethod.EditorInfo.IME_ACTION_SEND) return false;
          send.run();
          return true;
        });
    field.setOnKeyListener(
        (v, code, e) -> {
          if (code != KeyEvent.KEYCODE_ENTER && code != KeyEvent.KEYCODE_NUMPAD_ENTER
              || e.isShiftPressed()) return false;
          if (e.getAction() == KeyEvent.ACTION_DOWN && e.getRepeatCount() == 0) send.run();
          return true;
        });
  }

  LinearLayout composer(EditText field, Runnable prefs, Runnable send, Runnable stop) {
    LinearLayout wrap = a.column(), row = a.row();
    wrap.setClipToPadding(false);
    wrap.setClipChildren(false);
    a.pad(wrap, 12, 7);
    LinearLayout voiceBar = a.column(), strip = a.column(), queue = a.column();
    boolean chat = field == a.input;
    a.fill(wrap, queue);
    a.fill(wrap, voiceBar);
    a.voice.bind(voiceBar);
    if (chat) a.fill(wrap, strip);
    MobileEffects.composer(a, row, field);
    if (prefs != null) row.addView(control(R.drawable.ic_options, tr("这次怎么做"), a.MUTED, prefs));
    if (chat && a.offers(Capabilities.SEND_FILES, a.project))
      row.addView(control(R.drawable.ic_attach, tr("添加附件"), a.MUTED, a.attachments::pick));
    if (prefs == null)
      row.addView(control(R.drawable.ic_mode, tr("运行方式"), a.MUTED, a.controls::settings));
    a.grow(row, field);
    if (a.voice.available()) {
      ImageView mic = control(R.drawable.ic_mic, tr("语音输入"), a.MUTED, () -> a.voice.toggle(field));
      // TalkBack clicks rather than touches, so it still turns listening on and off.
      mic.setOnTouchListener(
          (v, e) -> {
            if (!a.prefs.voiceHold()) return false;
            if (e.getAction() == MotionEvent.ACTION_DOWN) a.voice.press(field);
            else if (e.getAction() == MotionEvent.ACTION_UP
                || e.getAction() == MotionEvent.ACTION_CANCEL) a.voice.release();
            return true;
          });
      row.addView(mic);
    }
    ImageView submit = control(R.drawable.ic_send, tr("发送"), a.onAccent, send);
    a.pad(submit, 13, 13);
    row.addView(submit);
    gap(row, 2);
    a.fill(wrap, row);
    a.fill(a.bottom, wrap);
    Runnable update =
        () -> {
          boolean typed =
              !field.getText().toString().trim().isEmpty()
                  || chat && !a.attachments.list().isEmpty();
          boolean cancelling =
              !typed && stop != null && !a.offline && a.session != null && a.running(a.session);
          boolean enabled = field.isEnabled() && (typed || cancelling);
          submit.setImageResource(cancelling ? R.drawable.ic_stop : R.drawable.ic_send);
          submit.setContentDescription(cancelling ? tr("停止本轮") : tr("发送"));
          submit.setColorFilter(enabled ? a.onAccent : a.subtle);
          submit.setBackground(MobileEffects.submit(a, enabled, cancelling));
          submit.setEnabled(enabled);
          submit.setOnClickListener(
              v -> {
                if (cancelling) stop.run();
                else send.run();
              });
        };
    watch(field, s -> update.run());
    update.run();
    enterSends(
        field,
        () -> {
          // Return never stops a turn, which the same button does when the box is empty.
          if (submit.isEnabled() && !field.getText().toString().trim().isEmpty()) send.run();
        });
    if (chat) {
      a.updateSend = update;
      a.attachments.bind(strip);
    }
    a.mail.bind(queue);
    return wrap;
  }
}
