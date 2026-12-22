package avenor

import (
	"context"
	"errors"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestControlRoundTripAndClose(t *testing.T) {
	ctx := context.Background()
	dir := shortSocketsDir(t)
	sock := SupervisorSocket(dir, "poo", "ses-control")
	fs := avenortest.NewAt(t, sock)
	fs.SetRows(map[string]any{"runtime_id": "rt_1", "status": "running"})
	fs.SetHistory("rt_1", []map[string]any{
		{"event": "agent.status", "seq": 1, "ts": 10, "phase": "working"},
		{"event": "session.end", "seq": 2, "ts": 20, "stop_reason": "end_turn"},
	}, 2)
	fs.SetResult("rt_1", map[string]any{"final_output": "done"})

	c, err := Dial(ctx, sock)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	rows, err := c.List(ctx)
	if err != nil || len(rows) != 1 || rows[0]["runtime_id"] != "rt_1" {
		t.Fatalf("List = %v, %v", rows, err)
	}
	page, err := c.History(ctx, "rt_1", 1, 10)
	if err != nil || len(page.Events) != 1 || page.LatestSeq != 2 {
		t.Fatalf("History = %+v, %v", page, err)
	}
	result, err := c.Result(ctx, "rt_1")
	if err != nil || result["final_output"] != "done" {
		t.Fatalf("Result = %v, %v", result, err)
	}
	subscription, err := c.Subscribe(ctx, "", false, 0, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	events := subscription.Events()
	fs.PushEvent(map[string]any{"event": "agent.status", "phase": "waiting"})
	select {
	case ev := <-events:
		if ev["event"] != "agent.status" {
			t.Fatalf("event = %v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := fs.WaitConnClosed(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.List(ctx); err == nil {
		t.Fatal("List after Close succeeded")
	}
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("subscription channel stayed open after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription channel did not close")
	}
}

func TestDialNoSupervisor(t *testing.T) {
	dir := shortSocketsDir(t)
	missing := SupervisorSocket(dir, "poo", "nobody")
	_, err := Dial(context.Background(), missing)
	if !errors.Is(err, ErrNoSupervisor) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing socket error = %v, want ErrNoSupervisor wrapping ErrNotExist", err)
	}

	stale := dir + "/stale.sock"
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	_ = listener.Close()
	_, err = Dial(context.Background(), stale)
	if !errors.Is(err, ErrNoSupervisor) || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("refused socket error = %v, want ErrNoSupervisor wrapping ECONNREFUSED", err)
	}
}
