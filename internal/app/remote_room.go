package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Group chats for a paired phone (remote.room.*). A room is the owner's own:
// its members are the owner's managed bots and the built-in assistant, never
// an organisation's, so the organisation's data cannot reach a phone this
// way. A read-only phone sees the list and the messages and changes nothing.

// roomHistoryDefault is how many messages remote.room.history returns when
// the phone names no limit: enough to fill a screen a few times over.
const roomHistoryDefault = 100

// roomHistoryMost is the most messages one answer holds, however small.
const roomHistoryMost = 500

// roomLastClip bounds the one-line preview in remote.room.list.
const roomLastClip = 200

// roomHistoryMax is the most one history answer holds, in bytes: a
// hundred long replies would be several megabytes, more than a phone
// wants in one frame. The newest message always comes whole, or clipped
// to a single message's roomPostClip when it alone is over.
const roomHistoryMax = 512 << 10

// roomPostClip is how much of one message over the limit is shown.
const roomPostClip = 16 << 10

// roomClipNote ends a message that was cut for length.
const roomClipNote = "\n\n…（这条消息太长，已截断；完整内容请在电脑上查看）"

// roomSentMax bounds the message ids remembered, oldest forgotten first,
// so a message resent after a cut connection is not posted twice.
const roomSentMax = 500

var errRoomNotFound = errors.New("没有这个群聊")

// roomReply is the members' reply a phone's message starts: the group's
// own turn, which tests swap for one that answers without a runtime.
var roomReply = func(a *App, ctx context.Context, b bots.Bot, mode, input string) (string, error) {
	return a.groupReply(ctx, b, mode, input)
}

// roomSent remembers the message ids each phone sent, so that one sent
// again after the connection was cut goes in once. In memory only: a
// restart clears it, and a phone does not resend across a desktop restart.
type roomSent struct {
	mu   sync.Mutex
	seen map[string]bool
	list []string // oldest first
}

// once reports whether key is new for this device; a repeated one is a
// resend and must not post again.
func (r *roomSent) once(key string) bool {
	if key == "" {
		return true // nothing to remember it by
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	if r.seen[key] {
		return false
	}
	r.seen[key] = true
	r.list = append(r.list, key)
	if n := len(r.list) - roomSentMax; n > 0 {
		for _, gone := range r.list[:n] {
			delete(r.seen, gone)
		}
		r.list = append([]string(nil), r.list[n:]...)
	}
	return true
}

// spent reports whether key was already sent.
func (r *roomSent) spent(key string) bool {
	if key == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[key]
}

// forget gives a key back: the message it named was not posted, so a later
// try with the same id is that message's first post, not a resend.
func (r *roomSent) forget(key string) {
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.seen, key)
	if i := slices.Index(r.list, key); i >= 0 {
		r.list = slices.Delete(r.list, i, i+1)
	}
}

// roomSummary is a room as a phone shows it: name, members with their
// faces, the last message, whether a member is replying, the pause state
// and the card counts. It reads the board for the counts, so it is a
// little dearer than BotRooms alone.
func (a *App) roomSummary(r bots.Room) mesh.RoomSummary {
	out := mesh.RoomSummary{ID: r.ID, Name: r.Name, Goal: r.Goal, Paused: r.Paused, PauseReason: r.PauseReason}
	out.Members = make([]mesh.RoomMember, 0, len(r.Members))
	for _, m := range r.Members {
		out.Members = append(out.Members, a.roomMemberFace(m))
	}
	if n := len(r.Posts); n > 0 {
		p := r.Posts[n-1]
		out.Last = &mesh.RoomPost{Sender: p.Sender, Text: clipRoomText(oneLineRoom(p.Text), roomLastClip), At: p.At, Failed: p.Failed}
	}
	m := &a.bots.manager
	m.mu.Lock()
	out.Replying = m.running[r.ID]
	m.mu.Unlock()
	for _, ms := range r.Milestones {
		if ms.State == bots.MilestoneWaiting {
			out.WaitingPoint, out.WaitingPointID = ms.Title, ms.ID
			break
		}
	}
	for _, c := range a.roomCards(r.ID) {
		out.TotalCards++
		switch c.State {
		case board.Running, board.Planning:
			out.ActiveCards++
		case board.Queued:
			out.QueuedCards++
		case board.Done:
			out.DoneCards++
		}
	}
	return out
}

