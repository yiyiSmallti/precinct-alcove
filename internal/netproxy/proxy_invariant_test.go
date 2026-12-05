package netproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/url"
	"strings"
	"testing"
	"testing/quick"
)

// userinfoAlphabet 是 net/url 在 userinfo 里接受的全部字符（validUserinfo）外加几个它拒绝的。
const userinfoAlphabet = "abcXYZ019-._~!$&'()*+,;=:%@ #/?\"<>\\"

// INV-NP-1（属性测试）：凡 validateURL 接受、带 userinfo 的代理地址，Redact 后在原样、
// u.String()、JSON 编码、%q 四种写法里都不再出现用户名和密码（整段 userinfo 换成 [redacted]）。
func TestInvRedactRemovesUserinfo(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	tested := 0
	for i := 0; i < 200000 && tested < 20000; i++ {
		var ui strings.Builder
		for n := 1 + r.Intn(12); n > 0; n-- {
			ui.WriteByte(userinfoAlphabet[r.Intn(len(userinfoAlphabet))])
		}
		scheme := []string{"http", "HTTP", "Http"}[r.Intn(3)]
		raw := scheme + "://" + ui.String() + "@proxy.example:8080"
		u, err := url.Parse(raw)
		if err != nil || u.User == nil || validateURL(strings.ToLower(scheme)+raw[len(scheme):]) != nil {
			continue
		}
		tested++
		js, _ := json.Marshal(raw)
		for _, text := range []string{raw, u.String(), string(js), fmt.Sprintf("%q", raw), "env HTTP_PROXY=" + raw + " end"} {
			out := Redact(text)
			if !strings.Contains(out, "[redacted]@proxy.example:8080") || strings.Contains(out, u.User.String()+"@") {
				t.Fatalf("Redact(%q) = %q", text, out)
			}
		}
	}
	if tested < 1000 {
		t.Fatalf("only %d URLs exercised", tested)
	}
	t.Logf("%d proxy URLs with userinfo", tested)
}

// INV-NP-2：Strip 去掉代理变量的一切大小写写法，其余条目原样保序；IsVariable 与大小写无关。
func TestInvStripCaseInsensitive(t *testing.T) {
	f := func(keys []uint8, vals []string) bool {
		names := []string{"HTTP_PROXY", "http_proxy", "Https_Proxy", "all_proxy", "No_Proxy", "PATH", "HOME", "HTTP_PROXYX", "XHTTP_PROXY", ""}
		var env, keep []string
		for i, k := range keys {
			v := ""
			if i < len(vals) {
				v = vals[i]
			}
			kv := names[int(k)%len(names)] + "=" + v
			env = append(env, kv)
			if !IsVariable(names[int(k)%len(names)]) {
				keep = append(keep, kv)
			}
		}
		got := Strip(env)
		for _, kv := range got {
			k, _, _ := strings.Cut(kv, "=")
			if IsVariable(k) {
				return false
			}
		}
		return fmt.Sprint(got) == fmt.Sprint(keep)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 5000}); err != nil {
		t.Fatal(err)
	}
}

// INV-NP-3：Resolve 的结果要么为空，要么每个代理地址都通过 validateURL（http、主机、1–65535 端口、
// 无路径/查询/片段）；"off" 永远为空；手动模式原样采用已验证的地址。
func TestInvResolveOnlyValidProxies(t *testing.T) {
	noSys := func(context.Context) (System, error) { return System{}, nil }
	f := func(hp, hsp, all string, mode uint8) bool {
		env := []string{"HTTP_PROXY=" + hp, "https_proxy=" + hsp, "ALL_PROXY=" + all}
		m := []string{"", "system", "off"}[int(mode)%3]
		v, _, err := Resolve(context.Background(), Settings{Mode: m}, env, noSys)
		if err != nil {
			return true
		}
		if m == "off" {
			return v == Values{}
		}
		for _, p := range []string{v.HTTP, v.HTTPS} {
			if p != "" && validateURL(p) != nil {
				t.Logf("resolved %q", p)
				return false
			}
		}
		return true
	}
	seeds := []string{"", "proxy:3128", "http://u:p@h:1", "h", "http://h", "https://h:1", "socks5://h:1", "http://h:0", "http://h:65536", "http://h:1/p", "http://[::1]:8080", " ", "http://h:1?x"}
	for _, a := range seeds {
		for _, b := range seeds {
			if !f(a, b, "", 0) || !f("", "", a, 1) {
				t.Fatalf("env %q / %q", a, b)
			}
		}
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 5000}); err != nil {
		t.Fatal(err)
	}
}
