package cloud.precinct.alcovego;

import static java.nio.charset.StandardCharsets.UTF_8;

import android.os.ParcelFileDescriptor;
import android.system.*;
import java.io.*;
import java.net.Socket;
import org.json.JSONObject;

final class Mesh extends Socket {
  static {
    System.loadLibrary("alcovemesh");
  }

  private static native byte[] invoke(byte[] request);

  private final ParcelFileDescriptor descriptor;
  private volatile boolean closed;
  final String transport;

  static JSONObject call(JSONObject request) throws Exception {
    JSONObject r = new JSONObject(new String(invoke(request.toString().getBytes(UTF_8)), UTF_8));
    if (r.has("error")) throw new IOException(r.getString("error"));
    return r;
  }

  Mesh(JSONObject response) throws Exception {
    transport = response.getString("transport");
    descriptor = ParcelFileDescriptor.adoptFd(response.getInt("fd"));
  }

  public InputStream getInputStream() {
    return new FileInputStream(descriptor.getFileDescriptor());
  }

  public OutputStream getOutputStream() {
    return new FileOutputStream(descriptor.getFileDescriptor());
  }

  public boolean isClosed() {
    return closed;
  }

  public synchronized void close() throws IOException {
    if (closed) return;
    closed = true;
    try {
      Os.shutdown(descriptor.getFileDescriptor(), OsConstants.SHUT_RDWR);
    } catch (ErrnoException ignored) {
    }
    descriptor.close();
  }
}
