package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.content.*;
import android.net.*;
import android.os.*;
import java.util.concurrent.*;
import java.util.function.Consumer;
import org.json.*;

// The connection to the computer in use, for the whole process. The screen
// makes it and works with it while it is in front. With background alerts on,
// LinkService keeps the process, and this keeps the connection: it hears the
// alerts and connects again by itself. Everything here runs on the main thread
// except what says otherwise.
final class Link {
  interface Screen {
    boolean visible();

    // On the reader's thread.
    void push(Remote r, String method, JSONObject p);

    void lost(Remote r);
  }

  // How often a quiet connection is asked whether it still is one.
  private static final long CHECK = 15 * 60_000;

  private static Link shared;

  static Link get(Context c) {
    if (shared == null) shared = new Link(c.getApplicationContext());
    return shared;
  }

  private final Context app;
  private final Handler ui = new Handler(Looper.getMainLooper());
  private final ExecutorService io = Executors.newCachedThreadPool();
  private final Prefs prefs;
  final Alerts alerts;
  private volatile Screen screen;
  private Remote remote;
  // The computer it is for, also between two connections. Null when nobody
  // wants one.
  private JSONObject desktop, phone;
  // The last state the computer gave, for names and pending requests.
  private JSONObject state = obj();
  private boolean dialing;
  private int attempt, tries;
  private final Runnable again = this::dial;
  private ConnectivityManager.NetworkCallback watching;
  private Network network;
  private boolean heard;

  private Link(Context app) {
    this.app = app;
    prefs = new Prefs(app.getSharedPreferences("options", 0));
    alerts = new Alerts(app);
  }

  private boolean front() {
    Screen s = screen;
    return s != null && s.visible();
  }

  private boolean alive() {
    return remote != null && remote.alive();
  }

  private boolean keeps() {
    return desktop != null && LinkService.enabled(app);
  }

  private boolean same(JSONObject computer) {
    return desktop != null
        && computer != null
        && desktop.optString("id").equals(computer.optString("id"))
        && desktop.optString("pub").equals(computer.optString("pub"));
  }

  // The screen.

  void show(Screen s) {
    screen = s;
  }

  // The connection kept while the screen was away, for the same computer.
  Remote kept(JSONObject computer) {
    return alive() && same(computer) ? remote : null;
  }

  // Hears what r pushes, before it is the one in use.
  void watch(Remote r) {
    r.receive = (method, p) -> hear(r, method, p);
    r.start(() -> {}, () -> ui.post(() -> gone(r)));
  }

  // r is the connection to use from now on.
  void use(Remote r, JSONObject identity) {
    if (!same(r.desktop)) state = obj();
    stop();
    remote = r;
    desktop = r.desktop;
    phone = identity;
    LinkService.start(app);
    LinkService.connected(app, true);
    if (!r.alive()) ui.post(() -> gone(r));
  }

  void seen(JSONObject snapshot) {
    state = snapshot;
    if (desktop != null) alerts.seen(desktop, AlertPlan.newest(snapshot));
  }

  // Nobody wants the connection any more.
  void drop() {
    Remote r = remote;
    remote = null;
    desktop = null;
    state = obj();
    stop();
    LinkService.stop(app);
    if (r != null) r.close();
  }

  // The screen comes to the front, where it connects by itself, or leaves it.
  void front(boolean yes) {
    if (yes) stop();
    else away();
  }

  // The screen is gone for good.
  void leave(Screen s) {
    if (screen != s) return;
    screen = null;
    if (keeps()) away();
    else drop();
  }

  private void stop() {
    attempt++;
    dialing = false;
    tries = 0;
    ui.removeCallbacks(again);
    alarm(0);
  }

  // Alone.

  private void away() {
    if (!keeps()) return;
    if (alive()) alarm(CHECK);
    else later();
  }