// roomMemberFace is a member with the picture the desktop draws for it:
// the avatar string a BotSummary carries, or "index" for the assistant.
// A picture the owner uploaded stays on the desktop; the phone draws its
// own face when the string is empty.
func (a *App) roomMemberFace(m bots.Member) mesh.RoomMember {
	out := mesh.RoomMember{ID: m.ID, Name: m.Name}
	if m.ID == bots.IndexID {
		out.Avatar = "index"
		return out
	}
	if b, err := a.Bots.Get(m.ID); err == nil {
		out.Avatar = b.Avatar
	}
	return out
}

// oneLineRoom folds a message to one line for a list row.
func oneLineRoom(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// roomHasOrgMember reports whether a room lists an organisation's bot. The
// desktop never puts one in a room; a file that says so is not shown.
func roomHasOrgMember(r bots.Room) bool {
	return slices.ContainsFunc(r.Members, func(m bots.Member) bool { return isOrgBot(m.ID) })
}

// remoteRoom is the room a phone asked for by id, or the refusal: unknown,
// or one an organisation's bot is in, which a phone never sees or changes.
func (a *App) remoteRoom(id string) (bots.Room, error) {
	r, ok, err := a.roomByID(id)
	if err != nil {
		return r, err
	}
	if !ok || roomHasOrgMember(r) {
		return bots.Room{}, errRoomNotFound
	}
	return r, nil
}

// checkRemoteRoom is remoteRoom for a call that needs only the refusal.
func (a *App) checkRemoteRoom(id string) error {
	_, err := a.remoteRoom(id)
	return err
}

// roomBusy reports whether a member of the room is replying now.
func roomBusy(a *App, id string) bool {
	m := &a.bots.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running[id]
}

func (a *App) remoteRoomList() (any, error) {
	rooms, err := a.BotRooms()
	if err != nil {
		return nil, err
	}
	out := mesh.RoomListResponse{Rooms: []mesh.RoomSummary{}}
	for _, r := range rooms {
		if roomHasOrgMember(r) {
			continue
		}
		out.Rooms = append(out.Rooms, a.roomSummary(r))
	}
	return out, nil
}

// roomHistoryPage is the newest messages of a room for one answer: at most
// limit of them (0: the default, at most roomHistoryMost) and together at
// most roomHistoryMax bytes. The newest is always given, alone if need be,
// and one too long on its own is cut with a note. before is how many older
// messages the desktop still keeps.
func roomHistoryPage(posts []bots.Post, limit int) (out []mesh.RoomPost, before int) {
	if limit <= 0 {
		limit = roomHistoryDefault
	}
	limit = min(limit, roomHistoryMost)
	if n := len(posts) - limit; n > 0 {
		before, posts = n, posts[n:]
	}
	out = make([]mesh.RoomPost, 0, len(posts))
	size := 0
	for i := len(posts) - 1; i >= 0; i-- {
		p := mesh.RoomPost{Sender: posts[i].Sender, Text: posts[i].Text, At: posts[i].At, Failed: posts[i].Failed}
		// The newest message goes in whatever its size, clipped when it
		// alone is over the limit; an older one is left out, not clipped,
		// so the page holds whole messages.
		if len(p.Text) > roomHistoryMax-roomPostClip {
			if i != len(posts)-1 || len(out) > 0 {
				before++
				continue
			}
			p.Text = clipRoomText(p.Text, roomPostClip) + roomClipNote
		}
		if size+len(p.Text) > roomHistoryMax && len(out) > 0 {
			before += i + 1
			break
		}
		size += len(p.Text)
		out = append(out, p)
	}
	slices.Reverse(out)
	return out, before
}

func (a *App) remoteRoomHistory(req mesh.RoomRequest) (any, error) {
	r, err := a.remoteRoom(req.RoomID)
	if err != nil {
		return nil, err
	}
	posts, before := roomHistoryPage(r.Posts, req.Limit)
	return mesh.RoomHistoryResponse{RoomID: r.ID, Room: a.roomSummary(r), Posts: posts, Before: before}, nil
}

// remoteRoomSend posts the owner's message and starts the members' reply,
// as the window's composer does. It answers once the owner's words are in
// the room (or could not be), so the phone knows whether the message went;
// the members answer on after that, and the phone reads them through
// remote.stateChanged. ID is the phone's, so a resend after a cut
// connection is the same message and not two.
func (a *App) remoteRoomSend(peer mesh.TrustedPeer, req mesh.RoomSendRequest) (any, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" || len(text) > 16384 {
		return nil, errCard("消息不能为空或超过 16 KiB")
	}
	r, ok, err := a.roomByID(req.RoomID)
	if err != nil {
		return nil, err
	}
	if !ok || roomHasOrgMember(r) {
		return nil, errRoomNotFound
	}
	if _, err := r.Recipients(text); err != nil {
		return nil, errCard("%v", err)
	}
	// A resend is a resend whatever is under way: the same id goes in
	// once. The refusals above spend no id, so a message the phone fixes
	// and sends again is that one's first post.
	key := onceKey(peer, "room:"+req.ID)
	if !a.roomsSent.once(key) {
		return map[string]any{"accepted": true, "again": true}, nil
	}
	// A reply under way refuses here, where the phone learns it. Nothing
	// was posted, so the id is given back for the next try.
	if roomBusy(a, r.ID) {
		a.roomsSent.forget(key)
		return nil, errCard("群成员正在回复，请稍后再发或先停止")
	}
	// The reply runs on its own, as from the window: it outlives the
	// request. The owner's words are its first post; the moment they are
	// in the room this answers, and the members go on answering.
	written := make(chan error, 1)
	id := r.ID
	go func() {
		err := a.sendRoom(context.Background(), id, text, func(ctx context.Context, b bots.Bot, mode, input string) (string, error) {
			return roomReply(a, ctx, b, mode, input)
		}, func(p bots.Post) {
			if p.Sender == "我" {
				written <- nil // the message went in; a member's trouble after is not its own
			}
		})
		if err != nil {
			// Either the words never went in, or a member then failed or
			// was stopped: only the first is the message not being sent.
			select {
			case <-written:
			default:
				written <- err
			}
		}
	}()
	// The answer waits for the words to be in the room, or to have failed.
	got := <-written
	if got != nil {
		a.roomsSent.forget(key) // not sent: the next try with this id is a first send
		a.pluginLog("host", "warn", "room message of "+id+": "+got.Error())
		return nil, errCard("%v", got)
	}
	return map[string]any{"accepted": true}, nil
}

