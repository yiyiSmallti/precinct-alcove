package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Nobody but a full-access viewer reaches the clipboard, and a bad request's
// error quotes none of the text. No helper is started.
func TestScreenClipboardAccess(t *testing.T) {
	a := desktopTestApp(t)
	for _, method := range []string{mesh.MethodScreenWindows, mesh.MethodScreenFocus, mesh.MethodScreenClipboardGet, mesh.MethodScreenClipboardSet} {
		for _, role := range []string{mesh.RoleReadOnly, mesh.RoleFull} {
			if out, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{DeviceID: "phone", Role: role}, method, json.RawMessage(`{"text":"x"}`)); err == nil {
				t.Fatal(role, method, out)
			}
		}
	}
	_, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{DeviceID: "phone", Role: mesh.RoleFull}, mesh.MethodScreenClipboardSet, json.RawMessage(`{"text":"secret`))
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}
