package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Remote.obj;

import android.app.Activity;
import android.content.*;
import android.database.Cursor;
import android.graphics.*;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.util.*;
import org.json.*;

// Handles image/file picking, thumbnail preview chips, and remote.attach.put uploads.
final class Attachments {
  static final int REQ_PICK_IMAGE = 101;
  static final int REQ_PICK_FILE = 102;
  private static final int MAX_FILES = 8;
  private static final int MAX_RAW_BYTES = 16 * 1024 * 1024;
  private static final int IMAGE_COMPRESS_THRESHOLD = 2 * 1024 * 1024;
  private static final int MAX_IMAGE_DIM = 2048;

  static final class Item {
    final String name;
    final String mime;
    final byte[] bytes;
    final Bitmap thumb;

    Item(String name, String mime, byte[] bytes, Bitmap thumb) {
      this.name = name;
      this.mime = mime;
      this.bytes = bytes;
      this.thumb = thumb;
    }

    boolean isImage() {
      return mime != null && mime.startsWith("image/");
    }

    JSONObject toJson() {
      return obj(
          "name",
          name,
          "mime",
          mime == null ? "application/octet-stream" : mime,
          "data",
          Base64.getEncoder().encodeToString(bytes));
    }
  }

  private final MainActivity a;
  private final List<Item> pending = new ArrayList<>();
  private LinearLayout container;
  private Runnable onChanged;

  Attachments(MainActivity a) {
    this.a = a;
  }

  void bind(LinearLayout strip, Runnable changed) {
    this.container = strip;
    this.onChanged = changed;
    render();
  }

  boolean hasPending() {
    return !pending.isEmpty();
  }

  List<Item> snapshot() {
    return new ArrayList<>(pending);
  }

  void clear() {
    pending.clear();
    render();
    if (onChanged != null) onChanged.run();
  }

  JSONArray toQueueJson() {
    JSONArray arr = new JSONArray();
    for (Item item : pending) arr.put(item.toJson());
    return arr;
  }

  void openPicker() {
    if (!a.capabilities.supports(Capabilities.ATTACH_PUT)) {
      a.toast(a.tr("当前电脑版本暂不支持附件上传", "This computer version does not support attachments"));
      return;
    }
    a.controls.select(
        a.tr("添加附件", "Add attachment"),
        Arrays.asList(a.tr("选择图片", "Choose images"), a.tr("选择文件", "Choose files")),
        i -> launch(i == 0));
  }

  private void launch(boolean imageOnly) {
    Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
    intent.addCategory(Intent.CATEGORY_OPENABLE);
    intent.setType(imageOnly ? "image/*" : "*/*");
    intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
    try {
      a.startActivityForResult(intent, imageOnly ? REQ_PICK_IMAGE : REQ_PICK_FILE);
    } catch (ActivityNotFoundException e) {
      a.toast(a.tr("无法打开系统文件选择器", "No file picker available"));
    }
  }

  boolean onResult(int req, int res, Intent data) {
    if (req != REQ_PICK_IMAGE && req != REQ_PICK_FILE) return false;
    if (res != Activity.RESULT_OK || data == null) return true;
    List<Uri> uris = new ArrayList<>();
    ClipData clip = data.getClipData();
    if (clip != null) {
      for (int i = 0; i < clip.getItemCount(); i++) {
        Uri u = clip.getItemAt(i).getUri();
        if (u != null) uris.add(u);
      }
    } else if (data.getData() != null) {
      uris.add(data.getData());
    }
    if (uris.isEmpty()) return true;
    int remaining = MAX_FILES - pending.size();
    if (remaining <= 0) {
      a.toast(a.tr("单条消息最多附加 8 个文件", "Up to 8 attachments per message"));
      return true;
    }
    List<Uri> slice = uris.subList(0, Math.min(remaining, uris.size()));
    a.io.execute(
        () -> {
          List<Item> loaded = new ArrayList<>();
          String err = null;
          for (Uri uri : slice) {
            try {
              Item item = readUri(uri);
              if (item != null) loaded.add(item);
            } catch (Exception e) {
              err = e.getMessage();
            }
          }
          String finalErr = err;
          a.ui.post(
              () -> {
                pending.addAll(loaded);
                render();
                if (onChanged != null) onChanged.run();
                if (finalErr != null && !finalErr.isEmpty()) a.toast(finalErr);
              });
        });
    return true;
  }

