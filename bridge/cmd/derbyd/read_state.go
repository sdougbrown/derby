package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/store"
)

const markReadMethod = "derby/session.markRead"

type completion struct {
	ID      string `json:"last_run_id"`
	At      string `json:"last_settled_at"`
	Session string `json:"session_id"`
}

// Poo owns settlements. Only the owner's acknowledgements need to survive a restart.
type readState struct {
	mu       sync.Mutex
	path     string
	seen     map[string]string
	latest   map[string]completion
	watchers map[*proxyConn]bool
}

func openReadState(path string) (*readState, error) {
	seen, err := store.ReadJSON[map[string]string](path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if seen == nil {
		seen = make(map[string]string)
	}
	return &readState{path: path, seen: seen, latest: make(map[string]completion), watchers: make(map[*proxyConn]bool)}, nil
}

func (r *readState) watch(n notifier, enable bool) {
	c, ok := n.(*proxyConn)
	if !ok || r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if enable && c.ctx.Err() == nil {
		r.watchers[c] = true
	} else {
		delete(r.watchers, c)
	}
}

func (r *readState) publishLocked(item completion) {
	for c := range r.watchers {
		if err := c.Notify("derby/session.readStateChanged", map[string]any{"session_id": item.Session, "completion_id": item.ID, "unread": r.seen[item.Session] != item.ID}); err != nil {
			delete(r.watchers, c)
		}
	}
}

func (r *readState) observe(rows []json.RawMessage) {
	if r == nil {
		return
	}
	for _, raw := range rows {
		var item completion
		if json.Unmarshal(raw, &item) != nil || item.ID == "" || item.Session == "" {
			continue
		}
		r.mu.Lock()
		old, known := r.latest[item.Session]
		if old.ID != item.ID {
			// Concurrent list responses can arrive out of order.
			at, _ := time.Parse(time.RFC3339Nano, item.At)
			prev, _ := time.Parse(time.RFC3339Nano, old.At)
			if !known || !at.Before(prev) {
				r.latest[item.Session] = item
				if known {
					r.publishLocked(item)
				}
			}
		}
		r.mu.Unlock()
	}
}

func (r *readState) fill(v *bindingView) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if item, ok := r.latest[v.SessionID]; ok {
		v.CompletionID = item.ID
		unread := r.seen[v.SessionID] != item.ID
		v.Unread = &unread
	}
}

func (r *readState) mark(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Session string `json:"session_id"`
		ID      string `json:"completion_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.Session == "" || p.ID == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "session_id and completion_id are required")
	}
	if r == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "read state unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.latest[p.Session]
	if !ok {
		return nil, rpcErrorf(codeServerError, "session_not_found", "no listed completion")
	}
	if p.ID == item.ID && r.seen[p.Session] != p.ID {
		next := maps.Clone(r.seen)
		next[p.Session] = p.ID
		if err := store.WriteJSONAtomic(r.path, next); err != nil {
			return nil, rpcErrorf(codeServerError, "unavailable", "could not save read state")
		}
		r.seen = next
		r.publishLocked(item)
	}
	return map[string]any{"session_id": p.Session, "unread": r.seen[p.Session] != item.ID}, nil
}
