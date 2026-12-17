package speech

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DefaultLocalModelID is the balanced multilingual whisper.cpp model suggested by default.
const DefaultLocalModelID = "ggml-base"

// DefaultOpenAIBaseURL and DefaultOpenAIModel are defaults for OpenAI-compatible STT.
const (
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "whisper-1"
)

// ModelSpec describes a downloadable local whisper.cpp GGML model.
type ModelSpec struct {
	ID          string // stable catalog ID
	Name        string // user-facing display name
	Summary     string // short Chinese quality/speed hint
	Filename    string // local filename under <dataDir>/speech/models/
	URL         string // official HTTPS download URL
	SizeBytes   int64  // exact expected byte size
	SHA256      string // lowercase hex SHA-256 digest
	License     string
	Recommended bool
}

// Catalog lists official ggerganov/whisper.cpp multilingual GGML models with
// verified Hugging Face byte sizes and SHA-256 digests.
var Catalog = []ModelSpec{
	{
		ID:        "ggml-tiny",
		Name:      "Whisper Tiny",
		Summary:   "体积最小、速度最快，适合轻度速记",
		Filename:  "ggml-tiny.bin",
		URL:       "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.bin",
		SizeBytes: 77691713,
		SHA256:    "be07e048e1e599ad46341c8d2a135645097a538221678b7acdd1b1919c6e1b21",
		License:   "MIT",
	},
	{
		ID:          "ggml-base",
		Name:        "Whisper Base",
		Summary:     "均衡默认，速度与中英文准确度兼顾",
		Filename:    "ggml-base.bin",
		URL:         "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin",
		SizeBytes:   147951465,
		SHA256:      "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe",
		License:     "MIT",
		Recommended: true,
	},
	{
		ID:        "ggml-small",
		Name:      "Whisper Small",
		Summary:   "较高准确度，中文与中英混说更稳",
		Filename:  "ggml-small.bin",
		URL:       "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin",
		SizeBytes: 487601967,
		SHA256:    "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b",
		License:   "MIT",
	},
	{
		ID:        "ggml-large-v3-turbo-q5_0",
		Name:      "Whisper Large v3 Turbo (Q5)",
		Summary:   "高精度量化版，多语言与专业词汇识别优秀",
		Filename:  "ggml-large-v3-turbo-q5_0.bin",
		URL:       "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin",
		SizeBytes: 574041195,
		SHA256:    "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2",
		License:   "MIT",
	},
	{
		ID:        "ggml-large-v3-turbo",
		Name:      "Whisper Large v3 Turbo",
		Summary:   "完整高精度模型，需要较大磁盘与内存空间",
		Filename:  "ggml-large-v3-turbo.bin",
		URL:       "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo.bin",
		SizeBytes: 1624555275,
		SHA256:    "1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69",
		License:   "MIT",
	},
}

// ModelByID returns the catalog entry for id.
func ModelByID(id string) (ModelSpec, bool) {
	id = strings.TrimSpace(id)
	for _, m := range Catalog {
		if m.ID == id {
			return m, true
		}
	}
	return ModelSpec{}, false
}

// ModelPath returns the on-disk path for spec under modelsDir.
func ModelPath(modelsDir string, spec ModelSpec) string {
	return filepath.Join(modelsDir, spec.Filename)
}

// FormatSize formats a byte count in human-readable Chinese-friendly units (MB / GB).
func FormatSize(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const (
		kb = 1000
		mb = 1000 * kb
		gb = 1000 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.0f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.0f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
