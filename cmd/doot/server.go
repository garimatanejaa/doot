package main

import (
	"errors"
	"net/http"
	"time"
)

// timeouts bound how long a client may hold a connection.
type timeouts struct {
	ReadHeader time.Duration // client must finish sending headers
	Read       time.Duration // client must finish sending the whole request
	Write      time.Duration // the response must be written within this
	Idle       time.Duration // keep-alive connections wait this long for a next request
}

// defaultTimeouts: requests are small (MaxRequestBytes), so reads are tight.
// Write is long enough for a slow model call; ask-mode approvals (task 9) must
// return a working task instead of blocking past it.
var defaultTimeouts = timeouts{
	ReadHeader: 10 * time.Second,
	Read:       30 * time.Second,
	Write:      2 * time.Minute,
	Idle:       2 * time.Minute,
}

// maxHeaderBytes caps request header size.
const maxHeaderBytes = 1 << 16

func newHTTPServer(h http.Handler, t timeouts) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		WriteTimeout:      t.Write,
		IdleTimeout:       t.Idle,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// writeMargin is the headroom between the end of an answer and the server
// giving up on writing the response.
const writeMargin = 5 * time.Second

// checkTimeouts fails startup if an answer could outlive the response write
// timeout, which would leave the asker with a dropped connection.
func checkTimeouts(agentTimeout time.Duration, t timeouts) error {
	if agentTimeout <= 0 || t.Write <= 0 {
		return errors.New("timeouts must be positive")
	}
	if agentTimeout+writeMargin > t.Write {
		return errors.New("agent timeout must be at least 5s shorter than the server write timeout")
	}
	return nil
}
