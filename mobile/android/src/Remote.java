package cloud.precinct.alcovego;

import static java.nio.charset.StandardCharsets.UTF_8;

import java.io.*;
import java.net.*;
import java.nio.ByteBuffer;
import java.security.*;
import java.time.Instant;
import java.util.*;
import java.util.concurrent.*;
import javax.crypto.*;
import javax.crypto.spec.*;
import org.bouncycastle.crypto.digests.SHA256Digest;
import org.bouncycastle.crypto.generators.HKDFBytesGenerator;
import org.bouncycastle.crypto.params.HKDFParameters;
import org.bouncycastle.math.ec.rfc7748.X25519;
import org.bouncycastle.math.ec.rfc8032.Ed25519;
import org.json.*;

// Android-independent client for internal/mesh/crypto and internal/jsonrpc.
// A single writer issues requests serially. The reader also drains desktop pushes
// while the user is idle, so the desktop never waits for us to poll.
final class Remote implements Closeable {
  static final String PREFIX = "alcove-pair:v1:", PROTOCOL = "alcove-e2ee/1";
  static final int CODE_METHOD_NOT_FOUND = -32601;

  static final class RpcException extends IOException {
    final int code;

    RpcException(int code, String message) {
      super(message == null || message.isEmpty() ? "请求失败" : message);
      this.code = code;
    }

    boolean isMethodNotFound() {
      if (code == CODE_METHOD_NOT_FOUND) return true;
      String m = getMessage();
      if (m == null) return false;
      String lower = m.toLowerCase(Locale.ROOT);
      return lower.contains("method not found") || lower.contains("unknown method");
    }
  }

  interface Logger {
    void log(String hostId, String hostName, String level, String code, String msg, String detail);
  }

  static volatile Logger logger;

  private static void emitLog(
      JSONObject target, String level, String code, String msg, String detail) {
    Logger l = logger;
    if (l == null) return;
    String id = target == null ? "" : target.optString("id");
    String name = target == null ? "" : target.optString("name");
    l.log(id, name, level, code, msg, detail);
  }

  private static final SecureRandom RANDOM = new SecureRandom();
  private final Socket socket;
  private final DataInputStream in;
  private final DataOutputStream out;
  private final byte[] sendKey, recvKey;
  private long sent, received, request;
  private final BlockingQueue<JSONObject> replies = new ArrayBlockingQueue<>(2);
  private static final JSONObject CLOSED = new JSONObject();
  private Demo demo;

  Remote(Demo demo) {
    this.demo = demo;
    socket = null;
    in = null;
    out = null;
    sendKey = recvKey = null;
    safety = "本机模拟";
    transport = "demo";
    desktop = obj("name", "演示电脑", "id", "alcove-demo");
  }

  final JSONObject desktop;
  final String safety, transport;
  volatile java.util.function.BiConsumer<String, JSONObject> receive;

  static String publicKey(JSONObject phone) throws Exception {
    byte[] key = new byte[32];
    Ed25519.generatePublicKey(decode(phone, "seed"), 0, key, 0);
    return b64(key);
  }

  static String fingerprint(JSONObject phone) throws Exception {
    return hex(hash(Base64.getDecoder().decode(publicKey(phone))))
        .substring(0, 16)
        .toUpperCase(Locale.ROOT)
        .replaceAll("(.{4})(?!$)", "$1-");
  }

  static boolean grantValid(JSONObject g, JSONObject phone, JSONObject desktop) throws Exception {
    JSONObject v = g.optJSONObject("voucher");
    return g.optBoolean("granted")
        && v != null
        && decode(g, "secret").length == 32
        && v.getString("deviceId").equals(phone.getString("id"))
        && v.getString("devicePubKey").equals(publicKey(phone))
        && v.getString("accountKey").equals(g.getString("accountKey"))
        && v.getString("voucherId").equals(desktop.getString("id"));
  }

  private static byte[] accountMAC(byte[] key, String role, byte[] transcript) throws Exception {
    Mac mac = Mac.getInstance("HmacSHA256");
    mac.init(new SecretKeySpec(key, "HmacSHA256"));
    mac.update(bytes("alcove-acct-v1:" + role + ":"));
    return mac.doFinal(transcript);
  }

