package acp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type Block struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIME     string `json:"mimeType,omitempty"`
	Resource object `json:"resource,omitempty"`
}

type Tool struct {
	ToolCallID, Title, Kind, Status string
	RawInput, RawOutput             json.RawMessage
	Locations                       []struct{ Path string }
}
type Update struct {
	SessionUpdate, CurrentModeID, CurrentModelID string
	ConfigOptions                                []ConfigOption
	Tool
	Content json.RawMessage
	Entries []struct{ Content, Status, Priority string }
}

// replayed reports whether u is part of a conversation, as an agent plays
// one back, rather than the session's state.
func (u Update) replayed() bool {
	switch u.SessionUpdate {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		return true
	}
	return false
}

func (u Update) Text() string {
	var block Block
	if json.Unmarshal(u.Content, &block) == nil {
		return block.Text
	}
	var parts []struct {
		Type, Path, OldText, NewText string
		Content                      Block
	}
	var lines []string
	if json.Unmarshal(u.Content, &parts) == nil {
		for _, p := range parts {
			switch p.Type {
			case "content":
				lines = append(lines, p.Content.Text)
			case "diff":
				lines = append(lines, p.Path+"\n"+p.OldText+"\n→\n"+p.NewText)
			}
		}
	}
	if s := strings.Join(lines, "\n"); s != "" {
		return s
	}
	var str string
	if json.Unmarshal(u.RawOutput, &str) == nil {
		return str
	}
	return string(u.RawOutput)
}

// Blocks reads only explicitly attached regular files. Limit the aggregate
// payload before base64 expansion, including files growing during the read.
func (p PromptCapabilities) Blocks(text string, paths []string) ([]Block, error) {
	var out []Block
	if text != "" {
		out = append(out, Block{Type: "text", Text: text})
	}
	remaining := int64(24 << 20)
	for _, path := range paths {
		st, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() || st.Size() > remaining {
			return nil, errors.New("请选择总计不超过 24 MB 的普通文件")
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, remaining+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(b))
		if remaining < 0 {
			return nil, errors.New("附件过大")
		}
		mime := http.DetectContentType(b)
		switch {
		case p.Image && strings.HasPrefix(mime, "image/"):
			out = append(out, Block{Type: "image", Data: base64.StdEncoding.EncodeToString(b), MIME: mime})
		case p.Audio && strings.HasPrefix(mime, "audio/"):
			out = append(out, Block{Type: "audio", Data: base64.StdEncoding.EncodeToString(b), MIME: mime})
		case p.EmbeddedContext:
			name := filepath.ToSlash(path)
			if !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			uri := url.URL{Scheme: "file", Path: name}
			r := object{"uri": uri.String(), "mimeType": mime}
			if strings.HasPrefix(mime, "text/") && utf8.Valid(b) {
				r["text"] = string(b)
			} else {
				r["blob"] = base64.StdEncoding.EncodeToString(b)
			}
			out = append(out, Block{Type: "resource", Resource: r})
		default:
			return nil, fmt.Errorf("此 Agent 不支持附件 %s", filepath.Base(path))
		}
	}
	if len(out) == 0 {
		return nil, errors.New("消息为空")
	}
	return out, nil
}
