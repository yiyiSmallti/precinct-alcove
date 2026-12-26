package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static java.nio.charset.StandardCharsets.UTF_8;

import java.io.*;
import java.net.*;
import org.json.*;

// The dedicated relay for the picture (internal/mesh/relay/screen.go). The computer offers an
// address and a ticket over the encrypted session; the stream behind it still goes through the
// usual handshake, so the relay sees nothing.
final class ScreenRelay {
  // Only a public IPv4 address, so an offer cannot send the phone knocking around at home.
  static boolean valid(JSONObject offer) {
    if (offer == null || !offer.optString("ticket").matches("[0-9a-f]{32}")) return false;
    if (!offer.optString("address").matches("\\d{1,3}(\\.\\d{1,3}){3}:\\d{1,5}")) return false;
    String[] p = offer.optString("address").split("[.:]");
    int[] n = new int[5];
    for (int i = 0; i < 5; i++) {
      n[i] = Integer.parseInt(p[i]);
      if (!p[i].equals(Integer.toString(n[i]))) return false;
    }
    if (n[4] < 1 || n[4] > 65535) return false;
    for (int i = 0; i < 4; i++) if (n[i] > 255) return false;
    return !(n[0] == 0
        || n[0] == 10
        || n[0] == 28
        || n[0] == 198 && (n[1] == 18 || n[1] == 19)
        || n[0] == 127
        || n[0] >= 224
        || n[0] == 100 && n[1] >= 64 && n[1] <= 127
        || n[0] == 169 && n[1] == 254
        || n[0] == 172 && n[1] >= 16 && n[1] <= 31
        || n[0] == 192 && n[1] == 168);
  }

  static InetSocketAddress address(JSONObject offer) throws IOException {
    if (!valid(offer)) throw new IOException("screen relay offer");
    String a = offer.optString("address");
    int colon = a.indexOf(':');
    return new InetSocketAddress(a.substring(0, colon), Integer.parseInt(a.substring(colon + 1)));
  }

  static Socket dial(InetSocketAddress to, String ticket) throws IOException {
    Socket s = new Socket();
    try {
      s.connect(to, 3000);
      s.setTcpNoDelay(true);
      s.setSoTimeout(3000);
      s.getOutputStream()
          .write((obj("type", "dial", "targetDeviceId", ticket) + "\n").getBytes(UTF_8));
      // Byte by byte: what comes after the line is the handshake's.
      ByteArrayOutputStream line = new ByteArrayOutputStream();
      for (int b; (b = s.getInputStream().read()) != '\n'; line.write(b))
        if (b < 0 || line.size() > 4096) throw new IOException("screen relay unavailable");
      JSONObject ack = new JSONObject(new String(line.toByteArray(), UTF_8));
      if (!ack.optBoolean("ok") || !ack.optString("type").equals("ready"))
        throw new IOException("screen relay unavailable");
      return s;
    } catch (JSONException e) {
      s.close();
      throw new IOException("screen relay unavailable");
    } catch (IOException e) {
      s.close();
      throw e;
    }
  }
}
