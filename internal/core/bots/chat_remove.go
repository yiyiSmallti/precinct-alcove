package bots

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// RemoveContact detaches the local chat (also the outgoing queue) before
// the ID can be reused. Keep the archive outside the bot's own directory:
// an imported bot must never be able to read its predecessor's history.
func (c *Chats) RemoveContact(home, id string, wipe bool, remove func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	path, err := c.path(home, id)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return remove()
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("助手的聊天记录不是普通文件")
	}
	archive := filepath.Join(filepath.Dir(path), ".removed-"+id+"-"+time.Now().UTC().Format("20060102T150405.000000000")+".json")
	if err := os.Rename(path, archive); err != nil {
		return err
	}
	if err := remove(); err != nil {
		return errors.Join(err, os.Rename(archive, path))
	}
	if wipe {
		return os.Remove(archive)
	}
	return nil
}
