package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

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
  static final int INK = 0xff182639,
      MUTED = 0xff596b81,
      BLUE = 0xff205ac3,
      TINT = 0xffe5efff,
      BG = 0xfff5f7fa,
      GREEN = 0xff13735b,
      RED = 0xffad342d,
      WHITE = Color.WHITE;
  private static final String[] TABS = {"消息", "项目", "待办", "设备"};
  final ExecutorService io = Executors.newSingleThreadExecutor();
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
      toast("无法保存配对，请检查手机存储空间和密钥库");
      return false;
    }
  }

  void selectComputer(JSONObject target) {
    disconnect("");
    desktop = target;
    connect(null);
  }

  void addComputer() {
    disconnect("");
    desktop = null;
    welcome("");
  }

  void notifications(boolean on) {
    getSharedPreferences("options", 0).edit().putBoolean("notify", on).apply();
    if (on) LinkService.start(this);
    else LinkService.stop(this);
    if (remote != null && tab == 3) home(false);
  }

  void query(String method, JSONObject params, Consumer<JSONObject> callback) {
    Remote owner = remote;
    if (owner == null) return;
    io.execute(
        () -> {
          try {
            JSONObject result = owner.call(method, params);
            ui.post(
                () -> {
                  if (remote == owner) callback.accept(result);
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  if (remote == owner) toast(error(e));
                });
          }
        });
  }

  void push(Remote owner, String method, JSONObject p) {
    if (method.startsWith("remote.screen.") || method.equals("remote.terminal.frame")) {
      mirror.frame(owner, method, p);
      return;
    }
    if (method.equals("remote.taskAlert") || method.endsWith(".new")) {
      ui.post(
          () -> {
            if (remote == owner && !visible)
              LinkService.alert(
                  this,
                  desktop.optString("name", "AlcoveGO"),
                  p.optString("message", "有新的待处理事项"),
                  p.optString("id", method).hashCode());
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
  int generation, tab, limit = 50;
  String project, session, chatTitle, lastTranscript = "";
  LinearLayout root, body, header, bottom;
  ScrollView scroll;
  EditText input, code;
  private TextView send, stop;
  private AlertDialog dialog;

  @Override
  protected void onCreate(Bundle saved) {
    super.onCreate(saved);
    vault = new Vault(this);
    root = column();
    root.setBackgroundColor(BG);
    fitInsets(root);
    setContentView(root);
    try {
      JSONObject record = vault.load();
      phone = record.optJSONObject("phone");
      desktop = record.optJSONObject("desktop");
      account = record.optJSONObject("account");
      if (record.optJSONObject("computers") != null) computers = record.optJSONObject("computers");
      if (desktop != null) computers.put(desktop.getString("id"), desktop);
    } catch (Exception e) {
      toast("无法读取本机配对记录，请重新配对");
    }
    welcome("");
    if (desktop != null) connect(null);
  }

  @Override
  protected void onStart() {
    super.onStart();
    visible = true;
    if (remote != null && !connecting && !demo()) LinkService.start(this);
    if (remote != null && !connecting) refresh(false);
  }

  @Override
  protected void onStop() {
    visible = false;
    mirror.stopScreen();
    ui.removeCallbacks(reload);
    scheduled = false;
    super.onStop();
  }

  @Override
  protected void onDestroy() {
    generation++;
    if (dialing != null) dialing.cancel(true);
    if (dialog != null) dialog.dismiss();
    controls.close();
    mirror.close();
    if (remote != null) remote.close();
    remote = null;
    io.shutdownNow();
    ui.removeCallbacksAndMessages(null);
    LinkService.stop(this);
    super.onDestroy();
  }

  @Override
  public void onBackPressed() {
    if (connecting) disconnect("");
    else if (session != null || project != null || tab != 0) back();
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
    TextView t = text(s, 15, fg, true);
    action(t, bg, r);
    t.setGravity(Gravity.CENTER);
    t.setMinHeight(dp(48));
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
    e.setBackground(shape(WHITE, 14));
    e.setHint(hint);
    e.setHintTextColor(MUTED);
    e.setTextColor(INK);
    e.setTextSize(16);
    e.setMinHeight(dp(52));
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
    return msg == null || msg.isEmpty() ? "无法完成操作，请确认电脑在线后重试" : msg;
  }

  private void page() {
    getSystemService(InputMethodManager.class).hideSoftInputFromWindow(root.getWindowToken(), 0);
    root.removeAllViews();
    code = null;
    header = row();
    pad(header, 12, 6);
    fill(root, header);
    scroll = new ScrollView(this);
    body = column();
    pad(body, 18, 12);
    scroll.addView(body, -1, -2);
    grow(root, scroll);
    bottom = column();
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
    v.setBackground(shape(WHITE, 18));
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
    gap(body, 38);
    ImageView icon = new ImageView(this);
    icon.setImageResource(R.drawable.alcove);
    icon.setBackground(shape(WHITE, 18));
    icon.setClipToOutline(true);
    body.addView(icon, dp(68), dp(68));
    gap(body, 18);
    fill(body, text("AlcoveGO", 33, INK, true));
    label(body, "用手机查看电脑上的任务，随时回复和审批。");
    gap(body, 22);
    if (!reason.isEmpty()) {
      fill(body, text(reason, 15, RED, false));
      gap(body, 14);
    }
    if (desktop != null) {
      LinearLayout saved = card(body);
      fill(saved, text(desktop.optString("name"), 19, INK, true));
      label(saved, connecting ? "正在建立加密连接…" : "已配对的电脑");
      gap(saved, 6);
      fill(
          saved,
          button(
              connecting ? "取消连接" : "重新连接",
              BLUE,
              WHITE,
              () -> {
                if (connecting) disconnect("");
                else connect(null);
              }));
      if (!connecting) fill(saved, button("忘记这台电脑", WHITE, RED, this::forget));
    }
    if (connecting) return;
    controls.computers(body);
    LinearLayout info = card(body);
    fill(info, text(desktop == null ? "连接电脑" : "配对其他电脑", 19, INK, true));
    label(info, "让手机和电脑接入同一网络。在电脑上打开 Alcove，进入「设置 › 设备」，点击「生成配对码」。");
    gap(info, 12);
    fill(info, button("扫描二维码", BLUE, WHITE, this::scan));
    gap(body, 5);
    code = editor("或在这里粘贴配对码");
    code.setMaxLines(3);
    code.setInputType(
        InputType.TYPE_CLASS_TEXT
            | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
            | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
    code.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
    fill(body, code);
    gap(body, 10);
    fill(body, button("使用配对码连接", TINT, BLUE, () -> connect(code.getText().toString())));
    gap(body, 16);
    label(body, "连接采用端到端加密。配对时，请核对两端的安全码。");
    controls.option(body, "本机演示 · 不连接电脑", () -> connect(Demo.CODE));
  }

  private void scan() {
    if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED)
      requestPermissions(new String[] {Manifest.permission.CAMERA}, 1);
    else startActivityForResult(new Intent(this, ScanActivity.class), 1);
  }

  @Override
  public void onRequestPermissionsResult(int req, String[] permissions, int[] results) {
    if (req == 2) {
      notifications(results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED);
      return;
    }
    if (results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED) scan();
    else toast("相机权限未开启，仍可粘贴配对码");
  }

  @Override
  protected void onActivityResult(int req, int result, Intent data) {
    super.onActivityResult(req, result, data);
    if (req == 1 && result == RESULT_OK && data != null) connect(data.getStringExtra("code"));
  }

  private void forget() {
    new AlertDialog.Builder(this)
        .setTitle("忘记这台电脑？")
        .setMessage("将删除手机上的配对记录。要撤销授权，请同时在电脑的设备列表中移除本机。")
        .setNegativeButton("取消", null)
        .setPositiveButton(
            "忘记",
            (d, w) -> {
              String id = desktop.optString("id");
              computers.remove(id);
              if (account != null && id.equals(account.optString("by"))) account = null;
              if (computers.length() == 0 && account == null) {
                vault.clear();
                phone = desktop = null;
              } else if (!saveDevice(phone, null, computers, account)) return;
              disconnect("");
            })
        .show();
  }

  void disconnect(String reason) {
    controls.close();
    mirror.close();
    workspace.reset();
    LinkService.stop(this);
    generation++;
    if (dialing != null) dialing.cancel(true);
    ui.removeCallbacks(reload);
    scheduled = false;
    if (dialog != null) {
      dialog.dismiss();
      dialog = null;
    }
    if (demo()) {
      desktop = realDesktop;
      realDesktop = null;
    }
    if (remote != null) remote.close();
    remote = null;
    project = session = null;
    tab = 0;
    state = obj();
    lastTranscript = "";
    input = code = null;
    historyView = waiting = null;
    send = stop = null;
    loading = dirty = writing = connecting = false;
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
      title("正在连接");
      label(body, "正在核验电脑身份…");
      fill(body, button("取消", WHITE, BLUE, () -> disconnect("")));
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
                      dialog =
                          new AlertDialog.Builder(this)
                              .setTitle("核对安全码")
                              .setMessage(
                                  r.desktop.optString("name")
                                      + "\n\n"
                                      + r.safety
                                      + "\n\n请在电脑的设备列表核对这部手机的安全码。两端一致才可以继续。")
                              .setCancelable(false)
                              .setPositiveButton("一致，继续", (d, w) -> accepted(r, identity))
                              .setNegativeButton(
                                  "不一致，断开", (d, w) -> disconnect("已断开，请在电脑的设备列表移除本次配对。"))
                              .show();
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
      disconnect("无法保存配对");
      return;
    }
    r.receive = (method, params) -> push(r, method, params);
    if (visible) LinkService.start(this);
    dialog = null;
    connecting = false;
    phone = identity;
    desktop = r.desktop;
    page();
    title("正在同步");
    label(body, "正在获取项目和会话…");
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
                  if (remote == r) disconnect("与电脑的连接已断开，请重连后确认任务状态。");
                }));
    refresh(true);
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
            JSONObject history =
                sid == null || sid.isEmpty()
                    ? null
                    : r.call("transcript.get", obj("workspaceId", wid, "taskId", sid))
                        .optJSONObject("snapshot");
            ui.post(
                () -> {
                  if (remote != r) return;
                  state = snap;
                  controls.updateSignal();
                  workspace.synced();
                  if (session == null) home(manual);
                  else if (Objects.equals(session, sid) && Objects.equals(project, wid))
                    conversation(history);
                  done();
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  if (remote != r) return;
                  if (!state.has("role")) {
                    disconnect(error(e));
                    return;
                  }
                  toast(error(e));
                  done();
                });
          }
        });
  }

  private void done() {
    loading = false;
    if (dirty && visible) {
      dirty = false;
      refresh(false);
    }
  }

  void write(String method, JSONObject params, Consumer<JSONObject> success) {
    if (writing || remote == null || !full()) return;
    writing = true;
    if (session != null) {
      send.setText("处理中");
      input.setEnabled(false);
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
                  finishWrite();
                  boolean pendingRefresh = loading;
                  success.accept(result);
                  if (pendingRefresh || !loading) refresh(false);
                });
          } catch (Exception e) {
            ui.post(
                () -> {
                  if (remote == r) {
                    finishWrite();
                    toast(error(e));
                  }
                });
          }
        });
  }

  private void finishWrite() {
    writing = false;
    if (session != null) {
      send.setText("发送");
      input.setEnabled(true);
    }
  }

  boolean full() {
    return "full".equals(state.optString("role"));
  }

  static List<JSONObject> rows(JSONObject o, String field) {
    List<JSONObject> list = new ArrayList<>();
    JSONArray a = o == null ? null : o.optJSONArray(field);
    if (a != null)
      for (int i = 0; i < a.length(); i++)
        if (a.optJSONObject(i) != null) list.add(a.optJSONObject(i));
    return list;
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
    for (JSONObject w : rows(state, "workspaces"))
      if (wid.equals(w.optString("id"))) return w.optString("name");
    return "默认文件夹";
  }

  List<JSONObject> tasks(String wid) {
    return rows(state.optJSONObject("tasks"), wid);
  }

  private void back() {
    if (writing) {
      toast("请等待操作完成");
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
    tab = i;
    project = session = null;
    limit = 50;
    home(true);
  }

  void home(boolean reset) {
    int y = reset ? 0 : scroll.getScrollY();
    if (!reset && workspace.typing()) return;
    lastTranscript = "";
    input = code = null;
    historyView = waiting = null;
    send = stop = null;
    page();
    if (project != null) header.addView(button("返回", BG, BLUE, this::back));
    title(project == null ? TABS[tab] : name(project));
    header.addView(button("刷新", BG, BLUE, () -> refresh(true)));
    int pending = workspace.pending();
    if (!full()) label(body, "当前连接只有查看权限");
    if (tab == 3 && demo()) {
      label(body, "演示电脑 · 仅使用本机示例数据");
      controls.option(body, "模型与设置", controls::settings);
      controls.option(body, "退出演示", () -> disconnect(""));
    } else if (tab == 3) {
      LinearLayout v = card(body);
      fill(v, text(desktop.optString("name"), 20, INK, true));
      label(v, controls.transport() + "  ·  端到端加密");
      gap(v, 16);
      label(v, "安全码");
      fill(v, text(remote.safety, 17, INK, true));
      controls.device();
      fill(body, button("断开连接", WHITE, BLUE, () -> disconnect("")));
      gap(body, 10);
      fill(body, button("忘记这台电脑", WHITE, RED, this::forget));
    } else if (tab == 2) {
      workspace.todo(pending);
    } else if (tab == 1 && project == null) {
      workspace.projects();
    } else {
      workspace.messages();
    }
    if (full() && (tab == 0 || tab == 1 && project != null)) workspace.quick();
    LinearLayout nav = row();
    nav.setBackgroundColor(WHITE);
    pad(nav, 8, 8);
    for (int i = 0; i < 4; i++) {
      int index = i;
      grow(
          nav,
          button(
              TABS[i] + (i == 2 && pending > 0 ? " " + pending : ""),
              tab == i ? TINT : WHITE,
              tab == i ? BLUE : MUTED,
              () -> switchTab(index)));
    }
    fill(bottom, nav);
    ScrollView sc = scroll;
    sc.post(() -> sc.scrollTo(0, y));
  }

  void item(String title, String detail, boolean active, Runnable click) {
    LinearLayout c = card(body);
    action(c, WHITE, click);
    pad(c, 16, 13);
    TextView h = text(title, 17, INK, true);
    h.setMaxLines(2);
    h.setEllipsize(TextUtils.TruncateAt.END);
    fill(c, h);
    gap(c, 4);
    TextView sub = text(detail, 13, active ? GREEN : MUTED, false);
    sub.setSingleLine();
    sub.setEllipsize(TextUtils.TruncateAt.END);
    fill(c, sub);
  }

  void newChat() {
    workspace.runtime = null;
    workspace.permission = null;
    if (project != null) {
      chat(project, "", "新建会话");
      return;
    }
    List<JSONObject> spaces = rows(state, "workspaces");
    if (spaces.isEmpty()) {
      toast("请先在电脑上创建项目");
      return;
    }
    String[] names = new String[spaces.size()];
    for (int i = 0; i < names.length; i++) names[i] = spaces.get(i).optString("name");
    new AlertDialog.Builder(this)
        .setTitle("选择项目")
        .setItems(names, (d, i) -> chat(spaces.get(i).optString("id"), "", "新建会话"))
        .show();
  }

  private int entriesLimit;
  private LinearLayout historyView, waiting;

  void chat(String wid, String sid, String caption) {
    project = wid;
    session = sid;
    chatTitle = caption;
    lastTranscript = "";
    entriesLimit = 60;
    page();
    header.addView(button("返回", BG, BLUE, this::back));
    title(caption.isEmpty() ? "会话" : caption);
    header.addView(button("选项", BG, BLUE, controls::chatOptions));
    label(body, name(wid) + "  ·  " + desktop.optString("name"));
    workspace.editing = null;
    LinearLayout toolbar = row();
    if (sid.isEmpty()) grow(toolbar, button("执行者与权限", TINT, BLUE, controls::chatOptions));
    if (!sid.isEmpty())
      grow(
          toolbar,
          button("查看改动", TINT, BLUE, () -> controls.diff(obj("workspaceId", wid, "taskId", sid))));
    if (workspace.terminal(sid)) grow(toolbar, button("终端画面", TINT, BLUE, mirror::terminal));
    else if (full()) grow(toolbar, button("可视化回复", TINT, BLUE, reader::prompt));
    fill(body, toolbar);
    gap(body, 10);
    historyView = column();
    fill(body, historyView);
    waiting = column();
    fill(body, waiting);
    label(historyView, sid.isEmpty() ? "发送第一条消息，使用电脑的默认执行者和权限。" : "正在读取会话…");
    stop =
        button(
            "停止本轮",
            WHITE,
            RED,
            () -> {
              new AlertDialog.Builder(this)
                  .setTitle("停止当前任务？")
                  .setMessage(chatTitle)
                  .setNegativeButton("返回", null)
                  .setPositiveButton(
                      "停止",
                      (d, w) ->
                          write(
                              "task.cancel",
                              obj("workspaceId", project, "sessionId", session),
                              res -> toast(res.optBoolean("cancelled") ? "已停止" : "当前没有运行中的任务")))
                  .show();
            });
    stop.setVisibility(View.GONE);
    fill(bottom, stop);
    LinearLayout compose = row();
    pad(compose, 12, 10);
    input = editor("输入消息");
    grow(compose, input);
    send =
        button(
            "发送",
            BLUE,
            WHITE,
            () -> {
              String content = input.getText().toString().trim();
              if (content.isEmpty()) {
                toast("请输入消息");
                return;
              }
              write(
                  "task.send",
                  obj(
                      "workspaceId",
                      project,
                      "sessionId",
                      session.isEmpty() ? null : session,
                      "runtimeKind",
                      session.isEmpty() ? workspace.runtime : null,
                      "permission",
                      session.isEmpty() ? workspace.permission : null,
                      "text",
                      content),
                  res -> {
                    String id = res.optString("sessionId");
                    if (id.isEmpty()) {
                      toast("电脑没有返回会话，请刷新确认");
                      return;
                    }
                    input.setText("");
                    if (session.isEmpty()) {
                      chat(project, id, content);
                    } else {
                      toast("已发送");
                      scroll.post(() -> scroll.fullScroll(View.FOCUS_DOWN));
                    }
                  });
            });
    LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-2, -2);
    lp.leftMargin = dp(8);
    compose.addView(send, lp);
    fill(bottom, compose);
    compose.setVisibility(full() ? View.VISIBLE : View.GONE);
    if (!sid.isEmpty()) refresh(true);
  }

  private void conversation(JSONObject history) {
    boolean writable = full();
    for (JSONObject task : tasks(project))
      if (session.equals(task.optString("id"))
          && (task.optJSONObject("terminal") != null
              || "terminal".equals(task.optString("runtime"))
              || !task.optString("handedTo").isEmpty())) writable = false;
    ((View) input.getParent()).setVisibility(writable ? View.VISIBLE : View.GONE);
    stop.setVisibility(full() && running(session) ? View.VISIBLE : View.GONE);
    String fingerprint =
        (history == null ? "" : history.optLong("seq") + ":" + history.optJSONArray("entries"))
            + state.optJSONArray("pendingApprovals")
            + state.optJSONArray("pendingQuestions")
            + writable;
    if (fingerprint.equals(lastTranscript)) return;
    lastTranscript = fingerprint;
    int y = scroll.getScrollY();
    boolean follow = body.getHeight() - scroll.getHeight() - y < dp(90);
    waiting.removeAllViews();
    requests(waiting);
    historyView.removeAllViews();
    List<JSONObject> all = rows(history, "entries");
    if (all.isEmpty()) label(historyView, session.isEmpty() ? "发送消息以新建会话" : "暂无已保存的对话，稍后刷新查看。");
    if (all.size() > entriesLimit)
      fill(
          historyView,
          button(
              "加载更早的消息",
              TINT,
              BLUE,
              () -> {
                int previous = body.getHeight();
                entriesLimit += 60;
                lastTranscript = "";
                conversation(history);
                scroll.post(() -> scroll.scrollTo(0, body.getHeight() - previous));
              }));
    for (JSONObject entry : all.subList(Math.max(0, all.size() - entriesLimit), all.size())) {
      String kind = entry.optString("kind"), content = entry.optString("text");
      boolean mine = "user".equals(kind), tool = "tool".equals(kind);
      if (tool) content = (entry.optString("args") + "\n" + entry.optString("result")).trim();
      if (content.isEmpty() && !tool) continue;
      LinearLayout bubble = card(historyView);
      if (mine) bubble.setBackground(shape(TINT, 18));
      String who =
          mine
              ? "你"
              : tool
                  ? entry.optString("toolName", "工具")
                  : "reasoning".equals(kind) ? "思考" : "assistant".equals(kind) ? "助手" : "提示";
      fill(bubble, text(who, 13, entry.optBoolean("isError") ? RED : mine ? BLUE : MUTED, true));
      gap(bubble, 5);
      TextView msg = text(content, tool ? 14 : 16, INK, false);
      msg.setTextIsSelectable(true);
      fill(bubble, msg);
      if (!tool && !mine) reader.enrich(bubble, msg, content);
      if (tool || content.length() > 2500) {
        msg.setMaxLines(tool ? 3 : 15);
        msg.setEllipsize(TextUtils.TruncateAt.END);
        fill(
            bubble,
            button(
                "展开全文",
                Color.TRANSPARENT,
                BLUE,
                () -> {
                  msg.setMaxLines(Integer.MAX_VALUE);
                  msg.setEllipsize(null);
                  bubble.removeViewAt(bubble.getChildCount() - 1);
                }));
      }
    }
    workspace.stats(historyView, all);
    workspace.live(historyView);
    if (!writable) label(waiting, "当前会话仅供查看");
    fill(waiting, button("回到最新", BG, BLUE, () -> scroll.fullScroll(View.FOCUS_DOWN)));
    ScrollView sc = scroll;
    sc.post(() -> sc.scrollTo(0, follow ? body.getHeight() : y));
  }

  void requests(LinearLayout target) {
    for (String field : new String[] {"pendingApprovals", "pendingQuestions"}) {
      boolean approval = field.equals("pendingApprovals");
      for (JSONObject pending : rows(state, field)) {
        JSONObject req = pending.optJSONObject("request");
        if (req == null) continue;
        String wid = pending.optString("workspaceId"),
            sid = req.optString("sessionId"),
            id = req.optString("requestId");
        if (session != null && (!project.equals(wid) || !session.equals(sid))) continue;
        LinearLayout box = card(target);
        label(box, name(wid) + "  ·  " + (approval ? "待审批" : "待回答"));
        for (JSONObject t : tasks(wid))
          if (sid.equals(t.optString("id"))) label(box, t.optString("title"));
        if (approval) {
          String tool = req.optString("toolName", "操作"), reason = req.optString("reason");
          fill(box, text(tool, 18, INK, true));
          fill(box, text(reason, 16, INK, false));
          gap(box, 12);
          if (!full()) continue;
          LinearLayout actions = row();
          grow(actions, button("拒绝", WHITE, RED, () -> answer(id, "rejected")));
          grow(
              actions,
              button(
                  "允许一次",
                  TINT,
                  BLUE,
                  () ->
                      new AlertDialog.Builder(this)
                          .setTitle("允许一次 · " + tool)
                          .setMessage(reason)
                          .setNegativeButton("取消", null)
                          .setPositiveButton("允许一次", (d, w) -> answer(id, "allowed-once"))
                          .show()));
          fill(box, actions);
        } else {
          List<JSONObject> questions = rows(req, "questions");
          for (JSONObject q : questions) fill(box, text(q.optString("question"), 16, INK, true));
          if (full() && !questions.isEmpty())
            fill(box, button("回答问题", TINT, BLUE, () -> questions(id, questions)));
        }
      }
    }
  }

  private void answer(String id, String outcome) {
    write("approval.answer", obj("requestId", id, "outcome", outcome), result -> toast("已提交审批结果"));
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
      if (!q.optString("detail").isEmpty()) label(form, q.optString("detail"));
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
      EditText e = editor("填写回答");
      custom.add(e);
      fill(form, e);
      gap(form, 14);
    }
    dialog =
        new AlertDialog.Builder(this)
            .setTitle("回答问题")
            .setView(list)
            .setNegativeButton("取消", null)
            .setPositiveButton("提交", null)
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
                  toast("请回答每个问题");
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
                    toast("已提交回答");
                  });
            });
  }
}
