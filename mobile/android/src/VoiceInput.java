package cloud.precinct.alcovego;

import android.Manifest;
import android.app.Activity;
import android.content.*;
import android.content.pm.PackageManager;
import android.os.Bundle;
import android.speech.*;
import android.view.*;
import android.widget.*;
import java.util.*;

// Voice input via Android SpeechRecognizer (live partial results) with RecognizerIntent fallback.
final class VoiceInput {
  static final int REQ_RECORD_AUDIO = 3;
  static final int REQ_SPEECH_ACTIVITY = 103;

  private final MainActivity a;
  private SpeechRecognizer recognizer;
  private EditText activeField;
  private LinearLayout bar;
  private TextView statusText;
  private boolean listening;

  VoiceInput(MainActivity a) {
    this.a = a;
  }

  boolean available() {
    if (SpeechRecognizer.isRecognitionAvailable(a)) return true;
    Intent i = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH);
    return a.getPackageManager().resolveActivity(i, 0) != null;
  }

  void bindBar(LinearLayout container) {
    this.bar = container;
    if (bar != null) bar.setVisibility(View.GONE);
  }

  void toggle(EditText target) {
    if (target == null) return;
    if (listening) {
      stopListening(false);
      return;
    }
    activeField = target;
    if (SpeechRecognizer.isRecognitionAvailable(a)) {
      if (a.checkSelfPermission(Manifest.permission.RECORD_AUDIO)
          != PackageManager.PERMISSION_GRANTED) {
        a.requestPermissions(new String[] {Manifest.permission.RECORD_AUDIO}, REQ_RECORD_AUDIO);
        return;
      }
      startLive();
    } else {
      launchSystemDialog();
    }
  }

  void onPermissionResult(boolean granted) {
    if (granted) startLive();
    else {
      a.toast(a.tr("未授予麦克风权限", "Microphone permission denied"));
      activeField = null;
    }
  }

  boolean onActivityResult(int req, int res, Intent data) {
    if (req != REQ_SPEECH_ACTIVITY) return false;
    if (res == Activity.RESULT_OK && data != null) {
      ArrayList<String> matches = data.getStringArrayListExtra(RecognizerIntent.EXTRA_RESULTS);
      if (matches != null && !matches.isEmpty() && activeField != null) {
        insertAtCursor(activeField, matches.get(0));
      }
    }
    return true;
  }

  private void startLive() {
    if (activeField == null) return;
    destroy();
    try {
      recognizer = SpeechRecognizer.createSpeechRecognizer(a);
      recognizer.setRecognitionListener(
          new RecognitionListener() {
            public void onReadyForSpeech(Bundle params) {
              updateStatus(a.tr("正在聆听…", "Listening…"));
            }

            public void onBeginningOfSpeech() {}

            public void onRmsChanged(float rmsdB) {}

            public void onBufferReceived(byte[] buffer) {}

            public void onEndOfSpeech() {
              updateStatus(a.tr("正在识别…", "Transcribing…"));
            }

            public void onError(int error) {
              boolean tryFallback =
                  error == SpeechRecognizer.ERROR_CLIENT
                      || error == SpeechRecognizer.ERROR_RECOGNIZER_BUSY
                      || error == SpeechRecognizer.ERROR_SERVER;
              stopListening(true);
              if (tryFallback && activeField != null) {
                launchSystemDialog();
              } else if (error != SpeechRecognizer.ERROR_NO_MATCH
                  && error != SpeechRecognizer.ERROR_SPEECH_TIMEOUT) {
                a.toast(a.tr("语音识别失败，请重试", "Voice recognition failed, please retry"));
              }
            }

            public void onResults(Bundle results) {
              ArrayList<String> list =
                  results.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
              if (list != null && !list.isEmpty() && activeField != null) {
                insertAtCursor(activeField, list.get(0));
              }
              stopListening(true);
            }

            public void onPartialResults(Bundle partialResults) {
              ArrayList<String> list =
                  partialResults.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
              if (list != null && !list.isEmpty() && !list.get(0).isEmpty()) {
                updateStatus(list.get(0));
              }
            }

            public void onEvent(int eventType, Bundle params) {}
          });
      Intent intent = buildIntent();
      listening = true;
      showBar();
      recognizer.startListening(intent);
    } catch (Exception e) {
      stopListening(true);
      launchSystemDialog();
    }
  }

  private void launchSystemDialog() {
    try {
      a.startActivityForResult(buildIntent(), REQ_SPEECH_ACTIVITY);
    } catch (ActivityNotFoundException e) {
      a.toast(a.tr("此设备没有可用的语音输入服务", "No speech recognition service available"));
    }
  }

  private Intent buildIntent() {
    Intent intent = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH);
    intent.putExtra(
        RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM);
    intent.putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true);
    intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, a.en ? "en-US" : "zh-CN");
    intent.putExtra(RecognizerIntent.EXTRA_PROMPT, a.tr("请说话…", "Speak now…"));
    return intent;
  }

  private void showBar() {
    if (bar == null) return;
    bar.removeAllViews();
    LinearLayout pill = a.row();
    pill.setBackground(a.pc.surface(a.TINT, 16));
    a.pad(pill, 12, 8);
    pill.addView(a.pc.icon(R.drawable.ic_mic, 18, a.BLUE));
    a.pc.gap(pill, 8);
    statusText = a.pc.line(a.tr("正在启动麦克风…", "Starting microphone…"), 14, a.INK, true);
    a.grow(pill, statusText);
    a.pc.gap(pill, 8);
    pill.addView(a.button(a.tr("完成", "Done"), a.BLUE, a.WHITE, () -> stopListening(false)));
    a.pc.gap(pill, 6);
    pill.addView(
        a.button(
            a.tr("取消", "Cancel"),
            android.graphics.Color.TRANSPARENT,
            a.MUTED,
            () -> stopListening(true)));
    a.fill(bar, pill);
    bar.setVisibility(View.VISIBLE);
  }

  private void updateStatus(String text) {
    if (statusText != null) statusText.setText(text);
  }

  void stopListening(boolean cancel) {
    listening = false;
    if (bar != null) {
      bar.removeAllViews();
      bar.setVisibility(View.GONE);
    }
    statusText = null;
    if (recognizer != null) {
      try {
        if (cancel) recognizer.cancel();
        else recognizer.stopListening();
      } catch (Exception ignored) {
      }
      if (cancel) destroy();
    }
  }

  void destroy() {
    listening = false;
    if (bar != null) {
      bar.removeAllViews();
      bar.setVisibility(View.GONE);
    }
    statusText = null;
    if (recognizer != null) {
      try {
        recognizer.destroy();
      } catch (Exception ignored) {
      }
      recognizer = null;
    }
  }

  static void insertAtCursor(EditText field, String spoken) {
    if (field == null || spoken == null) return;
    String clean = spoken.trim();
    if (clean.isEmpty()) return;
    android.text.Editable editable = field.getText();
    int start = Math.max(0, field.getSelectionStart());
    int end = Math.max(0, field.getSelectionEnd());
    if (start > end) {
      int tmp = start;
      start = end;
      end = tmp;
    }
    StringBuilder ins = new StringBuilder();
    if (start > 0 && isLatinWord(editable.charAt(start - 1)) && isLatinWord(clean.charAt(0))) {
      ins.append(' ');
    }
    ins.append(clean);
    if (end < editable.length()
        && isLatinWord(clean.charAt(clean.length() - 1))
        && isLatinWord(editable.charAt(end))) {
      ins.append(' ');
    }
    editable.replace(start, end, ins.toString());
    field.setSelection(start + ins.length());
  }

  private static boolean isLatinWord(char c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9');
  }
}
