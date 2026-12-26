package cloud.precinct.alcovego;

import android.graphics.*;
import android.util.LruCache;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.util.Base64;
import org.json.*;

// One atlas per activity. Each view draws its own source rectangle without
// allocating a bitmap per row. Uploaded photos are kept only in memory.
final class ContactPortraits {
  private final MainActivity a;
  private final LruCache<String, Bitmap> photos = new LruCache<>(64);
  private JSONObject atlas;
  private Bitmap sheet;
  private int columns, side;

  ContactPortraits(MainActivity a) { this.a = a; }

  private void load() {
    if (atlas != null) return;
    try (InputStream png = a.getAssets().open("ContactFaces.png");
         BufferedReader json = new BufferedReader(new InputStreamReader(a.getAssets().open("ContactFaces.json"), "UTF-8"))) {
      StringBuilder text = new StringBuilder();
      for (String line; (line = json.readLine()) != null; ) text.append(line);
      atlas = new JSONObject(text.toString());
      columns = atlas.getInt("columns");
      sheet = BitmapFactory.decodeStream(png);
      if (sheet != null && columns > 0) side = sheet.getWidth() / columns;
    } catch (IOException | JSONException e) {
      atlas = new JSONObject();
    }
  }

  View index(int size) {
    load();
    return face(ContactFaces.tile(atlas, "id:index", a.dark), a.pc.indexName(), "", "", size);
  }

  View executor(String key, int size) {
    load();
    if ("index".equals(key)) return face(ContactFaces.tile(atlas, "executor", a.dark), a.pc.agentName(key), "", "", size);
    if ("shell".equals(key) || "terminal".equals(key)) {
      View terminal = a.pc.icon(R.drawable.ic_terminal, size, 0xffe3e9ec);
      a.pad(terminal, size / 4, size / 4);
      terminal.setBackground(a.shape(0xff121a1f, size / 2));
      return terminal;
    }
    for (JSONObject bot : Rules.rows(a.state, "bots"))
      if (key.equals(ContactFaces.agent(bot))) return bot(bot, size);
    int n = ContactFaces.tile(atlas, "agent:" + key, a.dark);
    return face(n, key, "", n < 0 ? "" : key, size);
  }

  View bot(JSONObject bot, int size) {
    load();
    return face(ContactFaces.portrait(atlas, bot, a.dark), bot.optString("name"),
        bot.optString("avatarPNG"), ContactFaces.agent(bot), size);
  }

  private Bitmap photo(String encoded) {
    if (encoded.isEmpty() || encoded.length() > 56000) return null;
    Bitmap image = photos.get(encoded);
    if (image != null) return image;
    try {
      byte[] data = Base64.getDecoder().decode(encoded);
      BitmapFactory.Options options = new BitmapFactory.Options();
      options.inJustDecodeBounds = true;
      BitmapFactory.decodeByteArray(data, 0, data.length, options);
      if (options.outWidth != 96 || options.outHeight != 96 || !"image/png".equals(options.outMimeType)) return null;
      image = BitmapFactory.decodeByteArray(data, 0, data.length);
      if (image != null) photos.put(encoded, image);
      return image;
    } catch (IllegalArgumentException e) {
      return null;
    }
  }

  private View tile(int n, String name, int size) {
    if (n < 0 || side == 0 || n / columns >= sheet.getHeight() / side) {
      TextView text = a.pc.center(a.pc.initial(name), size * 2 / 5, a.MUTED, true);
      text.setBackground(a.shape(a.well, size / 2));
      return text;
    }
    int x = n % columns * side, y = n / columns * side;
    Rect src = new Rect(x, y, x + side, y + side);
    return new View(a) {
      private final Paint paint = new Paint(Paint.FILTER_BITMAP_FLAG);
      private final Rect dst = new Rect();
      @Override protected void onDraw(Canvas canvas) {
        dst.set(0, 0, getWidth(), getHeight());
        canvas.drawBitmap(sheet, src, dst, paint);
      }
    };
  }

  private View face(int n, String name, String encoded, String badge, int size) {
    FrameLayout frame = new FrameLayout(a);
    Bitmap upload = photo(encoded);
    if (upload == null) frame.addView(tile(n, name, size), -1, -1);
    else {
      ImageView image = new ImageView(a);
      image.setImageBitmap(upload);
      image.setBackground(a.shape(a.well, size));
      image.setClipToOutline(true);
      frame.addView(image, -1, -1);
    }
    if (!badge.isEmpty() && size >= 20) {
      int mark = Math.round(size * .45f);
      FrameLayout.LayoutParams p = new FrameLayout.LayoutParams(a.dp(mark), a.dp(mark), Gravity.RIGHT | Gravity.BOTTOM);
      p.rightMargin = p.bottomMargin = -a.dp(2);
      frame.setClipChildren(false);
      frame.addView(tile(ContactFaces.tile(atlas, "badge:" + badge, a.dark), name, mark), p);
    }
    frame.setLayoutParams(new LinearLayout.LayoutParams(a.dp(size), a.dp(size)));
    return a.pc.quiet(frame);
  }
}