  private Item readUri(Uri uri) throws IOException {
    ContentResolver cr = a.getContentResolver();
    String mime = cr.getType(uri);
    if (mime == null || mime.isEmpty()) mime = "application/octet-stream";
    String name = "attachment";
    try (Cursor cursor = cr.query(uri, null, null, null, null)) {
      if (cursor != null && cursor.moveToFirst()) {
        int nameIdx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME);
        if (nameIdx >= 0) {
          String n = cursor.getString(nameIdx);
          if (n != null && !n.trim().isEmpty()) name = n.trim();
        }
      }
    } catch (Exception ignored) {
    }
    byte[] raw;
    try (InputStream in = cr.openInputStream(uri);
        ByteArrayOutputStream out = new ByteArrayOutputStream()) {
      if (in == null) throw new IOException(a.tr("无法读取所选文件", "Cannot read selected file"));
      byte[] buf = new byte[16384];
      int n;
      while ((n = in.read(buf)) != -1) {
        if (out.size() + n > MAX_RAW_BYTES)
          throw new IOException(a.tr("文件超过 16 MB 上限：" + name, "File exceeds 16 MB limit: " + name));
        out.write(buf, 0, n);
      }
      raw = out.toByteArray();
    }
    Bitmap thumb = null;
    if (mime.startsWith("image/")) {
      if (raw.length > IMAGE_COMPRESS_THRESHOLD) {
        byte[] fitted = compressImage(raw);
        if (fitted != null && fitted.length < raw.length) {
          raw = fitted;
          mime = "image/jpeg";
          if (!name.toLowerCase(Locale.ROOT).endsWith(".jpg")
              && !name.toLowerCase(Locale.ROOT).endsWith(".jpeg")) {
            name = name + ".jpg";
          }
        }
      }
      thumb = decodeThumb(raw);
    }
    return new Item(name, mime, raw, thumb);
  }

  private static byte[] compressImage(byte[] raw) {
    BitmapFactory.Options opts = new BitmapFactory.Options();
    opts.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(raw, 0, raw.length, opts);
    int sample = 1;
    int maxSide = Math.max(opts.outWidth, opts.outHeight);
    while (maxSide / sample > MAX_IMAGE_DIM * 2) sample *= 2;
    opts.inJustDecodeBounds = false;
    opts.inSampleSize = sample;
    Bitmap bmp = BitmapFactory.decodeByteArray(raw, 0, raw.length, opts);
    if (bmp == null) return null;
    try {
      int w = bmp.getWidth(), h = bmp.getHeight();
      Bitmap scaled = bmp;
      if (Math.max(w, h) > MAX_IMAGE_DIM) {
        float ratio = (float) MAX_IMAGE_DIM / Math.max(w, h);
        scaled = Bitmap.createScaledBitmap(bmp, Math.round(w * ratio), Math.round(h * ratio), true);
      }
      ByteArrayOutputStream out = new ByteArrayOutputStream();
      scaled.compress(Bitmap.CompressFormat.JPEG, 85, out);
      if (scaled != bmp) scaled.recycle();
      return out.toByteArray();
    } finally {
      bmp.recycle();
    }
  }

  private static Bitmap decodeThumb(byte[] raw) {
    BitmapFactory.Options opts = new BitmapFactory.Options();
    opts.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(raw, 0, raw.length, opts);
    int maxSide = Math.max(opts.outWidth, opts.outHeight);
    int sample = 1;
    while (maxSide / sample > 160) sample *= 2;
    opts.inJustDecodeBounds = false;
    opts.inSampleSize = sample;
    return BitmapFactory.decodeByteArray(raw, 0, raw.length, opts);
  }

  void render() {
    if (container == null) return;
    container.removeAllViews();
    if (pending.isEmpty()) {
      container.setVisibility(View.GONE);
      return;
    }
    container.setVisibility(View.VISIBLE);
    HorizontalScrollView hsv = new HorizontalScrollView(a);
    hsv.setHorizontalScrollBarEnabled(false);
    LinearLayout row = a.row();
    a.pad(row, 4, 4);
    for (int i = 0; i < pending.size(); i++) {
      Item item = pending.get(i);
      LinearLayout chip = a.row();
      chip.setBackground(a.pc.surface(a.well, 12));
      a.pad(chip, 8, 5);
      if (item.thumb != null) {
        ImageView iv = new ImageView(a);
        iv.setImageBitmap(item.thumb);
        iv.setScaleType(ImageView.ScaleType.CENTER_CROP);
        iv.setBackground(a.shape(a.WHITE, 6));
        iv.setClipToOutline(true);
        chip.addView(iv, a.dp(28), a.dp(28));
      } else {
        chip.addView(a.pc.icon(R.drawable.ic_file, 20, a.MUTED));
      }
      a.pc.gap(chip, 6);
      LinearLayout info = a.column();
      TextView nameView = a.pc.line(item.name, 13, a.INK, true);
      nameView.setMaxWidth(a.dp(130));
      info.addView(nameView);
      info.addView(a.pc.line(formatBytes(item.bytes.length), 11, a.subtle, false));
      chip.addView(info);
      a.pc.gap(chip, 6);
      TextView rm = a.text("×", 16, a.MUTED, true);
      a.pad(rm, 6, 2);
      a.action(
          rm,
          Color.TRANSPARENT,
          () -> {
            pending.remove(item);
            render();
            if (onChanged != null) onChanged.run();
          });
      chip.addView(rm);
      row.addView(chip);
      a.pc.gap(row, 8);
    }
    hsv.addView(row);
    a.fill(container, hsv);
  }

  // Runs on IO thread: uploads attachments via remote.attach.put and returns structured metadata.
  static JSONArray uploadJsonItems(Remote r, String wid, String sid, JSONArray items)
      throws Exception {
    JSONArray uploaded = new JSONArray();
    if (items == null || items.length() == 0) return uploaded;
    for (int i = 0; i < items.length(); i++) {
      JSONObject raw = items.getJSONObject(i);
      JSONObject res =
          r.call(
              Capabilities.ATTACH_PUT,
              obj(
                  "workspaceId",
                  wid,
                  "sessionId",
                  sid == null || sid.isEmpty() ? null : sid,
                  "name",
                  raw.optString("name", "file"),
                  "mime",
                  raw.optString("mime", "application/octet-stream"),
                  "data",
                  raw.optString("data")));
      String path = res.optString("path", res.optString("filePath", res.optString("id")));
      uploaded.put(
          obj(
              "name",
              raw.optString("name", "file"),
              "mime",
              raw.optString("mime", "application/octet-stream"),
              "path",
              path));
    }
    return uploaded;
  }

  static String appendAttachmentPaths(String text, JSONArray uploaded) {
    if (uploaded == null || uploaded.length() == 0) return text == null ? "" : text;
    StringBuilder sb = new StringBuilder(text == null ? "" : text.trim());
    for (int i = 0; i < uploaded.length(); i++) {
      JSONObject u = uploaded.optJSONObject(i);
      if (u == null) continue;
      String path = u.optString("path");
      String name = u.optString("name");
      if (path.isEmpty() && name.isEmpty()) continue;
      if (sb.length() > 0) sb.append('\n');
      sb.append("[attachment: ").append(path.isEmpty() ? name : path).append(']');
    }
    return sb.toString();
  }

  static String formatBytes(long bytes) {
    if (bytes < 1024) return bytes + " B";
    if (bytes < 1024 * 1024) return String.format(Locale.US, "%.1f KB", bytes / 1024.0);
    return String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0));
  }
}
