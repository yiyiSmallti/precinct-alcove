package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import java.net.*;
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
    r.start(() -> {}, () -> {});
    if (r.relayed() || !r.transport.equals(Remote.SCREEN_RELAY)) throw new AssertionError();
    if (!r.call("screen.start", obj("fps", 20)).getString("videoCodec").equals("h264"))
      throw new AssertionError();
    r.close();
  }
}
