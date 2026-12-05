package dsh

import (
	"strings"
	"testing"
	"testing/quick"
)

// INV-DSH-1（属性测试）：setEnv 之后，与 key 不分大小写同名的变量恰好一个（值为给定值、在末尾），
// 其余条目原样保序；Environ 中 DSH_HOME / PATH 等由 Alcove 设定的变量不会被系统环境里的
// 大小写变体覆盖（Windows 环境变量不分大小写）。
func TestInvSetEnvSingleCaseInsensitive(t *testing.T) {
	names := []string{"PATH", "Path", "path", "PATHX", "XPATH", "DSH_HOME", "dsh_home", "HOME", "=C:", ""}
	f := func(idx []uint8, vals []string, key uint8, value string) bool {
		var env []string
		for i, k := range idx {
			v := ""
			if i < len(vals) {
				v = vals[i]
			}
			env = append(env, names[int(k)%len(names)]+"="+v)
		}
		k := names[int(key)%4] // PATH 的几种写法与 PATHX
		in := append([]string(nil), env...)
		out := setEnv(env, k, value)
		var same, rest []string
		for _, kv := range out {
			name, _, _ := strings.Cut(kv, "=")
			if strings.EqualFold(name, k) {
				same = append(same, kv)
			} else {
				rest = append(rest, kv)
			}
		}
		var want []string
		for _, kv := range in {
			name, _, _ := strings.Cut(kv, "=")
			if !strings.EqualFold(name, k) {
				want = append(want, kv)
			}
		}
		return len(same) == 1 && out[len(out)-1] == k+"="+value && strings.Join(rest, "\x00") == strings.Join(want, "\x00") &&
			strings.Join(env, "\x00") == strings.Join(in, "\x00") // 不改写调用方的切片
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 20000}); err != nil {
		t.Fatal(err)
	}
}
