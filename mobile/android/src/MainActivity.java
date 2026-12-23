package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.graphics.*;
import android.graphics.drawable.*;
import android.os.*;
import android.text.*;
import android.view.*;
import android.view.inputmethod.InputMethodManager;
import android.widget.*;
import java.util.*;
import java.util.concurrent.*;
import java.util.function.Consumer;
import org.json.*;

public final class MainActivity extends Activity {
  int INK,
      MUTED,
      BLUE,
      TINT,
      BG,
      GREEN,
      RED,
      WHITE,
      well,
      line,
      subtle,
      waitColor,
      raised,
      positive,
      negative,
      onAccent;
  boolean dark;
  private float fontScale;
  private int densityDpi;
  final Design pc = new Design(this);
  static final String[] TABS = {"消息", "项目", "待办"};

  void palette() {
    dark =
        prefs.dark(
            (getResources().getConfiguration().uiMode
                    & android.content.res.Configuration.UI_MODE_NIGHT_MASK)
                == android.content.res.Configuration.UI_MODE_NIGHT_YES);
    INK = dark ? 0xffe3e9ec : 0xff172027;
    MUTED = dark ? 0xffa6b1b8 : 0xff4d5961;
    subtle = dark ? 0xff7d8991 : 0xff69747b;
    BG = dark ? 0xff0e1215 : 0xffecefef;
    WHITE = dark ? 0xff161b1f : 0xfffcfdfd;
    well = dark ? 0xff1c2227 : 0xfff2f5f5;
    line = dark ? 0xff272f35 : 0xffdfe4e5;
    raised = dark ? 0xff20272c : 0xffffffff;
    BLUE = dark ? 0xff7aaee4 : 0xff1d5c99;
    onAccent = dark ? 0xff0b1722 : Color.WHITE;
    GREEN = dark ? 0xff5cc08e : 0xff1e7a52;
    RED = dark ? 0xffff8b80 : 0xffc2361f;
    waitColor = dark ? 0xffe4af4c : 0xff9a5b00;
    TINT = pc.tint(BLUE);
    positive = pc.tint(GREEN);
    negative = pc.tint(RED);
  }

  final ExecutorService io = Executors.newCachedThreadPool();
  // Keys reach the terminal in the order they were pressed.
  private final ExecutorService typing = Executors.newSingleThreadExecutor();
  // Writes on their way that do not hold up the others; the same one never goes twice.
  private final Set<String> busy = new HashSet<>();
  // Queries whose answer the screen has not taken yet.
  private int asking;
  // Local files, so a slow connection never holds them up.
  final ExecutorService disk = Executors.newSingleThreadExecutor();
  final Handler ui = new Handler(Looper.getMainLooper());
  private boolean scheduled;
  private final Runnable reload =
      () -> {
        scheduled = false;
        refresh(false);
      };
  private Vault vault;
  JSONObject computers = obj(), account;
  final Controls controls = new Controls(this);
  final Workspace workspace = new Workspace(this);
  final Mirror mirror = new Mirror(this);
  final Reader reader = new Reader(this);
  final Attachments attachments = new Attachments(this);
  final VoiceInput voice = new VoiceInput(this);
  final Links links = new Links(this);
  final Settings settings = new Settings(this);
  final TerminalSettings terminalSettings = new TerminalSettings(this);
  final Diagnostics diagnostics = new Diagnostics(this);
  Prefs prefs;
  Mailbox mail;
  private OfflineCache cache;
  Capabilities can = new Capabilities();

  String phoneName() {
    return getSharedPreferences("options", 0).getString("name", "Android · " + Build.MODEL);
  }

  boolean saveDevice(JSONObject identity, JSONObject selected, JSONObject all, JSONObject grant) {
    try {
      vault.store(identity, selected, all, grant);
      phone = identity;
      desktop = selected;
      computers = all;
      account = grant;
      return true;
    } catch (Exception e) {
      toast(tr("无法保存配对，请检查手机存储空间和密钥库"));
      return false;
    }
  }

  void selectComputer(JSONObject target) {
    Runnable go =
        () -> {
          disconnectNow("");
          desktop = target;
          connect(null);
        };
    if (!controls.leave(go)) go.run();
  }

  void addComputer() {
    Runnable go =
        () -> {
          disconnectNow("");
          desktop = null;
          welcome("");
        };
    if (!controls.leave(go)) go.run();
  }

  void notifications(boolean on) {
    getSharedPreferences("options", 0).edit().putBoolean("notify", on).apply();
    if (!on) LinkService.stop(this);
    else if (remote != null && !demo()) LinkService.start(this);
    controls.updateNotifications();
  }

  // The paired key and the connection stay the ones the screen was opened on:
  // changing computers closes every sheet.
  void query(String method, JSONObject params, Consumer<JSONObject> callback) {
    query(method, params, callback, this::toast);
  }

  // Sends without waiting for the answer, in the order called.
  void post(String method, JSONObject params) {
    Remote owner = remote;
    if (owner == null) return;
    typing.execute(
        () -> {
          try {
            owner.post(method, params);
          } catch (Exception e) {
            // The connection reports its own end.
          }
        });
  }

  void query(
      String method, JSONObject params, Consumer<JSONObject> callback, Consumer<String> failed) {
    Remote owner = remote;
    if (owner == null) {
      if (offline) failed.accept(tr("电脑离线，连上后再试"));
      return;
    }
    asking++;
    (method.startsWith("terminal.") ? typing : io)
        .execute(
        () -> {
          try {
            JSONObject result = owner.call(method, params);
            ui.post(
                () -> {
                  asking--;
                  if (remote == owner) callback.accept(result);
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  asking--;
                  if (remote == owner || offline) failed.accept(failure(method, e));
                });
          }
        });
  }

  // An older desktop: say so, and stop offering it.
  private String failure(String method, Exception e) {
    if (!(e instanceof Remote.RpcException)) return demo() ? error(e) : tr("连接已断开或超时，请重连后确认操作结果");
    if (!((Remote.RpcException) e).methodNotFound()) return error(e);
    can.missing(method);
    return tr("这台电脑的 Alcove 版本较旧，还不支持这项操作");
  }

  void push(Remote owner, String method, JSONObject p) {
    if (method.startsWith("remote.screen.") || method.equals("remote.terminal.frame")) {
      mirror.frame(owner, method, p);
      return;
    }
    if (method.equals("remote.taskAlert") || method.endsWith(".new")) {
      ui.post(
          () -> {
            String type = Prefs.alert(method, p.optString("kind"));
            if (remote != owner || visible || !prefs.alerts(type)) return;
            // A request comes both as itself and as an alert. Once is enough.
            JSONObject request = p.optJSONObject("request");
            String session =
                request == null ? p.optString("session") : request.optString("sessionId");
            LinkService.alert(
                this,
                desktop.optString("name", "AlcoveGO"),
                p.optString("message", tr("有新的待处理事项")),
                (session.isEmpty() ? p.optString("id", method) : type + session).hashCode());
          });
    }
    if (method.equals("remote.event"))
      ui.post(
          () -> {
            if (remote == owner) workspace.event(p);
          });
  }

  JSONObject phone, desktop, state = obj();
  Remote remote;
  private Future<?> dialing;
  private boolean visible, loading, dirty, writing, connecting;
  // The connection dropped. The last state stays on screen while it is retried.
  boolean offline, retrying;
  private boolean fresh;
  private int retries;
  private final Runnable retry = this::reconnect;
  private LinearLayout linkBar;
  private boolean keeping;
  int generation, tab, limit = 50;
  String project, session, chatTitle, lastTranscript = "";
  LinearLayout root, body, header, bottom;
  ScrollView scroll;
  EditText input, code;
  Runnable updateSend;
  LinearLayout composer;
  ImageView jump;
  private AlertDialog dialog;

