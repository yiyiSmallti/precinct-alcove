package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.widget.*;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

// Keeps Outbox on disk, sealed by the Android Keystore, and sends it when the
// computer is back. Attachment contents are written once, beside the list, so
// saving a draft never rewrites them.
final class Mailbox {
  final MainActivity a;
  final Outbox box = new Outbox();
  private final File dir;
  private final Vault vault;
  private String sending;
  private volatile boolean broken;
  private final Runnable save = this::flush;
  private LinearLayout strip;

  Mailbox(MainActivity a, Vault vault) {
    this.a = a;
    this.vault = vault;
    dir = new File(a.getFilesDir(), "outbox");
    File list = new File(dir, "list");
    if (!dir.isDirectory() && !dir.mkdirs()) broken = true;
    if (!list.exists()) return;
    try {
      byte[] raw = vault.open(Files.readAllBytes(list.toPath()));
      box.restore(new JSONObject(new String(raw, StandardCharsets.UTF_8)));
    } catch (Exception e) {
      // Leave what is there alone rather than save an empty list over it.
      broken = true;
      a.toast(tr("无法读取手机上的草稿和待发送消息，本次不会保存新的草稿"));
    }
  }

  String draft(String key) {
    return box.draft(key);
  }

  void draft(String key, String text) {
    if (text.equals(box.draft(key))) return;
    box.draft(key, text);
    if (a.demo()) return;
    a.ui.removeCallbacks(save);
    a.ui.postDelayed(save, 400);
  }

  private void write(String name, byte[] data) throws Exception {
    Path tmp = new File(dir, name + ".tmp").toPath();
    Files.write(tmp, vault.seal(data));
    Files.move(
        tmp,
        new File(dir, name).toPath(),
        StandardCopyOption.ATOMIC_MOVE,
        StandardCopyOption.REPLACE_EXISTING);
  }

  private byte[] snapshot() {
    return box.save().toString().getBytes(StandardCharsets.UTF_8);
  }

  void flush() {
    a.ui.removeCallbacks(save);
    if (broken || a.demo()) return;
    byte[] data = snapshot();
    a.disk.execute(
        () -> {
          try {
            write("list", data);
          } catch (Exception e) {
            a.ui.post(() -> a.toast(tr("草稿没有保存，请检查手机存储空间")));
          }
        });
  }

  // Tell the caller only once the message is on disk.
  void add(Outbox.Item item, List<Attachments.Item> files, Consumer<Boolean> done) {
    if (broken) {
      done.accept(false);
      a.toast(tr("手机存储不可用，消息没有加入待发送"));
      return;
    }
    try {
      box.add(item);
    } catch (IllegalStateException e) {
      done.accept(false);
      a.toast(e.getMessage());
      return;
    }
    item.saving = true;
    byte[] data = snapshot();
    a.disk.execute(
        () -> {
          try {
            if (!files.isEmpty()) write(item.id, pack(files));
            write("list", data);
            a.ui.post(
                () -> {
                  item.saving = false;
                  done.accept(true);
                  render();
                  drain();
                });
          } catch (Exception e) {
            a.ui.post(
                () -> {
                  drop(item.id);
                  done.accept(false);
                  a.toast(tr("消息没有保存，请检查手机存储空间"));
                });
          }
        });
  }

  // Attachments of a draft, under a name of their own so that a crash between
  // the two writes leaves the ones before.
  void attach(String key, List<Attachments.Item> files) {
    if (broken || a.demo()) return;
    String old = box.attached.get(key), name = files.isEmpty() ? null : "draft-" + UUID.randomUUID();
    if (old == null && name == null) return;
    if (old == null && box.attached.size() >= MAX_ATTACHED) {
      a.toast(tr("带附件的草稿太多，这份的附件没有保存到手机"));
      return;
    }
    if (name == null) box.attached.remove(key);
    else box.attached.put(key, name);
    byte[] data = snapshot();
    a.disk.execute(
        () -> {
          try {
            if (name != null) write(name, pack(files));
            write("list", data);
            if (old != null) new File(dir, old).delete();
          } catch (Exception e) {
            a.ui.post(() -> a.toast(tr("草稿没有保存，请检查手机存储空间")));
          }
        });
  }

  private static final int MAX_ATTACHED = 8;

  // The attachments of this computer's drafts, by draft.
  void attached(String computer, Consumer<Map<String, List<Attachments.Item>>> found) {
    if (broken) return;
    Map<String, String> names = new LinkedHashMap<>();
    for (Map.Entry<String, String> f : box.attached.entrySet())
      if (f.getKey().startsWith(computer + "|")) names.put(f.getKey(), f.getValue());
    if (names.isEmpty()) return;
    a.disk.execute(
        () -> {
          Map<String, List<Attachments.Item>> all = new LinkedHashMap<>();
          for (Map.Entry<String, String> f : names.entrySet())
            try {
              byte[] raw = vault.open(Files.readAllBytes(new File(dir, f.getValue()).toPath()));
              List<Attachments.Item> items = new ArrayList<>();
              JSONArray list = unpack(raw);
              for (JSONObject o : Rules.rows(obj("files", list), "files"))
                items.add(
                    Attachments.item(
                        o.optString("name"), Base64.getDecoder().decode(o.optString("data"))));
              all.put(f.getKey(), items);
            } catch (Exception ignored) {
              // The text of the draft is still there.
            }
          a.ui.post(() -> found.accept(all));
        });
  }

