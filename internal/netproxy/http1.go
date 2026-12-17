package netproxy

import (
	"net/http"
	"sync/atomic"
)

var http1 atomic.Bool

// HTTP1 reports whether requests stay on HTTP/1.1: some company proxies
// break HTTP/2 downloads.
func HTTP1() bool { return http1.Load() }

// UseHTTP1 has Go's default client stay on HTTP/1.1. Call it before the
// first request: connections already open keep their protocol.
func UseHTTP1(on bool) {
	if http1.Swap(on) == on {
		return
	}
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return
	}
	t = t.Clone()
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.Protocols.SetHTTP2(!on)
	http.DefaultTransport = t
}
