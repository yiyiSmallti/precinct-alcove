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
  private boolean noLocal;

  VoiceInput(MainActivity a) {
    this.a = a;
  }

  boolean available() {
    return SpeechRecognizer.isRecognitionAvailable(a);
  }

  boolean listening() {
    return recognizer != null;
  }

  void bind(LinearLayout box) {
    cancel();
    bar = box;
  }

  void toggle(EditText target) {
    if (recognizer != null) {
      finish();
      return;
    }
    field = target;
    if (a.checkSelfPermission(Manifest.permission.RECORD_AUDIO)
        == PackageManager.PERMISSION_GRANTED) listen();
    else a.requestPermissions(new String[] {Manifest.permission.RECORD_AUDIO}, PERMISSION);
  }

  void permitted(boolean yes) {
    if (!yes) a.toast(tr("麦克风权限未开启，无法语音输入"));
    else if (field != null && field.isAttachedToWindow()) listen();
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
            insert(field.getText(), field.getSelectionStart(), field.getSelectionEnd(), first(b));
            cancel();
          }

          public void onError(int error) {
            if (recognizer != r) return;
            cancel();
            // On-device recognition without this language: ask the phone's service.
            if (local
                && (error == SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED
                    || error == SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE)) {
              noLocal = true;
              listen();
              return;
            }
            a.toast(reason(error));
          }

          public void onEndOfSpeech() {
            show(tr("正在识别…"));
          }

          public void onBeginningOfSpeech() {}

          public void onRmsChanged(float level) {}

          public void onBufferReceived(byte[] data) {}

          public void onEvent(int type, Bundle b) {}

          private void show(String text) {
            if (recognizer == r && status != null) status.setText(text);
          }
        });
    LinearLayout row = a.row();
    a.pad(row, 12, 2);
    row.addView(a.pc.icon(R.drawable.ic_mic, 18, a.BLUE));
    a.pc.gap(row, 8);
    status = a.pc.line(tr("正在打开麦克风…"), 14, a.INK, false);
    a.grow(row, status);
    row.addView(a.button(tr("取消"), android.graphics.Color.TRANSPARENT, a.MUTED, this::cancel));
    row.addView(a.button(tr("说完了"), android.graphics.Color.TRANSPARENT, a.BLUE, this::finish));
    bar.removeAllViews();
    a.fill(bar, row);
    r.startListening(
        new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
            .putExtra(
                RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            .putExtra(RecognizerIntent.EXTRA_LANGUAGE, Strings.en ? "en-US" : "zh-CN")
            .putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true)
            .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true));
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
    if (recognizer == null) return;
    status.setText(tr("正在识别…"));
    recognizer.stopListening();
  }

  void cancel() {
    SpeechRecognizer r = recognizer;
    recognizer = null;
    status = null;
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
