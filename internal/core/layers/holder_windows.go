package layers

// ownerGone: session layers do not run on Windows (ADR 0015 待拍板 3).
func ownerGone(string, string) bool { return false }
