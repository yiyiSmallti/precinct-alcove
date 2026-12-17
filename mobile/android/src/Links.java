package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import android.app.*;
import android.content.*;
import android.net.Uri;
import android.view.*;
import android.webkit.*;
import android.widget.*;
import java.net.URI;

// Opens web pages, in the phone's browser or on a page inside the app.
final class Links {
  private final MainActivity a;
  private WebView page;

  Links(MainActivity a) {
    this.a = a;
  }

  // A link whose words hide where it goes shows the address first.
  void tapped(String shown, String url) {
    if (shown.equals(url)) open(url);
    else a.controls.confirm(tr("打开链接？"), url, () -> open(url));
  }

  void open(String url) {
    if (!WebLinks.web(url)) {
      a.toast(tr("链接无效"));
      return;
    }
    if (WebLinks.inApp(url, a.prefs.linksInApp())) browse(url);
    else outside(url);
  }

  void outside(String url) {
    if (!WebLinks.web(url)) {
      a.toast(tr("链接无效"));
      return;
    }
    try {
      a.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
    } catch (ActivityNotFoundException e) {
      a.toast(tr("手机上没有可用的浏览器"));
    }
  }

  void clear() {
    CookieManager.getInstance().removeAllCookies(null);
    WebStorage.getInstance().deleteAllData();
    WebView w = new WebView(a);
    w.clearCache(true);
    w.destroy();
  }

  // Ordinary web pages with no way into the app: no bridge, files or downloads.
  private void browse(String url) {
    WebView w = new WebView(a);
    page = w;
    WebSettings s = w.getSettings();
    s.setJavaScriptEnabled(true);
    s.setDomStorageEnabled(true);
    s.setAllowFileAccess(false);
    s.setAllowContentAccess(false);
    s.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
    s.setBuiltInZoomControls(true);
    s.setDisplayZoomControls(false);
    LinearLayout root = a.column(), bar = a.row(), name = a.column();
    root.setBackgroundColor(a.BG);
    a.pad(bar, 8, 4);
    TextView title = a.pc.line("", 15, a.INK, true),
        host = a.pc.line(host(url), 12, a.subtle, false);
    Dialog d =
        new Dialog(
            a,
            a.dark
                ? android.R.style.Theme_Material_NoActionBar
                : android.R.style.Theme_Material_Light_NoActionBar) {
          @Override
          public void onBackPressed() {
            if (w.canGoBack()) w.goBack();
            else super.onBackPressed();
          }
        };
    bar.addView(a.pc.control(R.drawable.ic_back, tr("返回"), a.MUTED, d::dismiss));
    a.fill(name, title);
    a.fill(name, host);
    a.grow(bar, name);
    bar.addView(
        a.button(
            tr("用浏览器打开"),
            a.BG,
            a.BLUE,
            () -> {
              String now = w.getUrl();
              outside(now != null && WebLinks.web(now) ? now : url);
            }));
    a.fill(root, bar);
    ProgressBar progress = new ProgressBar(a, null, android.R.attr.progressBarStyleHorizontal);
    root.addView(progress, -1, a.dp(3));
    TextView failed = a.text(tr("网页没有打开。检查网络，或改用手机浏览器打开。"), 15, a.MUTED, false);
    a.pad(failed, 20, 20);
    failed.setVisibility(View.GONE);
    a.fill(root, failed);
    a.grow(root, w);
    w.setWebViewClient(
        new WebViewClient() {
          private String at = host(url);

          private void fail(boolean now) {
            failed.setVisibility(now ? View.VISIBLE : View.GONE);
            w.setVisibility(now ? View.INVISIBLE : View.VISIBLE);
          }

          @Override
          public void onPageStarted(WebView v, String to, android.graphics.Bitmap icon) {
            at = host(to);
            fail(false);
          }

          @Override
          public void onReceivedError(WebView v, WebResourceRequest r, WebResourceError e) {
            if (r.isForMainFrame()) fail(true);
          }

          @Override
          public void onReceivedSslError(
              WebView v, SslErrorHandler h, android.net.http.SslError e) {
            h.cancel();
            if (host(e.getUrl()).equals(at)) fail(true);
          }

          @Override
          public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
            String to = r.getUrl().toString();
            if (WebLinks.inApp(to, true)) {
              if (r.isForMainFrame()) at = host(to);
              return false;
            }
            if (WebLinks.web(to) && r.isForMainFrame() && r.hasGesture()) outside(to);
            return true;
          }

          @Override
          public void doUpdateVisitedHistory(WebView v, String to, boolean again) {
            host.setText(host(to));
          }
        });
    w.setWebChromeClient(
        new WebChromeClient() {
          @Override
          public void onReceivedTitle(WebView v, String text) {
            title.setText(text);
          }

          @Override
          public void onProgressChanged(WebView v, int done) {
            progress.setProgress(done);
            progress.setVisibility(done < 100 ? View.VISIBLE : View.INVISIBLE);
          }
        });
    w.setDownloadListener((to, agent, disposition, mime, length) -> outside(to));
    a.fitInsets(root);
    d.setContentView(root);
    d.setOnDismissListener(
        x -> {
          a.controls.dialogs.remove(d);
          if (page == w) page = null;
          w.destroy();
        });
    a.controls.dialogs.add(d);
    d.show();
    w.loadUrl(url);
  }

  private static String host(String url) {
    try {
      String h = URI.create(url).getHost();
      return h == null ? "" : h;
    } catch (Exception e) {
      return "";
    }
  }
}
