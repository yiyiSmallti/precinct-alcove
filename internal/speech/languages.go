package speech

import "strings"

// Language describes one selectable dictation language.
type Language struct {
	Code  string // "auto" or ISO-639-1 (plus "yue")
	Label string // Simplified Chinese display label
}

// Languages lists "auto" plus supported Whisper / OpenAI-compatible dictation
// languages, with the most common languages for Alcove users first.
var Languages = []Language{
	{Code: "auto", Label: "自动检测"},
	{Code: "zh", Label: "中文（普通话）"},
	{Code: "en", Label: "英语 (en)"},
	{Code: "yue", Label: "粤语 (yue)"},
	{Code: "ja", Label: "日语 (ja)"},
	{Code: "ko", Label: "韩语 (ko)"},
	{Code: "fr", Label: "法语 (fr)"},
	{Code: "de", Label: "德语 (de)"},
	{Code: "es", Label: "西班牙语 (es)"},
	{Code: "pt", Label: "葡萄牙语 (pt)"},
	{Code: "ru", Label: "俄语 (ru)"},
	{Code: "it", Label: "意大利语 (it)"},
	{Code: "nl", Label: "荷兰语 (nl)"},
	{Code: "ar", Label: "阿拉伯语 (ar)"},
	{Code: "hi", Label: "印地语 (hi)"},
	{Code: "th", Label: "泰语 (th)"},
	{Code: "vi", Label: "越南语 (vi)"},
	{Code: "id", Label: "印度尼西亚语 (id)"},
	{Code: "ms", Label: "马来语 (ms)"},
	{Code: "tr", Label: "土耳其语 (tr)"},
	{Code: "pl", Label: "波兰语 (pl)"},
	{Code: "uk", Label: "乌克兰语 (uk)"},
	{Code: "sv", Label: "瑞典语 (sv)"},
	{Code: "da", Label: "丹麦语 (da)"},
	{Code: "no", Label: "挪威语 (no)"},
	{Code: "fi", Label: "芬兰语 (fi)"},
	{Code: "cs", Label: "捷克语 (cs)"},
	{Code: "el", Label: "希腊语 (el)"},
	{Code: "he", Label: "希伯来语 (he)"},
	{Code: "hu", Label: "匈牙利语 (hu)"},
	{Code: "ro", Label: "罗马尼亚语 (ro)"},
	{Code: "bg", Label: "保加利亚语 (bg)"},
	{Code: "hr", Label: "克罗地亚语 (hr)"},
	{Code: "sk", Label: "斯洛伐克语 (sk)"},
	{Code: "sl", Label: "斯洛文尼亚语 (sl)"},
	{Code: "sr", Label: "塞尔维亚语 (sr)"},
	{Code: "ca", Label: "加泰罗尼亚语 (ca)"},
	{Code: "fa", Label: "波斯语 (fa)"},
	{Code: "ta", Label: "泰米尔语 (ta)"},
	{Code: "tl", Label: "他加禄语 (tl)"},
	{Code: "ur", Label: "乌尔都语 (ur)"},
}

// LanguageLabel returns the display label for a language code.
func LanguageLabel(code string) string {
	code = strings.TrimSpace(strings.ToLower(code))
	if code == "" {
		code = "auto"
	}
	for _, l := range Languages {
		if l.Code == code {
			return l.Label
		}
	}
	return code
}

// LanguageCodeForLabel resolves a display label back to its code ("auto" if unknown).
func LanguageCodeForLabel(label string) string {
	for _, l := range Languages {
		if l.Label == label {
			return l.Code
		}
	}
	return "auto"
}

// LanguageLabels returns all display labels in order (for UI dropdowns).
func LanguageLabels() []string {
	out := make([]string, len(Languages))
	for i, l := range Languages {
		out[i] = l.Label
	}
	return out
}
