package layers

// pidAlive: session layers do not run on Windows (ADR 0015 待拍板 3).
func pidAlive(string) bool { return true }
