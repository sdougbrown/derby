package scheduler

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/jobs"
)

func scheduledJob(index int, conversation string) jobs.Record {
	return jobs.Record{JobID: fmt.Sprintf("job_%016d", index), ConversationID: conversation, State: jobs.StateQueued}
}

func TestPerConversationFIFOAndGlobalConcurrency(t *testing.T) {
	var mu sync.Mutex
	started := []string{}
	gates := map[string]chan struct{}{}
	var active, maximum atomic.Int32
	handler := func(ctx context.Context, job jobs.Record) error {
		current := active.Add(1)
		for {
			old := maximum.Load()
			if current <= old || maximum.CompareAndSwap(old, current) {
				break
			}
		}
		mu.Lock()
		started = append(started, job.JobID)
		gate := make(chan struct{})
		gates[job.JobID] = gate
		mu.Unlock()
		select {
		case <-ctx.Done():
		case <-gate:
		}
		active.Add(-1)
		return nil
	}
	s, err := NewScheduler(Config{MaxConcurrentJobs: 2}, handler)
	if err != nil {
		t.Fatal(err)
	}
	jobsToSubmit := []jobs.Record{scheduledJob(1, "conv_aaaaaaaaaaaaaaaa"), scheduledJob(2, "conv_aaaaaaaaaaaaaaaa"), scheduledJob(3, "conv_bbbbbbbbbbbbbbbb"), scheduledJob(4, "conv_cccccccccccccccc")}
	for _, job := range jobsToSubmit {
		if err := s.Submit(job); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(started) == 2 })
	mu.Lock()
	first := append([]string(nil), started...)
	mu.Unlock()
	if !contains(first, jobsToSubmit[0].JobID) {
		t.Fatalf("first lane did not start: %v", first)
	}
	if contains(first, jobsToSubmit[1].JobID) {
		t.Fatalf("same conversation ran concurrently: %v", first)
	}
	if maximum.Load() > 2 {
		t.Fatalf("maximum active = %d", maximum.Load())
	}
	mu.Lock()
	close(gates[jobsToSubmit[0].JobID])
	mu.Unlock()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(started) >= 3 })
	// A different ready lane may run first under round-robin fairness; FIFO
	// requires only that A2 never overlaps A1 and precedes any later A job.
	for {
		mu.Lock()
		for _, gate := range gates {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
		count := len(started)
		mu.Unlock()
		if count == 4 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCancelQueuedNeverInvokesHandlerAndActiveGetsContext(t *testing.T) {
	started := make(chan string, 2)
	done := make(chan struct{})
	s, err := NewScheduler(Config{MaxConcurrentJobs: 1}, func(ctx context.Context, job jobs.Record) error {
		started <- job.JobID
		<-ctx.Done()
		close(done)
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	first, second := scheduledJob(1, "conv_aaaaaaaaaaaaaaaa"), scheduledJob(2, "conv_bbbbbbbbbbbbbbbb")
	if err := s.Submit(first); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := s.Submit(second); err != nil {
		t.Fatal(err)
	}
	if outcome := s.Cancel(second.JobID); outcome != CancelQueued {
		t.Fatalf("queued outcome=%s", outcome)
	}
	if outcome := s.Cancel(first.JobID); outcome != CancelActive {
		t.Fatalf("active outcome=%s", outcome)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("active handler did not receive cancellation")
	}
	select {
	case id := <-started:
		t.Fatalf("queued handler started: %s", id)
	default:
	}
}

func TestRoundRobinPreventsBusyLaneStarvation(t *testing.T) {
	started := make(chan jobs.Record, 8)
	release := make(chan struct{}, 8)
	s, err := NewScheduler(Config{MaxConcurrentJobs: 1}, func(_ context.Context, job jobs.Record) error { started <- job; <-release; return nil })
	if err != nil {
		t.Fatal(err)
	}
	a1, a2, a3 := scheduledJob(1, "conv_aaaaaaaaaaaaaaaa"), scheduledJob(2, "conv_aaaaaaaaaaaaaaaa"), scheduledJob(3, "conv_aaaaaaaaaaaaaaaa")
	b1 := scheduledJob(4, "conv_bbbbbbbbbbbbbbbb")
	for _, job := range []jobs.Record{a1, a2, a3, b1} {
		if err := s.Submit(job); err != nil {
			t.Fatal(err)
		}
	}
	if got := (<-started).JobID; got != a1.JobID {
		t.Fatalf("first=%s", got)
	}
	release <- struct{}{}
	if got := (<-started).JobID; got != b1.JobID {
		t.Fatalf("fair second=%s", got)
	}
	release <- struct{}{}
	<-started
	release <- struct{}{}
	<-started
	release <- struct{}{}
}

func TestStopCanRetryAfterTimeout(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	s, _ := NewScheduler(Config{MaxConcurrentJobs: 1}, func(context.Context, jobs.Record) error { close(started); <-release; return nil })
	_ = s.Submit(scheduledJob(1, "conv_aaaaaaaaaaaaaaaa"))
	<-started
	short, cancelShort := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancelShort()
	if err := s.Stop(short); err == nil {
		t.Fatal("expected stop timeout")
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("retry stop: %v", err)
	}
}

func TestStopTimeoutDoesNotStartQueuedWork(t *testing.T) {
	started := make(chan string, 2)
	s, _ := NewScheduler(Config{MaxConcurrentJobs: 1}, func(ctx context.Context, job jobs.Record) error { started <- job.JobID; <-ctx.Done(); return nil })
	_ = s.Submit(scheduledJob(1, "conv_aaaaaaaaaaaaaaaa"))
	<-started
	_ = s.Submit(scheduledJob(2, "conv_bbbbbbbbbbbbbbbb"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-started:
		t.Fatalf("queued job started during stop: %s", id)
	default:
	}
	if !s.IsStopped() {
		t.Fatal("scheduler not stopped")
	}
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition not met")
}