  private static JSONObject claim(JSONObject grant, JSONObject phone) throws Exception {
    long at = Instant.now().getEpochSecond();
    String[] fields = {
      grant.getString("provider"),
      grant.optString("issuer"),
      grant.getString("subject"),
      grant.getString("accountKey"),
      phone.getString("id"),
      publicKey(phone)
    };
    String data = "alcove-claim-v1|" + String.join("|", fields) + "|" + at;
    for (String f : fields)
      if (f.contains("|")) {
        StringBuilder b = new StringBuilder("alcove-claim-v2|");
        for (String v : fields) b.append(bytes(v).length).append(':').append(v);
        data = b.append(at).toString();
        break;
      }
    byte[] payload = bytes(data), sig = new byte[64];
    Ed25519.sign(decode(phone, "seed"), 0, payload, 0, payload.length, sig, 0);
    return obj(
        "provider",
        fields[0],
        "issuer",
        fields[1],
        "subject",
        fields[2],
        "display",
        grant.optString("display"),
        "accountKey",
        fields[3],
        "deviceId",
        fields[4],
        "devicePubKey",
        fields[5],
        "issuedAt",
        Instant.ofEpochSecond(at).toString(),
        "signature",
        b64(sig),
        "voucher",
        grant.getJSONObject("voucher"));
  }

  private Runnable changed, disconnected;

  static JSONObject obj(Object... fields) {
    JSONObject o = new JSONObject();
    try {
      for (int i = 0; i < fields.length; i += 2) o.put((String) fields[i], fields[i + 1]);
    } catch (JSONException e) {
      throw new IllegalArgumentException(e);
    }
    return o;
  }

  static JSONObject invite(String input) throws Exception {
    int start = input.indexOf(PREFIX);
    if (start < 0 || input.length() > 65536) throw new IOException("请使用电脑生成的完整配对码");
    JSONObject code;
    try {
      String encoded = input.substring(start + PREFIX.length()).replaceAll("\\s", "");
      code = json(Base64.getUrlDecoder().decode(encoded));
      if (code.getInt("v") != 1
          || code.getString("id").isEmpty()
          || code.getString("tok").isEmpty()
          || decode(code, "pub").length != 32) throw new IllegalArgumentException();
      String exp = code.optString("exp");
      if (!exp.isEmpty() && !exp.startsWith("0001-") && Instant.parse(exp).isBefore(Instant.now()))
        throw new IOException("配对码已过期，请在电脑上重新生成");
    } catch (IOException e) {
      throw e;
    } catch (Exception e) {
      throw new IOException("配对码无效，请重新扫码或完整粘贴");
    }
    return code;
  }

  static JSONObject identity() {
    return obj("id", hex(random(16)), "seed", b64(random(32)));
  }

  static Remote connect(JSONObject code, JSONObject local, String name) throws Exception {
    return connect(code, local, name, 1500, 8000);
  }

