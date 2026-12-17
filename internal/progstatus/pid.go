package progstatus

// PID is zero while the terminal is still waiting for its first size.
func (c *Conn) PID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.p == nil || c.closed {
		return 0
	}
	return c.p.Pid()
}
