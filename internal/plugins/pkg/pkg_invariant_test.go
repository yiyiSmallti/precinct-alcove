package pkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
)

type entry struct {
	name string
	typ  byte
	body string
	link string
}

// mkTgz 写出一个 .tgz（只用于测试），返回路径。
func mkTgz(t testing.TB, entries ...entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "p.tgz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const okManifest = `{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":">=0.1.0"}}`

// INV-PKG-1：Inspect 拒绝一切非普通文件/目录条目（符号链接、硬链接、设备、FIFO）
// 以及任何逃出 package/ 的路径（..、绝对路径、反斜杠、盘符/冒号、其他顶层目录）。
func TestInvInspectRejectsUnsafeEntries(t *testing.T) {
	pj := entry{name: "package/package.json", typ: tar.TypeReg, body: okManifest}
	bad := []entry{
		{name: "package/l", typ: tar.TypeSymlink, link: "/etc/passwd"},
		{name: "package/h", typ: tar.TypeLink, link: "package/package.json"},
		{name: "package/c", typ: tar.TypeChar},
		{name: "package/f", typ: tar.TypeFifo},
		{name: "package/../x", typ: tar.TypeReg},
		{name: "package/a/../../x", typ: tar.TypeReg},
		{name: "../package/x", typ: tar.TypeReg},
		{name: "/package/x", typ: tar.TypeReg},
		{name: `package\..\x`, typ: tar.TypeReg},
		{name: "package/C:x", typ: tar.TypeReg},
		{name: "other/x", typ: tar.TypeReg},
		{name: "packagex/y", typ: tar.TypeReg},
		{name: "package", typ: tar.TypeReg},
	}
	for _, b := range bad {
		for _, order := range [][]entry{{pj, b}, {b, pj}} {
			if _, err := Inspect(mkTgz(t, order...)); err == nil {
				t.Errorf("entry %q (type %q) accepted", b.name, b.typ)
			}
		}
	}
	if _, err := Inspect(mkTgz(t, pj, pj)); err == nil {
		t.Error("duplicate package.json accepted")
	}
	if _, err := Inspect(mkTgz(t, entry{name: "package/", typ: tar.TypeDir}, pj, entry{name: "package/a/b.js", typ: tar.TypeReg})); err != nil {
		t.Errorf("good archive refused: %v", err)
	}
}

// INV-PKG-2（模糊测试）：ArchivePath 接受的条目只可能是普通文件/目录，返回的 rel
// 用 filepath.Join 放在任意根下不会逃出根，不含反斜杠和冒号。
// （更强的"rel 是局部路径"不成立："package//a" 得到 "/a"，见 CEX-PKG-3。）
// go test -fuzz=FuzzInvArchivePath -fuzztime=60s ./internal/plugins/pkg/
func FuzzInvArchivePath(f *testing.F) {
	for _, s := range []string{"package/a", "package/../a", "package", "package/./a/../../b", `package/a\b`, "package//a", "package/C:/x", "package/a/..", "package/..."} {
		f.Add(s, byte(tar.TypeReg))
		f.Add(s, byte(tar.TypeDir))
	}
	f.Fuzz(func(t *testing.T, name string, typ byte) {
		rel, err := ArchivePath(&tar.Header{Name: name, Typeflag: typ})
		if err != nil {
			return
		}
		if typ != tar.TypeReg && typ != tar.TypeRegA && typ != tar.TypeDir {
			t.Fatalf("type %q accepted for %q", typ, name)
		}
		if strings.ContainsAny(rel, `\:`) {
			t.Fatalf("%q → %q has a separator Windows reads differently", name, rel)
		}
		root := "/r/o/o/t"
		j := filepath.Join(root, rel)
		if j != root && !strings.HasPrefix(j, root+"/") {
			t.Fatalf("%q → %q escapes to %q", name, rel, j)
		}
	})
}

// INV-PKG-3：声明任一安装生命周期脚本的包都不可安装；未知能力一律报 capability。
func TestInvCheckScriptsAndCapabilities(t *testing.T) {
	env := Env{AlcoveVersion: "0.1.0", GOOS: "linux"}
	for _, s := range installScripts {
		var p Package
		json.Unmarshal([]byte(`{"name":"inv-p","version":"1.0.0","scripts":{"`+s+`":"x"},"alcove":{"protocol":1,"host":"*"}}`), &p)
		if !hasCode(p.Check(env), "scripts") {
			t.Errorf("script %q not reported", s)
		}
	}
	f := func(c string) bool {
		p := Package{Name: "inv-p", Version: "1.0.0", Alcove: &Alcove{Protocol: 1, Host: "*", Capabilities: []string{c}}}
		return KnownCapabilities[c] != hasCode(p.Check(env), "capability")
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 5000}); err != nil {
		t.Fatal(err)
	}
	for c := range KnownCapabilities {
		if !f(c) || f(strings.ToUpper(c)) == false {
			t.Errorf("capability %q misjudged", c)
		}
	}
}

func hasCode(ps []Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

// semverPairs 生成 (版本, 范围) 对：覆盖 = > >= < <= ^ ~ v 前缀、x 范围、部分版本、
// 连字符范围、|| 并集与预发布版本。
func semverPairs(seed int64, n int, withStar bool) [][2]string {
	r := rand.New(rand.NewSource(seed))
	vers := func() string {
		v := fmt.Sprintf("%d.%d.%d", r.Intn(3), r.Intn(3), r.Intn(3))
		if r.Intn(3) == 0 {
			v += []string{"-rc.1", "-rc.2", "-alpha", "-0", "-rc.1.2"}[r.Intn(5)]
		}
		return v
	}
	ops := []string{"", "=", ">", ">=", "<", "<=", "^", "~", "v"}
	partial := func() string {
		switch r.Intn(6) {
		case 0:
			return fmt.Sprintf("%d", r.Intn(3))
		case 1:
			return fmt.Sprintf("%d.%d", r.Intn(3), r.Intn(3))
		case 2:
			return fmt.Sprintf("%d.x", r.Intn(3))
		case 3:
			if withStar {
				return "*"
			}
			return fmt.Sprintf("%d.%d.x", r.Intn(3), r.Intn(3))
		default:
			return vers()
		}
	}
	rng := func() string {
		var sets []string
		for i := r.Intn(2); i >= 0; i-- {
			if r.Intn(5) == 0 {
				sets = append(sets, partial()+" - "+partial())
				continue
			}
			var cs []string
			for j := r.Intn(2); j >= 0; j-- {
				cs = append(cs, ops[r.Intn(len(ops))]+partial())
			}
			sets = append(sets, strings.Join(cs, " "))
		}
		return strings.Join(sets, " || ")
	}
	out := make([][2]string, n)
	for i := range out {
		out[i] = [2]string{vers(), rng()}
	}
	return out
}

// nodeSatisfies 用 node-semver（npm 的实现）作判定预言机；无 node 时跳过。
// 结果：T / F / E（范围非法）。
func nodeSatisfies(t testing.TB, pairs [][2]string) []string {
	t.Helper()
	node := os.Getenv("INV_NODE")
	if node == "" {
		node = "/opt/node22/bin/node"
	}
	mods := os.Getenv("INV_NODE_PATH")
	if mods == "" {
		mods = "/opt/node-tools/node_modules"
	}
	if _, err := os.Stat(filepath.Join(mods, "semver")); err != nil {
		t.Skip("node-semver not available (set INV_NODE / INV_NODE_PATH)")
	}
	in := filepath.Join(t.TempDir(), "pairs.json")
	b, _ := json.Marshal(pairs)
	os.WriteFile(in, b, 0o644)
	cmd := exec.Command(node, "-e", `const s=require('semver');const ps=JSON.parse(require('fs').readFileSync(process.argv[1]));`+
		`console.log(JSON.stringify(ps.map(([v,r])=>{try{if(s.validRange(r)===null)return 'E';return s.satisfies(v,r)?'T':'F'}catch(e){return 'E'}})))`, in)
	cmd.Env = append(os.Environ(), "NODE_PATH="+mods)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("node failed: %v", err)
	}
	var res []string
	if err := json.Unmarshal(out, &res); err != nil || len(res) != len(pairs) {
		t.Fatalf("node oracle: %v", err)
	}
	return res
}

func goSatisfies(v, r string) string {
	ok, err := Satisfies(v, r)
	switch {
	case err != nil:
		return "E"
	case ok:
		return "T"
	}
	return "F"
}

// INV-PKG-4（差分测试）：Satisfies（engines.dsh 与 alcove.host 的判定）与 npm 的
// node-semver 一致。2 万对不含带运算符的 "*"，另 2 万对含（CEX-PKG-2 修复后不再有已知差异类）。
// 修复时另跑过 28 个种子 × 两种 × 2 万对（112 万对）无差异。
func TestInvSatisfiesMatchesNodeSemver(t *testing.T) {
	pairs := append(semverPairs(1, 20000, false), semverPairs(2, 20000, true)...)
	want := nodeSatisfies(t, pairs)
	diff := 0
	for i, p := range pairs {
		if got := goSatisfies(p[0], p[1]); got != want[i] {
			diff++
			t.Errorf("Satisfies(%q, %q) = %s, node-semver = %s", p[0], p[1], got, want[i])
		}
	}
	t.Logf("%d pairs, %d differences", len(pairs), diff)
}
