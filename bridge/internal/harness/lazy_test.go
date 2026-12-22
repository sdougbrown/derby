package harness

import (
	"testing"
	"time"
)

func TestJournalsOpenLazilyAndClose(t *testing.T) {
	e := newEngineEnv(t, nil)
	id := e.create()
	closed := e.create()
	if _, err := e.dispatch("session/close", closeParams{closed}, e.client); err != nil {
		t.Fatal(err)
	}
	e.reopen()
	rows := e.mgr.ListRows()
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row.Open != (row.SessionID == id) {
			t.Fatalf("wrong index row: %+v", row)
		}
	}
	unlocked := func(id string) {
		j, err := Open(e.mgr.sessions[id].dir)
		if err != nil {
			t.Fatalf("historical journal held: %v", err)
		}
		j.Close()
	}
	unlocked(id)
	unlocked(closed)
	now := time.Now()
	e.mgr.clock = func() time.Time { return now }
	if _, err := e.dispatch("session/load", loadParams{SessionID: id}, e.client); err != nil {
		t.Fatal(err)
	}
	locked := func() {
		if j, err := Open(e.mgr.sessions[id].dir); err == nil {
			j.Close()
			t.Fatal("released active journal")
		}
	}
	locked()
	now = now.Add(6 * time.Minute)
	e.mgr.closeIdle()
	locked()
	if _, err := e.dispatch("session/detach", detachParams{SessionID: id}, e.client); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5*time.Minute - time.Second)
	e.mgr.closeIdle()
	locked()
	now = now.Add(time.Second)
	e.mgr.closeIdle()
	unlocked(id)
	if _, err := e.prompt(e.client, id, "next", "again"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	e.mgr.closeIdle()
	locked()
}
