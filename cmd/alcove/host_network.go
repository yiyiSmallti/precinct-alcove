package main

import "github.com/egoist/mygo"

// watchNetwork calls back when the computer is online again, wakes up or is
// unlocked: a connection may have spent its attempts meanwhile.
func watchNetwork(back func()) {
	mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		if st.Online {
			back()
		}
	})
	mygo.Power.OnResume(back)
	mygo.Power.OnUnlockScreen(back)
}
