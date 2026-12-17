package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"golang.org/x/image/draw"
	"golang.org/x/net/publicsuffix"
)

func captureBrowser(ctx context.Context, tab *browserTab, c browserctl.Command) (any, error) {
	size, err := tab.view.Page().EvalContext(ctx, "[window.innerWidth,window.innerHeight]")
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var width, height int
	if v, ok := size.([]any); ok && len(v) == 2 {
		w, _ := v[0].(float64)
		h, _ := v[1].(float64)
		width, height = int(w), int(h)
	}
	if width <= 0 || height <= 0 {
		return nil, errUnseenPage
	}
	var labels []browserctl.Annotation
	if c.Annotate {
		labels, err = browserctl.Annotations(ctx, tab.view.Page())
		if err != nil {
			return nil, err
		}
	}
	data, err := tab.view.CapturePage()
	if err != nil {
		return nil, err
	}
	data, mime, err := browserImage(data, width, height, c.Format, labels...)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if c.IfChanged && tab.lastCapture == sum {
		return map[string]bool{"unchanged": true}, nil
	}
	tab.lastCapture = sum
	return map[string]any{"image": base64.StdEncoding.EncodeToString(data), "mimeType": mime, "annotations": labels}, nil
}

func browserImage(data []byte, width, height int, format string, labels ...browserctl.Annotation) ([]byte, string, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if width > 0 && height > 0 && width <= src.Bounds().Dx() && height <= src.Bounds().Dy() && (width != src.Bounds().Dx() || height != src.Bounds().Dy()) {
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = dst
	} else if format != "jpeg" && len(labels) == 0 {
		return data, "image/png", nil
	}
	src = browserctl.LabelImage(src, labels)
	var buf bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90})
		return buf.Bytes(), "image/jpeg", err
	}
	err = png.Encode(&buf, src)
	return buf.Bytes(), "image/png", err
}

// Cookies are shared by the browser session. A filter may narrow the current
// host, never request the entire jar or write a cookie for a public suffix.
func browserCookieScope(addr string, c browserctl.Command) (string, string, error) {
	u, err := url.Parse(addr)
	if err != nil || !browserctl.WebURL(addr) || u.Hostname() == "" {
		return "", "", errors.New("请先打开网页")
	}
	if c.URL != "" {
		target, err := url.Parse(c.URL)
		if err != nil || !strings.EqualFold(target.Host, u.Host) || target.Scheme != u.Scheme {
			return "", "", errors.New("只能访问当前站点的 Cookie")
		}
		addr = c.URL
	}
	host := strings.ToLower(u.Hostname())
	domain := strings.ToLower(c.Domain)
	if domain == "" {
		domain = host
	}
	if domain != host {
		base := strings.TrimPrefix(domain, ".")
		suffix, _ := publicsuffix.PublicSuffix(base)
		if base == suffix || !strings.HasPrefix(domain, ".") || host != base && !strings.HasSuffix(host, domain) {
			return "", "", errors.New("Cookie 域名与当前站点不匹配")
		}
	}
	return addr, domain, nil
}

func browserCookies(ctx context.Context, addr string, c browserctl.Command) (any, error) {
	addr, domain, err := browserCookieScope(addr, c)
	if err != nil {
		return nil, err
	}
	jar := mygo.NewSession("browser").Cookies
	if c.Op == "cookie_set" {
		cookie := mygo.Cookie{Name: c.Name, Value: c.Value, Domain: domain, Path: c.Path, Secure: c.Secure, HTTPOnly: c.HTTPOnly, SameSite: mygo.CookieSameSite(c.SameSite)}
		if c.Expires != 0 {
			cookie.Expires = time.Unix(c.Expires, 0)
		}
		return map[string]bool{"ok": true}, jar.Set(cookie)
	}
	cookies, err := jar.List(mygo.CookieFilter{URL: addr, Name: c.Name, Path: c.Path})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	deleted := 0
	for _, cookie := range cookies {
		if c.Domain != "" && domain != cookie.Domain {
			continue
		}
		if c.Op == "cookie_delete" {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err := jar.Delete(cookie); err != nil {
				return nil, err
			}
			deleted++
			continue
		}
		item := map[string]any{"name": cookie.Name, "value": cookie.Value, "domain": cookie.Domain, "path": cookie.Path, "secure": cookie.Secure, "httpOnly": cookie.HTTPOnly, "sameSite": cookie.SameSite}
		if !cookie.Expires.IsZero() {
			item["expires"] = cookie.Expires.Unix()
		}
		out = append(out, item)
	}
	if c.Op == "cookie_delete" {
		return map[string]int{"deleted": deleted}, nil
	}
	return map[string]any{"cookies": out}, nil
}
