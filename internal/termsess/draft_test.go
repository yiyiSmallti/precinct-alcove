package termsess

import "testing"

func TestDraft(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		held bool
	}{
		{"nothing", nil, false},
		{"half a sentence", []string{"先别", "动"}, true},
		{"sent", []string{"ls", "\r"}, false},
		{"typed on after sending", []string{"a\rb"}, true},
		{"given up", []string{"abc", "\x03"}, false},
		{"erased", []string{"你好", "\x7f", "\x7f"}, false},
		{"partly erased", []string{"abc", "\x7f"}, true},
		{"erased from the middle", []string{"ab", "\x1b[D", "\x7f", "\x7f"}, true},
		{"the line cut", []string{"abc", "\x15"}, false},
		{"a line more", []string{"ab\\", "\r"}, true},
		{"alt+enter", []string{"ab", "\x1b\r", "\r"}, false},
		{"pasted", []string{"\x1b[200~x\ry\x1b[201~"}, true},
		{"pasted and sent", []string{"\x1b[200~x\ry\x1b[201~", "\r"}, false},
		{"a message came back from the history", []string{"\x1b[A"}, true},
		{"dialogs answered", []string{"1", "2", "y"}, false},
		{"a dialog answered with arrows", []string{"\x1b[B", "\r"}, false},
		{"starts with a digit", []string{"1", ".", " "}, true},
		{"reports", []string{"\x1b[I", "\x1b[O", "\x1b[<0;12;7M", "\x1b[M !!", "\x1b[?1;2c", "\x1b]11;rgb:ff/ff/ff\x07", "\x1bP>|x\x1b\\", "\x1b[?0u"}, false},
		{"cut sequences", []string{"\x1b[20", "0~a", "\x1b[201~", "\r", "\xe4\xbd"}, false},
		{"escape", []string{"\x1b"}, false},
		{"kitty keys", []string{"\x1b[97u"}, true},
		{"kitty enter", []string{"\x1b[97u", "\x1b[97;1:3u", "\x1b[13u"}, false},
		{"kitty shift+enter", []string{"a", "\x1b[13;2u"}, true},
		{"kitty ctrl+c", []string{"a", "\x1b[99;5u"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d Draft
			for _, in := range tc.in {
				d.Write([]byte(in))
			}
			if d.Held() != tc.held {
				t.Fatalf("held %v", !tc.held)
			}
		})
	}
	if (*Draft)(nil).Held() {
		t.Fatal("a session without one holds text")
	}
}
