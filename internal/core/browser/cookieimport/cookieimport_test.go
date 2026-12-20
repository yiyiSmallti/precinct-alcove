package cookieimport

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var now = time.Unix(1_800_000_000, 0)

func TestParseFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		data    string
		want    []Cookie
		skipped int
		err     error
	}{
		"extension": {`[{"domain":"Example.com","hostOnly":false,"name":"a","value":"1","path":"/x","secure":true,"httpOnly":true,"sameSite":"no_restriction","expirationDate":1900000000.5},
			{"domain":".one.test","hostOnly":true,"name":"b","value":"2","session":true,"expirationDate":5},
			{"domain":"old.test","name":"c","value":"3","expirationDate":1000},
			{"domain":"p.test","name":"d","value":"4","partitionKey":{"topLevelSite":"https://x.test"}}]`,
			[]Cookie{{Name: "a", Value: "1", Domain: ".example.com", Path: "/x", Secure: true, HTTPOnly: true, SameSite: "none", Expires: time.Unix(1900000000, 0)},
				{Name: "b", Value: "2", Domain: "one.test", Path: "/"}}, 2, nil},
		"playwright": {`{"cookies":[{"name":"a","value":"1","domain":".e.test","path":"/","expires":-1,"sameSite":"Lax"},{"name":"b","value":"","domain":"e.test","expires":1900000000000,"sameSite":"None"}],"origins":[]}`,
			[]Cookie{{Name: "a", Value: "1", Domain: ".e.test", Path: "/", SameSite: "lax"}, {Name: "b", Domain: "e.test", Path: "/", Expires: time.Unix(1900000000, 0)}}, 0, nil},
		"netscape": {"# Netscape HTTP Cookie File\r\n\r\ne.test\tTRUE\t/\tTRUE\t1900000000\ta\tv\tw\r\n#HttpOnly_h.test\tFALSE\t/p\tFALSE\t0\tb\t\r\n",
			[]Cookie{{Name: "a", Value: "v\tw", Domain: ".e.test", Path: "/", Secure: true, Expires: time.Unix(1900000000, 0)}, {Name: "b", Domain: "h.test", Path: "/p", HTTPOnly: true}}, 0, nil},
		"google": {`[{"domain":".google.com","name":"SIDCC","value":"1"},{"domain":".google.com","name":"SID","value":"2"}]`,
			[]Cookie{{Name: "SID", Value: "2", Domain: ".google.com", Path: "/"}}, 1, nil},
		"page":       {"<html>", nil, 0, ErrFormat},
		"other json": {`{"a":1}`, nil, 0, ErrFormat},
		"not ours":   {`[{"x":1}]`, nil, 0, ErrFormat},
		"empty":      {"[]", nil, 0, ErrNone},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Parse([]byte(tc.data), now)
			if !errors.Is(err, tc.err) || r.Skipped != tc.skipped || len(r.Cookies) != len(tc.want) {
				t.Fatalf("%+v %v", r, err)
			}
			for i, c := range r.Cookies {
				if c != tc.want[i] {
					t.Errorf("%+v, want %+v", c, tc.want[i])
				}
			}
		})
	}
}