  // The service was started. After the system ended the process, it is all there is.
  void serve() {
    watchNetwork();
    if (front()) return;
    if (desktop == null)
      try {
        JSONObject saved = new Vault(app).load();
        phone = saved.optJSONObject("phone");
        desktop = saved.optJSONObject("desktop");
      } catch (Exception e) {
        // The keystore may not answer right after a restart of the phone.
        later();
        return;
      }
    if (desktop == null || phone == null) {
      desktop = null;
      LinkService.stop(app);
    } else if (alive()) check();
    else dial();
  }

  void unserve() {
    if (watching != null)
      app.getSystemService(ConnectivityManager.class).unregisterNetworkCallback(watching);
    watching = null;
    network = null;
    heard = false;
    alarm(0);
  }

  private void watchNetwork() {
    if (watching != null) return;
    watching =
        new ConnectivityManager.NetworkCallback() {
          @Override
          public void onAvailable(Network n) {
            ui.post(
                () -> {
                  boolean first = !heard, changed = !n.equals(network);
                  heard = true;
                  network = n;
                  if (first || !changed || front() || !keeps()) return;
                  tries = 0;
                  // The old network may take the connection with it silently.
                  if (alive()) check();
                  else dial();
                });
          }

          @Override
          public void onLost(Network n) {
            ui.post(
                () -> {
                  // The same one coming back is a change too.
                  if (n.equals(network)) network = null;
                });
          }
        };
    app.getSystemService(ConnectivityManager.class).registerDefaultNetworkCallback(watching);
  }

  // A dead connection ends when it does not answer.
  private void check() {
    alarm(CHECK);
    fetch(
        remote,
        s -> {
          if (!front()) alerts.missed(s, desktop, prefs);
        });
  }

  private void later() {
    if (front() || !LinkService.enabled(app)) return;
    long wait = Needs.retry(tries++, false);
    ui.removeCallbacks(again);
    ui.postDelayed(again, wait);
    // The handler's clock stands still while the phone sleeps.
    if (wait >= 60_000) alarm(wait);
  }

  // Wakes the service once, within the limits of a sleeping phone. 0 for never.
  private void alarm(long wait) {
    AlarmManager alarms = app.getSystemService(AlarmManager.class);
    PendingIntent wake =
        PendingIntent.getService(
            app,
            0,
            new Intent(app, LinkService.class).setAction(LinkService.WAKE),
            PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    if (wait == 0) alarms.cancel(wake);
    else
      alarms.setAndAllowWhileIdle(
          AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + wait, wake);
  }

  private void dial() {
    ui.removeCallbacks(again);
    if (front() || !LinkService.enabled(app) || dialing || alive()) return;
    if (desktop == null) {
      serve();
      return;
    }
    dialing = true;
    int turn = ++attempt;
    JSONObject target = desktop, identity = phone;
    String name =
        app.getSharedPreferences("options", 0).getString("name", "Android · " + Build.MODEL);
    // For this try only, and half a minute at most.
    PowerManager.WakeLock awake =
        app.getSystemService(PowerManager.class)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "alcovego:connect");
    awake.setReferenceCounted(false);
    awake.acquire(30_000);
    io.execute(
        () -> {
          Remote found = null;
          Exception why = null;
          try {
            found = Remote.connect(target, identity, name);
          } catch (Exception e) {
            why = e;
          }
          Remote r = found;
          Exception failed = why;
          ui.post(
              () -> {
                if (awake.isHeld()) awake.release();
                if (turn != attempt) {
                  if (r != null) r.close();
                  return;
                }
                dialing = false;
                if (r != null) {
                  watch(r);
                  use(r, identity);
                  check();
                } else if (failed instanceof Remote.RefusedException) {
                  desktop = null;
                  alerts.refused(target, failed.getMessage());
                  LinkService.stop(app);
                } else later();
              });
        });
  }

  private void gone(Remote r) {
    if (remote != r) return;
    remote = null;
    LinkService.connected(app, false);
    Screen s = screen;
    if (s != null) s.lost(r);
    // The screen may have let go of the computer altogether.
    if (desktop != null && !front()) later();
  }

