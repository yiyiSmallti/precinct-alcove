package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// roomPhone is a phone calling remote.room.* on a, as HandleRemoteRequest
// serves it: the role check and the parameter parsing included.
func roomPhone(a *App, role, method string, req any) (any, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{DeviceID: "phone", Role: role}, method, raw)
}

func roomRows(t *testing.T, out any) []mesh.RoomSummary {
	t.Helper()
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var list mesh.RoomListResponse
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	return list.Rooms
}

// roomTestApp is a desktop with two managed bots and a room of them.
func roomTestApp(t *testing.T) (*App, []bots.Bot, bots.Room) {
	t.Helper()
	a, list := manageApp(t, "写手", "审稿")
	r, err := a.CreateRoom("评审组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	return a, list, r
}

// askedCount is how many members a test's reply was asked of, read while
// the reply runs on its own goroutine.
type askedCount struct {
	mu sync.Mutex
	n  int
}

func (c *askedCount) add() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *askedCount) get() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// roomTurn swaps the members' reply for one that answers at once, so no
// runtime is needed. The swap is undone only once every reply it started has
// ended, so none runs on into the next test.
func roomTurn(t *testing.T, a *App, answer func(bot bots.Bot) string) *askedCount {
	t.Helper()
	asked := &askedCount{}
	old := roomReply
	roomReply = func(_ *App, ctx context.Context, b bots.Bot, _, _ string) (string, error) {
		asked.add()
		if s := answer(b); s != "" {
			return s, nil
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	t.Cleanup(func() {
		if !waitForRooms(t, a) {
			return
		}
		roomReply = old
	})
	return asked
}

// waitForRooms blocks until no room of a is replying, so a test's background
// sends are done before it (or its cleanup) goes on.
func waitForRooms(t *testing.T, a *App) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if roomsIdle(a) {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("a room is still replying")
	return false
}

func roomsIdle(a *App) bool {
	m := &a.bots.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.running) == 0
}

func TestRemoteRoomListAndHistory(t *testing.T) {
	a, list, r := roomTestApp(t)
	roomTurn(t, a, func(b bots.Bot) string { return "收到，" + b.SoulName })
	// Three messages through the real path: the owner's, naming both
	// members, and their two replies. (Unnamed, the first member answers
	// alone, as on the desktop.)
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "m1", Text: "@写手 @审稿 大家好"}); err != nil {
		t.Fatal(err)
	}
	// The reply has truly ended (not merely written its last post) before
	// the list is read: the last broadcast comes after finish.
	if !waitForRooms(t, a) {
		t.Fatal("reply did not end")
	}
	rooms, _ := a.BotRooms()
	if len(rooms) != 1 || len(rooms[0].Posts) != 3 {
		t.Fatalf("posts: %+v", rooms)
	}

	// The list: one room, its members with faces, the last message, and not
	// replying any more. Read-only may read it.
	for _, role := range []string{mesh.RoleFull, mesh.RoleReadOnly} {
		out, err := roomPhone(a, role, mesh.MethodRoomList, nil)
		if err != nil {
			t.Fatal(role, err)
		}
		rows := roomRows(t, out)
		if len(rows) != 1 || rows[0].ID != r.ID || rows[0].Name != "评审组" || len(rows[0].Members) != 2 {
			t.Fatalf("%s: %+v", role, rows)
		}
		if rows[0].Replying || rows[0].Last == nil || rows[0].Last.Sender != "审稿" || rows[0].Last.Text != "收到，审稿" {
			t.Fatalf("%s: last/replying: %+v", role, rows[0])
		}
		if rows[0].Members[0].Name != "写手" || rows[0].Members[0].ID != list[0].ID {
			t.Fatalf("%s: members: %+v", role, rows[0].Members)
		}
		body, _ := json.Marshal(rows[0])
		for _, gone := range []string{`"totalCards":0`, `"activeCards":0`, `"waitingPoint":""`, `"before"`} {
			if strings.Contains(string(body), gone) {
				t.Fatalf("%s: %s written: %s", role, gone, body)
			}
		}
	}

	// History: every message, oldest first, with the room header.
	out, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(out)
	var hist mesh.RoomHistoryResponse
	if err := json.Unmarshal(body, &hist); err != nil {
		t.Fatal(err)
	}
	if hist.RoomID != r.ID || hist.Room.Name != "评审组" || len(hist.Posts) != 3 || hist.Posts[0].Sender != "我" || hist.Posts[0].Text != "@写手 @审稿 大家好" || hist.Posts[2].Sender != "审稿" {
		t.Fatalf("history: %s", body)
	}
	if hist.Before != 0 || hist.Posts[0].At.IsZero() {
		t.Fatalf("history fields: %s", body)
	}

	// An unknown room is refused clearly, on every method.
	for _, tc := range []struct {
		method string
		req    any
	}{
		{mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: "nope"}},
		{mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: "nope", ID: "x", Text: "hi"}},
		{mesh.MethodRoomStop, mesh.RoomRequest{RoomID: "nope"}},
		{mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: "nope", Paused: true}},
		{mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: "nope"}},
	} {
		if _, err := roomPhone(a, mesh.RoleFull, tc.method, tc.req); err == nil || !strings.Contains(err.Error(), "没有这个群聊") {
			t.Fatalf("%s: unknown room: %v", tc.method, err)
		}
	}
}

