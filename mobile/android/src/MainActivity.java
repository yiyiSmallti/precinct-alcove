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
import java.util.function.*;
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
  private Vault vault;
  JSONObject computers = obj(), account;
  final Controls controls = new Controls(this);
  final Workspace workspace = new Workspace(this);
  final Mirror mirror = new Mirror(this);
  final RemoteDesktop remoteDesktop = new RemoteDesktop(this);
  final Reader reader = new Reader(this);
  final Conversation conversation = new Conversation(this);
  final Opening opening = new Opening(this);
  Connection connection;
  final Attachments attachments = new Attachments(this);
  final VoiceInput voice = new VoiceInput(this);
  final Links links = new Links(this);
  final Settings settings = new Settings(this);
  final TerminalSettings terminalSettings = new TerminalSettings(this);
  final Diagnostics diagnostics = new Diagnostics(this);
  Prefs prefs;
  Mailbox mail;
  OfflineCache cache;
  ChatCache chats;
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

  // The group chats, into the snapshot's "rooms" so every list reads them
  // from one place. Asked of a desktop that has them (Capabilities.ROOM_LIST);
  // an older one is left without, silently, and is not asked again.
  private String roomsDrawn = "";

  void loadRooms() {
    if (remote == null || !offers(Capabilities.ROOM_LIST)) return;
    query(
        "room.list",
        null,
        r -> {
          try {
            state.put("rooms", r.getJSONArray("rooms"));
          } catch (Exception ignored) {
          }
          workspace.changed(false);
          // The list on screen (消息) shows them: redraw it when the rows
          // moved and nothing else is open, keeping the scroll place.
          String print = r.toString();
          if (print.equals(roomsDrawn) || session != null || project != null || tab != 0) return;
          roomsDrawn = print;
          home(false);
        },
        m -> {});
  }

  // An older desktop: say so, and stop offering it.
  private String failure(String method, Exception e) {
    if (!(e instanceof Remote.RpcException)) return demo() ? error(e) : tr("连接已断开或超时，请重连后确认操作结果");
    if (!((Remote.RpcException) e).methodNotFound()) return error(e);
    can.missing(method);
    return tr("这台电脑的 Alcove 版本较旧，还不支持这项操作");
  }

  JSONObject phone, desktop, state = obj();
  Remote remote;
  volatile boolean visible;
  private boolean writing;
  // The write on its way may be cut off without harm.
  private boolean harmless;
  // The connection dropped. The last state stays on screen while it is retried.
  boolean offline, retrying;
  int generation, tab, limit = 50;
  String project, session, chatTitle;
  LinearLayout root, body, header, bottom;
  ScrollView scroll;
  EditText input, code;
  Runnable updateSend;
  LinearLayout composer;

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
    chats = new ChatCache(new java.io.File(getFilesDir(), "chats"), vault::seal, vault::open);
    connection = new Connection(this);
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
    // Not again when the system brings an old screen back.
    if (saved == null && opening.take(getIntent())) desktop = opening.computer();
    welcome("");
    if (desktop != null) connect(null);
  }

  @Override
  protected void onNewIntent(Intent i) {
    super.onNewIntent(i);
    if (opening.take(i)) opening.go();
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
    if (connection.connecting) return;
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
    conversation.look();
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
    connection.front();
    diagnostics.checkUpdate(false);
    remoteDesktop.resume();
  }

  @Override
  protected void onStop() {
    visible = false;
    remoteDesktop.stop();
    voice.cancel();
    mail.flush();
    conversation.keep(true);
    connection.away();
    super.onStop();
  }

  @Override
  protected void onDestroy() {
    controls.discard();
    mirror.close();
    remoteDesktop.destroy();
    conversation.leave();
    connection.end();
    io.shutdownNow();
    typing.shutdownNow();
    voice.cancel();
    mail.flush();
    disk.shutdown();
    diagnostics.close();
    ui.removeCallbacksAndMessages(null);
    if (scanner != null) scanner.close();
    reader.clear();
    super.onDestroy();
  }

  @Override
  public void onBackPressed() {
    if (connection.connecting) disconnect("");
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
    t.setMinHeight(dp(48));
    t.setMinWidth(dp(48));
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
    e.setMinHeight(dp(48));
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

  void page() {
    remoteDesktop.closePreview(getWindow());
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
    LinearLayout link = column();
    fill(root, link);
    connection.bind(link);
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

  void title(String s) {
    TextView t = text(s, 23, INK, true);
    pc.heading(t);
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

  void welcome(String reason) {
    page();
    header.setVisibility(View.GONE);
    pad(body, 20, 14);
    gap(body, 14);
    FrameLayout emblem = new FrameLayout(this);
    emblem.addView(pc.indexAvatar(64), -1, -1);
    ImageView manual = pc.icon(R.drawable.ic_edit, 64, BLUE);
    pad(manual, 16, 16);
    manual.setBackground(shape(TINT, 32));
    manual.setVisibility(View.INVISIBLE);
    emblem.addView(manual, -1, -1);
    body.addView(emblem, dp(64), dp(64));
    gap(body, 14);
    TextView heading = text(tr("连接你的电脑"), 29, INK, true);
    pc.heading(heading);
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
      label(saved, connection.connecting ? tr("正在建立加密连接…") : tr("已配对的电脑"));
      gap(saved, 6);
      fill(
          saved,
          button(
              connection.connecting ? tr("取消连接") : tr("重新连接"),
              BLUE,
              WHITE,
              () -> {
                if (connection.connecting) disconnect("");
                else connect(null);
              }));
      if (!connection.connecting) fill(saved, button(tr("忘记这台电脑"), WHITE, RED, this::forget));
    }
    if (connection.connecting) return;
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
              remoteDesktop.forget(id);
              Link.get(this).alerts.forget(id);
              disk.execute(
                  () -> {
                    cache.forget(id);
                    chats.forget(id);
                  });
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
    remoteDesktop.close();
    workspace.reset();
    voice.cancel();
    mail.flush();
    conversation.leave();
    if (demo()) {
      mail.box.forget(computer());
      desktop = realDesktop;
      realDesktop = null;
    }
    connection.disconnect();
    can = new Capabilities();
    attachments.reset();
    project = session = null;
    tab = 0;
    // Another computer (or none): its rooms are not this one's, and what
    // was drawn for the old one says nothing about the new.
    roomsDrawn = "";
    state = obj();
    input = code = null;
    updateSend = null;
    composer = null;
    writing = false;
    busy.clear();
    welcome(reason);
  }

  boolean demo() {
    return remote != null && remote.transport.equals("demo");
  }

  JSONObject realDesktop;

  void connect(String raw) {
    connection.connect(raw);
  }

  void reconnect() {
    connection.reconnect();
  }

  boolean synced() {
    return connection.synced();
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
    connection.refresh(Needs.ALL, manual);
  }

  // The state on screen is a saved project list, not yet the computer's own.
  boolean cached() {
    return state.has(OfflineCache.AT);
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
    write(method, params, success, false, null);
  }

  // once says a write that is cut off comes to no harm, so nobody has to check.
  // cut is told of one, also after the connection is gone, and says whether it
  // saw to it.
  void write(
      String method,
      JSONObject params,
      Consumer<JSONObject> success,
      boolean once,
      BooleanSupplier cut) {
    write(method, params, success, once, cut, null);
  }

  // A write that may be tried again, whose failure is told to the page
  // rather than only toasted (a group message that did not go).
  void write(String method, JSONObject params, Consumer<JSONObject> success, Consumer<Exception> failed) {
    write(method, params, success, false, null, failed);
  }

  // failed is told why a write did not go, also when the connection to this
  // computer is what ended it: for a page that keeps what was not sent and offers it again. Without it
  // the failure is only toasted.
  void write(
      String method,
      JSONObject params,
      Consumer<JSONObject> success,
      boolean once,
      BooleanSupplier cut,
      Consumer<Exception> failed) {
    if (!full()) {
      if (failed != null) failed.accept(new java.io.IOException(tr("当前连接只有查看权限")));
      return;
    }
    if (remote == null) {
      if (offline) toast(tr("电脑离线，连上后再试"));
      if (failed != null) failed.accept(new java.io.IOException(tr("电脑离线，连上后再试")));
      return;
    }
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
      harmless = once;
      if (session != null) {
        input.setEnabled(false);
        updateSend.run();
      }
    }
    Remote r = remote;
    String computer = computer();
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
                  success.accept(result);
                  refresh(false);
                  opening.go();
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  boolean here = remote == r,
                      seen =
                          cut != null
                              && !(e instanceof Remote.RpcException)
                              && computer.equals(computer())
                              && cut.getAsBoolean();
                  if (!here) {
                    // The page still has to keep what may not have gone.
                    if (failed != null && computer.equals(computer())) failed.accept(e);
                    return;
                  }
                  busy.remove(key);
                  if (exclusive) finishWrite();
                  // failure() also marks an older desktop's method missing.
                  String why = failure(method, e);
                  if (failed != null) failed.accept(e);
                  else if (!seen) toast(why);
                  opening.go();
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

  // The connection is gone, and what was on its way with it.
  void cutOff() {
    if (writing) finishWrite();
    busy.clear();
  }

  boolean unsure() {
    return writing && !harmless || !busy.isEmpty();
  }

  boolean writing() {
    return writing;
  }

  // Something sent has no answer yet, or none the screen has taken.
  boolean waits() {
    return writing || asking > 0 || !busy.isEmpty();
  }

  void send(
      String wid,
      String sid,
      String runtime,
      String permission,
      String content,
      List<Attachments.Item> files,
      Consumer<String> sent) {
    conversation.send(wid, sid, runtime, permission, content, files, sent);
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

  // False when what is being typed kept it as it was.
  boolean home(boolean reset) {
    int y = reset ? 0 : scroll.getScrollY();
    if (!reset && workspace.searching && workspace.updateSearch != null
        && session == null && project == null && tab == 0) {
      workspace.updateSearch.run();
      return true;
    }
    if (!reset && (workspace.typing() || workspace.searching || voice.listening())) return false;
    workspace.updateSearch = null;
    conversation.leave();
    input = code = null;
    updateSend = null;
    composer = null;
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
      me.setContentDescription(tr("我") + (offline ? " · " + tr("离线") : ""));
      profile.addView(me, dp(48), dp(48));
      View dot = new View(this);
      dot.setBackground(shape(offline ? subtle : GREEN, 6));
      FrameLayout.LayoutParams lp =
          new FrameLayout.LayoutParams(dp(7), dp(7), Gravity.END | Gravity.BOTTOM);
      lp.setMargins(0, 0, dp(7), dp(7));
      dot.setTranslationZ(dp(3));
      profile.addView(dot, lp);
      header.addView(profile);
      if (tab == 0) {
        TextView heading = pc.line(tr(TABS[tab]), 19, INK, true);
        pc.heading(heading);
        pad(heading, 10, 0);
        grow(header, heading);
      } else grow(header, new Space(this));
      if (tab != 2) {
        if (tab == 0) pc.desktopButton(false);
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
      if (tab != 0) {
        TextView title = pc.line(tr(TABS[tab]), 28, INK, true);
        pc.heading(title);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        fill(body, title);
        gap(body, 14);
      }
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
    return true;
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

  void openSession(String wid, String sid, String caption) {
    conversation.pick(wid, sid, caption);
  }

  void chat(String wid, String sid, String caption) {
    conversation.open(wid, sid, caption);
  }

  void requests(LinearLayout target) {
    conversation.requests(target);
  }
}