// remoteRoomStop cancels the members' reply under way, as the window's
// stop button does: the members who have not answered yet do not.
func (a *App) remoteRoomStop(req mesh.RoomRequest) (any, error) {
	if err := a.checkRemoteRoom(req.RoomID); err != nil {
		return nil, err
	}
	m := &a.bots.manager
	m.mu.Lock()
	cancel := m.cancels[req.RoomID]
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return map[string]any{"ok": true, "stopped": cancel != nil}, nil
}

// remoteRoomSetPaused pauses or resumes the group by the owner: no new card
// is dispatched until resumed; cards already running finish their turn.
func (a *App) remoteRoomSetPaused(req mesh.RoomPausedRequest) (any, error) {
	if err := a.checkRemoteRoom(req.RoomID); err != nil {
		return nil, err
	}
	var room bots.Room
	var err error
	if req.Paused {
		room, err = a.PauseRoom(req.RoomID, "主人在手机上暂停了群")
	} else {
		room, err = a.ResumeRoom(req.RoomID)
	}
	if err != nil {
		return nil, err
	}
	a.broadcastStateChanged("rooms")
	return map[string]any{"ok": true, "paused": room.Paused, "pauseReason": room.PauseReason}, nil
}

// remoteRoomConfirm marks the waiting key point seen (看过了，继续) so the
// group goes on; the other pause causes stay as they were.
func (a *App) remoteRoomConfirm(req mesh.RoomPointRequest) (any, error) {
	r, err := a.remoteRoom(req.RoomID)
	if err != nil {
		return nil, err
	}
	// The phone confirms the point it showed. Without an id (a phone from
	// before them) the one waiting is confirmed; with one that is not the
	// waiting point now, the page is out of date and nothing is confirmed.
	id := req.MilestoneID
	var waiting bots.Milestone
	for _, ms := range r.Milestones {
		if ms.State == bots.MilestoneWaiting {
			waiting = ms
			break
		}
	}
	if waiting.ID == "" {
		return nil, errCard("群「%s」没有在等确认的关键节点", r.Name)
	}
	if id != "" && id != waiting.ID {
		return nil, errCard("群「%s」在等的是「%s」，不是你看到的那个，请刷新后再确认", r.Name, waiting.Title)
	}
	id = waiting.ID
	room, err := a.ConfirmRoomMilestone(r.ID, id)
	if err != nil {
		return nil, err
	}
	a.broadcastStateChanged("rooms")
	return map[string]any{"ok": true, "paused": room.Paused, "pauseReason": room.PauseReason}, nil
}