func TestSiteList(t *testing.T) {
	list := SiteList(" https://Example.com/login，*.b.test; c.test:8080 ")
	if fmt.Sprint(list) != "[example.com b.test c.test]" {
		t.Fatal(list)
	}
	for domain, want := range map[string]bool{".example.com": true, "a.example.com": true, "notexample.com": false, "b.test": true} {
		if Wanted(domain, list) != want {
			t.Error(domain)
		}
	}
	if !Wanted("any.test", nil) {
		t.Error("no list is all sites")
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeDB(t *testing.T, path string, fill func(*sql.DB)) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fill(db)
}

func run(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func cbc(password, text string) []byte {
	key, _ := pbkdf2.Key(sha1.New, password, []byte("saltysalt"), 1003, 16)
	block, _ := aes.NewCipher(key)
	pad := 16 - len(text)%16
	data := append([]byte(text), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, bytes.Repeat([]byte(" "), 16)).CryptBlocks(data, data)
	return append([]byte("v10"), data...)
}

func bound(host, value string) string {
	h := sha256.Sum256([]byte(host))
	return string(h[:]) + value
}

func chromeDB(t *testing.T, path string, version int, seal func(string) []byte) {
	makeDB(t, path, func(db *sql.DB) {
		run(t, db, `CREATE TABLE meta(key TEXT, value TEXT)`)
		run(t, db, `INSERT INTO meta VALUES('version', ?)`, fmt.Sprint(version))
		run(t, db, `CREATE TABLE cookies(host_key TEXT, name TEXT, value TEXT, encrypted_value BLOB, path TEXT, expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, samesite INTEGER, top_frame_site_key TEXT)`)
		add := func(host, name, value string, sealed []byte, expires time.Time, same int, top string) {
			utc := int64(0)
			if !expires.IsZero() {
				utc = (expires.Unix() + chromiumEpoch) * 1e6
			}
			run(t, db, `INSERT INTO cookies VALUES(?,?,?,?,'/',?,1,1,?,?)`, host, name, value, sealed, utc, same, top)
		}
		future := time.Now().Add(time.Hour).Truncate(time.Second)
		add(".a.test", "sid", "", seal(bound(".a.test", "secret")), future, 0, "")
		add("www.a.test", "plain", "open", nil, time.Time{}, 1, "")
		add("b.test", "stolen", "", seal(bound("a.test", "x")), future, -1, "")
		add("b.test", "v20", "", []byte("v20whatever"), future, 2, "")
		add("b.test", "old", "", seal(bound("b.test", "x")), time.Now().Add(-time.Hour), 2, "")
		add("b.test", "inner", "", seal(bound("b.test", "x")), future, 2, "https://top.test")
	})
}

func TestChromiumOnMac(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "Library", "Application Support", "Google", "Chrome")
	write(t, filepath.Join(root, "Local State"), `{"profile":{"info_cache":{"Default":{"name":"我"},"Profile 1":{"name":"工作"},"../out":{"name":"x"}}}}`)
	chromeDB(t, filepath.Join(root, "Default", "Network", "Cookies"), 24, func(s string) []byte { return cbc("pass", s) })
	chromeDB(t, filepath.Join(root, "Profile 1", "Cookies"), 24, func(s string) []byte { return cbc("pass", s) })
	asked := 0
	sys := System{OS: "darwin", Home: home, Password: func(_ context.Context, service, account string) (string, error) {
		asked++
		if service != "Chrome Safe Storage" || account != "Chrome" {
			t.Error(service, account)
		}
		return "pass", nil
	}}
	list := sys.Installed()
	if len(list) != 3 || list[0].Name() != "Chrome · 我" || list[1].Name() != "Chrome · 工作" || list[2].Name() != "Safari" {
		t.Fatalf("%+v", list)
	}
	sites, err := sys.Sites(t.Context(), list[0])
	if err != nil || len(sites) != 3 || sites[0] != (Site{"b.test", 4}) || asked != 0 {
		t.Fatal(sites, err, asked)
	}
	r, err := sys.Read(t.Context(), list[0], nil)
	if err != nil || len(r.Cookies) != 2 || r.Skipped != 3 || r.Locked != 1 || asked != 1 {
		t.Fatalf("%+v %v %d", r, err, asked)
	}
	if c := r.Cookies[0]; c.Value != "secret" || c.Domain != ".a.test" || c.SameSite != "none" || !c.Secure || !c.HTTPOnly || time.Until(c.Expires) < 50*time.Minute {
		t.Errorf("%+v", c)
	}
	if r, err := sys.Read(t.Context(), list[1], []string{"www.a.test"}); err != nil || len(r.Cookies) != 1 || r.Cookies[0].Value != "open" || asked != 1 {
		t.Errorf("the user was asked for nothing: %+v %v %d", r, err, asked)
	}
	sys.Password = func(context.Context, string, string) (string, error) { return "", ErrDenied }
	if _, err := sys.Read(t.Context(), list[0], nil); !errors.Is(err, ErrDenied) {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "alcove-cookies-*")); len(left) != 0 {
		t.Error("copies are left:", left)
	}
}