  static Remote connect(
      JSONObject code, JSONObject local, String name, int dialTimeoutMs, int handshakeTimeoutMs)
      throws Exception {
    JSONArray addrs = code.optJSONArray("addrs");
    if (addrs == null) addrs = new JSONArray();
    emitLog(
        code,
        ConnectionLog.INFO,
        "connect_start",
        "Connecting to host",
        "addrs=" + addrs.length());
    for (int i = 0; i < Math.min(24, addrs.length()); i++) {
      if (Thread.currentThread().isInterrupted()) throw new InterruptedException();
      Socket socket = new Socket();
      String addr = addrs.getString(i);
      long t0 = System.currentTimeMillis();
      try {
        int colon = addr.lastIndexOf(':');
        if (colon < 1) throw new IllegalArgumentException();
        String host = addr.substring(0, colon);
        if (host.startsWith("[") && host.endsWith("]")) host = host.substring(1, host.length() - 1);
        socket.connect(
            new InetSocketAddress(host, Integer.parseInt(addr.substring(colon + 1))),
            dialTimeoutMs);
      } catch (IOException | IllegalArgumentException e) {
        emitLog(
            code,
            ConnectionLog.INFO,
            "direct_fail",
            "Direct dial failed: " + addr,
            e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage());
        socket.close();
        continue;
      }
      try {
        socket.setSoTimeout(handshakeTimeoutMs);
        socket.setTcpNoDelay(true);
        Remote r = new Remote(socket, code, local, name, addr, "direct");
        socket.setSoTimeout(0);
        emitLog(
            r.desktop,
            ConnectionLog.OK,
            "handshake_ok",
            "Connected (direct)",
            addr + " · " + (System.currentTimeMillis() - t0) + "ms");
        return r;
      } catch (Exception e) {
        emitLog(
            code,
            ConnectionLog.ERROR,
            "handshake_fail",
            "Handshake failed: " + addr,
            e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage());
        socket.close();
        throw e;
      }
    }
    String signal = code.optString("sig"), relay = code.optString("relay");
    if (signal.isEmpty() && relay.isEmpty()) {
      emitLog(code, ConnectionLog.ERROR, "connect_fail", "No direct route or relay configured", "");
      throw new IOException("无法直连电脑，请确认电脑在线，或在电脑上开启跨网连接后重新配对");
    }
    emitLog(
        code,
        ConnectionLog.INFO,
        "mesh_try",
        "Trying P2P/relay transport",
        (!signal.isEmpty() ? "signal " : "") + (!relay.isEmpty() ? "relay" : ""));
    JSONObject result =
        Mesh.call(
            obj(
                "signal",
                signal,
                "relay",
                relay,
                "target",
                code.getString("id"),
                "pub",
                code.getString("pub"),
                "id",
                local.getString("id"),
                "name",
                name));
    Mesh socket = new Mesh(result);
    Timer watchdog = new Timer(true);
    watchdog.schedule(
        new TimerTask() {
          public void run() {
            try {
              socket.close();
            } catch (IOException ignored) {
            }
          }
        },
        Math.max(handshakeTimeoutMs, 15000));
    try {
      Remote r = new Remote(socket, code, local, name, null, socket.transport);
      emitLog(
          r.desktop, ConnectionLog.OK, "handshake_ok", "Connected (" + socket.transport + ")", "");
      return r;
    } catch (Exception e) {
      emitLog(
          code,
          ConnectionLog.ERROR,
          "mesh_fail",
          "Mesh handshake failed",
          e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage());
      socket.close();
      throw e;
    } finally {
      watchdog.cancel();
    }
  }

