package screen

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Clipboard reads this Mac's clipboard for the active viewer. Like
// SetClipboard it runs only when the viewer asks, and logs none of the text.
func (m *Manager) Clipboard(ctx context.Context, peerID string) (mesh.ScreenClipboard, error) {
	return m.ViewerClipboard(ctx, peerID, 0)
}

func (m *Manager) ViewerClipboard(ctx context.Context, peerID string, connID uint64) (mesh.ScreenClipboard, error) {
	rep, err := m.clipboardCmd(ctx, peerID, connID, map[string]any{"cmd": "clipboardGet"})
	if err != nil {
		return mesh.ScreenClipboard{}, err
	}
	if rep.Concealed {
		return mesh.ScreenClipboard{Concealed: true}, nil
	}
	out := mesh.ScreenClipboard{Text: rep.Text, Truncated: rep.Truncated}
	if n := mesh.MaxScreenClipboard; len(out.Text) > n {
		for n > 0 && !utf8.RuneStart(out.Text[n]) {
			n--
		}
		out.Text, out.Truncated = out.Text[:n], true
	}
	return out, nil
}

// SetClipboard puts the active viewer's text on this Mac's clipboard.
func (m *Manager) SetClipboard(ctx context.Context, peerID, text string) error {
	return m.SetViewerClipboard(ctx, peerID, 0, text)
}

func (m *Manager) SetViewerClipboard(ctx context.Context, peerID string, connID uint64, text string) error {
	if text == "" {
		return errors.New("没有可粘贴的文字")
	}
	if len(text) > mesh.MaxScreenClipboard {
		return errors.New("文字太长，一次最多 256 KB")
	}
	_, err := m.clipboardCmd(ctx, peerID, connID, map[string]any{"cmd": "clipboardSet", "text": strings.ToValidUTF8(text, "�")})
	return err
}

func (m *Manager) clipboardCmd(ctx context.Context, peerID string, connID uint64, cmd map[string]any) (helperReply, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return helperReply{}, err
	}
	m.mu.Lock()
	if !m.canControlLocked(peerID, connID) {
		m.mu.Unlock()
		return helperReply{}, errors.New("未在投屏中")
	}
	if !m.clipboard {
		m.mu.Unlock()
		return helperReply{}, errors.New("电脑端不支持剪贴板，请更新 Alcove")
	}
	m.clipboardID++
	id := m.clipboardID
	cmd["id"] = id
	m.drainRepliesLocked()
	ch := m.waitCh
	err := m.sendCmdLocked(cmd)
	m.mu.Unlock()
	if err != nil {
		return helperReply{}, errors.New("屏幕共享组件已退出，请重试")
	}
	for {
		rep, err := m.awaitReply(ctx, ch, "clipboard")
		if err != nil {
			return helperReply{}, err
		}
		if rep.Type == "clipboard" && rep.ID != id {
			continue // the late answer to one given up on
		}
		if rep.Error != "" {
			return helperReply{}, errors.New(rep.Error)
		}
		// The viewer may have changed while macOS asked about the read.
		m.mu.Lock()
		still := m.canControlLocked(peerID, connID)
		m.mu.Unlock()
		if !still {
			return helperReply{}, errors.New("未在投屏中")
		}
		return rep, nil
	}
}
