package hostipc

// PeerParentPID returns the OS-reported parent of a connected shared client.
// Hello.PID is supplied by the caller and must never be used for authorization.
// Unknown, unsupported and disconnected clients return zero.
func (s *Server) PeerParentPID(att *Attachment) int {
	s.mu.Lock()
	h := s.shared[att]
	s.mu.Unlock()
	if h == nil {
		return 0
	}
	return peerParentPID(h.nc)
}
