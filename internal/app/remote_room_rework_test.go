package app

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// A window is a local device on a's mesh, as the desktop's own window is:
// what it is told arrives on the pipe, one JSON per notice.
type roomWindow struct {
	told chan string
}

func openRoomWindow(t *testing.T, a *App) *roomWindow {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	window, host := net.Pipe()
	t.Cleanup(func() { window.Close() })
	go a.Mesh.ServeLocal(ctx, host, mesh.TrustedPeer{DeviceID: "window", DeviceName: "本机窗口", ControllerOnly: true, Role: mesh.RoleFull})
	w := &roomWindow{told: make(chan string, 256)}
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
				close(w.told)
				return
			}
			if n.Method == mesh.NotifyStateChanged {
				w.told <- n.Params.Reason
			}
		}
	}()
	return w
}

// next waits for the next notice and returns its reason.
func (w *roomWindow) next(t *testing.T) string {
	t.Helper()
	select {
	case reason, ok := <-w.told:
		if !ok {
			t.Fatal("window closed")
		}
		return reason
	case <-time.After(5 * time.Second):
		t.Fatal("no remote.stateChanged")
		return ""
	}
}

// A reply the window itself started (SendRoom) ends with one more notice,
// sent after the room stopped replying, so a phone reading then sees
// replying=false. So for one that failed, and one that was stopped.
func TestRemoteRoomReplyEndIsToldAfterFinish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		how   func(t *testing.T, a *App, r bots.Room)
		posts int
	}{
		{"answered", func(t *testing.T, a *App, r bots.Room) {
			err := a.sendRoom(t.Context(), r.ID, "@写手 @审稿 你好", func(context.Context, bots.Bot, string, string) (string, error) {
				return "好", nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}, 3},
		{"failed", func(t *testing.T, a *App, r bots.Room) {
			// Failure is a posted line, not an error: the round went on.
			err := a.sendRoom(t.Context(), r.ID, "@写手 你好", func(context.Context, bots.Bot, string, string) (string, error) {
				return "", context.DeadlineExceeded
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}, 2},
		{"stopped", func(t *testing.T, a *App, r bots.Room) {
			done := make(chan error, 1)
			go func() {
				done <- a.sendRoom(context.Background(), r.ID, "@写手 @审稿 你好", func(ctx context.Context, _ bots.Bot, _, _ string) (string, error) {
					<-ctx.Done()
					return "", ctx.Err()
				}, nil)
			}()
			if !roomReplying(a, r.ID) {
				t.Fatal("reply did not begin")
			}
			if out, err := a.remoteRoomStop(mesh.RoomRequest{RoomID: r.ID}); err != nil || out.(map[string]any)["stopped"] != true {
				t.Fatalf("stop: %v %v", out, err)
			}
			if err := <-done; err == nil {
				t.Fatal("a stopped reply reported success")
			}
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, r := roomTestApp(t)
			w := openRoomWindow(t, a)
			tc.how(t, a, r)
			// Each post is a notice; the one after them all is the reply
			// ending. Read past the posts and take that one.
			var last string
			for range tc.posts + 1 {
				last = w.next(t)
			}
			if last != "rooms" {
				t.Fatalf("last notice %q", last)
			}
			if roomBusy(a, r.ID) {
				t.Fatal("told the reply ended while it still runs")
			}
			rows := roomRows(t, mustRoomList(t, a))
			if rows[0].Replying {
				t.Fatalf("list still says replying: %+v", rows[0])
			}
		})
	}
}

// Confirming names the point the phone showed. One that is not the waiting
// point now is refused, and nothing is confirmed.
func TestRemoteRoomConfirmNamesThePointShown(t *testing.T) {
	a, _, r := roomTestApp(t)
	first, err := a.AddRoomMilestone(r.ID, "初稿")
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.AddRoomMilestone(r.ID, "终稿")
	if err != nil {
		t.Fatal(err)
	}
	aID, bID := first.Milestones[0].ID, second.Milestones[1].ID
	if _, err := a.ReachRoomMilestone(r.ID, aID); err != nil {
		t.Fatal(err)
	}
	rows := roomRows(t, mustRoomList(t, a))
	if rows[0].WaitingPoint != "初稿" || rows[0].WaitingPointID != aID {
		t.Fatalf("waiting point not listed with its id: %+v", rows[0])
	}
	// The list leaves the id out when nothing waits.
	if _, err := a.ConfirmRoomMilestone(r.ID, aID); err != nil {
		t.Fatal(err)
	}
	if rows = roomRows(t, mustRoomList(t, a)); rows[0].WaitingPointID != "" {
		t.Fatalf("waiting point id written empty: %+v", rows[0])
	}
	// The phone showed A; by now B waits. Confirming A's id is refused and
	// B stays waiting.
	if _, err := a.ReachRoomMilestone(r.ID, bID); err != nil {
		t.Fatal(err)
	}
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID, MilestoneID: aID}); err == nil || !strings.Contains(err.Error(), "刷新") {
		t.Fatalf("confirmed a point that was not the one waiting: %v", err)
	}
	if room, _ := a.GetRoom(r.ID); room.Milestones[1].State != bots.MilestoneWaiting {
		t.Fatalf("B was confirmed from the phone: %+v", room.Milestones)
	}
	// The right id confirms it.
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID, MilestoneID: bID}); err != nil {
		t.Fatal(err)
	}
	if room, _ := a.GetRoom(r.ID); room.Milestones[1].State != bots.MilestoneDone {
		t.Fatalf("B not confirmed: %+v", room.Milestones)
	}
	// No id (a phone from before them) confirms the waiting one.
	if _, err := a.ReachRoomMilestone(r.ID, aID); err != nil {
		t.Fatal(err)
	}
	if _, err := roomPhone(a, mesh.RoleFull, mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID}); err != nil {
		t.Fatal(err)
	}
	if room, _ := a.GetRoom(r.ID); room.Milestones[0].State != bots.MilestoneDone {
		t.Fatalf("A not confirmed without an id: %+v", room.Milestones)
	}
}

