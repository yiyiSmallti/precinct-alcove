package cloud.precinct.alcovego;

import java.io.IOException;
import java.util.concurrent.atomic.AtomicInteger;
import org.json.JSONObject;

public class Interop {
  public static void main(String[] args) throws Exception {
    Strings.use(Strings.ZH);
    checkDemo();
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
        try {
          remote.call("files.list", null);
          throw new AssertionError("older desktop");
        } catch (Remote.RpcException e) {
          if (!e.methodNotFound() || !remote.alive()) throw e;
        }
        JSONObject response =
            remote.call("task.send", Remote.obj("workspaceId", "w", "text", text));
        if (!text.equals(response.getString("text"))) throw new AssertionError("framing");
      }
    }
  }

  private static void checkDemo() throws Exception {
    Demo stop = new Demo();
    JSONObject key = stop.call("snapshot", null).getJSONArray("runningRuntimes").getJSONObject(1);
    stop.call("runtime.stop", Remote.obj("key", key));
    JSONObject remaining = stop.call("snapshot", null);
    if (remaining.getJSONArray("pendingQuestions").length() != 0
        || remaining.getJSONArray("pendingApprovals").length() != 1
        || remaining.getJSONArray("runningRuntimes").length() != 1)
      throw new AssertionError("stop only selected runtime");

    Demo demo = new Demo();
    JSONObject snap = demo.call("snapshot", null);
    if (snap.getJSONArray("pendingQuestions").length() != 1
        || snap.getJSONArray("pendingApprovals").length() != 1
        || snap.getJSONArray("runningRuntimes").length() != 2)
      throw new AssertionError("initial inbox");
    JSONObject chart = demo.call("transcript.get", Remote.obj("taskId", "chart"));
    if (!chart.toString().contains("chart") || !chart.toString().contains("mermaid"))
      throw new AssertionError("inline figures");
    demo.call("question.answer", Remote.obj("sessionId", "palette"));
    demo.call("approval.answer", Remote.obj("sessionId", "login", "outcome", "allowed-once"));
    snap = demo.call("snapshot", null);
    if (snap.getJSONArray("runningRuntimes").length() != 0
        || snap.getJSONArray("pendingApprovals").length() != 0
        || snap.getJSONArray("pendingQuestions").length() != 0)
      throw new AssertionError("inbox after answers");
    String sid =
        demo.call(
                "task.send",
                Remote.obj("workspaceId", "site", "text", "hello", "runtimeKind", "claude-code"))
            .getString("sessionId");
    if (!demo.call("transcript.get", Remote.obj("taskId", sid)).toString().contains("hello"))
      throw new AssertionError("new project chat");
  }
}
