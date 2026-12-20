package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// keychain stands for the credential store a window keeps its key in.
type keychain map[string][]byte

func (k keychain) Set(n string, v []byte) error { k[n] = bytes.Clone(v); return nil }
func (k keychain) Delete(n string) error        { delete(k, n); return nil }
func (k keychain) Get(n string) ([]byte, error) {
	if v, ok := k[n]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}

// A service on a data directory it cannot start on would be restarted for
// ever: the installation is refused instead.
func TestServiceDataPreflight(t *testing.T) {
	data := t.TempDir()
	l := paths.Layout{Root: data}
	if err := checkServiceData(data, false); err != nil {
		t.Fatal("fresh directory", err)
	}
	unlock, err := lockHost(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, installed := range []bool{false, true} { // an open window
		if err = checkServiceData(data, installed); err == nil || !strings.Contains(err.Error(), "ALCOVE_DATA_DIR") {
			t.Fatal("directory in use", installed, err)
		}
	}
	unlock()

	id, err := identity.LoadOrCreate(l.Identity())
	if err != nil {
		t.Fatal(err)
	}
	if err = checkServiceData(data, false); err != nil {
		t.Fatal("identity without a key", err)
	}
	if _, err = id.EnsureKey(l.Identity(), l.DeviceKey(), keychain{}); err != nil {
		t.Fatal(err)
	}
	if err = checkServiceData(data, false); err == nil || !strings.Contains(err.Error(), "钥匙串") {
		t.Fatal("key in the keychain", err)
	}

	// The data of an earlier host is fine.
	l = paths.Layout{Root: t.TempDir()}
	if id, err = identity.LoadOrCreate(l.Identity()); err != nil {
		t.Fatal(err)
	}
	if _, err = id.EnsureKey(l.Identity(), l.DeviceKey(), hostSecrets(l)); err != nil {
		t.Fatal(err)
	}
	if err = checkServiceData(l.Root, false); err != nil {
		t.Fatal("data of a host", err)
	}
}

func TestAwaitHostReportsFailure(t *testing.T) {
	data := t.TempDir()
	err := awaitHost(context.Background(), data, 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), paths.Layout{Root: data}.Logs()) {
		t.Fatal(err)
	}
}
