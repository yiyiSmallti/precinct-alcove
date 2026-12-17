package connectors

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	maxFiles      = 8        // of one message
	maxFileBytes  = 20 << 20 // of one file, which is also all Telegram hands out
	maxFilesBytes = 40 << 20 // of one message
)

// attachment is a file of a message, still on the platform.
type attachment struct {
	Key  string // what fetch asks for: a file id or an address
	Name string
	MIME string
	Size int64 // 0 when the platform did not say
	// Kind is the platform's word for it where that matters ("image").
	Kind string
	// On is the message that carries it.
	On   string
	data []byte // what came with the message itself
}

// File is an attachment as the bot's turn gets it: its content, or why there
// is none.
type File struct {
	Name    string
	Data    []byte
	Skipped string
}

// fetcher is a platform whose attachments can be read.
type fetcher interface {
	fetch(context.Context, attachment) ([]byte, error)
}

var errTooBig = fail(refused, "文件太大")

// unreadable says why a file is not worth fetching, going by what the
// platform tells about it; "" to fetch it. Its content decides in the end.
func (a attachment) unreadable() string {
	kind, _, _ := strings.Cut(a.MIME, "/")
	switch {
	case kind == "audio", kind == "video":
		return "音频和视频读不了"
	case a.Key == "" && a.data == nil:
		return "这类内容读不了"
	case a.Size > maxFileBytes:
		return "超过 20 MB"
	}
	switch strings.ToLower(path.Ext(a.Name)) {
	case ".zip", ".gz", ".tgz", ".rar", ".7z", ".dmg", ".pkg", ".exe", ".msi", ".apk", ".iso",
		".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".mp3", ".mp4", ".mov", ".wav", ".m4a", ".ogg", ".opus":
		return "只支持图片、PDF 和文本文件"
	}
	return ""
}

// plainName is a file's name as it may stand in a prompt and in a chat.
func plainName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == 0x2028 || r == 0x2029 || strings.ContainsRune(`/\<>［］「」`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" {
		return "未命名文件"
	}
	return clip(name, 80)
}

// readable reports whether the bot can be given anything of m's attachments.
func (l *link) readable(m message) bool {
	if !l.cfg.ReadFiles {
		return false
	}
	for _, a := range m.attach {
		if a.unreadable() == "" {
			return true
		}
	}
	return false
}

// files fetches what m carries. Each file that cannot be had says why.
func (l *link) files(ctx context.Context, m message) []File {
	if !l.cfg.ReadFiles {
		return nil
	}
	f, _ := l.p.(fetcher)
	var out []File
	total := 0
	for i, a := range m.attach {
		got := File{Name: plainName(a.Name), Skipped: a.unreadable()}
		switch {
		case i >= maxFiles:
			got.Skipped = "一条消息最多读 8 个附件"
		case got.Skipped != "":
		case a.data != nil:
			got.Data = a.data
		case f == nil:
			got.Skipped = "这类内容读不了"
		default:
			call, cancel := context.WithTimeout(ctx, 2*time.Minute)
			data, err := f.fetch(call, a)
			cancel()
			if got.Data = data; err != nil {
				got.Data, got.Skipped = nil, reason(err)
			}
		}
		if total += len(got.Data); total > maxFilesBytes {
			got.Data, got.Skipped = nil, "附件加起来超过 40 MB"
		}
		out = append(out, got)
	}
	return out
}

// reason is err in words that may be shown.
func reason(err error) string {
	var f *failure
	if errors.As(err, &f) {
		return f.text
	}
	return "没有取到"
}

// download reads a file of at most maxFileBytes. No error tells the address,
// which can hold a token.
func (l *link) download(ctx context.Context, address, auth string) ([]byte, http.Header, error) {
	for tries := 0; ; tries++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, nil, malformed()
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("User-Agent", "Alcove/1.0")
		res, err := l.http.Load().Do(req)
		if err != nil {
			return nil, nil, fail(temporary, unreachable)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxFileBytes+1))
		res.Body.Close()
		switch code := res.StatusCode; {
		case code == http.StatusTooManyRequests && tries < 2:
			if !pause(ctx, 2*time.Second) {
				return nil, nil, fail(temporary, unreachable)
			}
			continue
		case code/100 == 3, code == http.StatusUnauthorized, code == http.StatusForbidden:
			return body, res.Header, fail(refused, "机器人没有读取文件的权限")
		case code == http.StatusRequestEntityTooLarge:
			return nil, nil, errTooBig
		case code/100 != 2:
			return body, res.Header, fail(refused, "平台没有给出文件")
		case err != nil:
			return nil, nil, fail(temporary, unreachable)
		case len(body) > maxFileBytes:
			return nil, nil, errTooBig
		}
		return body, res.Header, nil
	}
}

// trusted reports whether address belongs to the platform: one of hosts or
// below it over HTTPS, or wherever its API is. A token goes nowhere else, and
// a message cannot have this computer fetch from its own network.
func (l *link) trusted(address string, hosts ...string) bool {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Host == "" {
		return false
	}
	if api, err := url.Parse(l.base); err == nil && u.Host == api.Host && u.Scheme == api.Scheme {
		return true
	}
	for _, h := range hosts {
		if u.Scheme == "https" && u.Port() == "" && (u.Hostname() == h || strings.HasSuffix(u.Hostname(), "."+h)) {
			return true
		}
	}
	return false
}