func TestRemoteRoomHistoryLimit(t *testing.T) {
	a, list, r := roomTestApp(t)
	// Forty messages on disk, as the window would have left them.
	var posts []bots.Post
	for i := range 40 {
		posts = append(posts, bots.Post{Sender: "我", Text: "第" + strings.Repeat("字", i+1), At: a.now().Add(time.Duration(i) * time.Second)})
	}
	r.Posts = posts
	if err := a.storeRoom(r); err != nil {
		t.Fatal(err)
	}
	read := func(limit int) mesh.RoomHistoryResponse {
		out, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: r.ID, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(out)
		var h mesh.RoomHistoryResponse
		if err := json.Unmarshal(body, &h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	// No limit: the newest 100, so all forty, and nothing before them.
	if h := read(0); len(h.Posts) != 40 || h.Before != 0 {
		t.Fatalf("default: %d before %d", len(h.Posts), h.Before)
	}
	// Ten: the newest ten, oldest first, and how many are before them.
	h := read(10)
	if len(h.Posts) != 10 || h.Before != 30 || h.Posts[0].Text != "第"+strings.Repeat("字", 31) || h.Posts[9].Text != "第"+strings.Repeat("字", 40) {
		t.Fatalf("ten: %d before %d first %q last %q", len(h.Posts), h.Before, h.Posts[0].Text, h.Posts[len(h.Posts)-1].Text)
	}
	// A limit above the most is the most.
	if h := read(1000); len(h.Posts) != 40 || h.Before != 0 {
		t.Fatalf("max: %d before %d", len(h.Posts), h.Before)
	}
	// An empty room answers an empty list, not null.
	empty, err := a.CreateRoom("空组", []string{bots.IndexID, list[0].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: empty.ID})
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := json.Marshal(out); !strings.Contains(string(body), `"posts":[]`) {
		t.Fatalf("empty room: %s", body)
	}
}

func TestRemoteRoomSendOnce(t *testing.T) {
	a, _, r := roomTestApp(t)
	roomTurn(t, a, func(bots.Bot) string { return "好" })
	// The same id twice, as after a cut connection: one message, one reply.
	// The first answers only once the words are in the room.
	req := mesh.RoomSendRequest{RoomID: r.ID, ID: "same", Text: "@写手 @审稿 只发一次"}
	for range 2 {
		out, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, req)
		if err != nil {
			t.Fatal(err)
		}
		if out.(map[string]any)["accepted"] != true {
			t.Fatal(out)
		}
	}
	if !waitForRooms(t, a) {
		t.Fatal("reply did not end")
	}
	rooms, _ := a.BotRooms()
	posts := rooms[0].Posts
	if len(posts) != 3 || posts[0].Text != "@写手 @审稿 只发一次" {
		t.Fatalf("posted twice or not at all: %+v", posts)
	}
	// A different message while the members are still replying is refused,
	// as the window is, and the phone is told so at once; its id is not
	// spent, so the same message goes in once the reply has ended.
	a2, _, r2 := roomTestApp(t)
	gate := make(chan struct{})
	roomTurn(t, a2, func(bots.Bot) string { <-gate; return "好" })
	if _, err := roomPhone(a2, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r2.ID, ID: "a", Text: "一"}); err != nil {
		t.Fatal(err)
	}
	if !roomReplying(a2, r2.ID) {
		t.Fatal("the first message's reply is not under way")
	}
	// Resending the message being replied to is a resend, not a refusal.
	if out, err := roomPhone(a2, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r2.ID, ID: "a", Text: "一"}); err != nil || out.(map[string]any)["again"] != true {
		t.Fatalf("a resend during the reply: %v %v", out, err)
	}
	if _, err := roomPhone(a2, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r2.ID, ID: "b", Text: "二"}); err == nil || !strings.Contains(err.Error(), "正在回复") {
		t.Fatalf("sent during a reply: %v", err)
	}
	close(gate)
	if !waitForRooms(t, a2) {
		t.Fatal("reply did not end")
	}
	if _, err := roomPhone(a2, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r2.ID, ID: "b", Text: "二"}); err != nil {
		t.Fatal("the refused message's id was spent:", err)
	}
	if !waitForRooms(t, a2) {
		t.Fatal("reply did not end")
	}
	rooms, _ = a2.BotRooms()
	if posts = rooms[0].Posts; len(posts) != 4 || posts[2].Text != "二" {
		t.Fatalf("after the reply: %+v", posts)
	}
}

