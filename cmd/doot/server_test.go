package main

import (
	"net"
	"net/http"
	"testing"
	"time"
)

func TestDefaultTimeoutsAreSetAndBounded(t *testing.T) {
	s := newHTTPServer(http.NotFoundHandler(), defaultTimeouts)
	if s.ReadHeaderTimeout <= 0 || s.ReadTimeout <= 0 || s.WriteTimeout <= 0 || s.IdleTimeout <= 0 {
		t.Fatalf("a timeout is unset: %+v", defaultTimeouts)
	}
	if s.ReadHeaderTimeout > s.ReadTimeout {
		t.Fatal("header timeout should not exceed the full read timeout")
	}
	if s.ReadTimeout > time.Minute || s.WriteTimeout > 5*time.Minute {
		t.Fatalf("timeouts too generous: read=%s write=%s", s.ReadTimeout, s.WriteTimeout)
	}
	if s.MaxHeaderBytes <= 0 || s.MaxHeaderBytes > 1<<20 {
		t.Fatalf("MaxHeaderBytes = %d", s.MaxHeaderBytes)
	}
}

// A client that stalls mid-request is cut off instead of holding a connection open.
func TestSlowClientsAreDisconnected(t *testing.T) {
	short := timeouts{ReadHeader: 150 * time.Millisecond, Read: 300 * time.Millisecond, Write: time.Second, Idle: time.Second}
	cases := map[string]string{
		"slow headers": "POST /invoke HTTP/1.1\r\nHost: x\r\n",
		"slow body":    "POST /invoke HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\nabc",
	}
	for name, partial := range cases {
		t.Run(name, func(t *testing.T) {
			ln := listen(t)
			srv := newHTTPServer(http.NotFoundHandler(), short)
			go srv.Serve(ln)
			t.Cleanup(func() { _ = srv.Close() })

			conn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.Write([]byte(partial)); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 512)
			start := time.Now()
			_, err = conn.Read(buf) // returns once the server answers or closes
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("server kept the stalled connection open")
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("took %s to cut off", time.Since(start))
			}
		})
	}
}
