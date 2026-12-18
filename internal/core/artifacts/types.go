// Package artifacts keeps the HTML, Markdown and chart outputs agents make,
// with local version history, single-file export, and opt-in publishing to
// an S3-compatible bucket or GitHub Gist.
package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"
)

// MaxContentBytes is the largest source artifact accepted.
const MaxContentBytes = 10 << 20

// Kinds of artifact.
const (
	KindHTML     = "html"
	KindMarkdown = "markdown"
	KindChart    = "chart"
)

// Source languages for chart artifacts.
const (
	LangChart   = "chart"
	LangMermaid = "mermaid"
)

// Version is one saved revision of an artifact's source.
type Version struct {
	Number    int       `json:"number"`
	Hash      string    `json:"hash"`
	ByteSize  int       `json:"byteSize"`
	CreatedAt time.Time `json:"createdAt"`
	// Ext is the source file's extension. It keeps older versions readable
	// if a later version of the same source key changes kind.
	Ext string `json:"ext,omitempty"`
}

// Publication is one live remote copy of an artifact.
type Publication struct {
	Target     string `json:"target"` // s3 | gist
	RemoteID   string `json:"remoteId,omitempty"`
	RemoteName string `json:"remoteName,omitempty"`
	URL        string `json:"url,omitempty"`
	// PageName is the page published next to a file, which URL shows on
	// S3: see FileUpload.Page.
	PageName    string    `json:"pageName,omitempty"`
	Version     int       `json:"version"`
	PublishedAt time.Time `json:"publishedAt"`
	// Public records whether a Gist was published publicly. Nil means an
	// older record whose visibility is unknown.
	Public *bool `json:"public,omitempty"`
	// Location fields needed to retract after the configured target changes.
	Endpoint    string `json:"endpoint,omitempty"`
	Bucket      string `json:"bucket,omitempty"`
	Region      string `json:"region,omitempty"`
	AccessKeyID string `json:"accessKeyId,omitempty"`
	APIBaseURL  string `json:"apiBaseUrl,omitempty"`
	// Gist account and token identity at publish time. A 404 for another
	// GitHub account (after changing the token) does not mean the old Gist
	// was withdrawn, so retraction checks these before treating it as gone.
	GistAccountID int64  `json:"gistAccountId,omitempty"`
	GistAccount   string `json:"gistAccount,omitempty"`
	GistTokenHash string `json:"gistTokenHash,omitempty"`
}

// Tombstone remembers a deleted artifact version so re-scanning a transcript
// does not bring it back. A later different version of the same source key
// may still be archived.
type Tombstone struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	SourceKey   string `json:"sourceKey"`
	Hash        string `json:"hash"`
}

// Artifact is one archived output.
type Artifact struct {
	ID               string        `json:"id"`
	WorkspaceID      string        `json:"workspaceId,omitempty"`
	TaskID           string        `json:"taskId,omitempty"`
	SourceKey        string        `json:"sourceKey"`
	Title            string        `json:"title"`
	Kind             string        `json:"kind"` // html | markdown | chart
	Language         string        `json:"language,omitempty"`
	ContentType      string        `json:"contentType"`
	OriginalFileName string        `json:"originalFileName,omitempty"`
	CreatedAt        time.Time     `json:"createdAt"`
	UpdatedAt        time.Time     `json:"updatedAt"`
	Versions         []Version     `json:"versions"`
	Publications     []Publication `json:"publications,omitempty"`
}

// Latest returns the most recent version.
func (a Artifact) Latest() (Version, bool) {
	if len(a.Versions) == 0 {
		return Version{}, false
	}
	return a.Versions[len(a.Versions)-1], true
}

// FindVersion returns version n.
func (a Artifact) FindVersion(n int) (Version, bool) {
	for _, v := range a.Versions {
		if v.Number == n {
			return v, true
		}
	}
	return Version{}, false
}

// PublicationFor returns the latest publication to target.
func (a Artifact) PublicationFor(target string) (Publication, bool) {
	for i := len(a.Publications) - 1; i >= 0; i-- {
		if a.Publications[i].Target == target {
			return a.Publications[i], true
		}
	}
	return Publication{}, false
}

// PublicationsFor returns every live publication to target.
func (a Artifact) PublicationsFor(target string) []Publication {
	var out []Publication
	for _, p := range a.Publications {
		if p.Target == target {
			out = append(out, p)
		}
	}
	return out
}

func cloneArtifact(a Artifact) Artifact {
	c := a
	c.Versions = append([]Version(nil), a.Versions...)
	c.Publications = append([]Publication(nil), a.Publications...)
	return c
}

// AddInput is one source to archive. The same workspace and source key
// keeps version history: unchanged content is deduplicated, changed content
// appends a version.
type AddInput struct {
	WorkspaceID      string
	TaskID           string
	SourceKey        string
	Title            string
	Kind             string
	Language         string
	OriginalFileName string
	Content          []byte
}

func normalizeKind(kind, lang string) (string, string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	l := strings.ToLower(strings.TrimSpace(lang))
	if k == "" {
		switch l {
		case "html", "htm":
			k = KindHTML
		case "markdown", "md":
			k = KindMarkdown
		case "chart", "mermaid":
			k = KindChart
		}
	}
	if l == "" {
		switch k {
		case KindHTML:
			l = "html"
		case KindMarkdown:
			l = "markdown"
		case KindChart:
			l = LangChart
		}
	}
	switch k {
	case KindHTML:
		if l == "" || l == "htm" {
			l = "html"
		}
	case KindMarkdown:
		if l == "" || l == "md" {
			l = "markdown"
		}
	case KindChart:
		if l != LangMermaid {
			l = LangChart
		}
	default:
		return "", "", &Error{Msg: "不支持的成果类型"}
	}
	return k, l, nil
}

func contentTypeOf(kind string) string {
	switch kind {
	case KindHTML:
		return "text/html"
	case KindMarkdown:
		return "text/markdown"
	default:
		return "application/json"
	}
}

func sourceExt(kind, lang string) string {
	switch kind {
	case KindHTML:
		return ".html"
	case KindMarkdown:
		return ".md"
	default:
		if lang == LangMermaid {
			return ".mmd"
		}
		return ".chart.json"
	}
}

func cleanFileName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == "/" || name == "\\" {
		return ""
	}
	return name
}

func contentHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Error is a user-facing artifact error.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }
