// Package vault owns Alcove's portable password-encrypted chat vault.
// No entry or unlock key is stored in the OS credential manager.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"golang.org/x/crypto/argon2"
)

// v1 = magic || 16-byte salt || GCM nonce || ciphertext || tag.
// The version fixes the KDF cost, never take it from untrusted input.
const magic = "AlcoveVault\x01"
const headerSize = len(magic) + 16
const maxFile = 8 << 20
const Idle = 15 * time.Minute

var (
	ErrLocked  = errors.New("保险库已锁定，请从聊天框的「＋」解锁")
	errOpen    = errors.New("主密码不正确或保险库文件已损坏")
	errChanged = errors.New("保险库已更改，请重新打开")
	errSave    = errors.New("无法保存保险库，请检查磁盘空间和权限")
	validName  = regexp.MustCompile(`^[\p{L}\p{N}_.-]{1,48}$`)
)

// Entry contains only the fields the local UI can inspect.
type Entry struct {
	Name, URL, Auth, User string
}

type record struct {
	Entry
	Workspace string
	Secret    []byte
}

type Store struct {
	path        string
	mu          sync.Mutex
	key, sealed []byte
	timer       *time.Timer
	expires     time.Time
	revision    uint64
}

func New(path string) *Store { return &Store{path: path} }

func (s *Store) Exists() bool {
	_, err := os.Stat(s.path)
	return !errors.Is(err, os.ErrNotExist)
}

func (s *Store) Lock() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lock()
}

func (s *Store) lock() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	clear(s.key)
	s.key, s.sealed = nil, nil
	s.revision++
}

func (s *Store) touch() {
	if s.timer != nil {
		s.timer.Stop()
	}
	s.expires = time.Now().Add(Idle)
	s.timer = time.AfterFunc(Idle, func() { s.Unlocked() })
}

func (s *Store) Unlocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unlocked()
}

func (s *Store) unlocked() bool {
	if s.key != nil && !time.Now().Before(s.expires) {
		s.lock()
	}
	return s.key != nil
}

func derive(password, salt []byte) []byte {
	// RFC 9106 section 4, second recommended Argon2id profile.
	return argon2.IDKey(password, salt, 3, 64*1024, 4, 32)
}

func aead(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	g, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return g
}

func (s *Store) Create(password []byte) error {
	if utf8.RuneCount(bytes.TrimSpace(password)) < 12 {
		return errors.New("主密码至少需要 12 个字符")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Exists() {
		return errChanged
	}
	header := make([]byte, headerSize)
	copy(header, magic)
	rand.Read(header[len(magic):])
	key := derive(password, header[len(magic):])
	data := aead(key).Seal(header, nil, []byte("[]"), header)
	// Exclusive creation must never overwrite an existing vault.
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		clear(key)
		return errSave
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		clear(key)
		os.Remove(s.path)
		return errSave
	}
	s.lock()
	s.key, s.sealed = key, data
	s.touch()
	return nil
}

func readFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errOpen
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil || len(data) > maxFile || len(data) < headerSize+28 || !bytes.HasPrefix(data, []byte(magic)) {
		return nil, errOpen
	}
	return data, nil
}

func (s *Store) Unlock(password []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lock()
	data, err := readFile(s.path)
	if err != nil {
		return err
	}
	key := derive(password, data[len(magic):headerSize])
	plain, err := aead(key).Open(nil, nil, data[headerSize:], data[:headerSize])
	if err != nil {
		clear(key)
		return errOpen
	}
	clear(plain)
	s.key, s.sealed = key, data
	s.touch()
	return nil
}

// Keep only ciphertext and a time-limited key between operations.
func (s *Store) records() ([]record, error) {
	if !s.unlocked() {
		return nil, ErrLocked
	}
	plain, err := aead(s.key).Open(nil, nil, s.sealed[headerSize:], s.sealed[:headerSize])
	if err != nil {
		return nil, errOpen
	}
	defer clear(plain)
	var rows []record
	if json.Unmarshal(plain, &rows) != nil {
		wipe(rows)
		return nil, errOpen
	}
	return rows, nil
}

func wipe(rows []record) {
	for _, r := range rows {
		clear(r.Secret)
	}
}

func (s *Store) write(rows []record) error {
	old, err := readFile(s.path)
	if err != nil || !bytes.Equal(old, s.sealed) {
		s.lock()
		return errChanged
	}
	plain, err := json.Marshal(rows)
	if err != nil {
		return errSave
	}
	defer clear(plain)
	header := s.sealed[:headerSize:headerSize]
	data := aead(s.key).Seal(header, nil, plain, header)
	if len(data) > maxFile {
		return errors.New("保险库已满")
	}
	if fsutil.WriteFile(s.path, data, 0600) != nil {
		return errSave
	}
	s.sealed = data
	s.revision++
	s.touch()
	return nil
}

func (s *Store) List(ws string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.records()
	if err != nil {
		return nil, err
	}
	defer wipe(rows)
	var out []Entry
	for _, r := range rows {
		if r.Workspace == ws {
			out = append(out, r.Entry)
		}
	}
	return out, nil
}

func find(rows []record, ws, name string) int {
	return slices.IndexFunc(rows, func(r record) bool { return r.Workspace == ws && r.Name == name })
}

// Save requires explicit replacement. Editing always requires a new value.
func (s *Store) Save(ws string, e Entry, secret []byte, replace bool) error {
	if ws == "" {
		return errors.New("缺少工作区")
	}
	if len(secret) == 0 || len(secret) > 16384 || bytes.ContainsAny(secret, "\r\n\x00") {
		return errors.New("请填写单行凭证，最多 16 KB")
	}
	if err := e.validate(); err != nil {
		return err
	}
	if e.Name == string(secret) {
		return errors.New("凭证名称不能与密钥或密码相同")
	}
	if strings.Contains(e.URL, string(secret)) {
		return errors.New("请勿在地址里填写凭证")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.records()
	if err != nil {
		return err
	}
	defer wipe(rows)
	i := find(rows, ws, e.Name)
	if i >= 0 && !replace {
		return errors.New("名称已存在，请选择更新或换个名称")
	}
	if i < 0 && replace {
		return errChanged
	}
	r := record{e, ws, bytes.Clone(secret)}
	defer clear(r.Secret)
	if i < 0 {
		rows = append(rows, r)
	} else {
		clear(rows[i].Secret)
		rows[i] = r
	}
	return s.write(rows)
}

func (s *Store) Delete(ws, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.records()
	if err != nil {
		return err
	}
	defer wipe(rows)
	i := find(rows, ws, name)
	if i < 0 {
		return errChanged
	}
	clear(rows[i].Secret)
	return s.write(slices.Delete(rows, i, i+1))
}

// Bind is only called by the local editor, never by a tool. Once bound,
// changing the destination requires entering a new credential.
func (s *Store) Bind(ws, name, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.records()
	if err != nil {
		return err
	}
	defer wipe(rows)
	i := find(rows, ws, name)
	if i < 0 || rows[i].URL != "" {
		return errChanged
	}
	if address == "" || strings.Contains(address, string(rows[i].Secret)) {
		return errors.New("请填写不含凭证的 HTTPS 地址")
	}
	rows[i].URL = address
	if err := rows[i].validate(); err != nil {
		return err
	}
	return s.write(rows)
}
