package main

import (
	"errors"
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
