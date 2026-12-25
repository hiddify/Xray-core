package http2

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

type watchedConn struct{ net.Conn }

// A connection that ends while a response is being read is let go at once, not after the idle timeout.
func TestClosedConnIsNotKeptByItsTimers(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello")
		if r.URL.Path == "/stay" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	defer server.Close()
	var collected atomic.Bool
	transport := ClientConfig{
		Dial: func(ctx context.Context) (net.Conn, error) {
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", server.Listener.Addr().String())
			if err != nil {
				return nil, err
			}
			watched := &watchedConn{conn}
			runtime.AddCleanup(watched, func(struct{}) { collected.Store(true) }, struct{}{})
			return watched, nil
		},
		IdleConnTimeout: 5 * time.Minute,
		ReadIdleTimeout: 5 * time.Minute,
	}.NewHTTP2Transport()
	get := func(path string) *http.Response {
		request, _ := http.NewRequest("GET", "https://example.com"+path, nil)
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	response := get("/")
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	response = get("/stay")
	server.CloseClientConnections()
	if _, err := io.Copy(io.Discard, response.Body); err == nil {
		t.Fatal("the connection did not end")
	}
	response.Body.Close()
	response = nil
	for deadline := time.Now().Add(10 * time.Second); !collected.Load(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the closed connection is still in memory")
		}
		runtime.GC()
	}
	runtime.KeepAlive(transport)
}
