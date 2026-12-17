package filepreview

import (
	"encoding/json"
	"net/http"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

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

func (s *Server) serveBlame(w http.ResponseWriter, r *http.Request, filePath string) {
	res := githistory.BlameFile(r.Context(), filePath)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(res)
}
