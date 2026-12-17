package shell

// postLocalWindow queues fn, which brings this device's state up to date,
// for the UI thread. What it read may arrive after the window went over to
// another device (the read itself takes a while): it then goes to the state
// kept for coming back, and the device shown keeps its own.
func (s *Shell) postLocalWindow(fn func()) {
	s.post(func() { s.withLocalWindow(fn) })
}

// withLocalWindow runs fn with all that a device switch puts aside back in
// its place, not only the maps withLocalState swaps: to fn the window shows
// this device. Caller must hold s.mu.
func (s *Shell) withLocalWindow(fn func()) {
	loc := s.remote.local
	if !s.isRemote() || loc == nil {
		fn()
		return
	}
	swap := func() {
		s.page, loc.page = loc.page, s.page
		s.curWS, loc.curWS = loc.curWS, s.curWS
		s.curProj, loc.curProj = loc.curProj, s.curProj
		s.scratchID, loc.scratchID = loc.scratchID, s.scratchID
		s.workspaces, loc.workspaces = loc.workspaces, s.workspaces
		s.views, loc.views = loc.views, s.views
		s.byRuntime, loc.byRuntime = loc.byRuntime, s.byRuntime
		s.index, loc.index = loc.index, s.index
		s.creds, loc.creds = loc.creds, s.creds
		s.availRuntimes, loc.availRuntimes = loc.availRuntimes, s.availRuntimes
		s.soul, loc.soul = loc.soul, s.soul
		s.settings, loc.settings = loc.settings, s.settings
		s.plugins, loc.installed = loc.installed, s.plugins
		s.sidecars, loc.sidecars = loc.sidecars, s.sidecars
	}
	device := s.remote.activeID
	swap()
	s.remote.activeID, s.remote.local = "", nil
	defer func() {
		s.remote.activeID, s.remote.local = device, loc
		swap()
	}()
	fn()
}