// A room an organisation's bot is in is refused by every method a phone
// has, the ones that change as much as the ones that read.
func TestRemoteRoomOrgRoomRefusedEverywhere(t *testing.T) {
	a, _, r := roomTestApp(t)
	path := a.roomPath()
	var rooms []bots.Room
	if err := fsutil.ReadJSON(path, &rooms); err != nil {
		t.Fatal(err)
	}
	rooms[0].Members = append(rooms[0].Members, bots.Member{ID: "org:acme:code", Name: "编码"})
	if err := fsutil.WriteJSON(path, rooms, 0600); err != nil {
		t.Fatal(err)
	}
	if room, err := a.AddRoomMilestone(r.ID, "初稿"); err != nil {
		t.Fatal(err)
	} else if _, err = a.ReachRoomMilestone(r.ID, room.Milestones[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		req    any
	}{
		{mesh.MethodRoomList, nil},
		{mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: r.ID}},
		{mesh.MethodRoomSend, mesh.RoomSendRequest{RoomID: r.ID, ID: "z", Text: "hi"}},
		{mesh.MethodRoomStop, mesh.RoomRequest{RoomID: r.ID}},
		{mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: r.ID, Paused: true}},
		{mesh.MethodRoomSetPaused, mesh.RoomPausedRequest{RoomID: r.ID, Paused: false}},
		{mesh.MethodRoomConfirmPoint, mesh.RoomPointRequest{RoomID: r.ID}},
	} {
		out, err := roomPhone(a, mesh.RoleFull, tc.method, tc.req)
		if tc.method == mesh.MethodRoomList {
			if err != nil || len(roomRows(t, out)) != 0 {
				t.Fatalf("%s: the organisation's room was listed: %v %v", tc.method, out, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%s: the organisation's room was answered: %v", tc.method, out)
		}
	}
	// Nothing changed: not paused by the phone, the point still waits.
	room, _ := a.GetRoom(r.ID)
	if room.PausedByOwner || room.Milestones[0].State != bots.MilestoneWaiting {
		t.Fatalf("the organisation's room was changed: %+v", room)
	}
}

// What phones sent is remembered per desktop, not across them.
func TestRemoteRoomSentIDsArePerApp(t *testing.T) {
	a, _, _ := roomTestApp(t)
	a.roomsSent.once("k")
	if !a.roomsSent.spent("k") {
		t.Fatal("not remembered")
	}
	a2, _, _ := roomTestApp(t)
	if a2.roomsSent.spent("k") {
		t.Fatal("another desktop remembered it")
	}
	// Bounded, oldest forgotten first: "k" and the first few go.
	for i := range roomSentMax + 5 {
		a.roomsSent.once("id-" + strconv.Itoa(i))
	}
	if a.roomsSent.spent("k") || a.roomsSent.spent("id-0") || !a.roomsSent.spent("id-"+strconv.Itoa(roomSentMax+4)) {
		t.Fatalf("bounded memory kept the wrong ones")
	}
	a.roomsSent.mu.Lock()
	n := len(a.roomsSent.list)
	a.roomsSent.mu.Unlock()
	if n != roomSentMax {
		t.Fatalf("kept %d, want %d", n, roomSentMax)
	}
	// Given back, a key is a first send again.
	a.roomsSent.forget("id-" + strconv.Itoa(roomSentMax+4))
	if a.roomsSent.spent("id-"+strconv.Itoa(roomSentMax+4)) || !a.roomsSent.once("id-"+strconv.Itoa(roomSentMax+4)) || a.roomsSent.once("id-"+strconv.Itoa(roomSentMax+4)) {
		t.Fatal("a forgotten key was not a first send again")
	}
}

// roomHistoryPage is one answer's messages: bounded by count and by bytes,
// the newest always in, a huge one clipped with a note, and before counting
// every older message the desktop still keeps.
func TestRoomHistoryPageBounds(t *testing.T) {
	post := func(text string) bots.Post { return bots.Post{Sender: "我", Text: text} }
	// By count: the newest limit, the rest before them.
	posts := make([]bots.Post, 650)
	for i := range posts {
		posts[i] = post(strconv.Itoa(i))
	}
	out, before := roomHistoryPage(posts, 10)
	if len(out) != 10 || before != 640 || out[0].Text != "640" || out[9].Text != "649" {
		t.Fatalf("count: %d before %d first %q last %q", len(out), before, out[0].Text, out[9].Text)
	}
	// No limit is the default; above the most is the most.
	if out, before = roomHistoryPage(posts, 0); len(out) != roomHistoryDefault || before != 650-roomHistoryDefault {
		t.Fatalf("default: %d before %d", len(out), before)
	}
	if out, before = roomHistoryPage(posts, 10_000); len(out) != roomHistoryMost || before != 650-roomHistoryMost {
		t.Fatalf("most: %d before %d", len(out), before)
	}
	// Fewer than the limit: all, nothing before.
	if out, before = roomHistoryPage(posts[:3], 10); len(out) != 3 || before != 0 {
		t.Fatalf("few: %d before %d", len(out), before)
	}

	// By bytes: messages of 100 KiB. Five fit (500 KiB), the sixth does
	// not; before counts it and all older ones. Whole messages only.
	big := make([]bots.Post, 10)
	for i := range big {
		big[i] = post(strconv.Itoa(i) + strings.Repeat("长", (100<<10)/3))
	}
	out, before = roomHistoryPage(big, 0)
	size := 0
	for _, p := range out {
		size += len(p.Text)
	}
	if len(out) != 5 || before != 5 || size > roomHistoryMax || out[0].Text[:1] != "5" || out[4].Text[:1] != "9" {
		t.Fatalf("bytes: %d messages, %d before, %d bytes, first %q", len(out), before, size, out[0].Text[:1])
	}
	for _, p := range out {
		// Whole: its digit, then every 长 of the 100 KiB it was made of.
		if len(p.Text) != 1+3*((100<<10)/3) {
			t.Fatalf("a message was not whole: %d", len(p.Text))
		}
	}
	// The newest alone over the limit: given anyway, clipped to one
	// message's room with a note saying so. What fits beside it (here the
	// short older message) is given whole; before counts the rest.
	huge := []bots.Post{post("旧"), post("更早" + strings.Repeat("远", roomHistoryMax)), post("新" + strings.Repeat("巨", roomHistoryMax))}
	out, before = roomHistoryPage(huge, 0)
	newest := out[len(out)-1]
	if len(out) != 2 || before != 1 || out[0].Text != "旧" {
		t.Fatalf("huge newest: %d messages, %d before, first %q", len(out), before, out[0].Text)
	}
	if len(newest.Text) > roomPostClip+len(roomClipNote)+4 || !strings.HasSuffix(newest.Text, roomClipNote) || !strings.HasPrefix(newest.Text, "新") {
		t.Fatalf("huge newest not clipped with a note: %d bytes, suffix %v", len(newest.Text), strings.HasSuffix(newest.Text, roomClipNote))
	}
	// Clipped at a character boundary: the note follows whole characters.
	if r := []rune(newest.Text[:len(newest.Text)-len(roomClipNote)]); !utf8.ValidString(string(r)) {
		t.Fatal("clipped mid-character")
	}
	// A huge message that is not the newest is left out, not clipped, so
	// the page holds whole messages and the newest whole.
	out, before = roomHistoryPage([]bots.Post{post("巨" + strings.Repeat("大", roomHistoryMax)), post("新")}, 0)
	if len(out) != 1 || before != 1 || out[0].Text != "新" {
		t.Fatalf("huge older: %d messages, %d before, %q", len(out), before, out[0].Text)
	}
	// Nothing at all is an empty page, not nil.
	if out, before = roomHistoryPage(nil, 0); out == nil || len(out) != 0 || before != 0 {
		t.Fatalf("empty: %v %d", out, before)
	}
	// A failed reply and its time come through as they are.
	now := time.Unix(1, 0).UTC()
	out, _ = roomHistoryPage([]bots.Post{{Sender: "写手", Text: "回复失败：x", At: now, Failed: true}}, 0)
	if len(out) != 1 || !out[0].Failed || !out[0].At.Equal(now) || out[0].Sender != "写手" {
		t.Fatalf("fields: %+v", out)
	}
	// Over the wire, the page is under the limit.
	a, _, r := roomTestApp(t)
	for i := range big {
		big[i].At = now
	}
	r.Posts = big
	if err := a.storeRoom(r); err != nil {
		t.Fatal(err)
	}
	raw, err := roomPhone(a, mesh.RoleReadOnly, mesh.MethodRoomHistory, mesh.RoomRequest{RoomID: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(raw)
	if len(wire) > roomHistoryMax+64<<10 {
		t.Fatalf("answer is %d bytes", len(wire))
	}
}