  static byte[] pack(List<Attachments.Item> files) throws IOException {
    ByteArrayOutputStream raw = new ByteArrayOutputStream();
    DataOutputStream out = new DataOutputStream(raw);
    out.writeInt(files.size());
    for (Attachments.Item f : files) {
      out.writeUTF(f.name);
      out.writeInt(f.data.length);
      out.write(f.data);
    }
    return raw.toByteArray();
  }

  private JSONArray unpack(Outbox.Item item) throws Exception {
    if (item.files.length() == 0) return new JSONArray();
    return unpack(vault.open(Files.readAllBytes(new File(dir, item.id).toPath())));
  }

  private static JSONArray unpack(byte[] raw) throws IOException {
    JSONArray list = new JSONArray();
    DataInputStream in = new DataInputStream(new ByteArrayInputStream(raw));
    for (int n = in.readInt(); n > 0; n--) {
      String name = in.readUTF();
      byte[] data = new byte[in.readInt()];
      in.readFully(data);
      list.put(obj("name", name, "data", Base64.getEncoder().encodeToString(data)));
    }
    return list;
  }

  private void drop(String id) {
    box.remove(id);
    a.disk.execute(() -> new File(dir, id).delete());
    flush();
    render();
  }

  void forget(String computer) {
    if (broken) {
      reset();
      return;
    }
    for (String id : box.forget(computer)) a.disk.execute(() -> new File(dir, id).delete());
    flush();
  }

  // Throw away an unreadable outbox so new drafts and queues work again.
  void reset() {
    box.clear();
    broken = false;
    a.disk.execute(
        () -> {
          File[] files = dir.listFiles();
          if (files != null) for (File f : files) f.delete();
          if (!dir.isDirectory() && !dir.mkdirs()) {
            broken = true;
            a.ui.post(() -> a.toast(tr("手机存储不可用，消息没有加入待发送")));
          }
        });
    render();
  }

  // One at a time, only over a synced connection that may write.
  void drain() {
    Remote r = a.remote;
    if (sending != null || r == null || !r.alive() || a.demo() || !a.synced() || !a.full()) return;
    String pub = a.desktop.optString("pub");
    boolean once = a.state.optBoolean("sendOnce");
    if (once) box.again(a.computer(), pub);
    Outbox.Item item = box.next(a.computer(), pub);
    if (item == null) return;
    String refused = a.unavailable(item);
    if (refused != null) {
      box.pause(item.id, refused);
      flush();
      render();
      drain();
      return;
    }
    sending = item.id;
    box.uncertain(item.id, once);
    byte[] saved = snapshot();
    render();
    a.disk.execute(
        () -> {
          try {
            write("list", saved);
          } catch (Exception e) {
            a.ui.post(
                () -> {
                  sending = null;
                  box.pause(item.id, tr("消息没有保存，请检查手机存储空间"));
                  render();
                });
            return;
          }
          a.io.execute(
              () -> {
                String problem = null;
                boolean known = true;
                try {
                  JSONArray files = unpack(item);
                  known = false;
                  r.call(
                      files.length() > 0 ? "task.sendFiles" : "task.send",
                      item.params(files));
                } catch (Remote.RpcException e) {
                  problem =
                      e.methodNotFound()
                          ? tr("这台电脑的 Alcove 版本较旧，收不了附件")
                          : a.error(e);
                } catch (Exception e) {
                  problem = known ? a.error(e) : Outbox.UNSURE;
                }
                String failed = problem;
                a.ui.post(
                    () -> {
                      sending = null;
                      boolean cut = Outbox.UNSURE.equals(failed);
                      if (failed == null) {
                        drop(item.id);
                        if (a.remote == r) a.refresh(false);
                      } else {
                        box.pause(item.id, failed);
                        flush();
                        render();
                      }
                      // Not over the connection that just failed it.
                      if (!cut || r.alive()) drain();
                    });
              });
        });
  }

  void bind(LinearLayout target) {
    strip = target;
    render();
  }

