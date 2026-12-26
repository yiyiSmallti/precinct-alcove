package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.graphics.Typeface;
import android.net.*;
import android.os.Build;
import android.widget.*;
import java.util.*;
import java.util.function.*;
import org.json.*;

// The settings and their pages. What is chosen here lives in Prefs, on this phone,
// except the page of what the computer keeps.
final class Settings {
  static final int TEST = 4;
  private final MainActivity a;

  Settings(MainActivity a) {
    this.a = a;
  }

  // Pieces the pages share.

  void toggle(
      LinearLayout box, String title, String detail, BooleanSupplier now, Consumer<Boolean> set) {
    LinearLayout row = a.row(), words = a.column();
    row.setMinimumHeight(a.dp(53));
    a.pad(row, 6, 7);
    a.fill(words, a.pc.line(title, 16, a.INK, true));
    if (!detail.isEmpty()) {
      a.gap(words, 2);
      a.fill(words, a.text(detail, 13, a.subtle, false));
    }
    a.grow(row, words);
    Switch s = new Switch(a);
    s.setContentDescription(title);
    s.setChecked(now.getAsBoolean());
    s.setOnClickListener(
        v -> {
          set.accept(s.isChecked());
          s.setChecked(now.getAsBoolean());
        });
    row.addView(s);
    a.fill(box, row);
    a.pc.rule(box, 6);
  }

  void segment(
      LinearLayout box, String title, String[] names, IntSupplier now, IntConsumer choose) {
    LinearLayout group = a.column(), slot = a.column();
    a.pad(group, 6, 10);
    a.fill(group, a.pc.line(title, 16, a.INK, true));
    a.gap(group, 8);
    a.fill(group, slot);
    Runnable[] draw = new Runnable[1];
    draw[0] =
        () -> {
          slot.removeAllViews();
          a.pc.segment(
              slot,
              names,
              now.getAsInt(),
              i -> {
                choose.accept(i);
                draw[0].run();
              });
        };
    draw[0].run();
    a.fill(box, group);
    a.pc.rule(box, 6);
  }

  private void size(
      LinearLayout box,
      String title,
      String smaller,
      String larger,
      IntSupplier now,
      IntConsumer set) {
    LinearLayout row = a.row();
    row.setMinimumHeight(a.dp(53));
    a.pad(row, 6, 4);
    a.grow(row, a.pc.line(title, 16, a.INK, true));
    TextView value = a.pc.center(String.valueOf(now.getAsInt()), 16, a.INK, true);
    value.setMinWidth(a.dp(36));
    for (int by : new int[] {-1, 1}) {
      if (by > 0) row.addView(value);
      TextView b =
          a.button(
              by < 0 ? "A−" : "A+",
              a.well,
              a.INK,
              () -> {
                set.accept(now.getAsInt() + by);
                value.setText(String.valueOf(now.getAsInt()));
              });
      b.setContentDescription(by < 0 ? smaller : larger);
      row.addView(b);
    }
    a.fill(box, row);
    a.pc.rule(box, 6);
  }

  // Names the choices in a list, with a mark at the current one.
  private void pick(String title, List<String> names, int current, IntConsumer choose) {
    a.controls.show(
        new AlertDialog.Builder(a)
            .setTitle(title)
            .setSingleChoiceItems(
                names.toArray(new String[0]),
                current,
                (d, i) -> {
                  d.dismiss();
                  choose.accept(i);
                })
            .setNegativeButton(tr("取消"), null));
  }

  // Draws again when a page on top of it closes, for the values beside its rows.
  private void redrawn(String title, Consumer<LinearLayout> content, Consumer<Runnable> given) {
    LinearLayout v = a.column();
    Runnable draw =
        () -> {
          v.removeAllViews();
          content.accept(v);
        };
    given.accept(draw);
    draw.run();
    a.controls.screen(title, v, null);
  }

  private Runnable front = () -> {};

  void open() {
    redrawn(tr("设置"), this::menu, d -> front = d);
  }

