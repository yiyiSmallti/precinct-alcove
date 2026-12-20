package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func (s *Shell) remoteAttachments(v *wsView, tk *taskView, input *string, text string, next func(string)) {
	rc := s.remote.activeClient
	if tk == nil && v.draftBot != "" {
		setDraft(input, text)
		s.notice = tx("请选择目标设备上的任务或终端接收附件")
		return
	}
	if !s.canAttach() || s.remote.uploading[input] {
		setDraft(input, text)
		s.notice = tx("暂时无法上传附件")
		return
	}
	if s.remote.uploading == nil {
		s.remote.uploading = map[*string]bool{}
	}
	s.remote.uploading[input] = true
	wasBusy := tk != nil && (tk.session.Running() || tk.starting)
	files := slices.Clone(composerAttach[input])
	ws, kind, bot := v.ws.ID, v.draftRuntime, v.draftBot
	s.notice = fmt.Sprintf(tx("正在向「%s」上传附件…"), s.remote.activeName)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var paths []string
		var err error
		for _, file := range files {
			var p string
			p, err = uploadAttachment(ctx, rc, file)
			if err != nil {
				break
			}
			paths = append(paths, p)
		}
		s.post(func() {
			delete(s.remote.uploading, input)
			if rc != s.remote.activeClient || s.views[ws] != v || tk != nil && v.tasks[tk.meta.ID] != tk ||
				tk == nil && (v.draftRuntime != kind || v.draftBot != bot) || !slices.Equal(composerAttach[input], files) || !s.canControlDesktop() {
				err = errors.New("设备、会话或附件已变更，请重新发送")
			}
			if err != nil {
				setDraft(input, text+*input)
				s.notice = tx("附件未发送：") + describe(err)
				return
			}
			s.notice = ""
			for _, p := range files {
				s.releaseImage(p)
			}
			delete(composerAttach, input)
			if strings.TrimSpace(text) == "" {
				text = "请看附件。"
			}
			full := text + "\n\n" + attachHead + "\n- " + strings.Join(paths, "\n- ")
			if tk != nil && wasBusy != (tk.session.Running() || tk.starting) {
				if wasBusy {
					s.send(v, tk, full)
				} else {
					s.followUpSend(v, tk, full, s.chatPrefs().SteerFollowUps)
				}
				return
			}
			next(full)
		})
	}()
}

// attachmentName is the file's name in a form every system can store: the
// other device may run Windows, whose names allow fewer characters.
func attachmentName(path string) string {
	name := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, filepath.Base(path))
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "附件"
	}
	return name
}

func uploadAttachment(ctx context.Context, rc *mesh.RemoteClient, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > mesh.MaxAttachmentSize {
		return "", fmt.Errorf("请选用不超过 %d MB 的普通文件", mesh.MaxAttachmentSize>>20)
	}
	req := mesh.AttachmentChunk{Name: attachmentName(path)}
	buf := make([]byte, mesh.AttachmentChunkSize)
	for {
		req.Data = buf[:min(int64(len(buf)), info.Size()-req.Offset)]
		if _, err := io.ReadFull(f, req.Data); err != nil {
			return "", err
		}
		req.Final = req.Offset+int64(len(req.Data)) == info.Size()
		var out mesh.AttachmentReceipt
		if err := rc.Call(ctx, mesh.MethodAttachmentChunk, req, &out); err != nil {
			return "", err
		}
		if req.Final {
			if out.Path == "" || strings.ContainsAny(out.Path, "\r\n") {
				return "", errors.New("无效的远端附件路径")
			}
			return out.Path, nil
		}
		if out.Token == "" {
			return "", errors.New("未取得上传凭据")
		}
		req.Name, req.Token = "", out.Token
		req.Offset += int64(len(req.Data))
	}
}
