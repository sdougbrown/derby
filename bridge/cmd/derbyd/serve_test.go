package main

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShutdownDrainsWritesDespiteSocketDrop(t *testing.T) {
	var requests admissions
	done, ok := requests.begin()
	if !ok {
		t.Fatal("write refused before shutdown")
	}
	defer done()
	steps := make(chan string, 6)
	sealed := make(chan struct{})
	flushedErr := errors.New("flush failed")
	result := make(chan error, 1)
	go func() {
		result <- (serveShutdown{
			stop: func() error { steps <- "stop"; return nil },
			drain: func() {
				requests.seal()
				close(sealed)
				requests.wait()
				steps <- "drain"
			},
			closeHub: func() { steps <- "hub" },
			flush:    func() error { steps <- "flush"; return flushedErr },
			unlock:   func() error { steps <- "unlock"; return nil },
		}).run()
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-sealed:
	case <-deadline.C:
		t.Fatal("shutdown never sealed admission")
	}
	if _, ok := requests.begin(); ok {
		t.Fatal("admitted a write while draining")
	}
	if step := <-steps; step != "stop" {
		t.Fatalf("shutdown began with %s", step)
	}
	// The socket drops while the admitted write still owns its entry.
	steps <- "drop"
	done()
	for _, want := range []string{"drop", "drain", "hub", "flush", "unlock"} {
		select {
		case got := <-steps:
			if got != want {
				t.Fatalf("shutdown step %s; want %s", got, want)
			}
		case <-deadline.C:
			t.Fatalf("shutdown did not reach %s", want)
		}
	}
	if err := <-result; !errors.Is(err, flushedErr) {
		t.Fatalf("shutdown error: %v", err)
	}
}

func TestLoopbackTestOwnerCheckUsesActualPeer(t *testing.T) {
	auth := loopbackTestOwnerCheck{value: "local-owner"}
	r := httptest.NewRequest("GET", "http://localhost/ws", nil)
	r.Header.Set("X-Test-Owner", "local-owner")
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	if auth.IsOwner(t.Context(), r) {
		t.Fatal("accepted a non-loopback peer on a forged forwarding header")
	}
	r.RemoteAddr = "127.0.0.1:1234"
	if !auth.IsOwner(t.Context(), r) {
		t.Fatal("refused configured loopback test owner")
	}
	r.Header.Del("X-Test-Owner")
	if auth.IsOwner(t.Context(), r) {
		t.Fatal("accepted missing header")
	}
}
