package netproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUseHTTP1(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { UseHTTP1(false); http.DefaultTransport = old })
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(r.Proto)) }))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	proto := func() string {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		tr.TLSClientConfig.NextProtos = nil
		defer tr.CloseIdleConnections()
		res, err := (&http.Client{Transport: tr}).Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Proto
	}
	if got := proto(); got != "HTTP/2.0" {
		t.Fatal("before:", got)
	}
	UseHTTP1(true)
	if got := proto(); got != "HTTP/1.1" || !HTTP1() {
		t.Fatal("on:", got)
	}
	UseHTTP1(false)
	if got := proto(); got != "HTTP/2.0" {
		t.Fatal("off again:", got)
	}
}
