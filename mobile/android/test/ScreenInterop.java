package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.net.*;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;
import org.json.JSONObject;

// The picture's own connection through a real screen relay to a real handshake: address of the
// relay, ticket, the computer's id and key.
public final class ScreenInterop {
  public static void main(String[] args) throws Exception {
    int colon = args[0].lastIndexOf(':');
    InetSocketAddress relay =
        new InetSocketAddress(
            args[0].substring(0, colon), Integer.parseInt(args[0].substring(colon + 1)));
    JSONObject computer = obj("id", args[2], "pub", args[3], "name", "Office");
    Remote r =
        Remote.overScreenRelay(
            ScreenRelay.dial(relay, args[1]), computer, Remote.identity(), "Phone");
    LinkedBlockingQueue<Long> receipts = new LinkedBlockingQueue<>();
    r.receive = (method, params) -> {
      if ("remote.screen.pulse".equals(method)) receipts.add(params.optLong("inputAck"));
    };
    r.start(() -> {}, () -> {});
    if (r.relayed() || !r.transport.equals(Remote.SCREEN_RELAY)) throw new AssertionError();
    JSONObject started = r.call("screen.start", obj("fps", 20, "pulse", true));
    if (!started.getString("videoCodec").equals("h264") || !started.optBoolean("inputFeedback"))
      throw new AssertionError();
    ScreenInputWatch watch = new ScreenInputWatch();
    watch.reset(true);
    for (int i = 0; i < 5; i++) {
      long at = i * 1000L;
      for (String kind : new String[] {"leftDown", "leftUp"}) {
        if (!watch.allows(kind, 0, at)) throw new AssertionError("input paused");
        r.post("screen.input", obj("kind", kind, "inputID", watch.number(kind, at)));
      }
      Long ack = receipts.poll(2, TimeUnit.SECONDS);
      if (ack == null) throw new AssertionError("missing pulse");
      watch.acknowledge(ack, at + 250);
      if (watch.pending()) throw new AssertionError("missing click");
    }
    if (!r.call("screen.focus", obj("windowId", 42)).getBoolean("ok")) throw new AssertionError();
    r.close();
  }
}
