package filepreview

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

//go:embed blame.css
var blameCSS string

//go:embed blame.js
var blameJS string

// SupportsBlame reports whether files of kind k can show inline Git blame.
func SupportsBlame(k Kind) bool {
	switch k {
	case KindCode, KindMarkdown, KindJSON, KindHTML, KindCSV:
		return true
	default:
		return false
	}
}

// URLWithBlame registers path for preview and returns a loopback URL that optionally
// opens with inline Git blame enabled.
func (s *Server) URLWithBlame(path string, dark, blame bool) string {
	u := s.URL(path, dark)
	if blame {
		return u + "&blame=1"
	}
	return u
}

// MarkdownSource makes a preview's URL open a Markdown file on its source.
func MarkdownSource(u string) string { return u + "&view=source" }

func blameDigest(content []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

func (s *Server) serveBlame(w http.ResponseWriter, r *http.Request, filePath string) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var res githistory.BlameResult
	raw, truncated, err := readLimited(filePath, maxTextBytes)
	switch {
	case err != nil:
		res.Kind = githistory.BlameUnavailable
	case truncated:
		res.Kind = githistory.BlameTooLarge
	case r.URL.Query().Has("snapshot") && r.URL.Query().Get("snapshot") != blameDigest(raw):
		res.Kind = "stale"
	default:
		res = githistory.BlameBuffer(ctx, filePath, raw)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(res)
}
