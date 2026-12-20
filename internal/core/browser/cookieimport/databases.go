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
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type database struct{ *sql.DB }

// withDatabase opens a copy of a browser's database: the browser may be
// running, and the file is its own.
func withDatabase(ctx context.Context, path string, fn func(*database) error) error {
	dir, err := os.MkdirTemp("", "alcove-cookies-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	to := filepath.Join(dir, "cookies.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		err := copyFile(path+suffix, to+suffix)
		if err != nil && (suffix == "" || !errors.Is(err, fs.ErrNotExist)) {
			if inUse(err) {
				return ErrBusy
			}
			return readable(err)
		}
	}
	name := filepath.ToSlash(to)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: name, RawQuery: "_pragma=trusted_schema(0)"}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return fn(&database{db})
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func (db *database) columns(ctx context.Context, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// pick is the first of names there is as a column, or other.
func pick(have map[string]bool, other string, names ...string) string {
	for _, n := range names {
		if have[n] {
			return n
		}
	}
	return other
}

// chromiumEpoch is 1601 in seconds before 1970.
const chromiumEpoch = 11644473600

func (sys System) readChromium(ctx context.Context, s Source, sites []string, now time.Time) (Result, error) {
	var r Result
	err := withDatabase(ctx, s.path, func(db *database) error {
		have, err := db.columns(ctx, "cookies")
		if err != nil {
			return err
		}
		// From version 24 on a value starts with the hash of its domain.
		version := 0
		_ = db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key='version'`).Scan(&version)
		rows, err := db.QueryContext(ctx, `SELECT host_key, name, value, CAST(encrypted_value AS BLOB), path, expires_utc, `+
			pick(have, "0", "is_secure", "secure")+`, `+pick(have, "0", "is_httponly", "httponly")+`, `+pick(have, "-1", "samesite")+`, `+
			pick(have, "''", "top_frame_site_key")+` FROM cookies`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var open func([]byte) ([]byte, error)
		for rows.Next() {
			var c Cookie
			var secret []byte
			var expires, same int64
			var partition string
			if err := rows.Scan(&c.Domain, &c.Name, &c.Value, &secret, &c.Path, &expires, &c.Secure, &c.HTTPOnly, &same, &partition); err != nil {
				return err
			}
			if !Wanted(c.Domain, sites) {
				continue
			}
			if expires > 0 {
				c.Expires = time.Unix(expires/1e6-chromiumEpoch, 0)
			}
			if partition != "" || !c.Expires.IsZero() && !c.Expires.After(now) {
				r.Skipped++
				continue
			}
			c.SameSite = map[int64]string{0: "none", 1: "lax", 2: "strict"}[same]
			if len(secret) > 0 {
				if bytes.HasPrefix(secret, []byte("v20")) {
					r.Locked++
					continue
				}
				if open == nil { // only now, so that nobody is asked for nothing
					if open, err = sys.chromiumKey(ctx, s); err != nil {
						return err
					}
				}
				plain, err := open(secret)
				if err != nil {
					r.Locked++
					continue
				}
				if version >= 24 {
					hash := sha256.Sum256([]byte(c.Domain))
					if !bytes.HasPrefix(plain, hash[:]) {
						r.Skipped++
						continue
					}
					plain = plain[len(hash):]
				}
				c.Value = string(plain)
			}
			r.add(c, now)
		}
		return rows.Err()
	})
	return r, err
}

var errCipher = errors.New("the value does not decrypt")

// chromiumKey is how to open the values of s. On macOS the system asks the
// user for it.
func (sys System) chromiumKey(ctx context.Context, s Source) (func([]byte) ([]byte, error), error) {
	if sys.OS == "darwin" {
		password, err := sys.Password(ctx, s.service, s.account)
		if err != nil {
			return nil, err
		}
		key, err := pbkdf2.Key(sha1.New, password, []byte("saltysalt"), 1003, 16)
		if err != nil {
			return nil, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		return func(data []byte) ([]byte, error) {
			data, ok := bytes.CutPrefix(data, []byte("v10"))
			if !ok || len(data) == 0 || len(data)%aes.BlockSize != 0 {
				return nil, errCipher
			}
			out := make([]byte, len(data))
			cipher.NewCBCDecrypter(block, bytes.Repeat([]byte(" "), aes.BlockSize)).CryptBlocks(out, data)
			pad := int(out[len(out)-1])
			if pad == 0 || pad > aes.BlockSize || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
				return nil, errCipher
			}
			return out[:len(out)-pad], nil
		}, nil
	}
	data, err := os.ReadFile(filepath.Join(s.root, "Local State"))
	if err != nil {
		return nil, err
	}
	var state struct {
		Crypt struct {
			Key string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	wrapped, err := base64.StdEncoding.DecodeString(state.Crypt.Key)
	wrapped, ok := bytes.CutPrefix(wrapped, []byte("DPAPI"))
	if err != nil || !ok {
		return nil, ErrLocked
	}
	key, err := sys.Unprotect(wrapped)
	if err != nil {
		return nil, ErrDenied
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return func(data []byte) ([]byte, error) {
		data, ok := bytes.CutPrefix(data, []byte("v10"))
		if !ok {
			return sys.Unprotect(data) // from before there was a key
		}
		if len(data) < gcm.NonceSize() {
			return nil, errCipher
		}
		return gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	}, nil
}

func readFirefox(ctx context.Context, path string, sites []string, now time.Time) (Result, error) {
	var r Result
	err := withDatabase(ctx, path, func(db *database) error {
		have, err := db.columns(ctx, "moz_cookies")
		if err != nil {
			return err
		}
		rows, err := db.QueryContext(ctx, `SELECT host, name, value, path, expiry, isSecure, isHttpOnly, `+
			pick(have, "-1", "sameSite")+`, `+pick(have, "''", "originAttributes")+` FROM moz_cookies`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Cookie
			var expiry float64
			var same int64
			var origin string
			if err := rows.Scan(&c.Domain, &c.Name, &c.Value, &c.Path, &expiry, &c.Secure, &c.HTTPOnly, &same, &origin); err != nil {
				return err
			}
			if !Wanted(c.Domain, sites) {
				continue
			}
			if origin != "" { // a container's, or of a page inside another
				r.Skipped++
				continue
			}
			c.Expires = unixTime(expiry) // seconds, milliseconds of late
			c.SameSite = map[int64]string{0: "none", 1: "lax", 2: "strict"}[same]
			r.add(c, now)
		}
		return rows.Err()
	})
	return r, err
}