  // Asks for the state, for its names and requests.
  private void fetch(Remote r, Consumer<JSONObject> then) {
    if (r == null) return;
    io.execute(
        () -> {
          try {
            JSONObject snap = r.call("snapshot", null);
            ui.post(
                () -> {
                  if (remote != r) return;
                  state = snap;
                  then.accept(snap);
                });
          } catch (Exception e) {
            // A dead connection reports its own end.
          }
        });
  }

  // On the reader's thread.
  private void hear(Remote r, String method, JSONObject p) {
    Screen s = screen;
    if (s != null) s.push(r, method, p);
    if (method.equals("remote.taskAlert")
        || method.endsWith(".new")
        || method.endsWith(".resolved")) ui.post(() -> tell(r, method, p));
  }

  private void tell(Remote r, String method, JSONObject p) {
    if (remote != r) return;
    if (method.endsWith(".resolved")) {
      alerts.resolved(r.desktop, p.optString("requestId"));
      return;
    }
    if (method.equals("remote.taskAlert")) alerts.seen(r.desktop, p.optLong("at"));
    if (front() || !LinkService.enabled(app)) return;
    AlertPlan plan = AlertPlan.of(method, p, state, r.desktop);
    if (plan == null || !prefs.alerts(plan.type)) return;
    boolean named =
        plan.session.isEmpty() || AlertPlan.task(state, plan.workspace, plan.session) != null;
    if (state.has("role") && named && (!plan.asks() || plan.found)) {
      alerts.show(plan);
      return;
    }
    // The state here is older than the conversation or the request. Better told
    // without a name than late.
    boolean[] told = new boolean[1];
    Runnable now =
        () -> {
          if (told[0]) return;
          told[0] = true;
          AlertPlan again = AlertPlan.of(method, p, state, r.desktop);
          if (!front() && again != null) alerts.show(again);
        };
    fetch(r, s -> now.run());
    ui.postDelayed(now, 4000);
  }

  // An answer given on a notification. id stays the same when it is sent again.
  void answer(AlertPlan plan, String what, String text, String id) {
    answer(plan, what, text, id, SystemClock.elapsedRealtime() + 25_000);
  }

  private void answer(AlertPlan plan, String what, String text, String id, long until) {
    Remote r = remote;
    boolean late = SystemClock.elapsedRealtime() > until;
    if (!alive() || !plan.computer.equals(r.desktop.optString("id"))) {
      if (late || desktop != null && !plan.computer.equals(desktop.optString("id"))) {
        alerts.failed(plan, text, tr("没有连上电脑"));
        return;
      }
      tries = 0;
      dial();
      ui.postDelayed(() -> answer(plan, what, text, id, until), 1000);
      return;
    }
    boolean message = what.equals(LinkService.REPLY) && !plan.asks(),
        once = state.optBoolean("sendOnce");
    String method =
        message
            ? "task.send"
            : what.equals(LinkService.REPLY) ? "question.answer" : "approval.answer";
    JSONObject p =
        message
            ? plan.message(text, id)
            : what.equals(LinkService.REPLY)
                ? plan.answer(text)
                : obj(
                    "requestId",
                    plan.request,
                    "outcome",
                    what.equals(LinkService.ALLOW) ? "allowed-once" : "rejected");
    io.execute(
        () -> {
          String problem = null;
          boolean cut = false;
          try {
            r.call(method, p);
          } catch (Remote.RpcException e) {
            problem = String.valueOf(e.getMessage());
          } catch (Exception e) {
            cut = true;
          }
          String refused = problem;
          boolean lost = cut;
          ui.post(
              () -> {
                // Only what the computer takes once is sent again.
                if (lost && !late && (!message || once))
                  ui.postDelayed(() -> answer(plan, what, text, id, until), 1500);
                else if (lost) alerts.failed(plan, text, tr("连接断开，电脑可能已经收到，请打开会话确认"));
                else if (refused != null) alerts.failed(plan, text, refused);
                else alerts.done(plan);
              });
        });
  }
}
