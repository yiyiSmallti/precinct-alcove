package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;
import static java.nio.charset.StandardCharsets.UTF_8;

import android.content.*;
import android.security.keystore.*;
import java.security.KeyStore;
import java.util.Base64;
import javax.crypto.*;
import javax.crypto.spec.GCMParameterSpec;
import org.json.JSONObject;

// Wrap the Ed25519 seed and the pinned desktop record with a non-exportable AES key.
final class Vault {
  private static final String ALIAS = "alcovego.device.v1";
  private final SharedPreferences prefs;

  Vault(Context context) {
    prefs = context.getSharedPreferences("device", Context.MODE_PRIVATE);
  }

  private SecretKey key() throws Exception {
    KeyStore store = KeyStore.getInstance("AndroidKeyStore");
    store.load(null);
    if (store.containsAlias(ALIAS)) return (SecretKey) store.getKey(ALIAS, null);
    KeyGenerator gen = KeyGenerator.getInstance("AES", "AndroidKeyStore");
    gen.init(
        new KeyGenParameterSpec.Builder(
                ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build());
    return gen.generateKey();
  }

  JSONObject load() throws Exception {
    String data = prefs.getString("sealed", null);
    if (data == null) return new JSONObject();
    Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
    c.init(
        Cipher.DECRYPT_MODE,
        key(),
        new GCMParameterSpec(128, Base64.getDecoder().decode(prefs.getString("iv", ""))));
    return new JSONObject(new String(c.doFinal(Base64.getDecoder().decode(data)), UTF_8));
  }

  void store(JSONObject phone, JSONObject desktop, JSONObject computers, JSONObject account)
      throws Exception {
    Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
    c.init(Cipher.ENCRYPT_MODE, key());
    byte[] data =
        c.doFinal(
            Remote.obj(
                    "phone", phone, "desktop", desktop, "computers", computers, "account", account)
                .toString()
                .getBytes(UTF_8));
    if (!prefs
        .edit()
        .putString("sealed", Base64.getEncoder().encodeToString(data))
        .putString("iv", Base64.getEncoder().encodeToString(c.getIV()))
        .commit()) throw new java.io.IOException(tr("无法保存配对信息"));
  }

  // Drafts and waiting messages, under the same non-exportable key.
  byte[] seal(byte[] data) throws Exception {
    Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
    c.init(Cipher.ENCRYPT_MODE, key());
    byte[] body = c.doFinal(data), iv = c.getIV();
    return java.nio.ByteBuffer.allocate(1 + iv.length + body.length)
        .put((byte) iv.length)
        .put(iv)
        .put(body)
        .array();
  }

  byte[] open(byte[] sealed) throws Exception {
    int n = sealed[0];
    Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
    c.init(Cipher.DECRYPT_MODE, key(), new GCMParameterSpec(128, sealed, 1, n));
    return c.doFinal(sealed, 1 + n, sealed.length - 1 - n);
  }

  void clear() {
    prefs.edit().clear().apply();
  }
}
