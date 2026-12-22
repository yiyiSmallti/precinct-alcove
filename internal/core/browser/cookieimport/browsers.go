package cookieimport

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A System is where the browsers of a computer keep their data. Tests make
// one of their own.
type System struct {
	OS string
	// Home is the user's folder; Local and Roaming those of Windows.
	Home, Local, Roaming string
	// Password asks the system's keychain for a password, which may ask the
	// user; Unprotect undoes what Windows protected for this user.
	Password  func(ctx context.Context, service, account string) (string, error)
	Unprotect func([]byte) ([]byte, error)
}

// This is this computer.
func This() System {
	home, _ := os.UserHomeDir()
	return System{OS: runtime.GOOS, Home: home, Local: os.Getenv("LOCALAPPDATA"), Roaming: os.Getenv("APPDATA"),
		Password: keychainPassword, Unprotect: unprotect}
}

// A Source is one profile of a browser.
type Source struct {
	Browser string
	Profile string // its name as the user knows it, "" when there is only one
	kind    kind
	root    string // of the browser
	path    string // the cookies
	service string // the keychain item
	account string
}

func (s Source) Name() string {
	if s.Profile == "" {
		return s.Browser
	}
	return s.Browser + " · " + s.Profile
}

type kind int

const (
	chromium kind = iota
	firefox
	safari
)

// family is a browser made of Chromium. An empty path is one that is not
// there.
type family struct {
	name, mac, windows string
	service, account   string
}

var families = []family{
	{"Chrome", "Google/Chrome", "Google/Chrome/User Data", "", "Chrome"},
	{"Edge", "Microsoft Edge", "Microsoft/Edge/User Data", "", "Microsoft Edge"},
	{"Arc", "Arc/User Data", "", "", "Arc"},
	{"Brave", "BraveSoftware/Brave-Browser", "BraveSoftware/Brave-Browser/User Data", "", "Brave"},
	{"Chromium", "Chromium", "Chromium/User Data", "", "Chromium"},
	{"Comet", "Comet", "Perplexity/Comet/User Data", "", "Comet"},
	{"Helium", "net.imput.helium", "", "Helium Storage Key", "Helium"},
	{"Vivaldi", "Vivaldi", "Vivaldi/User Data", "", "Vivaldi"},
}

// Installed are the browsers with cookies on this computer, by the files
// there are. It opens none of the cookies.
func (sys System) Installed() []Source {
	var out []Source
	for _, f := range families {
		root := ""
		switch {
		case sys.OS == "darwin" && f.mac != "":
			root = filepath.Join(sys.Home, "Library", "Application Support", filepath.FromSlash(f.mac))
		case sys.OS == "windows" && f.windows != "" && sys.Local != "":
			root = filepath.Join(sys.Local, filepath.FromSlash(f.windows))
		default:
			continue
		}
		list := chromiumProfiles(root)
		for _, s := range list {
			s.Browser, s.service, s.account = f.name, cmp.Or(f.service, f.account+" Safe Storage"), f.account
			if len(list) == 1 {
				s.Profile = ""
			}
			out = append(out, s)
		}
	}
	switch {
	case sys.OS == "darwin":
		out = append(out, firefoxProfiles(filepath.Join(sys.Home, "Library", "Application Support", "Firefox"))...)
		// Looking for Safari's files would have the system ask already.
		out = append(out, Source{Browser: "Safari", kind: safari, root: filepath.Join(sys.Home, "Library")})
	case sys.OS == "windows" && sys.Roaming != "":
		out = append(out, firefoxProfiles(filepath.Join(sys.Roaming, "Mozilla", "Firefox"))...)
	}
	return out
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func chromiumProfiles(root string) []Source {
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil
	}
	var state struct {
		Profile struct {
			Info map[string]struct {
				Name string `json:"name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	data, _ := os.ReadFile(filepath.Join(root, "Local State"))
	_ = json.Unmarshal(data, &state)
	dirs := []string{"Default"}
	for dir := range state.Profile.Info {
		if dir != "Default" && dir != "." && filepath.IsLocal(dir) && !strings.ContainsAny(dir, `/\`) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	var out []Source
	for _, dir := range dirs {
		for _, path := range []string{filepath.Join(root, dir, "Network", "Cookies"), filepath.Join(root, dir, "Cookies")} {
			if isFile(path) {
				out = append(out, Source{Profile: cmp.Or(state.Profile.Info[dir].Name, dir), kind: chromium, root: root, path: path})
				break
			}
		}
	}
	return out
}

func firefoxProfiles(root string) []Source {
	found, _ := filepath.Glob(filepath.Join(root, "Profiles", "*", "cookies.sqlite"))
	var out []Source
	for _, path := range found {
		_, name, _ := strings.Cut(filepath.Base(filepath.Dir(path)), ".")
		out = append(out, Source{Browser: "Firefox", Profile: cmp.Or(name, filepath.Base(filepath.Dir(path))), kind: firefox, path: path})
	}
	if len(out) == 1 {
		out[0].Profile = ""
	}
	return out
}

// Sites are the domains with cookies in s. It reads no value and needs no
// password.
func (sys System) Sites(ctx context.Context, s Source) ([]Site, error) {
	if s.kind == safari {
		r, err := readSafari(s.root, nil, time.Now())
		if err != nil {
			return nil, err
		}
		return Sites(r.Cookies), nil
	}
	query := `SELECT host_key, count(*) FROM cookies GROUP BY host_key`
	if s.kind == firefox {
		query = `SELECT host, count(*) FROM moz_cookies GROUP BY host`
	}
	count := map[string]int{}
	err := withDatabase(ctx, s.path, func(db *database) error {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var host string
			var n int
			if err := rows.Scan(&host, &n); err != nil {
				return err
			}
			count[strings.TrimPrefix(strings.ToLower(host), ".")] += n
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if len(count) == 0 {
		return nil, ErrNone
	}
	return sortSites(count), nil
}

// Read reads the cookies of s for sites, or all of them when sites is empty.
func (sys System) Read(ctx context.Context, s Source, sites []string) (Result, error) {
	var r Result
	var err error
	now := time.Now()
	switch s.kind {
	case safari:
		r, err = readSafari(s.root, sites, now)
	case firefox:
		r, err = readFirefox(ctx, s.path, sites, now)
	default:
		r, err = sys.readChromium(ctx, s, sites, now)
	}
	if err != nil {
		return Result{}, err
	}
	if len(r.Cookies) == 0 && r.Locked > 0 {
		return r, ErrLocked
	}
	return r, nil
}

// readable explains why a browser's file does not open.
func readable(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNone
	}
	return err
}