  private void menu(LinearLayout v) {
    LinearLayout look = a.card(v);
    a.controls.row(look, tr("外观"), "", themes().get(theme()), this::appearance);
    a.controls.row(look, tr("聊天"), "", "", this::chat);
    a.controls.row(
        look,
        tr("终端"),
        "",
        a.terminalSettings.size() + " px",
        () -> a.terminalSettings.open(front));
    a.controls.row(look, tr("语音"), "", "", this::voice);
    a.controls.row(look, tr("链接"), "", a.prefs.linksInApp() ? tr("应用内") : tr("浏览器"), this::links);
    LinearLayout help = a.card(v);
    a.controls.row(
        help, tr("通知"), "", LinkService.enabled(a) ? tr("已开启") : tr("已关闭"), this::notifications);
    a.controls.row(help, tr("连接与诊断"), "", "", this::connection);
    a.controls.row(help, tr("关于"), "", a.diagnostics.version(), this::about);
    if (!a.state.has("role")) return;
    LinearLayout computer = a.card(v);
    if (a.cached()) a.label(computer, tr("模型等电脑上的设置要连上后才能改。"));
    else
      a.controls.row(computer, tr("电脑上的设置"), tr("模型、自动压缩和项目"), "", () -> a.controls.settings(true));
    if (!a.demo())
      a.controls.row(
          computer,
          tr("设备与账号"),
          tr("手机名字、账号和指纹"),
          "",
          () -> {
            LinearLayout page = a.column();
            a.controls.device(a.card(page));
            a.controls.screen(tr("设备与账号"), page, null);
          });
  }

  // Appearance.

  private List<String> themes() {
    return Arrays.asList(tr("跟随系统"), tr("浅色"), tr("深色"));
  }

  private int theme() {
    return Prefs.THEMES.indexOf(a.prefs.theme());
  }

  void appearance() {
    LinearLayout v = a.column(), card = a.card(v);
    // Every page is drawn again in the new look, then this one comes back.
    Runnable again =
        () -> {
          open();
          appearance();
        };
    segment(
        card,
        tr("主题"),
        themes().toArray(new String[0]),
        this::theme,
        i -> {
          if (i == theme()) return;
          a.prefs.choose("theme", Prefs.THEMES.get(i));
          a.restyle(again);
        });
    List<String> names = Arrays.asList(tr("跟随系统"), tr("简体中文"), "English");
    a.controls.row(
        card,
        tr("界面语言"),
        "",
        names.get(Prefs.LANGUAGES.indexOf(a.prefs.language())),
        () ->
            pick(
                tr("界面语言"),
                names,
                Prefs.LANGUAGES.indexOf(a.prefs.language()),
                i -> {
                  a.prefs.choose("lang", Prefs.LANGUAGES.get(i));
                  a.restyle(again);
                }));
    a.controls.screen(tr("外观"), v, front);
  }

  // Chat.

  void chat() {
    LinearLayout v = a.column(), sample = a.column();
    Runnable show =
        () -> {
          sample.removeAllViews();
          a.reader.prose(sample, tr("改好了，**两个测试**都已通过。\n接下来要提交吗？"));
          a.reader.code(sample, "js", "const ok = check(email);");
        };
    show.run();
    Runnable changed =
        () -> {
          show.run();
          a.redraw();
        };
    a.pc.section(v, tr("预览"));
    a.fill(a.card(v), sample);
    a.pc.section(v, tr("文字"));
    LinearLayout text = a.card(v);
    size(
        text,
        tr("聊天字号"),
        tr("缩小字号"),
        tr("放大字号"),
        a.prefs::chatSize,
        n -> {
          a.prefs.number("chatSize", n);
          changed.run();
        });
    size(
        text,
        tr("代码字号"),
        tr("缩小代码字号"),
        tr("放大代码字号"),
        a.prefs::codeSize,
        n -> {
          a.prefs.number("codeSize", n);
          changed.run();
        });
    segment(
        text,
        tr("行距"),
        new String[] {tr("紧凑"), tr("适中"), tr("宽松")},
        () -> Prefs.SPACINGS.indexOf(a.prefs.spacing()),
        i -> {
          a.prefs.choose("chatSpacing", Prefs.SPACINGS.get(i));
          changed.run();
        });
    a.pc.section(v, tr("使用方式"));
    LinearLayout use = a.card(v);
    segment(
        use,
        tr("打开终端会话时先看"),
        new String[] {tr("聊天"), tr("终端")},
        () -> a.prefs.terminalFirst() ? 1 : 0,
        i -> a.prefs.turn("terminalFirst", i == 1));
    segment(
        use,
        tr("回车键"),
        new String[] {tr("换行"), tr("发送")},
        () -> a.prefs.enterSends() ? 1 : 0,
        i -> {
          a.prefs.turn("enterSends", i == 1);
          a.redrawComposer();
        });
    toggle(
        use,
        tr("离线时查看最近的会话"),
        tr("在手机上加密保存最近 20 个会话的最新内容。关掉会删除已保存的内容。"),
        a.prefs::keepsChats,
        a.conversation::keepChats);
    a.label(v, tr("选「发送」时，外接键盘按 Shift+回车换行。"));
    a.controls.screen(tr("聊天"), v, front);
  }