  private Remote(
      Socket socket,
      JSONObject code,
      JSONObject local,
      String name,
      String endpoint,
      String transport)
      throws Exception {
    this.socket = socket;
    this.transport = transport;
    in = new DataInputStream(new BufferedInputStream(socket.getInputStream()));
    out = new DataOutputStream(new BufferedOutputStream(socket.getOutputStream()));
    byte[] expected = decode(code, "pub"), eph = random(32), pub = new byte[32], nonce = random(32);
    X25519.scalarMultBase(eph, 0, pub, 0);
    Mac mac = Mac.getInstance("HmacSHA256");
    mac.init(new SecretKeySpec(hash(bytes("alcove-knock/1"), expected), "HmacSHA256"));
    mac.update(pub);
    byte[] hello =
        bytes(
            obj("p", PROTOCOL, "e", b64(pub), "n", b64(nonce), "k", b64(mac.doFinal(nonce)))
                .toString());
    write(hello);
    byte[] reply = read(65536);
    JSONObject server = json(reply);
    byte[] key = decode(server, "e"), shared = new byte[32];
    if (!PROTOCOL.equals(server.getString("p"))
        || key.length != 32
        || decode(server, "n").length != 32
        || !X25519.calculateAgreement(eph, 0, key, 0, shared, 0)) throw new IOException("加密协议不兼容");
    byte[] transcript = hash(bytes(PROTOCOL), new byte[1], hello, new byte[1], reply);
    byte[] hs = derive(shared, transcript, "hs-s2c", 32);
    JSONObject peer = json(crypt(false, hs, 1, read(65536), transcript));
    byte[] signature = decode(peer, "sig"), signed = join(bytes(PROTOCOL + ":server:"), transcript);
    if (!code.getString("id").equals(peer.getString("deviceId"))
        || !MessageDigest.isEqual(expected, decode(peer, "pubKey"))
        || signature.length != 64
        || !Ed25519.verify(signature, 0, expected, 0, signed, 0, signed.length))
      throw new IOException("电脑身份校验失败，已断开");

    byte[] seed = decode(local, "seed"), phone = new byte[32], sig = new byte[64];
    Ed25519.generatePublicKey(seed, 0, phone, 0);
    signed = join(bytes(PROTOCOL + ":client:"), transcript);
    Ed25519.sign(seed, 0, signed, 0, signed.length, sig, 0);
    JSONObject auth =
        obj(
            "deviceId",
            local.getString("id"),
            "deviceName",
            name,
            "pubKey",
            b64(phone),
            "sig",
            b64(sig),
            "controller",
            true,
            "pairToken",
            code.optString("tok", null));
    JSONObject grant = code.optJSONObject("grant");
    if (grant != null) {
      auth.put("authClaim", claim(grant, local));
      auth.put("accountMac", b64(accountMAC(decode(grant, "secret"), "client", transcript)));
    }
    if (Thread.currentThread().isInterrupted()) throw new InterruptedException();
    write(
        crypt(
            true, derive(shared, transcript, "hs-c2s", 32), 1, bytes(auth.toString()), transcript));
    JSONObject ack = json(crypt(false, hs, 2, read(65536), transcript));
    if (!ack.optBoolean("ok") || ack.optBoolean("claimWanted"))
      throw new IOException("电脑未接受连接，请重新配对。" + ack.optString("error"));
    if (grant != null
        && ack.has("accountMac")
        && !MessageDigest.isEqual(
            decode(ack, "accountMac"), accountMAC(decode(grant, "secret"), "server", transcript)))
      throw new IOException("账号验证失败");
    sendKey = derive(shared, transcript, "app-c2s", 36);
    recvKey = derive(shared, transcript, "app-s2c", 36);
    String number =
        hex(hash(
                bytes("alcove-safety-v1:"),
                hex(phone).compareTo(hex(expected)) < 0
                    ? join(phone, expected)
                    : join(expected, phone)))
            .substring(0, 20)
            .toUpperCase(Locale.ROOT);
    safety =
        number.substring(0, 5)
            + "-"
            + number.substring(5, 10)
            + "-"
            + number.substring(10, 15)
            + "-"
            + number.substring(15);
    // Only persist authenticated identity and addresses, never the one-use token.
    JSONArray addresses = new JSONArray();
    if (endpoint != null) addresses.put(endpoint);
    Set<String> seen = new HashSet<>();
    seen.add(endpoint);
    for (JSONArray list :
        new JSONArray[] {peer.optJSONArray("directAddrs"), code.optJSONArray("addrs")})
      if (list != null)
        for (int i = 0; i < list.length() && addresses.length() < 24; i++)
          if (seen.add(list.getString(i))) addresses.put(list.getString(i));
    desktop =
        obj(
            "name",
            peer.optString("deviceName", code.optString("name", "电脑")),
            "id",
            code.getString("id"),
            "pub",
            code.getString("pub"),
            "relay",
            code.optString("relay"),
            "sig",
            code.optString("sig"),
            "addrs",
            addresses);
  }

  void start(Runnable onChanged, Runnable onDisconnected) {
    if (demo != null) return;
    changed = onChanged;
    disconnected = onDisconnected;
    new Thread(this::listen, "Alcove-reader").start();
  }

  private void listen() {
    ByteArrayOutputStream line = new ByteArrayOutputStream();
    try {
      while (!socket.isClosed()) {
        byte[] part = crypt(false, recvKey, received++, read(16 * 1024 * 1024), null);
        int start = 0;
        for (int i = 0; i < part.length; i++)
          if (part[i] == '\n') {
            line.write(part, start, i - start);
            start = i + 1;
            if (line.size() == 0) continue;
            JSONObject msg = json(line.toByteArray());
            line.reset();
            if (msg.has("method")) {
              if (!msg.has("id")) {
                String method = msg.optString("method");
                JSONObject params = msg.optJSONObject("params");
                if (receive != null && params != null) receive.accept(method, params);
                if (!method.startsWith("remote.screen.") && !method.equals("remote.terminal.frame"))
                  changed.run();
              }
            } else if (msg.has("id")) replies.add(msg);
          }
        line.write(part, start, part.length - start);
        if (line.size() > 32 * 1024 * 1024) throw new IOException("消息过长");
      }
    } catch (Exception ignored) {
      // No retry of a write whose outcome is unknown.
    } finally {
      close();
      replies.offer(CLOSED);
      disconnected.run();
    }
  }

