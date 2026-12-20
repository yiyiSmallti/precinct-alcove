package cookieimport

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func readSafari(library string, sites []string, now time.Time) (Result, error) {
	var data []byte
	var err error
	for _, path := range []string{
		filepath.Join(library, "Containers", "com.apple.Safari", "Data", "Library", "Cookies", "Cookies.binarycookies"),
		filepath.Join(library, "Cookies", "Cookies.binarycookies"),
	} {
		if data, err = os.ReadFile(path); err == nil || errors.Is(err, fs.ErrPermission) {
			break
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		return Result{}, ErrDiskAccess
	}
	if err != nil {
		return Result{}, readable(err)
	}
	return parseSafari(data, sites, now)
}

// safariEpoch is 2001 in seconds after 1970.
const safariEpoch = 978307200

// parseSafari reads a .binarycookies file: pages, each a list of cookies.
func parseSafari(data []byte, sites []string, now time.Time) (Result, error) {
	var r Result
	if len(data) < 8 || string(data[:4]) != "cook" {
		return r, ErrFormat
	}
	pages := int(binary.BigEndian.Uint32(data[4:]))
	if pages > (len(data)-8)/4 {
		return r, ErrFormat
	}
	at := 8 + 4*pages
	for i := range pages {
		size := int(binary.BigEndian.Uint32(data[8+4*i:]))
		if size > len(data)-at {
			return r, ErrFormat
		}
		page := data[at : at+size]
		at += size
		if len(page) < 8 {
			continue
		}
		count := int(binary.LittleEndian.Uint32(page[4:]))
		if count > (len(page)-8)/4 {
			return r, ErrFormat
		}
		for j := range count {
			start := int(binary.LittleEndian.Uint32(page[8+4*j:]))
			if start > len(page)-56 {
				r.Skipped++
				continue
			}
			c, ok := safariCookie(page[start:])
			if !ok {
				r.Skipped++
			} else if Wanted(c.Domain, sites) {
				r.add(c, now)
			}
		}
	}
	return r, nil
}

func safariCookie(b []byte) (c Cookie, ok bool) {
	u32 := func(at int) int { return int(binary.LittleEndian.Uint32(b[at:])) }
	size := u32(0)
	if size < 56 || size > len(b) {
		return c, false
	}
	b = b[:size]
	text := func(at int) string {
		from := u32(at)
		if from < 56 || from >= size {
			return ""
		}
		s, _, _ := strings.Cut(string(b[from:]), "\x00")
		return s
	}
	flags := u32(8)
	c = Cookie{Domain: text(16), Name: text(20), Path: text(24), Value: text(28), Secure: flags&1 != 0, HTTPOnly: flags&4 != 0}
	c.SameSite = []string{"none", "lax", "", "strict"}[flags>>3&3]
	if t := math.Float64frombits(binary.LittleEndian.Uint64(b[40:])); t > 0 {
		c.Expires = time.Unix(int64(min(t, 2e11))+safariEpoch, 0)
	}
	return c, true
}