  // Notifications.

  private boolean permitted() {
    return Build.VERSION.SDK_INT < 33
        || a.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
            == PackageManager.PERMISSION_GRANTED;
  }

  void notifications() {
    LinearLayout v = a.column();
    Runnable draw =
        () -> {
          v.removeAllViews();
          LinearLayout main = a.card(v);
          toggle(
              main, tr("后台提醒"), "", () -> LinkService.enabled(a), on -> a.controls.toggleAlerts());
          a.label(
              v,
              tr(
                  "关掉应用界面后仍保持与电脑的连接，断线会自动重连。断开连接、强制停止应用或手机重启后不再提醒，打开应用即恢复。"));
          a.label(v, tr("通知里会写会话名称和要批准的命令，锁屏时不显示内容。批准、拒绝和回复需要先解锁手机。"));
          if (LinkService.enabled(a) && !Alerts.allowed(a))
            a.fill(v, a.text(tr("系统设置里关掉了 AlcoveGO 的通知，现在收不到提醒。"), 14, a.RED, false));
          a.pc.section(v, tr("提醒哪些事"));
          LinearLayout kinds = a.card(v);
          String[] names = {
            tr("等你审批"), tr("向你提问"), tr("任务完成"), tr("任务失败或停止"), tr("任务开始和补充"), tr("其他消息")
          };
          for (int i = 0; i < names.length; i++) {
            String type = Prefs.ALERTS.get(i);
            toggle(
                kinds,
                names[i],
                "",
                () -> a.prefs.alerts(type),
                on -> a.prefs.turn("alert." + type, on));
          }
          LinearLayout more = a.card(v);
          a.controls.row(more, tr("发送测试通知"), "", "", this::test);
          a.controls.row(more, tr("系统通知设置"), "", "", this::system);
        };
    draw.run();
    a.controls.notification = draw;
    a.controls.screen(
        tr("通知"),
        v,
        () -> {
          a.controls.notification = null;
          front.run();
        });
  }

