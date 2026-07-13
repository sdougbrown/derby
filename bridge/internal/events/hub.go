package events

import (
	"errors"
	"sync"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

var (
	ErrHubFull   = errors.New("event hub subscriber limit exceeded")
	ErrHubClosed = errors.New("event hub is closed")
)

type Hub struct {
	mu             sync.Mutex
	maxSubscribers int
	queueSize      int
	total          int
	closed         bool
	jobs           map[string]map[*Subscription]struct{}
}

type Subscription struct {
	hub   *Hub
	jobID string
	ch    chan Envelope
	once  sync.Once
}

func NewHub(maxSubscribers, queueSize int) *Hub {
	if maxSubscribers <= 0 {
		maxSubscribers = 128
	}
	if queueSize <= 0 {
		queueSize = 64
	}
	return &Hub{maxSubscribers: maxSubscribers, queueSize: queueSize, jobs: make(map[string]map[*Subscription]struct{})}
}

func (h *Hub) Subscribe(jobID string) (*Subscription, error) {
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrHubClosed
	}
	if h.total >= h.maxSubscribers {
		return nil, ErrHubFull
	}
	sub := &Subscription{hub: h, jobID: jobID, ch: make(chan Envelope, h.queueSize)}
	if h.jobs[jobID] == nil {
		h.jobs[jobID] = make(map[*Subscription]struct{})
	}
	h.jobs[jobID][sub] = struct{}{}
	h.total++
	return sub, nil
}

func (h *Hub) Publish(event Envelope) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs := h.jobs[event.JobID]
	for sub := range subs {
		select {
		case sub.ch <- event:
		default:
			h.closeLocked(sub)
		}
	}
}

func (h *Hub) Reset(jobID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.jobs[jobID] {
		h.closeLocked(sub)
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for jobID := range h.jobs {
		for sub := range h.jobs[jobID] {
			h.closeLocked(sub)
		}
	}
}

func (s *Subscription) Events() <-chan Envelope {
	if s == nil {
		return nil
	}
	return s.ch
}

func (s *Subscription) Close() {
	if s == nil || s.hub == nil {
		return
	}
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.closeLocked(s)
}

func (h *Hub) closeLocked(sub *Subscription) {
	if sub == nil {
		return
	}
	subs := h.jobs[sub.jobID]
	if _, ok := subs[sub]; !ok {
		return
	}
	delete(subs, sub)
	if len(subs) == 0 {
		delete(h.jobs, sub.jobID)
	}
	h.total--
	sub.once.Do(func() { close(sub.ch) })
}