  @Override
  protected void onCreate(Bundle saved) {
    super.onCreate(saved);
    prefs = new Prefs(getSharedPreferences("options", 0));
    Strings.use(prefs.language());
    palette();
    getTheme().applyStyle(dark ? R.style.Dark : R.style.Light, true);
    android.content.res.Configuration initial = getResources().getConfiguration();
    fontScale = initial.fontScale;
    densityDpi = initial.densityDpi;
    vault = new Vault(this);
    mail = new Mailbox(this, vault);
    cache = new OfflineCache(new java.io.File(getFilesDir(), "offline"), vault::seal, vault::open);
    root = column();
    fitInsets(root);
    setContentView(root);
    dress();
    try {
      JSONObject record = vault.load();
      phone = record.optJSONObject("phone");
      desktop = record.optJSONObject("desktop");
      account = record.optJSONObject("account");
      if (record.optJSONObject("computers") != null) computers = record.optJSONObject("computers");
      if (desktop != null) computers.put(desktop.getString("id"), desktop);
    } catch (Exception e) {
      toast(tr("无法读取本机配对记录，请重新配对"));
    }
    welcome("");
    if (desktop != null) connect(null);
  }

  @Override
  public void onConfigurationChanged(android.content.res.Configuration cfg) {
    super.onConfigurationChanged(cfg);
    boolean old = dark, en = Strings.en;
    float oldFont = fontScale;
    int oldDensity = densityDpi;
    fontScale = cfg.fontScale;
    densityDpi = cfg.densityDpi;
    palette();
    Strings.use(prefs.language());
    if (old == dark && en == Strings.en && oldFont == fontScale && oldDensity == densityDpi)
      return;
    dress();
    rebuild(null);
  }

  // A new look or language, then what was open over the page.
  void restyle(Runnable then) {
    Strings.use(prefs.language());
    palette();
    dress();
    rebuild(then);
  }

  // The system's own pieces, such as dialogs, switches and the bars.
  private void dress() {
    getTheme().applyStyle(dark ? R.style.Dark : R.style.Light, true);
    root.setBackgroundColor(remote == null && !offline ? BG : WHITE);
    if (Build.VERSION.SDK_INT >= 30) {
      int light =
          WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
              | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
      getWindow().getInsetsController().setSystemBarsAppearance(dark ? 0 : light, light);
    } else
      getWindow()
          .getDecorView()
          .setSystemUiVisibility(
              dark
                  ? 0
                  : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR
                      | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
    getWindow().setNavigationBarColor(BG);
    getWindow().setStatusBarColor(BG);
  }

  private void rebuild(Runnable then) {
    if (connecting) return;
    Runnable now =
        () -> {
          controls.close();
          mirror.close();
          show();
          if (then != null) then.run();
        };
    if (!controls.leave(now)) now.run();
  }

  // The message box as it is set now. What was typed is kept as a draft.
  void redrawComposer() {
    if (remote != null || offline) show();
  }

  // The conversation as it is set now.
  void redraw() {
    if (session == null || transcript == null) return;
    lastTranscript = "";
    conversation(transcript);
  }

  private void show() {
    if (remote == null && !offline) {
      String raw = code == null ? "" : code.getText().toString(),
          name = deviceName == null ? phoneName() : deviceName.getText().toString();
      welcome("");
      code.setText(raw);
      deviceName.setText(name);
    } else if (session != null) {
      chat(project, session, chatTitle);
      input.setEnabled(!writing);
      updateSend.run();
    } else home(true);
  }

  @Override
  protected void onStart() {
    super.onStart();
    visible = true;
    if (remote != null && !connecting && !demo()) LinkService.start(this);
    if (remote != null && !connecting) refresh(false);
    if (offline) {
      retries = 0;
      reconnect();
    } else if (remote != null && !connecting) seekDirect(remote);
    diagnostics.checkUpdate(false);
  }

  @Override
  protected void onStop() {
    visible = false;
    mirror.stopScreen();
    voice.cancel();
    mail.flush();
    ui.removeCallbacks(retry);
    ui.removeCallbacks(reload);
    scheduled = false;
    super.onStop();
  }

  @Override
  protected void onDestroy() {
    generation++;
    if (dialing != null) dialing.cancel(true);
    if (dialog != null) dialog.dismiss();
    controls.discard();
    mirror.close();
    if (remote != null) remote.close();
    remote = null;
    seeking++;
    io.shutdownNow();
    typing.shutdownNow();
    voice.cancel();
    mail.flush();
    disk.shutdown();
    diagnostics.close();
    ui.removeCallbacksAndMessages(null);
    LinkService.stop(this);
    if (scanner != null) scanner.close();
    reader.clear();
    super.onDestroy();
  }

  @Override
  public void onBackPressed() {
    if (connecting) disconnect("");
    else if (session != null || project != null || tab != 0 || workspace.searching) back();
    else super.onBackPressed();
  }

  void fitInsets(View root) {
    if (Build.VERSION.SDK_INT >= 35)
      root.setOnApplyWindowInsetsListener(
          (v, insets) -> {
            Insets pad =
                insets.getInsets(
                    WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout()
                        | WindowInsets.Type.ime());
            v.setPadding(pad.left, pad.top, pad.right, pad.bottom);
            return insets;
          });
  }

  int dp(int n) {
    return Math.round(n * getResources().getDisplayMetrics().density);
  }

  LinearLayout column() {
    LinearLayout v = new LinearLayout(this);
    v.setOrientation(LinearLayout.VERTICAL);
    return v;
  }

  LinearLayout row() {
    LinearLayout v = new LinearLayout(this);
    v.setGravity(Gravity.CENTER_VERTICAL);
    return v;
  }

  void pad(View v, int x, int y) {
    v.setPadding(dp(x), dp(y), dp(x), dp(y));
  }

  void fill(LinearLayout parent, View v) {
    parent.addView(v, -1, -2);
  }

  void grow(LinearLayout parent, View v) {
    boolean horizontal = parent.getOrientation() == LinearLayout.HORIZONTAL;
    parent.addView(v, new LinearLayout.LayoutParams(horizontal ? 0 : -1, horizontal ? -2 : 0, 1));
  }

  void gap(LinearLayout v, int height) {
    v.addView(new Space(this), 1, dp(height));
  }

  GradientDrawable shape(int color, int radius) {
    GradientDrawable d = new GradientDrawable();
    d.setColor(color);
    d.setCornerRadius(dp(radius));
    return d;
  }

  TextView text(String s, int sp, int color, boolean bold) {
    TextView t = new TextView(this);
    t.setText(s);
    t.setIncludeFontPadding(false);
    t.setTextColor(color);
    t.setTextSize(sp);
    if (bold) t.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
    t.setLineSpacing(dp(2), 1);
    return t;
  }

  void action(View v, int bg, Runnable r) {
    v.setBackground(
        new RippleDrawable(
            android.content.res.ColorStateList.valueOf(0x260a59af), shape(bg, 14), null));
    v.setOnClickListener(x -> r.run());
    v.setFocusable(true);
  }

  TextView button(String s, int bg, int fg, Runnable r) {
    TextView t = text(s, 15, bg == BLUE && fg == WHITE ? onAccent : fg, true);
    action(t, bg, r);
    t.setGravity(Gravity.CENTER);
    t.setMinHeight(dp(44));
    pad(t, 13, 9);
    t.setAccessibilityDelegate(
        new View.AccessibilityDelegate() {
          @Override
          public void onInitializeAccessibilityNodeInfo(
              View v, android.view.accessibility.AccessibilityNodeInfo info) {
            super.onInitializeAccessibilityNodeInfo(v, info);
            info.setClassName(Button.class.getName());
          }
        });
    return t;
  }

  EditText editor(String hint) {
    EditText e = new EditText(this);
    e.setBackground(pc.surface(WHITE, 12));
    e.setHint(hint);
    e.setHintTextColor(MUTED);
    e.setTextColor(INK);
    e.setTextSize(16);
    e.setMinHeight(dp(44));
    e.setMaxLines(5);
    e.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
    e.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE);
    pad(e, 14, 10);
    return e;
  }

