package filepreview

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// Server serves local file previews on a loopback-only HTTP port.
// Each instance generates a random URL capability token and only exposes
// files explicitly registered via URL().
type Server struct {
	token string
	ln    net.Listener
	srv   *http.Server
	base  string

	mu     sync.RWMutex
	byID   map[string]string
	byPath map[string]string
	links  LinkPreviews
	nextID atomic.Uint64
	rev    atomic.Uint64
}

// New starts a loopback HTTP server for file previews.
func New() (*Server, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{
		token:  hex.EncodeToString(raw[:]),
		ln:     ln,
		base:   "http://" + ln.Addr().String(),
		byID:   map[string]string{},
		byPath: map[string]string{},
	}
	s.srv = &http.Server{Handler: s}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// Close shuts down the preview server.
func (s *Server) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	return s.srv.Close()
}

// URL registers path for preview and returns a unique loopback URL for it.
// Each call increments a cache-busting query version so reloading picks up
// edits on disk.
func (s *Server) URL(path string, dark bool) string {
	clean := filepath.Clean(path)
	s.mu.Lock()
	id, ok := s.byPath[clean]
	if !ok {
		id = strconv.FormatUint(s.nextID.Add(1), 10)
		s.byPath[clean] = id
		s.byID[id] = clean
	}
	s.mu.Unlock()
	theme := "light"
	if dark {
		theme = "dark"
	}
	v := s.rev.Add(1)
	return fmt.Sprintf("%s/p/%s/%s?theme=%s&v=%d", s.base, s.token, id, theme, v)
}

