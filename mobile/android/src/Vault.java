package cloud.precinct.alcovego;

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
        .commit()) throw new java.io.IOException("无法保存配对信息");
  }

  void clear() {
    prefs.edit().clear().apply();
  }
}
