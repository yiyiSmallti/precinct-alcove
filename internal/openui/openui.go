// Package openui embeds the same local renderer and prompt as AlcoveGO.
package openui

import (
	_ "embed"
	"encoding/base64"
	"strings"
	"sync"
)

//go:embed OpenUI/prompt.txt
var Prompt string

//go:embed OpenUI/index.html
var template string

//go:embed OpenUI/runtime.gz
var runtime []byte

var Document = sync.OnceValue(func() string {
	return strings.Replace(template, "__RUNTIME_GZIP__", base64.StdEncoding.EncodeToString(runtime), 1)
})