// roomReplying waits until a member of the room is replying (the send
// returned, so the reply has begun) and reports whether one was seen.
func roomReplying(a *App, id string) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m := &a.bots.manager
		m.mu.Lock()
		busy := m.running[id]
		m.mu.Unlock()
		if busy {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A message the desktop could not write into the room is refused with the
// reason, and its id is given back, so the phone's next try with it is a
// first send and not taken for a resend. One that did go in keeps its id
// spent, whether a member then failed or the reply was stopped.
func TestRemoteRoomSendOnceGivesBackUnsentID(t *testing.T) {
	a, _, r := roomTestApp(t)
	// The words go in, a member is then stopped: the message was sent, so
	// the send answered well and its id stays spent.
	roomTurn(t, a, func(bots.Bot) string { return "" }) // every member waits, then is stopped
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "stopped", Text: "@写手 你好"}); err != nil {
		t.Fatal(err)
	}
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomStop, mesh.RoomRequest{RoomID: r.ID}); err != nil {
		t.Fatal(err)
	}
	if !waitForRooms(t, a) {
		t.Fatal("reply did not end")
	}
	if out, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "stopped", Text: "@写手 你好"}); err != nil || out.(map[string]any)["again"] != true {
		t.Fatalf("a message that went in had its id given back: %v %v", out, err)
	}

	// The desktop cannot read the room: the phone is told the reason at
	// once (not "accepted"), and no id is spent, so the same message goes
	// in as a first send once the room can be read again.
	path := filepath.Join(a.Layout.Root, "contacts", "rooms.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "lost", Text: "再见"})
	if err == nil {
		t.Fatal("an unreadable room was accepted")
	}
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	roomTurn(t, a, func(bots.Bot) string { return "好" })
	out, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "lost", Text: "再见"})
	if err != nil || out.(map[string]any)["again"] == true {
		t.Fatalf("a refused message's id was spent: %v %v", out, err)
	}
	if !waitForRooms(t, a) {
		t.Fatal("reply did not end")
	}
	// 你好 (its reply was stopped, so it has none), 再见, and 写手's answer.
	rooms, _ := a.BotRooms()
	if posts := rooms[0].Posts; len(posts) != 3 || posts[1].Text != "再见" || posts[2].Sender != "写手" {
		t.Fatalf("the refused id did not go in as a first send: %+v", posts)
	}
}
