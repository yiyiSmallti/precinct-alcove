package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;
import static cloud.precinct.alcovego.Strings.tr;

import android.app.Activity;
import android.content.*;
import android.database.Cursor;
import android.graphics.*;
import android.media.ExifInterface;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.util.*;
import org.json.*;

// Images and files chosen for the message being written, one list per
// conversation. They travel with the message in remote.task.sendFiles.
final class Attachments {
  static final int PICK = 101;

  static final class Item {
    final String name;
    final byte[] data;
    final Bitmap thumb;

    Item(String name, byte[] data, Bitmap thumb) {
      this.name = name;
      this.data = data;
      this.thumb = thumb;
    }
  }

  private final MainActivity a;
  private final Map<String, List<Item>> chosen = new HashMap<>();
  private String picking;
  private LinearLayout strip;

  Attachments(MainActivity a) {
    this.a = a;
  }

  List<Item> list() {
    return chosen.getOrDefault(a.draftKey(), Collections.emptyList());
  }

  boolean any(String key) {
    return chosen.containsKey(key);
  }

  private String loaded = "";

  // What was chosen before the app was closed, once for each computer.
  void load() {
    String computer = a.computer();
    if (a.demo() || computer.isEmpty() || loaded.equals(computer)) return;
    loaded = computer;
    a.mail.attached(
        computer,
        all -> {
          if (!computer.equals(a.computer())) return;
          for (Map.Entry<String, List<Item>> e : all.entrySet())
            chosen.putIfAbsent(e.getKey(), new ArrayList<>(e.getValue()));
          render();
        });
  }

  private void save(String key) {
    a.mail.attach(key, new ArrayList<>(chosen.getOrDefault(key, Collections.emptyList())));
  }

  void sent(String key, List<Item> items) {
    List<Item> left = chosen.get(key);
    if (left == null) return;
    left.removeAll(items);
    if (left.isEmpty()) chosen.remove(key);
    save(key);
    render();
  }

  // Follow the text when a new conversation moves to another project.
  void move(String from, String to) {
    List<Item> items = chosen.remove(from);
    chosen.remove(to);
    if (items != null) chosen.put(to, items);
    save(to);
    save(from);
  }

  void reset() {
    chosen.clear();
    loaded = "";
    strip = null;
  }

  void bind(LinearLayout box) {
    strip = box;
    render();
  }

  void pick() {
    a.controls.select(
        tr("添加附件"),
        Arrays.asList(tr("图片"), tr("文件")),
        i -> {
          picking = a.draftKey();
          Intent intent =
              new Intent(Intent.ACTION_GET_CONTENT)
                  .addCategory(Intent.CATEGORY_OPENABLE)
                  .setType(i == 0 ? "image/*" : "*/*")
                  .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
          try {
            a.startActivityForResult(intent, PICK);
          } catch (ActivityNotFoundException e) {
            a.toast(tr("手机上没有可用的文件选择器"));
          }
        });
  }

  void picked(int result, Intent data) {
    String key = picking;
    picking = null;
    if (result != Activity.RESULT_OK || data == null || key == null) return;
    List<Uri> uris = new ArrayList<>();
    ClipData clip = data.getClipData();
    if (clip != null)
      for (int i = 0; i < clip.getItemCount(); i++) uris.add(clip.getItemAt(i).getUri());
    else if (data.getData() != null) uris.add(data.getData());
    a.disk.execute(
        () -> {
          List<Item> items = new ArrayList<>();
          String problem = null;
          for (Uri uri : uris)
            try {
              if (items.size() == Rules.MAX_FILES) throw limit();
              items.add(read(uri));
            } catch (Exception e) {
              problem = a.error(e);
            }
          String failed = problem;
          a.ui.post(() -> add(key, items, failed));
        });
  }

  private static IOException limit() {
    return new IOException(tr("一条消息最多 10 个附件，合计 8 MB"));
  }

  private void add(String key, List<Item> items, String failed) {
    List<Item> all = chosen.computeIfAbsent(key, k -> new ArrayList<>());
    int bytes = 0;
    for (Item i : all) bytes += i.data.length;
    for (Item i : items) {
      bytes += i.data.length;
      if (all.size() >= Rules.MAX_FILES || bytes > Rules.MAX_BYTES) {
        failed = limit().getMessage();
        break;
      }
      all.add(i);
    }
    if (all.isEmpty()) chosen.remove(key);
    else save(key);
    if (failed != null) a.toast(failed);
    render();
  }