  void toast(String message) {
    Toast.makeText(this, message, Toast.LENGTH_LONG).show();
  }

  String error(Exception e) {
    String msg = e.getMessage();
    return msg == null || msg.isEmpty() ? tr("无法完成操作，请确认电脑在线后重试") : msg;
  }

  CameraBox scanner;
  EditText deviceName;
  boolean scanning;

  @Override
  protected void onPause() {
    if (scanner != null) scanner.pause();
    super.onPause();
  }

  @Override
  protected void onResume() {
    super.onResume();
    if (scanner != null
        && scanning
        && checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED)
      scanner.resume();
  }

  private void page() {
    voice.cancel();
    if (scanner != null) {
      scanner.close();
      scanner = null;
    }
    scanning = false;
    deviceName = null;
    reader.clear();
    getSystemService(InputMethodManager.class).hideSoftInputFromWindow(root.getWindowToken(), 0);
    root.removeAllViews();
    code = null;
    root.setBackgroundColor(remote == null && !offline ? BG : WHITE);
    if (demo()) pc.banner();
    linkBar = column();
    fill(root, linkBar);
    updateLink();
    header = row();
    pad(header, 16, 7);
    fill(root, header);
    scroll = new ScrollView(this);
    body = column();
    pad(body, 18, 6);
    scroll.addView(body, -1, -2);
    grow(root, scroll);
    bottom = column();
    bottom.setClipChildren(false);
    fill(root, bottom);
  }

  private void title(String s) {
    TextView t = text(s, 23, INK, true);
    t.setMaxLines(1);
    t.setEllipsize(TextUtils.TruncateAt.END);
    pad(t, 6, 8);
    grow(header, t);
  }

  LinearLayout card(LinearLayout container) {
    LinearLayout v = column();
    v.setBackground(pc.surface(WHITE, 18));
    pad(v, 17, 16);
    fill(container, v);
    gap(container, 10);
    return v;
  }

  void label(LinearLayout parent, String message) {
    TextView v = text(message, 14, MUTED, false);
    pad(v, 0, 6);
    fill(parent, v);
  }

  private void welcome(String reason) {
    page();
    header.setVisibility(View.GONE);
    pad(body, 20, 14);
    gap(body, 14);
    FrameLayout emblem = new FrameLayout(this);
    emblem.addView(pc.avatar("index", 64), -1, -1);
    ImageView manual = pc.icon(R.drawable.ic_edit, 64, BLUE);
    pad(manual, 16, 16);
    manual.setBackground(shape(TINT, 32));
    manual.setVisibility(View.INVISIBLE);
    emblem.addView(manual, -1, -1);
    body.addView(emblem, dp(64), dp(64));
    gap(body, 14);
    TextView heading = text(tr("连接你的电脑"), 29, INK, true);
    heading.setTypeface(Typeface.SERIF, Typeface.BOLD);
    fill(body, heading);
    gap(body, 14);
    if (!reason.isEmpty()) {
      fill(body, text(reason, 15, RED, false));
      gap(body, 14);
    }
    if (desktop != null) {
      LinearLayout saved = card(body);
      fill(saved, text(desktop.optString("name"), 19, INK, true));
      label(saved, connecting ? tr("正在建立加密连接…") : tr("已配对的电脑"));
      gap(saved, 6);
      fill(
          saved,
          button(
              connecting ? tr("取消连接") : tr("重新连接"),
              BLUE,
              WHITE,
              () -> {
                if (connecting) disconnect("");
                else connect(null);
              }));
      if (!connecting) fill(saved, button(tr("忘记这台电脑"), WHITE, RED, this::forget));
    }
    if (connecting) return;
    controls.computers(body);
    controls.option(body, tr("设置"), settings::open);
    if (!mail.box.queue.isEmpty())
      controls.option(body, tr("待发送消息") + " · " + mail.box.queue.size(), mail::open);
    if (!ConnectionLog.shared.list(false).isEmpty())
      controls.option(body, tr("连接与诊断"), settings::connection);
    LinearLayout info = row(), copy = column();
    info.setBackground(pc.surface(WHITE, 18));
    pad(info, 14, 10);
    ImageView mac = pc.icon(R.drawable.ic_desktop, 34, BLUE);
    pad(mac, 7, 7);
    mac.setBackground(shape(TINT, 9));
    info.addView(mac);
    pc.gap(info, 12);
    fill(copy, text(tr("1 · 在电脑上打开 Alcove"), 15, INK, true));
    gap(copy, 3);
    fill(copy, text(tr("设置 › 设备 › 生成配对码"), 15, INK, false));
    grow(info, copy);
    fill(body, info);
    gap(body, 12);
    LinearLayout qr = row();
    grow(qr, text(tr("2 · 用手机扫描二维码"), 15, INK, true));
    qr.addView(
        button(
            tr("改用配对码"),
            Color.TRANSPARENT,
            BLUE,
            () -> {
              code.requestFocus();
              getSystemService(InputMethodManager.class).showSoftInput(code, 0);
            }));
    fill(body, qr);
    gap(body, 12);
    FrameLayout preview = new FrameLayout(this);
    preview.setBackground(shape(0xff121a1f, 18));
    preview.setClipToOutline(true);
    boolean camera = getPackageManager().hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY);
    TextView hint = pc.center(camera ? tr("扫描二维码") : tr("没有可用的相机"), 17, 0xffe3e9ec, true);
    Drawable icon = getDrawable(R.drawable.ic_camera);
    icon.setTint(0xffe3e9ec);
    icon.setBounds(0, 0, dp(34), dp(34));
    hint.setCompoundDrawables(null, icon, null, null);
    hint.setCompoundDrawablePadding(dp(9));
    scanner = new CameraBox(this, hint);
    preview.addView(scanner, -1, -1);
    preview.addView(hint, -1, -2);
    ((FrameLayout.LayoutParams) hint.getLayoutParams()).gravity = Gravity.CENTER;
    body.addView(preview, -1, dp(120));
    if (camera) preview.setOnClickListener(v -> scan());
    gap(body, 14);
    LinearLayout or = row();
    for (int i = 0; i < 2; i++) {
      View lineView = new View(this);
      lineView.setBackgroundColor(line);
      or.addView(lineView, new LinearLayout.LayoutParams(0, 1, 1));
      if (i == 0) {
        TextView t = text(tr("或者粘贴配对码"), 13, subtle, false);
        pad(t, 10, 0);
        or.addView(t);
      }
    }
    fill(body, or);
    gap(body, 12);
    code = editor("alcove-pair:v1:…");
    code.setSingleLine();
    code.setTextSize(13);
    code.setTypeface(Typeface.MONOSPACE);
    code.setInputType(
        InputType.TYPE_CLASS_TEXT
            | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
            | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
    code.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
    code.setOnFocusChangeListener(
        (v, focus) -> {
          manual.setVisibility(focus ? View.VISIBLE : View.INVISIBLE);
          if (focus && manual.isLaidOut() && MobileEffects.motion(this)) {
            int radius = dp(32);
            ViewAnimationUtils.createCircularReveal(manual, radius, radius, 0, radius * 1.5f)
                .setDuration(320).start();
          }
          if (focus && scanner != null && scanning) {
            scanning = false;
            scanner.pause();
            hint.setText(tr("扫描二维码"));
          }
        });
    LinearLayout paste = row();
    grow(paste, code);
    paste.addView(
        button(
            tr("粘贴"),
            Color.TRANSPARENT,
            BLUE,
            () -> {
              android.content.ClipData clip =
                  getSystemService(android.content.ClipboardManager.class).getPrimaryClip();
              if (clip != null && clip.getItemCount() > 0 && clip.getItemAt(0).getText() != null) {
                code.requestFocus();
                code.setText(clip.getItemAt(0).getText().toString().trim());
              } else toast(tr("剪贴板中没有配对码"));
            }));
    fill(body, paste);
    gap(body, 9);
    label(body, tr("手机名字"));
    deviceName = editor(tr("我的手机"));
    deviceName.setSingleLine();
    deviceName.setText(phoneName());
    Drawable device = getDrawable(R.drawable.ic_phone);
    device.setTint(subtle);
    deviceName.setCompoundDrawablesWithIntrinsicBounds(device, null, null, null);
    deviceName.setCompoundDrawablePadding(dp(9));
    fill(body, deviceName);
    gap(body, 6);
    fill(body, button(tr("本机演示 · 不连接电脑"), Color.TRANSPARENT, BLUE, () -> connect(Demo.CODE)));
    pad(bottom, 20, 10);
    TextView submit =
        button(tr("使用配对码连接"), BLUE, WHITE, () -> pair(code.getText().toString().trim()));
    submit.setEnabled(false);
    submit.setAlpha(.36f);
    submit.setMinHeight(dp(50));
    fill(bottom, submit);
    pc.watch(
        code,
        s -> {
          boolean ready = !s.trim().isEmpty();
          submit.setEnabled(ready);
          submit.setAlpha(ready ? 1 : .36f);
        });
  }

