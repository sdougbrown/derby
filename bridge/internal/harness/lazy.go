package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const indexFile = "index.json"

type journalIndex struct {
	Pending string `json:"pending,omitempty"`
	Live    bool   `json:"live,omitempty"`
	Asks    int    `json:"asks,omitempty"`
	Closed  bool   `json:"closed,omitempty"`
	LastAt  string `json:"last_at,omitempty"`
}

func (i journalIndex) active() bool { return i.Live || i.Pending != "" || i.Asks > 0 }
func (i journalIndex) next(b Batch) journalIndex {
	if b.Admit != nil {
		i.Pending = b.Admit.OpID
	}
	if b.Outcome != nil && b.Outcome.OpID == i.Pending {
		i.Pending = ""
	}
	if b.Link != nil {
		i.Live = (!b.Link.Retired || b.Link.Degraded) && b.Link.RT != ""
	}
	if b.Ask != nil {
		i.Asks++
	}
	if b.Answer != nil && i.Asks > 0 {
		i.Asks--
	}
	i.Asks = max(0, i.Asks-len(b.Expiries))
	if s := b.reducer(); s != nil {
		i.Closed = s.Closed
		if !i.active() {
			i.LastAt = s.LastAt
		}
	}
	return i
}
func (j *Journal) saveIndex(i journalIndex) error {
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return writeAtomic(j.dir, filepath.Join(j.dir, indexFile), data)
}
func (m *Manager) indexActor(dir, id string) *sessionActor {
	meta, err := readMeta(dir)
	if errors.Is(err, ErrNoSession) {
		return nil
	}
	a := &sessionActor{manager: m, id: id, dir: dir, meta: meta, rev: 1, broken: err}
	if err != nil {
		return a
	}
	var index journalIndex
	data, err := os.ReadFile(filepath.Join(dir, indexFile))
	if err != nil || json.Unmarshal(data, &index) != nil {
		// An unindexed nonempty journal may predate the index. Never miss a surviving run.
		info, err := os.Stat(filepath.Join(dir, JournalFile))
		a.recovering.Store(err == nil && info.Size() > 0)
	} else {
		a.recovering.Store(index.active())
		a.closedSession = index.Closed
		a.state.LastAt = index.LastAt
	}
	return a
}

func (a *sessionActor) openLocked() {
	if a.journal != nil || a.broken != nil || a.closed {
		return
	}
	j, err := Open(a.dir)
	if err != nil {
		a.broken = err
		a.manager.logger.Error("harness session journal did not open", "session", a.id, "error", err)
		return
	}
	a.journal = j
	a.opening = j.Opening()
	a.state = j.State()
	a.closedSession = a.state.Closed
	a.admits = map[string]*admitState{}
	a.submissions = map[string]string{}
	a.asks = map[string]*askState{}
	a.nextAdmit = 0
	a.admitOrder = nil
	a.askOrder = nil
	a.degraded = nil
	a.backendSessionID = ""
	a.loadJournalLocked()
	a.lastUse = a.manager.clock()
}

func (m *Manager) acquire(id string, demand bool) (*sessionActor, *EngineError) {
	a, err := m.lookup(id)
	if err != nil {
		return nil, err
	}
	if demand && a.recovering.Load() {
		ctx, cancel := context.WithTimeout(m.recoveryCtx, recoveryCallTimeout)
		a.reconcile(ctx)
		cancel()
		if a.recovering.Load() {
			return nil, engineErr(EngineCodeServerError, DataBusy, "session recovery in progress")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "harness engine is closed")
	}
	a.openLocked()
	a.users++
	return a, nil
}
func (a *sessionActor) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.users--
	a.lastUse = a.manager.clock()
}
func (m *Manager) sweep(ctx context.Context) {
	defer close(m.sweepDone)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.closeIdle()
		}
	}
}
func (m *Manager) closeIdle() {
	now := m.clock()
	m.mu.RLock()
	actors := make([]*sessionActor, 0, len(m.sessions))
	for _, a := range m.sessions {
		actors = append(actors, a)
	}
	m.mu.RUnlock()
	for _, a := range actors {
		if !a.mu.TryLock() {
			continue
		}
		if a.journal != nil && a.users == 0 && !a.recovering.Load() && len(a.clients) == 0 && a.link == nil && a.state.Run == nil && !a.hasUnreconciledAdmitLocked() && now.Sub(a.lastUse) >= 5*time.Minute {
			if err := a.journal.Close(); err != nil {
				a.broken = err
			}
			a.journal = nil
			a.admits = nil
			a.submissions = nil
			a.asks = nil
			a.admitOrder = nil
			a.askOrder = nil
		}
		a.mu.Unlock()
	}
}
