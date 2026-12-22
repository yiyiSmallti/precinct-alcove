package textenc

import (
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
)

func TestDecodePair(t *testing.T) {
	utf16 := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	for _, c := range []struct {
		name, text string
		in         encoding.Encoding
		enc        string // also tried by name
	}{
		{"gbk", "// 读取配置文件，失败时返回默认值\nvar 名称 = 1\n", encodings[GB18030], GB18030},
		{"gbk short", "// 中文\n", encodings[GB18030], GB18030},
		{"big5", "// 讀取設定檔，失敗時傳回預設值\n", encodings[Big5], Big5},
		{"shift jis", "// 設定ファイルを読み込みます。失敗したら既定値\n", encodings[ShiftJIS], ShiftJIS},
		{"euc-kr", "// 설정 파일을 읽고 실패하면 기본값을 돌려줍니다\n", encodings[EUCKR], EUCKR},
		{"western", "// café, naïve, größer\n", encodings[Western], Western},
		{"utf-16", "// 中文 abc\n", utf16, Auto},
	} {
		raw, err := c.in.NewEncoder().Bytes([]byte(c.text))
		if err != nil {
			t.Fatal(c.name, err)
		}
		for _, enc := range []string{Auto, c.enc} {
			old, cur, ok := DecodePair(raw, []byte("已是 UTF-8"), enc)
			if !ok || string(old) != c.text || string(cur) != "已是 UTF-8" {
				t.Errorf("%s as %s: %q %q %v", c.name, enc, old, cur, ok)
			}
		}
		if _, _, ok := DecodePair(raw, nil, ""); ok {
			t.Errorf("%s was read with no encoding chosen", c.name)
		}
	}
	for _, b := range []string{"\x00\x01\x02\xff", "\x89PNG\r\n\x1a\n\x00", "\xff\x01\x02"} {
		if _, _, ok := DecodePair([]byte(b), nil, Auto); ok {
			t.Errorf("%q passed for text", b)
		}
	}
}
