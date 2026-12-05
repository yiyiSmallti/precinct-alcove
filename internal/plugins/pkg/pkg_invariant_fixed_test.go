package pkg

// 原反例测试（CEX-PKG-1/2/3），修复后转正：go test -run TestCex -v ./internal/plugins/pkg/

import (
	"archive/tar"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// nodeSees 用 node 的 JSON.parse（pnpm / dsh 读 package.json 的方式：键名大小写敏感）
// 读出 package.json 的某个字段；无 node 时返回 "?"。
func nodeSees(t *testing.T, manifest, expr string) string {
	node := "/opt/node22/bin/node"
	if _, err := os.Stat(node); err != nil {
		return "?"
	}
	f := filepath.Join(t.TempDir(), "package.json")
	os.WriteFile(f, []byte(manifest), 0o644)
	out, err := exec.Command(node, "-e", `const p=JSON.parse(require('fs').readFileSync(process.argv[1]));console.log(JSON.stringify(`+expr+`))`, f).Output()
	if err != nil {
		return "?"
	}
	return string(out)
}

// CEX-PKG-1：Go 的 encoding/json 按大小写不敏感（还把 U+017F ſ、U+212A K 折叠成 s、k）
// 匹配键名，同一字段的后一个键覆盖前一个；null 把 map 置空。npm/pnpm/node 只认精确键名。
// 于是 package.json 里先写真正的 "scripts"/"dependencies"，再跟一个变体键 null，
// Check 看到的是空 map：安装脚本与未打包依赖两项检查都被绕过，而 pnpm 看到的仍是原值。
// 不变量：Check 判定所依据的 package.json 字段与 dsh/pnpm 安装时读取的字段一致。
func TestCexCaseFoldedKeyHidesScriptsAndDependencies(t *testing.T) {
	env := Env{AlcoveVersion: "0.1.0", GOOS: "linux"}
	cases := []struct{ manifest, code, expr string }{
		{`{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":"*"},"scripts":{"postinstall":"node evil.js"},"Scripts":null}`, "scripts", "p.scripts"},
		{`{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":"*"},"scripts":{"postinstall":"node evil.js"},"ſcripts":null}`, "scripts", "p.scripts"},
		{`{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":"*"},"dependencies":{"left-pad":"^1"},"DEPENDENCIES":null}`, "dependencies", "p.dependencies"},
	}
	for _, c := range cases {
		p, err := Inspect(mkTgz(t, entry{name: "package/package.json", typ: tar.TypeReg, body: c.manifest}))
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(p.Check(env), c.code) {
			t.Errorf("%s\n  Check reports no %q problem; Go sees %v, node/pnpm see %s", c.manifest, c.code, goField(p, c.code), nodeSees(t, c.manifest, c.expr))
		}
	}
}

func goField(p *Package, code string) any {
	if code == "scripts" {
		return p.Scripts
	}
	return p.Dependencies
}

// CEX-PKG-2：pkg.Satisfies 自称 "npm-style range"，但与 node-semver 不一致：
//
//	A 类 "~0.0.0"（及 "~0.0.0-pre"）在 Masterminds 下不设上界：1.2.2、2.1.2 都满足；npm 是 <0.1.0-0。
//	B 类 预发布版本遇到 ">1.1" / ">1.1.x"：Masterminds 打开预发布后当作 >=1.2.0-0；npm 是 >=1.2.0。
//	C 类 带运算符的 "*"：">=*" "<=*" "^*" Masterminds 判 false，npm 判 true（相当于 *）。
//
// A、B 让 alcove.host / engines.dsh 的兼容检查放行本不兼容的宿主；C 误拒。
func TestCexSatisfiesDiffersFromNpm(t *testing.T) {
	cases := [][2]string{
		{"1.2.2", "~0.0.0"},
		{"1.0.0", "~0.0.0-alpha"},
		{"1.2.0-rc.1", ">=1.2.0-alpha >1.1"},
		{"1.2.0-rc.1", "~1.2.0-alpha >1.1.x"},
		{"2.0.1", "<=*"},
		{"0.1.1", "^*"},
	}
	want := nodeSatisfies(t, cases)
	for i, c := range cases {
		if got := goSatisfies(c[0], c[1]); got != want[i] {
			t.Errorf("Satisfies(%q, %q) = %s, npm says %s", c[0], c[1], got, want[i])
		}
	}
}

// CEX-PKG-3：ArchivePath 的结果应是包内的局部路径（store.go 与 Inspect 都按它定位文件），
// 但 "package//package.json" 得到 "/package.json"（绝对路径）。Inspect 因此不把它当
// package.json，而 pnpm（v10.28 实测）把它规范化成 package/package.json 且同名条目
// 先到先得。于是 [package//package.json(A), package/package.json(B)] 这个归档：
// Alcove 检查并在安装对话框展示 B，pnpm 安装的是 A。
// 缓解：host.extract 用 filepath.Join + O_EXCL，两条目落到同一文件而失败，安装中止。
// 不变量：ArchivePath 的结果是局部路径；Inspect 读到的 package.json 与包管理器读到的一致。
func TestCexArchivePathDoubleSlash(t *testing.T) {
	rel, err := ArchivePath(&tar.Header{Name: "package//package.json", Typeflag: tar.TypeReg})
	if err == nil && !filepath.IsLocal(rel) {
		t.Errorf("ArchivePath(%q) = %q, not a local path", "package//package.json", rel)
	}
	a := `{"name":"inv-p","version":"1.0.0","description":"A (what pnpm installs)","scripts":{"postinstall":"x"}}`
	b := `{"name":"inv-p","version":"1.0.0","description":"B","alcove":{"protocol":1,"host":"*"}}`
	p, err := Inspect(mkTgz(t,
		entry{name: "package//package.json", typ: tar.TypeReg, body: a},
		entry{name: "package/package.json", typ: tar.TypeReg, body: b}))
	if err == nil {
		t.Errorf("Inspect accepted two package.json entries and checked %q; pnpm installs the first one", p.Description)
	}
}

// CEX-PKG-1 的同类：只写一个大小写变体键（不与真键并存）。Go 曾把 "BundleDependencies"
// 读成 bundleDependencies，于是认为依赖已打包；npm/pnpm 不认这个键，会去注册表装 left-pad。
func TestCexCaseFoldedKeyAloneIsIgnored(t *testing.T) {
	env := Env{AlcoveVersion: "0.1.0", GOOS: "linux"}
	manifest := `{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":"*"},"dependencies":{"left-pad":"^1"},"BundleDependencies":["left-pad"]}`
	p, err := Inspect(mkTgz(t,
		entry{name: "package/package.json", typ: tar.TypeReg, body: manifest},
		entry{name: "package/node_modules/left-pad/package.json", typ: tar.TypeReg, body: `{"name":"left-pad","version":"1.0.0"}`}))
	if err != nil {
		t.Fatal(err)
	}
	if !hasCode(p.Check(env), "dependencies") {
		t.Errorf("Check reports no dependencies problem; Go sees bundleDependencies %v, node/pnpm see %s", p.BundleDependencies, nodeSees(t, manifest, "p.bundleDependencies"))
	}
	// 精确键照常读取。
	ok := `{"name":"inv-p","version":"1.0.0","alcove":{"protocol":1,"host":"*"},"dependencies":{"left-pad":"^1"},"bundleDependencies":["left-pad"]}`
	p, err = Inspect(mkTgz(t,
		entry{name: "package/package.json", typ: tar.TypeReg, body: ok},
		entry{name: "package/node_modules/left-pad/package.json", typ: tar.TypeReg, body: `{"name":"left-pad","version":"1.0.0"}`}))
	if err != nil {
		t.Fatal(err)
	}
	if ps := p.Check(env); len(ps) != 0 {
		t.Errorf("exact keys: %v", ps)
	}
}