func TestChromiumOnWindows(t *testing.T) {
	local := t.TempDir()
	root := filepath.Join(local, "Microsoft", "Edge", "User Data")
	key := bytes.Repeat([]byte{7}, 32)
	write(t, filepath.Join(root, "Local State"), `{"os_crypt":{"encrypted_key":"`+base64.StdEncoding.EncodeToString(append([]byte("DPAPI"), key...))+`"}}`)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := []byte("123456789012")
	chromeDB(t, filepath.Join(root, "Default", "Network", "Cookies"), 24, func(s string) []byte {
		return append(append([]byte("v10"), nonce...), gcm.Seal(nil, nonce, []byte(s), nil)...)
	})
	sys := System{OS: "windows", Local: local, Unprotect: func(b []byte) ([]byte, error) { return b, nil }}
	list := sys.Installed()
	if len(list) != 1 || list[0].Name() != "Edge" {
		t.Fatalf("%+v", list)
	}
	r, err := sys.Read(t.Context(), list[0], []string{"a.test"})
	if err != nil || len(r.Cookies) != 2 || r.Cookies[0].Value != "secret" {
		t.Fatalf("%+v %v", r, err)
	}
	makeDB(t, filepath.Join(root, "Default", "Network", "Cookies"), func(db *sql.DB) { run(t, db, `DELETE FROM cookies WHERE name<>'v20'`) })
	if _, err := sys.Read(t.Context(), list[0], nil); !errors.Is(err, ErrLocked) {
		t.Error(err)
	}
}

func TestFirefox(t *testing.T) {
	home := t.TempDir()
	future := time.Now().Add(time.Hour)
	makeDB(t, filepath.Join(home, "Library/Application Support/Firefox/Profiles/ab12.default-release/cookies.sqlite"), func(db *sql.DB) {
		run(t, db, `CREATE TABLE moz_cookies(host TEXT, name TEXT, value TEXT, path TEXT, expiry INTEGER, isSecure INTEGER, isHttpOnly INTEGER, sameSite INTEGER, originAttributes TEXT)`)
		run(t, db, `INSERT INTO moz_cookies VALUES('.f.test','s','1','/',?,1,1,2,''),('f.test','ms','2','/',?,0,0,0,''),('f.test','box','3','/',?,0,0,0,'^userContextId=2')`,
			future.Unix(), future.UnixMilli(), future.Unix())
	})
	sys := System{OS: "darwin", Home: home}
	s := sys.Installed()[0]
	if s.Name() != "Firefox" {
		t.Fatal(s.Name())
	}
	r, err := sys.Read(t.Context(), s, nil)
	if err != nil || len(r.Cookies) != 2 || r.Skipped != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if r.Cookies[0].SameSite != "strict" || r.Cookies[1].SameSite != "" || r.Cookies[1].Expires.Unix() != future.Unix() {
		t.Errorf("%+v", r.Cookies)
	}
}

func safariFile(cookies ...[]byte) []byte {
	page := []byte{0, 0, 1, 0}
	page = binary.LittleEndian.AppendUint32(page, uint32(len(cookies)))
	at := 12 + 4*len(cookies)
	for _, c := range cookies {
		page = binary.LittleEndian.AppendUint32(page, uint32(at))
		at += len(c)
	}
	page = append(page, 0, 0, 0, 0)
	page = append(page, bytes.Join(cookies, nil)...)
	out := append([]byte("cook"), 0, 0, 0, 1)
	out = binary.BigEndian.AppendUint32(out, uint32(len(page)))
	return append(out, page...)
}

func safariRecord(domain, name, value string, flags uint32, expires time.Time) []byte {
	b := make([]byte, 56)
	binary.LittleEndian.PutUint32(b[8:], flags)
	for i, s := range []string{domain, name, "/", value} {
		binary.LittleEndian.PutUint32(b[16+4*i:], uint32(len(b)))
		b = append(append(b, s...), 0)
	}
	binary.LittleEndian.PutUint64(b[40:], math.Float64bits(float64(expires.Unix()-safariEpoch)))
	binary.LittleEndian.PutUint32(b, uint32(len(b)))
	return b
}

func TestSafari(t *testing.T) {
	data := safariFile(safariRecord(".s.test", "a", "1", 5|1<<3, now.Add(time.Hour)), safariRecord("s.test", "b", "2", 0, now.Add(-time.Hour)))
	r, err := parseSafari(data, nil, now)
	if err != nil || len(r.Cookies) != 1 || r.Skipped != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if want := (Cookie{Name: "a", Value: "1", Domain: ".s.test", Path: "/", Secure: true, HTTPOnly: true, SameSite: "lax", Expires: now.Add(time.Hour)}); r.Cookies[0] != want {
		t.Errorf("%+v", r.Cookies[0])
	}
	for n := range data { // cut short anywhere, it says so or reads less
		_, _ = parseSafari(data[:n], nil, now)
	}
	sys := System{OS: "darwin", Home: t.TempDir()}
	if _, err := sys.Sites(t.Context(), sys.Installed()[0]); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
}