  void render() {
    if (refreshSheet != null) refreshSheet.run();
    if (strip == null) return;
    strip.removeAllViews();
    if (a.demo()) return;
    // The home page counts them all; a project, its new conversations.
    int n =
        a.project == null
            ? box.count(a.computer())
            : box.count(a.computer(), a.project, a.session == null ? "" : a.session);
    if (n == 0) return;
    LinearLayout row = a.row();
    a.pad(row, 12, 8);
    row.addView(a.pc.icon(R.drawable.ic_clock, 16, a.waitColor));
    a.pc.gap(row, 8);
    a.grow(row, a.pc.line(tr("%d 条消息待发送", n), 13, a.INK, true));
    row.addView(a.pc.line(tr("查看"), 13, a.BLUE, true));
    a.action(row, a.pc.tint(a.waitColor), this::open);
    a.fill(strip, row);
    a.gap(strip, 6);
  }

  private Runnable refreshSheet;

  private String problem(Outbox.Item i) {
    JSONObject host = a.computers.optJSONObject(i.computer);
    if (host == null || !i.pub.equals(host.optString("pub"))) return tr("配对的电脑已变，不会发送。可复制内容后移除。");
    if (i.id.equals(sending)) return tr("正在发送…");
    if (i.saving) return tr("正在保存…");
    if (!i.paused) return tr("连上电脑后自动发送");
    if (i.problem.equals(Outbox.RESTARTED)) return tr("应用重启过，点「发送」后才会发出");
    if (i.problem.equals(Outbox.UNSURE) && i.once) return tr("发送时连接断了，连上后自动重发，不会重复");
    if (i.problem.equals(Outbox.UNSURE)) return tr("发送时连接断了，电脑可能已经收到。请先看一眼会话");
    return i.problem;
  }

  void open() {
    LinearLayout list = a.column();
    refreshSheet =
        () -> {
          list.removeAllViews();
          if (broken) {
            a.label(list, tr("草稿和待发送消息无法读取，可以清除后重新保存"));
            a.fill(
                list,
                a.button(
                    tr("清除无法读取的内容"),
                    a.TINT,
                    a.BLUE,
                    () ->
                        a.controls.confirm(
                            tr("清除草稿和待发送消息？"),
                            tr("无法读取的内容会被删除，无法恢复。"),
                            () -> {
                              reset();
                              refreshSheet.run();
                            })));
            return;
          }
          if (box.queue.isEmpty()) a.label(list, tr("没有待发送的消息"));
          for (Outbox.Item i : new ArrayList<>(box.queue)) item(list, i);
        };
    refreshSheet.run();
    a.controls
        .page(tr("待发送消息"), list, null)
        .setOnDismissListener(
            d -> {
              a.controls.dialogs.remove(d);
              refreshSheet = null;
            });
  }

  private void item(LinearLayout list, Outbox.Item i) {
    LinearLayout card = a.card(list);
    JSONObject host = a.computers.optJSONObject(i.computer);
    boolean here = a.remote != null && i.computer.equals(a.computer());
    String where = host == null ? tr("已移除的电脑") : host.optString("name");
    if (i.computer.equals(a.computer())) where += " · " + a.name(i.workspace);
    if (i.session.isEmpty()) where += " · " + tr("新会话");
    a.fill(card, a.pc.line(where, 13, a.subtle, true));
    a.gap(card, 5);
    if (!i.text.isEmpty()) {
      TextView text = a.text(i.text, 15, a.INK, false);
      text.setMaxLines(6);
      a.fill(card, text);
    }
    for (int n = 0; n < i.files.length(); n++) a.label(card, tr("附件") + " · " + i.files.optString(n));
    a.label(card, problem(i));
    LinearLayout actions = a.row();
    boolean busy = i.saving || i.id.equals(sending);
    boolean same = host != null && i.pub.equals(host.optString("pub"));
    if (i.paused && here && same && a.full() && !busy) {
      actions.addView(
          a.button(
              tr("发送"),
              a.BLUE,
              a.WHITE,
              () -> {
                Runnable go =
                    () -> {
                      box.resume(i.id);
                      flush();
                      render();
                      drain();
                    };
                if (i.problem.equals(Outbox.UNSURE) && !i.once)
                  a.controls.confirm(tr("再发一次？"), tr("电脑可能已经收到这条消息，再发会重复。"), go);
                else go.run();
              }));
      a.pc.gap(actions, 8);
    }
    if (!i.text.isEmpty()) {
      actions.addView(a.button(tr("复制"), a.well, a.BLUE, () -> a.reader.copy(i.text)));
      a.pc.gap(actions, 8);
    }
    if (!busy)
      actions.addView(
          a.button(
              tr("移除"),
              a.well,
              a.RED,
              () -> a.controls.confirm(tr("移除这条待发送消息？"), tr("内容和附件不会保留。"), () -> drop(i.id))));
    a.fill(card, actions);
  }

  // For the confirmation that forgets a computer.
  String holding(String computer) {
    int queued = box.count(computer), drafts = box.draftCount(computer);
    return queued + drafts == 0
        ? ""
        : "\n\n" + tr("手机上还有 %d 条待发送消息和 %d 份草稿，会一并删除。", queued, drafts);
  }
}
