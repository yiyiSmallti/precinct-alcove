package cloud.precinct.alcovego;

import java.io.IOException;
import java.util.concurrent.atomic.AtomicInteger;
import org.json.JSONObject;

public class Interop {
  public static void main(String[] args) throws Exception {
    try {
      Remote.invite(args[1]);
      throw new AssertionError("expired code");
    } catch (IOException expected) {
      if (!expected.getMessage().contains("过期")) throw expected;
    }
    JSONObject local = Remote.identity(), code = Remote.invite(args[0]);
    String text = new String(new char[40000]).replace("\0", "测");
    for (int i = 0; i < 2; i++) {
      try (Remote remote = Remote.connect(code, local, "Android")) {
        AtomicInteger notifications = new AtomicInteger();
        remote.start(notifications::incrementAndGet, () -> {});
        code = remote.desktop;
        if (code.has("tok")) throw new AssertionError("saved pairing token");
        JSONObject snap = remote.call("snapshot", null);
        if (!remote.safety.equals(snap.getString("number")) || notifications.get() != 1)
          throw new AssertionError("safety or notification");
        JSONObject response =
            remote.call("task.send", Remote.obj("workspaceId", "w", "text", text));
        if (!text.equals(response.getString("text"))) throw new AssertionError("framing");
      }
    }
  }
}
