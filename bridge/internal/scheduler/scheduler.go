package scheduler

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/jobs"
)

type JobHandler func(context.Context, jobs.Record) error

type Config struct{ MaxConcurrentJobs int }

type SchedulerError struct{ Code, Message string }

func (e SchedulerError) Error() string { return fmt.Sprintf("scheduler: %s: %s", e.Code, e.Message) }

type activeJob struct {
	job    jobs.Record
	cancel context.CancelFunc
}
type lane struct {
	queue  []jobs.Record
	active bool
}

type CancelOutcome string

const (
	CancelNotFound CancelOutcome = "not_found"
	CancelQueued   CancelOutcome = "queued"
	CancelActive   CancelOutcome = "active"
)

// Scheduler provides one FIFO lane per conversation and fair round-robin
// dispatch across lanes under a global concurrency limit. Exactly one job from
// a conversation may be active at a time.
type Scheduler struct {
	mu             sync.Mutex
	max            int
	handler        JobHandler
	lanes          map[string]*lane
	laneOrder      []string
	lastDispatched string
	queued         map[string]string
	active         map[string]activeJob
	stopped        bool
	wg             sync.WaitGroup
	stopDone       chan struct{}
	stopOnce       sync.Once
}

func NewScheduler(config Config, handler JobHandler) (*Scheduler, error) {
	if config.MaxConcurrentJobs < 1 {
		return nil, SchedulerError{Code: "invalid_config", Message: "MaxConcurrentJobs must be >= 1"}
	}
	if handler == nil {
		return nil, SchedulerError{Code: "invalid_config", Message: "handler must not be nil"}
	}
	s := &Scheduler{max: config.MaxConcurrentJobs, handler: handler, lanes: make(map[string]*lane), queued: make(map[string]string), active: make(map[string]activeJob), stopDone: make(chan struct{})}
	return s, nil
}

func (s *Scheduler) Submit(job jobs.Record) error {
	if job.State != jobs.StateQueued {
		return SchedulerError{Code: "invalid_job_state", Message: fmt.Sprintf("job %s must be queued", job.JobID)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return SchedulerError{Code: "scheduler_stopped", Message: "scheduler has been stopped"}
	}
	if _, ok := s.queued[job.JobID]; ok {
		return SchedulerError{Code: "duplicate_job", Message: job.JobID}
	}
	if _, ok := s.active[job.JobID]; ok {
		return SchedulerError{Code: "duplicate_job", Message: job.JobID}
	}
	l, ok := s.lanes[job.ConversationID]
	if !ok {
		l = &lane{}
		s.lanes[job.ConversationID] = l
		s.laneOrder = append(s.laneOrder, job.ConversationID)
	}
	l.queue = append(l.queue, job)
	s.queued[job.JobID] = job.ConversationID
	s.dispatchLocked()
	return nil
}

func (s *Scheduler) dispatchLocked() {
	for !s.stopped && len(s.active) < s.max {
		conversationID, ok := s.nextReadyLaneLocked()
		if !ok {
			return
		}
		l := s.lanes[conversationID]
		job := l.queue[0]
		l.queue = l.queue[1:]
		l.active = true
		delete(s.queued, job.JobID)
		ctx, cancel := context.WithCancel(context.Background())
		s.active[job.JobID] = activeJob{job: job, cancel: cancel}
		s.wg.Add(1)
		go s.run(ctx, job)
	}
}

func (s *Scheduler) nextReadyLaneLocked() (string, bool) {
	if len(s.laneOrder) == 0 {
		return "", false
	}
	start := 0
	if s.lastDispatched != "" {
		for index, id := range s.laneOrder {
			if id == s.lastDispatched {
				start = (index + 1) % len(s.laneOrder)
				break
			}
		}
	}
	for checked := 0; checked < len(s.laneOrder); checked++ {
		id := s.laneOrder[(start+checked)%len(s.laneOrder)]
		l := s.lanes[id]
		if !l.active && len(l.queue) > 0 {
			s.lastDispatched = id
			return id, true
		}
	}
	return "", false
}

func (s *Scheduler) run(ctx context.Context, job jobs.Record) {
	defer s.wg.Done()
	_ = s.handler(ctx, job)
	s.mu.Lock()
	defer s.mu.Unlock()
	active, ok := s.active[job.JobID]
	if !ok {
		return
	}
	active.cancel()
	delete(s.active, job.JobID)
	if l := s.lanes[job.ConversationID]; l != nil {
		l.active = false
	}
	s.dispatchLocked()
	if s.stopped && len(s.active) == 0 {
		s.stopOnce.Do(func() { close(s.stopDone) })
	}
}

// Cancel removes a queued job without invoking its handler, or cancels the
// active handler context. The handler remains responsible for runtime
// termination and durable final state.
func (s *Scheduler) Cancel(jobID string) CancelOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	if conversationID, ok := s.queued[jobID]; ok {
		l := s.lanes[conversationID]
		for i := range l.queue {
			if l.queue[i].JobID == jobID {
				l.queue = append(l.queue[:i], l.queue[i+1:]...)
				break
			}
		}
		delete(s.queued, jobID)
		return CancelQueued
	}
	if active, ok := s.active[jobID]; ok {
		active.cancel()
		return CancelActive
	}
	return CancelNotFound
}

func (s *Scheduler) ActiveJobs() []jobs.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]jobs.Record, 0, len(s.active))
	for _, item := range s.active {
		result = append(result, item.job)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].JobID < result[j].JobID })
	return result
}
func (s *Scheduler) QueuedJobs() []jobs.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]jobs.Record, 0, len(s.queued))
	for _, id := range s.laneOrder {
		result = append(result, s.lanes[id].queue...)
	}
	return result
}

// WaitIdle waits without spawning a waiter goroutine that could leak after a
// context timeout.
func (s *Scheduler) WaitIdle(ctx context.Context) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		idle := len(s.active) == 0 && len(s.queued) == 0
		s.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Stop refuses new work, discards queued work, cancels active handlers, and
// waits for them to return or for ctx to expire.
func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		for _, active := range s.active {
			active.cancel()
		}
		for _, l := range s.lanes {
			l.queue = nil
		}
		s.queued = make(map[string]string)
		if len(s.active) == 0 {
			s.stopOnce.Do(func() { close(s.stopDone) })
		}
	}
	done := s.stopDone
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Scheduler) IsStopped() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.stopped }