  private void test() {
    if (permitted()) tested(true);
    else a.requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, TEST);
  }

  void tested(boolean allowed) {
    if (!allowed || !Alerts.allowed(a)) {
      a.controls.confirm(tr("系统没有允许通知"), tr("在系统设置里允许 AlcoveGO 发通知后再试。"), this::system);
      return;
    }
    Link.get(a).alerts.test();
    a.toast(tr("已发送，请下拉通知栏查看"));
  }

  private void system() {
    a.startActivity(
        new Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)
            .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, a.getPackageName()));
  }

  // Voice.

  void voice() {
    LinearLayout v = a.column();
    if (!a.voice.available()) a.label(v, tr("手机上没有语音识别服务，聊天里不会显示麦克风按钮。"));
    LinearLayout card = a.card(v);
    Runnable[] draw = new Runnable[1];
    draw[0] =
        () -> {
          card.removeAllViews();
          List<String> names =
              Arrays.asList(
                  tr("跟随界面语言"), tr("普通话"), tr("国语（台湾）"), tr("粤语"), tr("英语"), tr("日语"), tr("韩语"));
          int now = Prefs.VOICE_LANGUAGES.indexOf(a.prefs.voiceLanguage());
          a.controls.row(
              card,
              tr("说话的语言"),
              "",
              names.get(now),
              () ->
                  pick(
                      tr("说话的语言"),
                      names,
                      now,
                      i -> {
                        a.prefs.choose("voiceLang", Prefs.VOICE_LANGUAGES.get(i));
                        draw[0].run();
                      }));
          segment(
              card,
              tr("麦克风按钮"),
              new String[] {tr("点一下开始"), tr("按住说话")},
              () -> a.prefs.voiceHold() ? 1 : 0,
              i -> {
                a.prefs.turn("voiceHold", i == 1);
                draw[0].run();
              });
          if (!a.prefs.voiceHold())
            toggle(
                card,
                tr("没声音时停止"),
                tr("关掉后会一直听，直到你点「说完了」。"),
                a.prefs::voiceStops,
                on -> a.prefs.turn("voiceStops", on));
        };
    draw[0].run();
    a.label(v, tr("使用手机系统的语音识别，声音不会发给电脑。能识别哪些语言由手机决定。"));
    a.controls.screen(tr("语音"), v, front);
  }

  // Links.

  void links() {
    LinearLayout v = a.column(), card = a.card(v);
    segment(
        card,
        tr("打开链接用"),
        new String[] {tr("手机浏览器"), tr("应用内")},
        () -> a.prefs.linksInApp() ? 1 : 0,
        i -> a.prefs.turn("linksInApp", i == 1));
    a.controls.row(
        card,
        tr("清除网页数据"),
        tr("登录状态和缓存"),
        "",
        () ->
            a.controls.confirm(
                tr("清除网页数据？"),
                tr("在应用内打开过的网站需要重新登录。"),
                () -> {
                  a.links.clear();
                  a.toast(tr("已清除"));
                }));
    a.label(v, tr("对聊天、PR 里的链接生效。未加密的网页和下载总是用手机浏览器打开。"));
    a.controls.screen(tr("链接"), v, front);
  }

  // Connection.

  private TextView link;

  void linked() {
    if (link != null && a.state.has("role")) link.setText(a.controls.connection());
  }

  void connection() {
    LinearLayout v = a.column();
    LinearLayout now = a.card(v);
    boolean here = a.desktop != null && a.state.has("role");
    link = null;
    if (here) a.fill(now, link = a.pc.line(a.controls.connection(), 15, a.INK, true));
    else a.fill(now, a.pc.line(tr("没有连接电脑"), 15, a.INK, true));
    LinearLayout found = a.column();
    a.gap(now, 10);
    TextView[] go = new TextView[1];
    go[0] = a.button(tr("开始排查"), a.TINT, a.BLUE, () -> a.diagnostics.check(found, go[0]));
    a.fill(now, go[0]);
    a.fill(now, found);
    LinearLayout more = a.card(v);
    a.controls.row(
        more,
        tr("连接日志"),
        "",
        String.valueOf(ConnectionLog.shared.list(false).size()),
        a.diagnostics::logs);
    if (here && !a.demo()) a.controls.row(more, tr("所有电脑"), "", "", a.diagnostics::computers);
    a.pc.section(v, tr("常见问题"));
    LinearLayout known = a.card(v);
    for (String cause : Checkup.ALL)
      a.controls.row(known, Checkup.title(cause), "", "", () -> steps(cause));
    a.controls.screen(tr("连接与诊断"), v, front);
  }

  void steps(String cause) {
    LinearLayout v = a.column(), card = a.card(v);
    int n = 1;
    for (String step : Checkup.steps(cause)) {
      TextView t = a.text(n++ + ". " + step, 16, a.INK, false);
      a.pad(t, 4, 8);
      a.fill(card, t);
    }
    a.controls.screen(Checkup.title(cause), v, null);
  }

  // About.

  void about() {
    LinearLayout v = a.column(), hero = a.column();
    hero.setGravity(android.view.Gravity.CENTER);
    a.gap(hero, 8);
    hero.addView(a.pc.indexAvatar(64));
    a.gap(hero, 10);
    hero.addView(a.pc.center("AlcoveGO", 22, a.INK, true));
    a.gap(hero, 4);
    AppUpdater.Channel channel = a.diagnostics.channel();
    String label =
        channel == AppUpdater.Channel.OFFICIAL
            ? tr("正式版")
            : channel == AppUpdater.Channel.PREVIEW ? tr("预览版") : tr("本地构建");
    hero.addView(a.pc.center(label + " · " + a.diagnostics.version(), 14, a.MUTED, false));
    a.fill(v, hero);
    a.gap(v, 16);
    LinearLayout card = a.card(v);
    if (channel != AppUpdater.Channel.LOCAL)
      a.controls.row(
          card, tr("检查更新"), a.diagnostics.lastCheck(), "", () -> a.diagnostics.checkUpdate(true));
    a.controls.row(card, tr("官网"), "", "", () -> a.links.open("https://alcove.precinct.cloud"));
    a.controls.row(card, tr("开源许可"), "", "", this::licenses);
    a.controls.screen(tr("关于"), v, front);
  }

  private void licenses() {
    LinearLayout v = a.column();
    TextView t = a.text(a.reader.notices(), 11, a.MUTED, false);
    t.setTypeface(Typeface.MONOSPACE);
    t.setTextIsSelectable(true);
    a.fill(v, t);
    a.controls.screen(tr("开源许可"), v, null);
  }
}
