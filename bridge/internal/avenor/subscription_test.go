package avenor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
)

const subscribeWait = 5 * time.Second

func drainUntilClosed(t *testing.T, events <-chan map[string]any) {
	t.Helper()
	timer := time.NewTimer(subscribeWait)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-timer.C:
			t.Fatal("timed out draining closed subscription")
		}
	}
}

func waitLagged(t *testing.T, sub *Subscription) {
	t.Helper()
	select {
	case <-sub.Done():
	case <-time.After(subscribeWait):
		t.Fatal("timed out waiting for subscription to close")
	}
	if !errors.Is(sub.Err(), ErrLagged) {
		t.Fatalf("subscription Err = %v, want ErrLagged", sub.Err())
	}
	drainUntilClosed(t, sub.Events())
}

func TestSubscriptionOverflowSignalsLagged(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "overflow.sock")
	fs := avenortest.NewAt(t, socketPath)
	control, err := Dial(context.Background(), socketPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	sub, err := control.Subscribe(context.Background(), "rt_overflow", false, 0, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	fs.Flood("rt_overflow", subscribeBufferSize*4)
	waitLagged(t, sub)
}

func TestAvenorLaggedNotificationSignalsLagged(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "lagged.sock")
	fs := avenortest.NewAt(t, socketPath)
	control, err := Dial(context.Background(), socketPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	sub, err := control.Subscribe(context.Background(), "rt_lagged", false, 0, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	fs.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_lagged", "phase": "working"})
	select {
	case event := <-sub.Events():
		if event["event"] != "agent.status" {
			t.Fatalf("event = %v, want agent.status", event)
		}
	case <-time.After(subscribeWait):
		t.Fatal("timed out waiting for live event")
	}

	fs.PushLagged(1)
	waitLagged(t, sub)
}

func TestSubscribeReplayAfterSeq(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "replay.sock")
	fs := avenortest.NewAt(t, socketPath)
	fs.SetHistory("rt_replay", []map[string]any{
		{"event": "agent.status", "runtime_id": "rt_replay", "seq": float64(1)},
		{"event": "agent.message_chunk", "runtime_id": "rt_replay", "seq": float64(2)},
		{"event": "session.end", "runtime_id": "rt_replay", "seq": float64(3)},
	}, 3)
	control, err := Dial(context.Background(), socketPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	sub, err := control.Subscribe(context.Background(), "rt_replay", true, 10, 1)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	for _, want := range []string{"agent.message_chunk", "session.end"} {
		select {
		case event := <-sub.Events():
			if event["event"] != want {
				t.Fatalf("replay event = %v, want %s", event, want)
			}
		case <-time.After(subscribeWait):
			t.Fatalf("timed out waiting for replay event %s", want)
		}
	}

	fs.PushEvent(map[string]any{"event": "session.end", "runtime_id": "rt_replay", "seq": float64(4), "end_kind": "run"})
	select {
	case event := <-sub.Events():
		if event["end_kind"] != "run" {
			t.Fatalf("live event = %v, want end_kind run", event)
		}
	case <-time.After(subscribeWait):
		t.Fatal("timed out waiting for live event after replay")
	}
}