  synchronized JSONObject call(String method, JSONObject params) throws Exception {
    if (demo != null) return demo.call(method, params);
    long id = ++request;
    byte[] data =
        bytes(
            obj(
                    "jsonrpc",
                    "2.0",
                    "method",
                    "mesh.accountGrant".equals(method) ? method : "remote." + method,
                    "id",
                    id,
                    "params",
                    params)
                + "\n");
    JSONObject reply;
    try {
      for (int off = 0; off < data.length; off += 32768)
        write(
            crypt(
                true,
                sendKey,
                sent++,
                Arrays.copyOfRange(data, off, Math.min(data.length, off + 32768)),
                null));
      reply = replies.poll(method.equals("task.send") ? 120 : 25, TimeUnit.SECONDS);
      if (reply == null || reply == CLOSED || reply.getLong("id") != id)
        throw new IOException("连接已断开或超时，请重连后确认操作结果");
    } catch (Exception e) {
      close();
      throw e;
    }
    JSONObject err = reply.optJSONObject("error");
    if (err != null) {
      int code = err.optInt("code", 0);
      String msg = err.optString("message", "请求失败");
      if (code != CODE_METHOD_NOT_FOUND) {
        emitLog(desktop, ConnectionLog.WARN, "rpc_error", method + " failed", code + " " + msg);
      }
      throw new RpcException(code, msg);
    }
    return reply.optJSONObject("result") != null ? reply.optJSONObject("result") : new JSONObject();
  }

  @Override
  public void close() {
    if (socket == null) return;
    try {
      socket.close();
    } catch (IOException ignored) {
    }
  }

  private byte[] read(int max) throws IOException {
    int n = in.readInt();
    if (n < 1 || n > max) throw new IOException("帧长度无效");
    byte[] data = new byte[n];
    in.readFully(data);
    return data;
  }

  private void write(byte[] data) throws IOException {
    out.writeInt(data.length);
    out.write(data);
    out.flush();
  }

  private static byte[] crypt(boolean encrypt, byte[] key, long counter, byte[] input, byte[] aad)
      throws Exception {
    ByteBuffer iv = ByteBuffer.allocate(12);
    if (key.length == 36) iv.put(key, 32, 4);
    iv.putLong(4, counter);
    Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
    cipher.init(
        encrypt ? Cipher.ENCRYPT_MODE : Cipher.DECRYPT_MODE,
        new SecretKeySpec(key, 0, 32, "AES"),
        new GCMParameterSpec(128, iv.array()));
    if (aad != null) cipher.updateAAD(aad);
    return cipher.doFinal(input);
  }

  private static byte[] derive(byte[] secret, byte[] salt, String info, int length) {
    HKDFBytesGenerator gen = new HKDFBytesGenerator(new SHA256Digest());
    gen.init(new HKDFParameters(secret, salt, bytes(PROTOCOL + "/" + info)));
    byte[] output = new byte[length];
    gen.generateBytes(output, 0, length);
    return output;
  }

  private static byte[] hash(byte[]... arrays) throws Exception {
    MessageDigest md = MessageDigest.getInstance("SHA-256");
    for (byte[] b : arrays) md.update(b);
    return md.digest();
  }

  private static byte[] join(byte[] a, byte[] b) {
    return ByteBuffer.allocate(a.length + b.length).put(a).put(b).array();
  }

  private static byte[] random(int n) {
    byte[] b = new byte[n];
    RANDOM.nextBytes(b);
    return b;
  }

  private static String hex(byte[] b) {
    StringBuilder out = new StringBuilder();
    for (byte x : b) out.append(Integer.toHexString(256 + (x & 255)).substring(1));
    return out.toString();
  }

  private static byte[] bytes(String s) {
    return s.getBytes(UTF_8);
  }

  private static JSONObject json(byte[] data) throws JSONException {
    return new JSONObject(new String(data, UTF_8));
  }

  private static byte[] decode(JSONObject o, String field) throws JSONException {
    return Base64.getDecoder().decode(o.getString(field));
  }

  private static String b64(byte[] data) {
    return Base64.getEncoder().encodeToString(data);
  }
}
