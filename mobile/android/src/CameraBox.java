package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.hardware.Camera;
import android.view.*;
import android.widget.*;
import com.google.zxing.*;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;
import java.util.concurrent.*;

// Decode the luminance plane locally. A one-shot callback provides back pressure.
@SuppressWarnings("deprecation")
final class CameraBox extends TextureView implements TextureView.SurfaceTextureListener {
  private final MainActivity a;
  private final ExecutorService worker = Executors.newSingleThreadExecutor();
  private Camera camera;
  private boolean active;
  private final TextView hint;

  CameraBox(MainActivity owner, TextView hint) {
    super(owner);
    a = owner;
    this.hint = hint;
    setSurfaceTextureListener(this);
  }

  public void onSurfaceTextureAvailable(android.graphics.SurfaceTexture t, int w, int h) {
    open();
  }

  public void onSurfaceTextureSizeChanged(android.graphics.SurfaceTexture t, int w, int h) {
    release();
    open();
  }

  public boolean onSurfaceTextureDestroyed(android.graphics.SurfaceTexture t) {
    release();
    return true;
  }

  public void onSurfaceTextureUpdated(android.graphics.SurfaceTexture t) {}

  void pause() {
    active = false;
    release();
  }

  void resume() {
    active = true;
    open();
  }

  void close() {
    pause();
    worker.shutdownNow();
  }

  private void release() {
    if (camera != null) {
      camera.release();
      camera = null;
    }
  }

  private void open() {
    if (!active || !isAvailable() || camera != null) return;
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
      Camera.CameraInfo info = new Camera.CameraInfo();
      Camera.getCameraInfo(0, info);
      int rotation =
          (info.orientation + 360 - 90 * a.getWindowManager().getDefaultDisplay().getRotation())
              % 360;
      camera.setDisplayOrientation(rotation);
      Camera.Size size = camera.getParameters().getPreviewSize();
      float ratio =
          rotation % 180 == 0 ? (float) size.width / size.height : (float) size.height / size.width;
      float scale = ratio * getHeight() / getWidth();
      android.graphics.Matrix m = new android.graphics.Matrix();
      m.setScale(Math.max(1f, scale), Math.max(1f, 1f / scale), getWidth() / 2f, getHeight() / 2f);
      setTransform(m);
      camera.setPreviewTexture(getSurfaceTexture());
      camera.startPreview();
      hint.setText(tr("对准电脑上的二维码"));
      hint.setCompoundDrawables(null, null, null, null);
      camera.setOneShotPreviewCallback(this::scan);
    } catch (Exception e) {
      release();
      hint.setText(tr("无法打开相机，请粘贴配对码"));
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
              a.runOnUiThread(
                  () -> {
                    if (camera != source) return;
                    pause();
                    a.pair(code);
                  });
              return;
            }
          } catch (ReaderException | RuntimeException ignored) {
          }
          a.runOnUiThread(
              () -> {
                if (camera == source) source.setOneShotPreviewCallback(this::scan);
              });
        });
  }
}