func (s *Server) lookup(id string) (string, bool) {
	s.mu.RLock()
	p, ok := s.byID[id]
	s.mu.RUnlock()
	return p, ok
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	// Expected paths:
	//   /p/<token>/<id>
	//   /p/<token>/<id>/raw
	//   /p/<token>/<id>/asset/<rel...>
	//   /p/<token>/<id>/office-media/<rel...>
	trimmed := strings.TrimPrefix(r.URL.Path, "/p/")
	if trimmed == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	parts := strings.SplitN(trimmed, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(parts[0]), []byte(s.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	id := parts[1]
	filePath, ok := s.lookup(id)
	if !ok {
		http.NotFound(w, r)
		return
	}

	sub := ""
	if len(parts) == 3 {
		sub = parts[2]
	}

	switch {
	case sub == "":
		s.servePreview(w, r, id, filePath)
	case sub == "raw":
		s.serveRaw(w, r, filePath)
	case sub == "blame":
		s.serveBlame(w, r, filePath)
	case sub == "link":
		s.serveLink(w, r, filePath)
	case strings.HasPrefix(sub, "asset/"):
		s.serveAsset(w, r, filePath, strings.TrimPrefix(sub, "asset/"))
	case strings.HasPrefix(sub, "office-media/"):
		s.serveOfficeMedia(w, r, filePath, strings.TrimPrefix(sub, "office-media/"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) servePreview(w http.ResponseWriter, r *http.Request, id, filePath string) {
	dark := r.URL.Query().Get("theme") == "dark"
	blameOn := r.URL.Query().Get("blame") == "1"
	meta := Inspect(filePath)
	if meta.Err != "" || meta.IsDir {
		writeHTML(w, renderFallbackPage(meta, "", dark))
		return
	}

	basePrefix := fmt.Sprintf("/p/%s/%s", s.token, id)
	rawURL := basePrefix + "/raw"
	blameURL := basePrefix + "/blame"
	if v := r.URL.Query().Get("v"); v != "" {
		rawURL += "?v=" + url.QueryEscape(v)
	}

	if blameOn && SupportsBlame(meta.Kind) {
		raw, truncated, err := readLimited(filePath, maxTextBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		writeHTML(w, renderCodePageWithBlame(meta, string(raw), truncated, dark, blameURL+"?snapshot="+blameDigest(raw), true))
		return
	}

	switch meta.Kind {
	case KindPDF:
		// Let the WebView's native PDF viewer render the stream directly with Range support.
		s.serveRaw(w, r, filePath)
		return
	case KindImage:
		writeHTML(w, renderImagePage(meta, rawURL, dark))
	case KindVideo:
		writeHTML(w, renderVideoPage(meta, rawURL, dark))
	case KindAudio:
		writeHTML(w, renderAudioPage(meta, rawURL, dark))
	case KindMarkdown:
		raw, truncated, err := readLimited(filePath, maxTextBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		page := renderMarkdownPage(meta, string(raw), basePrefix+"/asset/", truncated, dark, r.URL.Query().Get("view") == "source")
		if _, on := s.linkPreviews(); on {
			page = withLinkCards(page, basePrefix+"/link")
		}
		writeHTML(w, page)
	case KindHTML:
		raw, truncated, err := readLimited(filePath, maxTextBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		writeHTML(w, renderHTMLPage(meta, string(raw), rawURL, truncated, dark))
	case KindJSON:
		raw, truncated, err := readLimited(filePath, maxTextBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		writeHTML(w, renderJSONPage(meta, string(raw), truncated, dark))
	case KindCSV:
		sep := ','
		if meta.Ext == ".tsv" {
			sep = '\t'
		}
		raw, _, _ := readLimited(filePath, maxTextBytes)
		td, err := parseCSVFile(filePath, sep)
		if err != nil {
			writeHTML(w, renderCodePage(meta, string(raw), false, dark))
			return
		}
		writeHTML(w, renderCSVPage(meta, td, string(raw), dark))
	case KindDocx:
		blocks, err := parseDocx(filePath)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "无法解析 Word 文档："+err.Error(), dark))
			return
		}
		writeHTML(w, renderDocxPage(meta, blocks, basePrefix+"/office-media/", dark))
	case KindXlsx:
		sheets, err := parseXlsx(filePath)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "无法解析 Excel 表格："+err.Error(), dark))
			return
		}
		writeHTML(w, renderXlsxPage(meta, sheets, dark))
	case KindPptx:
		slides, err := parsePptx(filePath)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "无法解析 PPT 演示文稿："+err.Error(), dark))
			return
		}
		writeHTML(w, renderPptxPage(meta, slides, dark))
	case KindArchive:
		entries, truncated, err := parseZipArchive(filePath)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "无法读取压缩包："+err.Error(), dark))
			return
		}
		writeHTML(w, renderZipPage(meta, entries, truncated, dark))
	case KindNotebook:
		raw, truncated, err := readLimited(filePath, editorx.MaxNotebookBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		writeHTML(w, renderNotebookPage(meta, string(raw), basePrefix+"/asset/", truncated, dark))
	case KindCode:
		raw, truncated, err := readLimited(filePath, maxTextBytes)
		if err != nil {
			writeHTML(w, renderFallbackPage(meta, "读取失败："+err.Error(), dark))
			return
		}
		writeHTML(w, renderCodePage(meta, string(raw), truncated, dark))
	default:
		writeHTML(w, renderFallbackPage(meta, "", dark))
	}
}

func writeHTML(w http.ResponseWriter, doc string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(doc))
}

func (s *Server) serveRaw(w http.ResponseWriter, r *http.Request, filePath string) {
	f, err := os.Open(filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mimeType(filePath))
	w.Header().Set("Content-Disposition", "inline")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, filePath, rel string) {
	meta := Inspect(filePath)
	if meta.Kind != KindMarkdown && meta.Kind != KindHTML && meta.Kind != KindNotebook {
		http.NotFound(w, r)
		return
	}
	decoded, err := url.PathUnescape(rel)
	if err != nil || decoded == "" {
		http.NotFound(w, r)
		return
	}
	baseDir := filepath.Dir(filePath)
	target := filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(decoded)))
	relCheck, err := filepath.Rel(baseDir, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		http.NotFound(w, r)
		return
	}
	s.serveRaw(w, r, target)
}

func (s *Server) serveOfficeMedia(w http.ResponseWriter, r *http.Request, filePath, rel string) {
	meta := Inspect(filePath)
	if meta.Kind != KindDocx {
		http.NotFound(w, r)
		return
	}
	decoded, err := url.PathUnescape(rel)
	if err != nil || decoded == "" {
		http.NotFound(w, r)
		return
	}
	data, ct, err := readOfficeMedia(filePath, decoded)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
