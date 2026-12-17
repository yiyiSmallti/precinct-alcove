package cloud.precinct.alcovego;

import java.util.concurrent.*;
import org.json.JSONObject;

public class Concurrent {
  public static void main(String[] args) throws Exception {
    Strings.use(Strings.ZH);
    JSONObject local = Remote.identity(), code = Remote.invite(args[0]);
    ExecutorService pool = Executors.newSingleThreadExecutor();
    try (Remote remote = Remote.connect(code, local, "Android")) {
      remote.start(() -> {}, () -> {});
      CountDownLatch started = new CountDownLatch(1);
      Future<JSONObject> slow =
          pool.submit(
              () -> {
                started.countDown();
                try {
                  return remote.call("pr.list", Remote.obj("workspaceId", "w"));
                } catch (Exception e) {
                  throw new RuntimeException(e);
                }
              });
      started.await(5, TimeUnit.SECONDS);
      Thread.sleep(500);
      long begin = System.nanoTime();
      JSONObject fast = remote.call("snapshot", null);
      long ms = (System.nanoTime() - begin) / 1_000_000;
      if (!"fast".equals(fast.optString("text"))) throw new AssertionError("fast reply");
      if (ms > 5000) throw new AssertionError("fast call waited " + ms + "ms");
      JSONObject done = slow.get(5, TimeUnit.SECONDS);
      if (!"slow".equals(done.optString("text"))) throw new AssertionError("slow reply");
    } finally {
      pool.shutdownNow();
    }
  }
}
