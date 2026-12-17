package connectors

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// tgFile is a document, or one size of a picture.
type tgFile struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
	MIME string `json:"mime_type"`
	Size int64  `json:"file_size"`
}

func (v tgMessage) files() []attachment {
	on := strconv.FormatInt(v.ID, 10)
	var out []attachment
	if n := len(v.Photo); n > 0 {
		big := slices.MaxFunc(v.Photo, func(a, b tgFile) int { return int(a.Size - b.Size) })
		out = append(out, attachment{Key: big.ID, Name: "图片-" + on + ".jpg", MIME: "image/jpeg", Size: big.Size, On: on})
	}
	if d := v.Document; d != nil {
		out = append(out, attachment{Key: d.ID, Name: d.Name, MIME: d.MIME, Size: d.Size, On: on})
	}
	for _, x := range []struct {
		name, mime string
		there      bool
	}{{"语音", "audio/ogg", v.Voice != nil}, {"音频", "audio/mpeg", v.Audio != nil}, {"视频", "video/mp4", v.Video != nil}, {"贴纸", "", v.Sticker != nil}} {
		if x.there {
			out = append(out, attachment{Name: x.name, MIME: x.mime, On: on})
		}
	}
	return append(out, v.more...)
}

// line is v as something said in the group.
func (v tgMessage) line() Line {
	text := v.Text + v.Caption
	for _, a := range v.files() {
		text += "［" + plainName(a.Name) + "］"
	}
	return Line{ID: strconv.FormatInt(v.ID, 10), Sender: strconv.FormatInt(v.From.ID, 10), Name: v.From.name(), Text: text, At: time.Unix(v.Date, 0)}
}

// tgAlbums puts pictures sent together, which come as a message each, on the
// one with the words: only that one calls the bot.
func tgAlbums(list []*tgMessage) {
	first := map[string]int{}
	for i, v := range list {
		if v == nil || v.Album == "" {
			continue
		}
		key := strconv.FormatInt(v.Chat.ID, 10) + "/" + v.Album
		at, ok := first[key]
		if !ok {
			first[key] = i
			continue
		}
		head := list[at]
		if head.Caption == "" {
			head.Caption, head.Reply = v.Caption, cmpReply(head.Reply, v.Reply)
		}
		head.more = append(head.more, v.files()...)
		list[i] = nil
	}
}

func cmpReply(a, b *tgMessage) *tgMessage {
	if a != nil {
		return a
	}
	return b
}

func (t *telegram) fetch(ctx context.Context, a attachment) ([]byte, error) {
	var file struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if err := t.call(ctx, 20*time.Second, "getFile", object{"file_id": a.Key}, &file); err != nil {
		if isKind(err, refused) {
			return nil, fail(refused, "Telegram 没有给出文件，可能超过 20 MB")
		}
		return nil, err
	}
	if file.Size > maxFileBytes {
		return nil, errTooBig
	}
	if file.Path == "" || strings.Contains(file.Path, "..") || path.IsAbs(file.Path) || strings.ContainsAny(file.Path, "?#") {
		return nil, malformed()
	}
	data, _, err := t.download(ctx, t.base+"/file/bot"+t.keys.Token+"/"+file.Path, "")
	return data, err
}

// tgPast remembers what was said in the groups lately, in memory only:
// Telegram does not tell a bot what it did not receive.
type tgPast struct {
	mu    sync.Mutex
	lines map[string][]Line
	at    map[string]time.Time
	all   map[string]bool // groups it hears everyone in
}

const tgGroups = 200

func (p *tgPast) add(group string, v Line, overheard bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lines == nil {
		p.lines, p.at, p.all = map[string][]Line{}, map[string]time.Time{}, map[string]bool{}
	}
	if r := []rune(v.Text); len(r) > maxLineRunes {
		v.Text = string(r[:maxLineRunes]) + "…"
	}
	list := append(p.lines[group], v)
	p.lines[group], p.at[group] = slices.Clone(list[max(0, len(list)-maxPast-1):]), time.Now()
	chat, _, _ := strings.Cut(group, "/")
	p.all[chat] = p.all[chat] || overheard
	trim(p.at, tgGroups, func(t time.Time) time.Time { return t })
	for k := range p.lines {
		if _, ok := p.at[k]; !ok {
			delete(p.lines, k)
		}
	}
}

func (t *telegram) past(_ context.Context, m message, _ int) ([]Line, string, error) {
	t.said.mu.Lock()
	defer t.said.mu.Unlock()
	note := ""
	if !t.self.All && !t.said.all[m.Chat] {
		note = "机器人开着隐私模式，只看得到叫它的消息。在 @BotFather 里用 /setprivacy 关掉，再把它重新拉进群。"
	}
	lines := t.said.lines[m.origin]
	// What came after m in the same batch is not before it.
	if i := slices.IndexFunc(lines, func(v Line) bool { return v.ID == m.ID }); i >= 0 {
		lines = lines[:i]
	}
	return slices.Clone(lines), note, nil
}
