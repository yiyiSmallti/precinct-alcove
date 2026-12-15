package cloud.precinct.alcovego;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.hardware.Camera;
import android.os.Bundle;
import android.view.*;
import android.widget.*;
import com.google.zxing.*;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;
import java.util.concurrent.*;

// Decode the luminance plane locally. A one-shot callback provides back pressure.
@SuppressWarnings("deprecation")
public final class ScanActivity extends Activity implements SurfaceHolder.Callback {
  private final ExecutorService worker = Executors.newSingleThreadExecutor();
  private Camera camera;
  private SurfaceHolder surface;
  private boolean active;

  @Override
  protected void onCreate(Bundle saved) {
    super.onCreate(saved);
    FrameLayout root = new FrameLayout(this);
    root.setBackgroundColor(Color.BLACK);
    SurfaceView preview = new SurfaceView(this);
    root.addView(preview);
    preview.getHolder().addCallback(this);
    TextView hint = new TextView(this);
    hint.setText("将电脑上的配对二维码放在画面中央");
    hint.setGravity(Gravity.CENTER);
    hint.setTextColor(Color.WHITE);
    hint.setBackgroundColor(0x99000000);
    hint.setPadding(16, 48, 16, 140);
    hint.setTextSize(17);
    root.addView(hint, new FrameLayout.LayoutParams(-1, -2, Gravity.BOTTOM));
    setContentView(root);
  }

  @Override
  public void surfaceCreated(SurfaceHolder s) {
    surface = s;
    open();
  }

  @Override
  public void surfaceChanged(SurfaceHolder s, int f, int w, int h) {}

  @Override
  public void surfaceDestroyed(SurfaceHolder s) {
    surface = null;
    release();
  }

  @Override
  protected void onResume() {
    super.onResume();
    active = true;
    open();
  }

  @Override
  protected void onPause() {
    active = false;
    release();
    super.onPause();
  }

  @Override
  protected void onDestroy() {
    worker.shutdownNow();
    super.onDestroy();
  }

  private void release() {
    if (camera != null) {
      camera.release();
      camera = null;
    }
  }

  private void open() {
    if (!active || surface == null || camera != null) return;
    try {
      camera = Camera.open();
      Camera.Parameters p = camera.getParameters();
      if (p.getSupportedFocusModes().contains(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE))
        p.setFocusMode(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE);
      Camera.Size best = null;
      for (Camera.Size size : p.getSupportedPreviewSizes())
        if (size.width <= 1920 && (best == null || size.width > best.width)) best = size;
      if (best != null) p.setPreviewSize(best.width, best.height);
      camera.setParameters(p);
      camera.setDisplayOrientation(90);
      camera.setPreviewDisplay(surface);
      camera.startPreview();
      camera.setOneShotPreviewCallback(this::scan);
    } catch (Exception e) {
      release();
      Toast.makeText(this, "无法打开相机，请粘贴配对码", Toast.LENGTH_LONG).show();
      finish();
    }
  }

  private void scan(byte[] frame, Camera source) {
    if (source != camera || !active) return;
    Camera.Size size = source.getParameters().getPreviewSize();
    worker.execute(
        () -> {
          try {
            LuminanceSource y =
                new PlanarYUVLuminanceSource(
                    frame, size.width, size.height, 0, 0, size.width, size.height, false);
            String code =
                new QRCodeReader().decode(new BinaryBitmap(new HybridBinarizer(y))).getText();
            if (code.startsWith(Remote.PREFIX) || code.equals(Demo.CODE)) {
              runOnUiThread(
                  () -> {
                    if (camera != source) return;
                    setResult(RESULT_OK, new Intent().putExtra("code", code));
                    finish();
                  });
              return;
            }
          } catch (ReaderException | RuntimeException ignored) {
          }
          runOnUiThread(
              () -> {
                if (camera == source) source.setOneShotPreviewCallback(this::scan);
              });
        });
  }
}
