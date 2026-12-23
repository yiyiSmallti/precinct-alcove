package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.Manifest;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.*;
import android.speech.*;
import android.text.Editable;
import android.widget.*;
import java.util.*;

// Dictation through the phone's own speech service. The audio never goes to the
// computer, and on-device recognition is asked for where the phone has it.
final class VoiceInput {
  static final int PERMISSION = 3;
  private final MainActivity a;
  private SpeechRecognizer recognizer;
  private EditText field;
  private LinearLayout bar;
  private TextView status;
  private MobileEffects.VoiceRing meter;
  private boolean noLocal;
  // Set from the first listen until the last word is in.
  private Dictation run;
  private final Runnable next = this::listen;

  VoiceInput(MainActivity a) {
    this.a = a;
  }

  boolean available() {
    return SpeechRecognizer.isRecognitionAvailable(a);
  }

  boolean listening() {
    return run != null;
  }

  void bind(LinearLayout box) {
    cancel();
    bar = box;
  }

  void toggle(EditText target) {
    if (run != null) {
      finish();
      return;
    }
    start(target, false);
  }

  // The button held down: listens until release().
  void press(EditText target) {
    if (run == null) start(target, true);
  }

  void release() {
    finish();
  }

  private void start(EditText target, boolean hold) {
    field = target;
    if (a.checkSelfPermission(Manifest.permission.RECORD_AUDIO)
        == PackageManager.PERMISSION_GRANTED) {
      run = new Dictation(hold, a.prefs.voiceStops());
      open();
      listen();
    } else a.requestPermissions(new String[] {Manifest.permission.RECORD_AUDIO}, PERMISSION);
  }

  void permitted(boolean yes) {
    if (!yes) a.toast(tr("麦克风权限未开启，无法语音输入"));
    // The finger is off the button by now.
    else if (a.prefs.voiceHold()) a.toast(tr("已允许使用麦克风，按住麦克风按钮说话"));
    else if (field != null && field.isAttachedToWindow()) start(field, false);
  }

  private void listen() {
    boolean local =
        !noLocal
            && Build.VERSION.SDK_INT >= 31
            && SpeechRecognizer.isOnDeviceRecognitionAvailable(a);
    SpeechRecognizer r =
        local
            ? SpeechRecognizer.createOnDeviceSpeechRecognizer(a)
            : SpeechRecognizer.createSpeechRecognizer(a);
    recognizer = r;
    r.setRecognitionListener(
        new RecognitionListener() {
          public void onReadyForSpeech(Bundle b) {
            show(tr("正在听…"));
          }

          public void onPartialResults(Bundle b) {
            String heard = first(b);
            if (!heard.isEmpty()) show(heard);
          }

          public void onResults(Bundle b) {
            if (recognizer != r) return;
            String heard = first(b);
            insert(field.getText(), field.getSelectionStart(), field.getSelectionEnd(), heard);
            if (run.again(!heard.isEmpty())) later();
            else cancel();
          }

          public void onError(int error) {
            if (recognizer != r) return;
            // On-device recognition without this language: ask the phone's service.
            if (local
                && (error == SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED
                    || error == SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE)) {
              noLocal = true;
              later();
              return;
            }
            boolean quiet =
                error == SpeechRecognizer.ERROR_NO_MATCH
                    || error == SpeechRecognizer.ERROR_SPEECH_TIMEOUT;
            if (quiet && run.again(false)) {
              later();
              return;
            }
            boolean heard = run.heard();
            cancel();
            if (!quiet || !heard) a.toast(reason(error));
          }

          public void onEndOfSpeech() {
            show(tr("正在识别…"));
          }

          public void onBeginningOfSpeech() {}

          public void onRmsChanged(float level) {
            if (recognizer == r && meter != null) meter.sample(level);
          }

          public void onBufferReceived(byte[] data) {}

          public void onEvent(int type, Bundle b) {}

          private void show(String text) {
            if (recognizer == r && status != null) status.setText(text);
          }
        });
    r.startListening(
        new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
            .putExtra(
                RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            .putExtra(RecognizerIntent.EXTRA_LANGUAGE, a.prefs.heardIn(Strings.en))
            .putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true)
            .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true));
  }

  // A recognizer just told it is done refuses to start again at once.
  private void later() {
    recognizer.destroy();
    recognizer = null;
    a.ui.postDelayed(next, 150);
  }

  private void open() {
    LinearLayout row = a.row();
    a.pad(row, 12, 2);
    row.setBackground(a.shape(a.well, 16));
    meter = new MobileEffects.VoiceRing(a);
    row.addView(meter);
    a.pc.gap(row, 8);
    status = a.pc.line(tr("正在打开麦克风…"), 14, a.INK, false);
    a.grow(row, status);
    row.addView(a.button(tr("取消"), android.graphics.Color.TRANSPARENT, a.MUTED, this::cancel));
    row.addView(a.button(tr("说完了"), android.graphics.Color.TRANSPARENT, a.BLUE, this::finish));
    bar.removeAllViews();
    a.fill(bar, row);
  }

  private static String first(Bundle b) {
    List<String> all = b.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
    return all == null || all.isEmpty() ? "" : all.get(0).trim();
  }

  private static String reason(int error) {
    switch (error) {
      case SpeechRecognizer.ERROR_NO_MATCH:
      case SpeechRecognizer.ERROR_SPEECH_TIMEOUT:
        return tr("没有听清，请再试一次");
      case SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS:
        return tr("麦克风权限未开启，无法语音输入");
      case SpeechRecognizer.ERROR_NETWORK:
      case SpeechRecognizer.ERROR_NETWORK_TIMEOUT:
        return tr("手机的语音识别服务需要联网，请检查网络");
      default:
        return tr("语音识别没有成功（%d）", error);
    }
  }

  private void finish() {
    if (run == null) return;
    run.finish();
    if (recognizer == null) {
      cancel();
      return;
    }
    status.setText(tr("正在识别…"));
    recognizer.stopListening();
  }

  void cancel() {
    SpeechRecognizer r = recognizer;
    recognizer = null;
    run = null;
    status = null;
    meter = null;
    a.ui.removeCallbacks(next);
    if (bar != null) bar.removeAllViews();
    if (r != null) r.destroy();
  }

  // Put a space between two Latin words, none next to Chinese.
  private static void insert(Editable text, int from, int to, String heard) {
    if (heard.isEmpty()) return;
    int start = Math.max(0, Math.min(from, to)), end = Math.max(0, Math.max(from, to));
    String before = start > 0 && latin(text.charAt(start - 1)) && latin(heard.charAt(0)) ? " " : "";
    String after =
        end < text.length() && latin(text.charAt(end)) && latin(heard.charAt(heard.length() - 1))
            ? " "
            : "";
    text.replace(start, end, before + heard + after);
  }

  private static boolean latin(char c) {
    return c < 128 && Character.isLetterOrDigit(c);
  }
}