  void pair(String raw) {
    if (deviceName != null) {
      String name = deviceName.getText().toString().trim();
      if (!name.isEmpty())
        getSharedPreferences("options", 0).edit().putString("name", name).apply();
    }
    connect(raw);
  }

  private void scan() {
    if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED)
      requestPermissions(new String[] {Manifest.permission.CAMERA}, 1);
    else if (scanner != null) {
      code.clearFocus();
      getSystemService(InputMethodManager.class).hideSoftInputFromWindow(root.getWindowToken(), 0);
      scanning = true;
      View box = (View) scanner.getParent();
      box.getLayoutParams().height = Math.max(dp(160), box.getWidth() * 5 / 6);
      box.requestLayout();
      scanner.resume();
    }
  }

  @Override
  public void onRequestPermissionsResult(int req, String[] permissions, int[] results) {
    if (req == 2) {
      boolean allowed = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
      notifications(allowed);
      if (!allowed) settings.tested(false);
      return;
    }
    if (req == Settings.TEST) {
      settings.tested(results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED);
      return;
    }
    if (req == VoiceInput.PERMISSION) {
      voice.permitted(results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED);
      return;
    }
    if (results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED) scan();
    else toast(tr("相机权限未开启，仍可粘贴配对码"));
  }

  @Override
  protected void onActivityResult(int req, int result, Intent data) {
    super.onActivityResult(req, result, data);
    if (req == Attachments.PICK) attachments.picked(result, data);
  }

  void forget() {
    new AlertDialog.Builder(this)
        .setTitle(tr("忘记这台电脑？"))
        .setMessage(
            tr("将删除手机上的配对记录。要撤销授权，请同时在电脑的设备列表中移除本机。") + mail.holding(desktop.optString("id")))
        .setNegativeButton(tr("取消"), null)
        .setPositiveButton(
            tr("忘记"),
            (d, w) -> {
              String id = desktop.optString("id");
              computers.remove(id);
              if (account != null && id.equals(account.optString("by"))) account = null;
              if (computers.length() == 0 && account == null) {
                vault.clear();
                phone = desktop = null;
              } else if (!saveDevice(phone, null, computers, account)) return;
              mail.forget(id);
              disk.execute(() -> cache.forget(id));
              disconnect("");
            })
        .show();
  }

  void disconnect(String reason) {
    if (controls.leave(() -> disconnectNow(reason))) return;
    disconnectNow(reason);
  }

  private void disconnectNow(String reason) {
    controls.close();
    mirror.close();
    workspace.reset();
    voice.cancel();
    mail.flush();
    LinkService.stop(this);
    generation++;
    if (dialing != null) dialing.cancel(true);
    offline = retrying = fresh = false;
    ui.removeCallbacks(retry);
    ui.removeCallbacks(reload);
    scheduled = false;
    if (dialog != null) {
      dialog.dismiss();
      dialog = null;
    }
    if (demo()) {
      mail.box.forget(computer());
      desktop = realDesktop;
      realDesktop = null;
    }
    if (remote != null) remote.close();
    remote = null;
    can = new Capabilities();
    attachments.reset();
    project = session = null;
    tab = 0;
    state = obj();
    lastTranscript = "";
    input = code = null;
    historyView = waiting = null;
    updateSend = null;
    composer = null;
    jump = null;
    loading = dirty = writing = connecting = false;
    busy.clear();
    welcome(reason);
  }

  boolean demo() {
    return remote != null && remote.transport.equals("demo");
  }

  private JSONObject realDesktop;

  void connect(String raw) {
    if (raw != null && Demo.CODE.equals(raw.trim())) {
      try {
        realDesktop = desktop;
        remote = new Remote(new Demo());
        desktop = remote.desktop;
        refresh(true);
      } catch (Exception e) {
        toast(error(e));
      }
      return;
    }
    if (connecting) return;
    JSONObject saved = raw == null && desktop != null ? cache.load(desktop) : null;
    if (saved != null) {
      // The projects are known, so writing can start while the computer is called.
      generation++;
      state = saved;
      offline = true;
      retrying = fresh = false;
      retries = 0;
      home(true);
      reconnect();
      return;
    }
    final JSONObject target, identity = phone == null ? Remote.identity() : phone;
    try {
      target = raw == null ? desktop : Remote.invite(raw);
    } catch (Exception e) {
      toast(error(e));
      return;
    }
    connecting = true;
    int attempt = ++generation;
    if (raw == null) welcome("");
    else {
      page();
      title(tr("正在连接"));
      label(body, tr("正在核验电脑身份…"));
      fill(body, button(tr("取消"), WHITE, BLUE, () -> disconnect("")));
    }
    dialing =
        io.submit(
            () -> {
              try {
                Remote r = Remote.connect(target, identity, phoneName());
                ui.post(
                    () -> {
                      if (attempt != generation) {
                        r.close();
                        return;
                      }
                      remote = r;
                      if (raw == null) {
                        accepted(r, identity);
                        return;
                      }
                      page();
                      root.setBackgroundColor(BG);
                      gap(body, 38);
                      body.addView(pc.avatar("index", 64));
                      gap(body, 16);
                      fill(body, text(tr("核对安全码"), 28, INK, true));
                      gap(body, 12);
                      label(body, tr("在电脑「设置 › 设备」中找到这部手机，确认两端显示的安全码完全一致。"));
                      LinearLayout card = card(body);
                      label(card, r.desktop.optString("name"));
                      TextView safety = text(r.safety, 22, INK, true);
                      safety.setTypeface(Typeface.MONOSPACE);
                      fill(card, safety);
                      pad(bottom, 20, 10);
                      fill(bottom, button(tr("一致，开始使用"), BLUE, WHITE, () -> accepted(r, identity)));
                      fill(
                          bottom,
                          button(
                              tr("不一致，取消配对"),
                              BG,
                              RED,
                              () -> disconnect(tr("已断开，请在电脑的设备列表移除本次配对。"))));
                    });
              } catch (Exception e) {
                ui.post(
                    () -> {
                      if (attempt == generation) disconnect(error(e));
                    });
              }
            });
  }

  private void accepted(Remote r, JSONObject identity) {
    try {
      computers.put(r.desktop.getString("id"), r.desktop);
    } catch (Exception e) {
      disconnect(error(e));
      return;
    }
    if (!saveDevice(identity, r.desktop, computers, account)) {
      disconnect(tr("无法保存配对"));
      return;
    }
    dialog = null;
    connecting = false;
    phone = identity;
    desktop = r.desktop;
    page();
    title(tr("正在同步"));
    label(body, tr("正在获取项目和会话…"));
    listen(r);
    refresh(true);
  }

  // Seconds before each try for a direct way while on a relay, as on iOS
  // (Connector.directRetries). Then the relay stays until the next connection.
  private static final long[] SEEK = {3, 15, 60, 180};
  private int seeking;

  private void seekDirect(Remote r) {
    int seek = ++seeking;
    if (r.relayed()) seekDirect(r, seek, 0);
  }

  private void seekDirect(Remote r, int seek, int turn) {
    if (turn == SEEK.length) return;
    ui.postDelayed(
        () -> {
          // Coming back to the front starts over.
          if (remote != r || seek != seeking || !visible) return;
          JSONObject target = desktop, identity = phone;
          io.execute(
              () -> {
                try {
                  Remote direct = Remote.connectDirect(target, identity, phoneName());
                  ui.post(
                      () -> {
                        attach(direct);
                        takeOver(r, direct, seek, turn);
                      });
                } catch (Remote.RefusedException e) {
                  // The relayed session still works. Asking again changes nothing.
                } catch (Exception e) {
                  ui.post(() -> seekDirect(r, seek, turn + 1));
                }
              });
        },
        SEEK[turn] * 1000);
  }

  // The relayed session goes on until nothing sent over it waits for an answer,
  // so no action is cut off by the change.
  private void takeOver(Remote old, Remote direct, int seek, int turn) {
    if (remote != old || seek != seeking) {
      direct.close();
      return;
    }
    if (!direct.alive()) {
      seekDirect(old, seek, turn + 1);
      return;
    }
    if (connecting || loading || writing || asking > 0 || !busy.isEmpty() || !old.idle()) {
      ui.postDelayed(() -> takeOver(old, direct, seek, turn), 200);
      return;
    }
    try {
      computers.put(direct.desktop.getString("id"), direct.desktop);
    } catch (JSONException ignored) {
    }
    remote = direct;
    desktop = direct.desktop;
    seeking++;
    saveDevice(phone, desktop, computers, account);
    mirror.moved();
    refresh(false);
    retire(old);
  }

  // A caller may have picked the old session up just before the change.
  private void retire(Remote old) {
    ui.postDelayed(
        () -> {
          if (old.alive() && !old.idle()) retire(old);
          else old.close();
        },
        5000);
  }

  private void listen(Remote r) {
    fresh = false;
    attach(r);
    seekDirect(r);
  }

  private void attach(Remote r) {
    r.receive = (method, params) -> push(r, method, params);
    if (visible) LinkService.start(this);
    r.start(
        () ->
            ui.post(
                () -> {
                  if (remote == r && visible && !scheduled) {
                    scheduled = true;
                    ui.postDelayed(reload, 900);
                  }
                }),
        () ->
            ui.post(
                () -> {
                  if (remote == r) lost();
                }));
  }

  // Nothing on screen goes away: an unsent message or a half-edited file would
  // go with it. Try again by itself while the app is in front.
  private void lost() {
    if (!state.has("role")) {
      disconnect(tr("与电脑的连接已断开，请重连后确认任务状态。"));
      return;
    }
    mirror.close();
    LinkService.stop(this);
    toast(writing || !busy.isEmpty() ? tr("连接中断，重连后请确认刚才的操作是否完成") : tr("与电脑的连接已断开，正在重连"));
    remote.close();
    remote = null;
    offline = true;
    fresh = loading = dirty = false;
    if (writing) finishWrite();
    busy.clear();
    retries = 0;
    updateLink();
    if (updateSend != null) updateSend.run();
    if (visible) ui.postDelayed(retry, 1500);
  }

  void reconnect() {
    ui.removeCallbacks(retry);
    if (!offline || retrying) return;
    retrying = true;
    updateLink();
    int attempt = ++generation;
    JSONObject target = desktop, identity = phone;
    dialing =
        io.submit(
            () -> {
              try {
                Remote r = Remote.connect(target, identity, phoneName());
                ui.post(
                    () -> {
                      if (attempt != generation || !offline) {
                        r.close();
                        return;
                      }
                      offline = retrying = false;
                      try {
                        computers.put(r.desktop.getString("id"), r.desktop);
                      } catch (Exception ignored) {
                      }
                      saveDevice(identity, r.desktop, computers, account);
                      remote = r;
                      listen(r);
                      updateLink();
                      if (updateSend != null) updateSend.run();
                      refresh(false);
                    });
              } catch (Exception e) {
                ui.post(
                    () -> {
                      if (attempt != generation) return;
                      retrying = false;
                      if (e instanceof Remote.RefusedException) {
                        disconnect(error(e));
                        return;
                      }
                      updateLink();
                      long[] wait = {3, 6, 12, 25, 45, 60};
                      if (visible)
                        ui.postDelayed(retry, wait[Math.min(retries++, wait.length - 1)] * 1000);
                    });
              }
            });
  }

  private void updateLink() {
    settings.linked();
    if (linkBar == null) return;
    linkBar.removeAllViews();
    if (!offline) return;
    LinearLayout bar = row();
    pad(bar, 16, 4);
    bar.setBackgroundColor(pc.tint(waitColor));
    grow(bar, pc.line(retrying ? tr("正在重新连接…") : tr("电脑离线 · 消息会留在手机，连上后发送"), 13, INK, true));
    if (!retrying)
      bar.addView(
          button(
              tr("重连"),
              Color.TRANSPARENT,
              BLUE,
              () -> {
                retries = 0;
                reconnect();
              }));
    fill(linkBar, bar);
  }

  boolean synced() {
    return fresh;
  }

  String computer() {
    return desktop == null ? "" : desktop.optString("id");
  }

  String draftKey() {
    return Outbox.key(computer(), project, session);
  }

  boolean offers(String method) {
    return !demo() && can.supports(method);
  }

  // Files, Git, pull requests and terminals work in the user's own projects.
  boolean offers(String method, String wid) {
    if (!offers(method)) return false;
    for (JSONObject w : rows(state, "workspaces"))
      if (wid.equals(w.optString("id")))
        return w.optString("owner").isEmpty() || w.optString("owner").equals("personal");
    return false;
  }

  // Why a waiting message can no longer go where it was written.
  String unavailable(Outbox.Item item) {
    boolean found = false;
    for (JSONObject w : rows(state, "workspaces"))
      found |= item.workspace.equals(w.optString("id"));
    if (!found) return tr("电脑上已没有这个项目");
    if (item.session.isEmpty()) return null;
    for (JSONObject task : tasks(item.workspace))
      if (item.session.equals(task.optString("id")))
        return locked(task) ? tr("会话已交给别处，不能再发送") : null;
    return tr("电脑上已没有这个会话");
  }

  static boolean locked(JSONObject task) {
    return task.optJSONObject("terminal") != null
        || "terminal".equals(task.optString("runtime"))
        || !task.optString("handedTo").isEmpty();
  }

  void refresh(boolean manual) {
    if (remote == null || connecting) return;
    if (loading) {
      dirty = true;
      return;
    }
    loading = true;
    Remote r = remote;
    String wid = project, sid = session;
    io.execute(
        () -> {
          try {
            JSONObject snap = r.call("snapshot", null);
            boolean mayWrite = "full".equals(snap.optString("role"));
            Capabilities found =
                r.transport.equals("demo") || fresh && mayWrite == full()
                    ? null
                    : Capabilities.probe(r::call, mayWrite);
            JSONObject history =
                sid == null || sid.isEmpty()
                    ? null
                    : r.call("transcript.get", obj("workspaceId", wid, "taskId", sid))
                        .optJSONObject("snapshot");
            ui.post(
                () -> {
                  if (remote != r) return;
                  state = snap;
                  if (found != null) can = found;
                  fresh = true;
                  remember(snap);
                  controls.updateSignal();
                  diagnostics.seen(snap);
                  workspace.synced();
                  if (session == null) home(manual);
                  else if (Objects.equals(session, sid) && Objects.equals(project, wid))
                    conversation(history);
                  done();
                  mail.drain();
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  if (remote != r) return;
                  if (!state.has("role")) {
                    disconnect(error(e));
                    return;
                  }
                  // A dead connection reports itself through lost().
                  if (e instanceof Remote.RpcException) toast(error(e));
                  done();
                });
          }
        });
  }

  // What the next start without the computer needs.
  private void remember(JSONObject snap) {
    if (demo()) return;
    JSONObject computer = desktop, kept = OfflineCache.keep(snap);
    disk.execute(
        () -> {
          try {
            cache.save(computer, kept, System.currentTimeMillis());
          } catch (Exception ignored) {
            // Only the offline list goes stale. Messages have their own warning.
          }
        });
  }

  // The state on screen is a saved project list, not yet the computer's own.
  boolean cached() {
    return state.has(OfflineCache.AT);
  }

  private void done() {
    loading = false;
    if (dirty && visible) {
      dirty = false;
      refresh(false);
    }
  }

  // Long optional tools must not lock chat, approvals or the terminal.
  private static boolean independent(String method) {
    return method.startsWith("files.")
        || method.startsWith("git.")
        || method.startsWith("pr.")
        || method.startsWith("automation.")
        || method.startsWith("bot.")
        || method.startsWith("terminal.")
        || method.startsWith("review.")
        || method.equals("task.action")
        || method.equals("task.cancel")
        || method.equals("runtime.stop")
        || method.equals("approval.answer")
        || method.equals("question.answer");
  }

  void write(String method, JSONObject params, Consumer<JSONObject> success) {
    if (!full()) return;
    if (remote == null) {
      if (offline) toast(tr("电脑离线，连上后再试"));
      return;
    }
    boolean exclusive = !independent(method);
    String key = method + params;
    if (exclusive ? writing : !busy.add(key)) {
      toast(tr("请等待操作完成"));
      return;
    }
    if (exclusive) {
      writing = true;
      if (session != null) {
        input.setEnabled(false);
        updateSend.run();
      }
    }
    Remote r = remote;
    io.execute(
        () -> {
          try {
            JSONObject result;
            if (method.equals("settings.save")) {
              JSONObject settings = r.call("snapshot", null).getJSONObject("settings");
              String k = params.getString("key");
              JSONObject base = settings;
              if (k.startsWith("compaction.")) {
                base = settings.optJSONObject("compaction");
                if (base == null) {
                  base = obj();
                  settings.put("compaction", base);
                }
                k = k.substring(11);
              }
              base.put(k, params.get("value"));
              result = r.call(method, settings);
            } else result = r.call(method, params);
            ui.post(
                () -> {
                  if (remote != r) return;
                  busy.remove(key);
                  if (exclusive) finishWrite();
                  boolean pendingRefresh = loading;
                  success.accept(result);
                  if (pendingRefresh || !loading) refresh(false);
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  if (remote == r) {
                    busy.remove(key);
                    if (exclusive) finishWrite();
                    toast(failure(method, e));
                  }
                });
          }
        });
  }

  private void finishWrite() {
    writing = false;
    if (session != null) {
      input.setEnabled(true);
      updateSend.run();
    }
  }

  // Send now, or keep the message until the computer is back. Later messages to
  // a conversation wait behind the ones already waiting for it.
  void send(
      String wid,
      String sid,
      String runtime,
      String permission,
      String content,
      List<Attachments.Item> files,
      Consumer<String> sent) {
    if (content.isEmpty() && files.isEmpty()) {
      toast(tr("请输入消息"));
      return;
    }
    if (!full() || keeping) return;
    String key = Outbox.key(computer(), wid, sid);
    if (offline || !demo() && mail.box.holds(computer(), wid, sid)) {
      JSONArray names = new JSONArray();
      for (Attachments.Item f : files) names.put(f.name);
      JSONObject settings = state.optJSONObject("settings");
      if (settings == null) settings = obj();
      // Defaults as they are now: they may be looser by the time this goes out.
      String tier = permission == null ? settings.optString("defaultPermission") : permission,
          kind = runtime == null ? settings.optString("defaultRuntime") : runtime;
      Outbox.Item item =
          new Outbox.Item(
              UUID.randomUUID().toString(),
              computer(),
              desktop.optString("pub"),
              wid,
              sid,
              kind,
              tier.isEmpty() ? "workspace" : tier,
              content,
              names,
              System.currentTimeMillis());
      keeping = true;
      mail.add(
          item,
          files,
          kept -> {
            keeping = false;
            if (!kept) return;
            attachments.sent(key, files);
            mail.draft(key, "");
            sent.accept(null);
            toast(offline ? tr("已留在手机，连上电脑后发送") : tr("已排在前面的消息之后"));
          });
      return;
    }
    JSONObject params =
        obj(
            "workspaceId",
            wid,
            "sessionId",
            sid.isEmpty() ? null : sid,
            "runtimeKind",
            sid.isEmpty() ? runtime : null,
            "permission",
            sid.isEmpty() ? permission : null,
            "text",
            content);
    if (!files.isEmpty())
      try {
        params.put("attachments", Attachments.json(files));
      } catch (JSONException e) {
        throw new IllegalStateException(e);
      }
    write(
        files.isEmpty() ? "task.send" : Capabilities.SEND_FILES,
        params,
        res -> {
          String id = res.optString("sessionId");
          if (id.isEmpty()) {
            toast(tr("电脑没有返回会话，请刷新确认"));
            return;
          }
          attachments.sent(key, files);
          mail.draft(key, "");
          sent.accept(id);
        });
  }

  boolean full() {
    return "full".equals(state.optString("role"));
  }

  static List<JSONObject> rows(JSONObject o, String field) {
    return Rules.rows(o, field);
  }

  boolean running(String id) {
    for (JSONObject runtime : rows(state, "runningRuntimes")) {
      JSONArray a = runtime.optJSONArray("Running");
      if (a != null)
        for (int i = 0; i < a.length(); i++) if (id.equals(a.optString(i))) return true;
    }
    return false;
  }

  String name(String wid) {
    if (!wid.isEmpty() && wid.equals(state.optString("scratchId"))) return tr("默认文件夹");
    for (JSONObject w : rows(state, "workspaces"))
      if (wid.equals(w.optString("id"))) return w.optString("name");
    return tr("默认文件夹");
  }

  List<JSONObject> tasks(String wid) {
    return rows(state.optJSONObject("tasks"), wid);
  }

  void back() {
    if (writing) {
      toast(tr("请等待操作完成"));
      return;
    }
    if (workspace.searching && session == null && project == null) {
      workspace.searching = false;
      home(true);
      return;
    }
    if (session != null) {
      workspace.runtime = workspace.permission = null;
      session = null;
      if (tab != 1) project = null;
    } else if (project != null) project = null;
    else tab = 0;
    limit = 50;
    home(true);
  }

  void switchTab(int i) {
    if (writing) return;
    workspace.searching = false;
    tab = i;
    project = session = null;
    limit = 50;
    home(true);
  }

  void home(boolean reset) {
    int y = reset ? 0 : scroll.getScrollY();
    if (!reset && (workspace.typing() || workspace.searching || voice.listening())) return;
    lastTranscript = "";
    input = code = null;
    historyView = waiting = null;
    updateSend = null;
    composer = null;
    jump = null;
    page();
    int pending = workspace.pending();
    if (project != null) {
      header.addView(pc.circle(R.drawable.ic_back, tr("返回"), this::back));
      grow(header, new Space(this));
      header.addView(
          pc.circle(R.drawable.ic_more, tr("项目操作"), () -> controls.projectMenu(project)));
    } else {
      ImageView me = pc.circle(R.drawable.ic_person, tr("我"), controls::me);
      pad(me, 8, 8);
      FrameLayout profile = new FrameLayout(this);
      profile.addView(me, dp(44), dp(44));
      View dot = new View(this);
      dot.setBackground(shape(offline ? subtle : GREEN, 6));
      FrameLayout.LayoutParams lp =
          new FrameLayout.LayoutParams(dp(7), dp(7), Gravity.END | Gravity.BOTTOM);
      lp.setMargins(0, 0, dp(5), dp(5));
      dot.setTranslationZ(dp(3));
      profile.addView(dot, lp);
      header.addView(profile);
      grow(header, new Space(this));
      if (tab != 2) {
        header.addView(
            pc.control(
                R.drawable.ic_search,
                tab == 1 ? tr("搜索项目") : tr("搜索会话"),
                MUTED,
                () -> {
                  workspace.searching = !workspace.searching;
                  home(true);
                }));
        if (full()) {
          Runnable r = tab == 0 ? this::newChat : () -> controls.dirs(null);
          TextView b = button(tab == 0 ? tr("新会话") : tr("新建项目"), WHITE, BLUE, r);
          pc.pill(b, r);
          header.addView(b);
        }
      }
      TextView title = pc.line(tr(TABS[tab]), 28, INK, true);
      title.setTypeface(Typeface.DEFAULT_BOLD);
      fill(body, title);
      gap(body, 14);
    }
    if (!full()) label(body, tr("当前连接只有查看权限"));
    if (cached())
      label(
          body,
          tr(
              "离线数据 · 项目列表来自%s的连接",
              Strings.ago(
                  Math.max(0, System.currentTimeMillis() - state.optLong(OfflineCache.AT))
                      / 60000)));
    if (project == null) diagnostics.updateNotice(body);
    if (tab == 2) workspace.todo(pending);
    else if (tab == 1 && project == null) workspace.projects();
    else workspace.messages();
    if (full() && (tab == 0 || tab == 1 && project != null) && !workspace.searching)
      workspace.quick();
    if (project == null) pc.navigation(pending);
    ScrollView sc = scroll;
    sc.post(() -> sc.scrollTo(0, y));
  }

  void newChat() {
    workspace.runtime = null;
    workspace.permission = null;
    if (project != null) {
      chat(project, "", tr("新建会话"));
      return;
    }
    String id = workspace.defaultWorkspace();
    if (id.isEmpty()) {
      toast(tr("请先在电脑上创建项目"));
      return;
    }
    workspace.runtime = "index";
    chat(id, "", tr("新建会话"));
  }

  private int entriesLimit;
  private LinearLayout historyView, waiting;

  // A conversation picked from a list, shown the way its kind is set to open.
  void openSession(String wid, String sid, String caption) {
    chat(wid, sid, caption);
    if (prefs.opensTerminal(workspace.terminal(sid), remote != null)) mirror.terminal();
  }

  void chat(String wid, String sid, String caption) {
    transcript = null;
    project = wid;
    session = sid;
    chatTitle = caption;
    lastTranscript = "";
    entriesLimit = 60;
    page();
    pc.chatTitle(wid, sid, caption);
    workspace.editing = null;
    historyView = column();
    fill(body, historyView);
    waiting = column();
    fill(body, waiting);
    if (sid.isEmpty()) pc.newChat(historyView, wid);
    else label(historyView, tr("正在读取会话…"));
    input = editor(sid.isEmpty() ? tr("给 %s 发消息…", pc.agentName(pc.agent(wid, sid))) : tr("继续说…"));
    input.setText(mail.draft(draftKey()));
    input.setSelection(input.length());
    jump = pc.circle(R.drawable.ic_expand, tr("回到最新"), () -> scroll.fullScroll(View.FOCUS_DOWN));
    LinearLayout.LayoutParams jp = new LinearLayout.LayoutParams(dp(38), dp(38));
    jp.gravity = Gravity.END;
    jp.rightMargin = dp(16);
    bottom.addView(jump, jp);
    jump.setVisibility(View.GONE);
    scroll.setOnScrollChangeListener(
        (v, x, y, oldX, oldY) -> {
          if (v == scroll && jump != null)
            jump.setVisibility(
                body.getHeight() - scroll.getHeight() - y > dp(110) ? View.VISIBLE : View.GONE);
        });
    composer =
        pc.composer(
            input,
            sid.isEmpty() ? controls::chatOptions : null,
            () -> {
              EditText field = input;
              String content = field.getText().toString().trim();
              send(
                  wid,
                  sid,
                  workspace.runtime,
                  workspace.permission,
                  content,
                  new ArrayList<>(attachments.list()),
                  id -> {
                    field.setText("");
                    if (id == null || input != field) return;
                    if (session.isEmpty()) {
                      chat(project, id, content.isEmpty() ? tr("附件") : content);
                    } else {
                      toast(tr("已发送"));
                      scroll.post(() -> scroll.fullScroll(View.FOCUS_DOWN));
                    }
                  });
            },
            sid.isEmpty() ? null : this::cancelTurn);
    pc.watch(input, s -> mail.draft(Outbox.key(computer(), wid, sid), s));
    composer.setVisibility(full() ? View.VISIBLE : View.GONE);
    if (!sid.isEmpty()) refresh(true);
    else if (full()) {
      EditText field = input;
      field.requestFocus();
      field.postDelayed(
          () -> {
            if (input == field && field.hasFocus() && controls.dialogs.isEmpty())
              getSystemService(InputMethodManager.class).showSoftInput(field, 0);
          },
          180);
    }
  }

  void cancelTurn() {
    if (session == null || session.isEmpty()) return;
    controls.confirm(
        tr("停止当前任务？"),
        chatTitle,
        () ->
            write(
                "task.cancel",
                obj("workspaceId", project, "sessionId", session),
                res -> {
                  controls.close();
                  toast(res.optBoolean("cancelled") ? tr("已停止") : tr("当前没有运行中的任务"));
                }));
  }

  private JSONObject transcript;

  private void conversation(JSONObject history) {
    transcript = history;
    boolean writable = full();
    for (JSONObject task : tasks(project))
      if (session.equals(task.optString("id")) && locked(task)) writable = false;
    composer.setVisibility(writable ? View.VISIBLE : View.GONE);
    updateSend.run();
    if (session.isEmpty()) return;
    String fingerprint =
        (history == null ? "" : history.optLong("seq") + ":" + history.optJSONArray("entries"))
            + state.optJSONArray("pendingApprovals")
            + state.optJSONArray("pendingQuestions")
            + writable
            + running(session);
    if (fingerprint.equals(lastTranscript)) return;
    lastTranscript = fingerprint;
    int y = scroll.getScrollY();
    boolean follow = body.getHeight() - scroll.getHeight() - y < dp(90);
    waiting.removeAllViews();
    requests(waiting);
    historyView.removeAllViews();
    List<JSONObject> all = rows(history, "entries");
    if (all.isEmpty())
      label(historyView, session.isEmpty() ? tr("发送消息以新建会话") : tr("暂无已保存的对话，稍后刷新查看。"));
    if (all.size() > entriesLimit)
      fill(
          historyView,
          button(
              tr("加载更早的消息"),
              TINT,
              BLUE,
              () -> {
                int previous = body.getHeight();
                entriesLimit += 60;
                lastTranscript = "";
                conversation(history);
                scroll.post(() -> scroll.scrollTo(0, body.getHeight() - previous));
              }));
    reader.transcript(historyView, all.subList(Math.max(0, all.size() - entriesLimit), all.size()));
    workspace.stats(historyView, all);
    workspace.live(historyView, all);
    if (!writable) label(waiting, tr("当前会话仅供查看"));

    ScrollView sc = scroll;
    sc.post(() -> sc.scrollTo(0, follow ? body.getHeight() : y));
  }

  void requests(LinearLayout target) {
    for (String field : new String[] {"pendingApprovals", "pendingQuestions"}) {
      boolean approval = field.equals("pendingApprovals");
      List<JSONObject> pendingList = rows(state, field);
      if (session == null && !pendingList.isEmpty())
        pc.section(target, (approval ? tr("审批  ") : tr("要你回答  ")) + pendingList.size());
      for (JSONObject pending : pendingList) {
        JSONObject req = pending.optJSONObject("request");
        if (req == null) continue;
        String wid = pending.optString("workspaceId"),
            sid = req.optString("sessionId"),
            id = req.optString("requestId");
        if (session != null && (!project.equals(wid) || !session.equals(sid))) continue;
        LinearLayout box = card(target);
        box.setBackground(shape(pc.tint(waitColor), 18));
        LinearLayout head = row();
        String tool = req.optString("toolName", tr("操作")), reason = req.optString("reason");
        String verb = tool.equals("bash") || tool.equals("shell") ? tr("运行命令") : tr("执行 ") + tool;
        TextView title =
            text(
                approval ? tr("等你确认 · %s 想%s", pc.agentName(pc.agent(wid, sid)), verb) : tr("等你回答"),
                15,
                INK,
                true);
        head.addView(pc.icon(R.drawable.ic_diamond, 12, waitColor));
        pc.gap(head, 6);
        grow(head, title);
        if (session == null) {
          String taskTitle = name(wid);
          for (JSONObject task : tasks(wid))
            if (sid.equals(task.optString("id"))) taskTitle = task.optString("title", taskTitle);
          String caption = taskTitle;
          TextView which = pc.line(name(wid) + " 〉", 12, subtle, false);
          which.setMaxWidth(dp(94));
          head.addView(which);
          action(head, 0, () -> openSession(wid, sid, caption));
        }
        fill(box, head);
        gap(box, 7);
        if (approval) {
          int sep = reason.indexOf("：");
          label(box, sep > 0 ? reason.substring(0, sep) : reason);
          if (sep > 0) {
            TextView command = text(reason.substring(sep + 1).trim(), 14, INK, false);
            command.setTypeface(Typeface.MONOSPACE);
            pad(command, 10, 9);
            command.setBackground(shape(WHITE, 8));
            command.setTextIsSelectable(true);
            fill(box, command);
          }
          gap(box, 12);
          if (!full()) continue;
          LinearLayout actions = row();
          grow(actions, button(tr("拒绝"), pc.tint(subtle), INK, () -> answer(id, "rejected")));
          pc.gap(actions, 8);
          grow(
              actions,
              button(
                  tr("允许一次"),
                  BLUE,
                  WHITE,
                  () ->
                      new AlertDialog.Builder(this)
                          .setTitle(tr("允许一次 · ") + tool)
                          .setMessage(reason)
                          .setNegativeButton(tr("取消"), null)
                          .setPositiveButton(tr("允许一次"), (d, w) -> answer(id, "allowed-once"))
                          .show()));
          fill(box, actions);
        } else {
          List<JSONObject> questions = rows(req, "questions");
          for (JSONObject q : questions) fill(box, text(q.optString("question"), 16, INK, true));
          if (full() && !questions.isEmpty()) {
            JSONObject q = questions.get(0);
            boolean simple =
                questions.size() == 1
                    && !q.optBoolean("multiSelect")
                    && q.optString("detail").isEmpty()
                    && !rows(q, "options").isEmpty();
            if (simple)
              for (JSONObject opt : rows(q, "options")) {
                String label = opt.optString("label");
                LinearLayout choice = column();
                action(
                    choice,
                    WHITE,
                    () -> {
                      JSONObject answer =
                          obj(
                              "id",
                              q.optString("id"),
                              "selected",
                              new JSONArray().put(label),
                              "custom",
                              "");
                      write(
                          "question.answer",
                          obj("requestId", id, "answers", new JSONArray().put(answer)),
                          r -> toast(tr("已提交回答")));
                    });
                pad(choice, 11, 8);
                fill(choice, text(label, 15, INK, true));
                if (!opt.optString("description").isEmpty())
                  fill(choice, text(opt.optString("description"), 13, subtle, false));
                gap(box, 6);
                fill(box, choice);
              }
            fill(
                box,
                button(
                    simple ? tr("其他回答…") : tr("回答问题"), 0, MUTED, () -> questions(id, questions)));
          }
        }
      }
    }
  }

  private void answer(String id, String outcome) {
    write(
        "approval.answer",
        obj("requestId", id, "outcome", outcome),
        result -> toast(tr("已提交审批结果")));
  }

  private void questions(String id, List<JSONObject> questions) {
    ScrollView list = new ScrollView(this);
    LinearLayout form = column();
    pad(form, 18, 14);
    list.addView(form);
    List<EditText> custom = new ArrayList<>();
    List<List<CheckBox>> options = new ArrayList<>();
    for (JSONObject q : questions) {
      fill(form, text(q.optString("question"), 17, INK, true));
      if (!q.optString("detail").isEmpty()) reader.prose(form, q.optString("detail"));
      List<CheckBox> choices = new ArrayList<>();
      options.add(choices);
      for (JSONObject opt : rows(q, "options")) {
        CheckBox box = new CheckBox(this);
        box.setText(opt.optString("label"));
        box.setMinHeight(dp(48));
        choices.add(box);
        fill(form, box);
        if (!opt.optString("description").isEmpty()) label(form, opt.optString("description"));
        if (!q.optBoolean("multiSelect"))
          box.setOnCheckedChangeListener(
              (b, checked) -> {
                if (checked) for (CheckBox other : choices) if (other != b) other.setChecked(false);
              });
      }
      EditText e = editor(tr("填写回答"));
      custom.add(e);
      fill(form, e);
      gap(form, 14);
    }
    dialog =
        new AlertDialog.Builder(this)
            .setTitle(tr("回答问题"))
            .setView(list)
            .setNegativeButton(tr("取消"), null)
            .setPositiveButton(tr("提交"), null)
            .show();
    AlertDialog current = dialog;
    current.setOnDismissListener(
        d -> {
          if (dialog == current) dialog = null;
        });
    current
        .getButton(AlertDialog.BUTTON_POSITIVE)
        .setOnClickListener(
            v -> {
              JSONArray answers = new JSONArray();
              for (int i = 0; i < questions.size(); i++) {
                JSONArray selected = new JSONArray();
                for (CheckBox box : options.get(i))
                  if (box.isChecked()) selected.put(box.getText().toString());
                String reply = custom.get(i).getText().toString().trim();
                if (selected.length() == 0 && reply.isEmpty()) {
                  toast(tr("请回答每个问题"));
                  return;
                }
                answers.put(
                    obj(
                        "id",
                        questions.get(i).optString("id"),
                        "selected",
                        selected,
                        "custom",
                        reply));
              }
              write(
                  "question.answer",
                  obj("requestId", id, "answers", answers),
                  res -> {
                    current.dismiss();
                    toast(tr("已提交回答"));
                  });
            });
  }
}
