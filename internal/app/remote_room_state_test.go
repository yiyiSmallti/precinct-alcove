package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestRemoteRoomPauseResumeConfirm(t *testing.T) {
	a, _, r := roomTestApp(t)
	// Pause from the phone: the list says so and why.
	out, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: r.ID, Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["paused"] != true {
		t.Fatal(out)
	}
	rows := roomRows(t, mustRoomList(t, a))
	if !rows[0].Paused || rows[0].PauseReason == "" {
		t.Fatalf("pause not listed: %+v", rows[0])
	}
	// Resume: gone.
	if out, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: r.ID, Paused: false}); err != nil || out.(map[string]any)["paused"] != false {
		t.Fatal(out, err)
	}
	if rows = roomRows(t, mustRoomList(t, a)); rows[0].Paused {
		t.Fatalf("resumed but still paused: %+v", rows[0])
	}

	// A key point reached by a member waits for the owner; the phone sees
	// it, confirms it, and the group goes on.
	room, err := a.AddRoomMilestone(r.ID, "初稿")
	if err != nil {
		t.Fatal(err)
	}
	if room, err = a.ReachRoomMilestone(r.ID, room.Milestones[0].ID); err != nil {
		t.Fatal(err)
	}
	rows = roomRows(t, mustRoomList(t, a))
	if !rows[0].Paused || rows[0].WaitingPoint != "初稿" || !strings.Contains(rows[0].PauseReason, "初稿") {
		t.Fatalf("waiting point not listed: %+v", rows[0])
	}
	out, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["paused"] != false {
		t.Fatal(out)
	}
	if rows = roomRows(t, mustRoomList(t, a)); rows[0].Paused || rows[0].WaitingPoint != "" {
		t.Fatalf("confirmed but still paused: %+v", rows[0])
	}
	// By id too, and once it is done there is nothing to confirm.
	room, _ = a.AddRoomMilestone(r.ID, "终稿")
	a.ReachRoomMilestone(r.ID, room.Milestones[1].ID)
	if _, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID, MilestoneID: room.Milestones[1].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID, MilestoneID: "ms-nope"}); err == nil {
		t.Fatal("confirmed a point that is not there")
	}
}

func mustRoomList(t *testing.T, a *App) any {
	t.Helper()
	out, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomList, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRemoteRoomStop(t *testing.T) {
	a, _, r := roomTestApp(t)
	// Two members; the first answers at once, the second waits.
	asked := roomTurn(t, a, func(b bots.Bot) string {
		if b.SoulName == "写手" {
			return "先到"
		}
		return "" // 审稿 waits until stopped
	})
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "m", Text: "@写手 @审稿 都说说"}); err != nil {
		t.Fatal(err)
	}
	// The list says a member is replying.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && asked.get() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if rows := roomRows(t, mustRoomList(t, a)); !rows[0].Replying {
		t.Fatalf("not replying: %+v", rows[0])
	}
	out, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomStop, mesh.RoomRequest{RoomID: r.ID})
	if err != nil || out.(map[string]any)["stopped"] != true {
		t.Fatal(out, err)
	}
	// The one who had not answered does not; the two committed stay.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rooms, _ := a.BotRooms()
		if len(rooms[0].Posts) == 2 && !roomRows(t, mustRoomList(t, a))[0].Replying {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	rooms, _ := a.BotRooms()
	if len(rooms[0].Posts) != 2 || rooms[0].Posts[1].Text != "先到" {
		t.Fatalf("after stop: %+v", rooms[0].Posts)
	}
	// Stopping when nothing runs is fine and says nothing was stopped.
	if out, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomStop, mesh.RoomRequest{RoomID: r.ID}); err != nil || out.(map[string]any)["stopped"] != false {
		t.Fatal(out, err)
	}
}

func TestRemoteRoomOlderPhoneAndOrgData(t *testing.T) {
	a, _, r := roomTestApp(t)
	out, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomList, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(out)
	// The fields a phone written before this release reads are there under
	// their own names, and every optional one is left out when empty.
	var plain struct {
		Rooms []map[string]json.RawMessage `json:"rooms"`
	}
	if err := json.Unmarshal(body, &plain); err != nil || len(plain.Rooms) != 1 {
		t.Fatalf("%s %v", body, err)
	}
	for _, key := range []string{"id", "name", "members"} {
		if _, ok := plain.Rooms[0][key]; !ok {
			t.Fatalf("%s missing: %s", key, body)
		}
	}
	for _, key := range []string{"last", "replying", "paused", "pauseReason", "waitingPoint", "goal"} {
		if _, ok := plain.Rooms[0][key]; ok {
			t.Fatalf("%s written empty: %s", key, body)
		}
	}

	// An organisation's bot in a room (a file that says so) keeps that room
	// off the phone, on every method.
	path := filepath.Join(a.Layout.Root, "contacts", "rooms.json")
	var rooms []bots.Room
	if err := fsutil.ReadJSON(path, &rooms); err != nil {
		t.Fatal(err)
	}
	rooms[0].Members = append(rooms[0].Members, bots.Member{ID: "org:acme:code", Name: "编码"})
	if err := os.WriteFile(path, mustJSON(rooms), 0600); err != nil {
		t.Fatal(err)
	}
	if rows := roomRows(t, mustRoomList(t, a)); len(rows) != 0 {
		t.Fatalf("organisation's room listed: %+v", rows)
	}
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: r.ID}); err == nil {
		t.Fatal("organisation's room read")
	}
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "z", Text: "hi"}); err == nil {
		t.Fatal("organisation's room written")
	}
}

// A room's changes made on the desktop are told to a connected device, so
// it reads the rooms again, as it does for the other state. The test's
// window is the same local session the real window uses.
func TestRemoteRoomStateChanged(t *testing.T) {
	a, _, r := roomTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	window, host := net.Pipe()
	defer window.Close()
	go a.Mesh.ServeLocal(ctx, host, mesh.TrustedPeer{DeviceID: "window", DeviceName: "本机窗口", ControllerOnly: true, Role: mesh.RoleFull})
	told := make(chan string, 64)
	go func() {
		dec := json.NewDecoder(window)
		for {
			var n struct {
				Method string `json:"method"`
				Params struct {
					Reason string `json:"reason"`
				} `json:"params"`
			}
			if dec.Decode(&n) != nil {
				close(told)
				return
			}
			if n.Method == mesh.NotifyStateChanged {
				told <- n.Params.Reason
			}
		}
	}()
	await := func(want string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case reason, ok := <-told:
				if !ok {
					t.Fatal("window closed")
				}
				if reason == want {
					return
				}
			case <-deadline:
				t.Fatalf("no remote.stateChanged %q", want)
			}
		}
	}
	roomTurn(t, a, func(bots.Bot) string { return "好" })
	if _, err := a.PauseRoom(r.ID, "歇一下"); err != nil {
		t.Fatal(err)
	}
	await("rooms")
	if _, err := a.ResumeRoom(r.ID); err != nil {
		t.Fatal(err)
	}
	await("rooms")
	// Each message committed on the desktop (the owner's, then a member's)
	// is one more notice, and so is the reply ending.
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "m", Text: "@写手 @审稿 你好"}); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		await("rooms") // 我, 写手, 审稿, and the reply ending
	}
	// A phone's own pause is told too.
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: r.ID, Paused: true}); err != nil {
		t.Fatal(err)
	}
	await("rooms")
}