  private Item read(Uri uri) throws IOException {
    ContentResolver files = a.getContentResolver();
    String name = null, type = files.getType(uri);
    try (Cursor c =
        files.query(uri, new String[] {OpenableColumns.DISPLAY_NAME}, null, null, null)) {
      if (c != null && c.moveToFirst()) name = c.getString(0);
    }
    boolean image = type != null && type.startsWith("image/");
    // A photo may be larger than the limit before it is scaled down.
    int max = image ? 40 << 20 : Rules.MAX_BYTES;
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    try (InputStream in = files.openInputStream(uri)) {
      if (in == null) throw new IOException(tr("无法读取所选文件"));
      byte[] buf = new byte[65536];
      for (int n; (n = in.read(buf)) > 0; ) {
        out.write(buf, 0, n);
        if (out.size() > max) throw limit();
      }
    }
    byte[] data = out.toByteArray();
    name = Rules.fileName(name);
    if (!image) return new Item(name, data, null);
    if (data.length > 2 << 20) {
      byte[] small = shrink(data);
      if (small != null && small.length < data.length) {
        data = small;
        name = Rules.fileName(name.replaceFirst("\\.[^.]*$", "") + ".jpg");
      }
    }
    return new Item(name, data, decode(data, 160));
  }

  // One read back from the phone's storage.
  static Item item(String name, byte[] data) {
    return new Item(name, data, decode(data, 160));
  }

  static Bitmap decode(byte[] data, int side) {
    BitmapFactory.Options o = new BitmapFactory.Options();
    o.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(data, 0, data.length, o);
    if (o.outWidth <= 0) return null;
    o.inSampleSize = 1;
    while (Math.max(o.outWidth, o.outHeight) / (o.inSampleSize * 2) >= side) o.inSampleSize *= 2;
    o.inJustDecodeBounds = false;
    return BitmapFactory.decodeByteArray(data, 0, data.length, o);
  }

  private static byte[] shrink(byte[] data) {
    Bitmap src = decode(data, 2048);
    if (src == null) return null;
    int turn = 0;
    try {
      int o =
          new ExifInterface(new ByteArrayInputStream(data))
              .getAttributeInt(ExifInterface.TAG_ORIENTATION, 1);
      turn =
          o == ExifInterface.ORIENTATION_ROTATE_90
              ? 90
              : o == ExifInterface.ORIENTATION_ROTATE_180
                  ? 180
                  : o == ExifInterface.ORIENTATION_ROTATE_270 ? 270 : 0;
    } catch (IOException ignored) {
    }
    float scale = Math.min(1, 2048f / Math.max(src.getWidth(), src.getHeight()));
    Matrix m = new Matrix();
    m.postScale(scale, scale);
    m.postRotate(turn);
    Bitmap fit = Bitmap.createBitmap(src, 0, 0, src.getWidth(), src.getHeight(), m, true);
    Bitmap page = Bitmap.createBitmap(fit.getWidth(), fit.getHeight(), Bitmap.Config.ARGB_8888);
    page.eraseColor(Color.WHITE);
    new Canvas(page).drawBitmap(fit, 0, 0, null);
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    page.compress(Bitmap.CompressFormat.JPEG, 85, out);
    return out.toByteArray();
  }

  static JSONArray json(List<Item> items) {
    JSONArray list = new JSONArray();
    for (Item i : items)
      list.put(obj("name", i.name, "data", Base64.getEncoder().encodeToString(i.data)));
    return list;
  }

  private void render() {
    if (strip == null) return;
    strip.removeAllViews();
    List<Item> items = list();
    if (a.updateSend != null) a.updateSend.run();
    if (items.isEmpty()) return;
    HorizontalScrollView scroll = new HorizontalScrollView(a);
    scroll.setHorizontalScrollBarEnabled(false);
    LinearLayout row = a.row();
    a.pad(row, 4, 5);
    for (Item item : items) {
      LinearLayout chip = a.row();
      chip.setBackground(a.pc.surface(a.well, 12));
      a.pad(chip, 8, 3);
      ImageView mark = a.pc.icon(R.drawable.ic_file, 28, a.MUTED);
      if (item.thumb != null) {
        mark.clearColorFilter();
        mark.setImageBitmap(item.thumb);
        mark.setScaleType(ImageView.ScaleType.CENTER_CROP);
      }
      chip.addView(mark);
      a.pc.gap(chip, 6);
      TextView name = a.pc.line(item.name + "  " + Rules.size(item.data.length), 13, a.INK, false);
      name.setMaxWidth(a.dp(190));
      chip.addView(name);
      TextView remove =
          a.button(
              "×",
              Color.TRANSPARENT,
              a.MUTED,
              () -> sent(a.draftKey(), Collections.singletonList(item)));
      remove.setContentDescription(tr("移除附件") + " " + item.name);
      chip.addView(remove);
      row.addView(chip);
      a.pc.gap(row, 8);
    }
    scroll.addView(row);
    a.fill(strip, scroll);
  }
}
