package events

import "testing"

func TestHubEnforcesGlobalSubscriberLimit(t *testing.T) {
	hub := NewHub(1, 1)
	first, err := hub.Subscribe(testJobID)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := hub.Subscribe("job_1111111111111111"); err != ErrHubFull {
		t.Fatalf("err = %v", err)
	}
}

func TestHubOverflowDisconnectsSlowSubscriber(t *testing.T) {
	hub := NewHub(2, 1)
	sub, err := hub.Subscribe(testJobID)
	if err != nil {
		t.Fatal(err)
	}
	event := Envelope{SchemaVersion: SchemaVersion, StreamID: testStreamID, EventID: 1, JobID: testJobID, Type: EventTypeJobSnapshot, OccurredAt: "2026-07-13T12:00:00Z", Payload: jsonRaw(`{"conversation_id":"conv_abcdef1234567890","job":{"id":"` + testJobID + `","conversation_id":"conv_abcdef1234567890","state":"queued","created_at":"2026-07-13T12:00:00Z","updated_at":"2026-07-13T12:00:00Z","resolved_run_config":{"preset_id":"preset_abcdef1234567890","backend_kind":"pi","workflow_kind":"chat","timeout_seconds":60,"permission_mode":"read_only","capability_snapshot":{"revision":1,"checked_at":"2026-07-13T12:00:00Z","session_resume":true,"attachments":true,"supports_agent_profiles":true,"safe_in_session_model_switch":false,"safe_in_session_reasoning_switch":false,"permission_relay":false,"supported_workflows":["chat"]},"config_revision":1,"fallback_policy":"forbidden"}}}`)}
	hub.Publish(event)
	event.EventID = 2
	hub.Publish(event)
	if _, ok := <-sub.Events(); !ok {
		// subscriber already disconnected before first drain; acceptable
		return
	}
	if _, ok := <-sub.Events(); ok {
		t.Fatal("expected overflow subscriber to disconnect")
	}
}

func TestHubCloseDisconnectsAndRefusesNewSubscribers(t *testing.T) {
	hub := NewHub(2, 1)
	sub, err := hub.Subscribe(testJobID)
	if err != nil {
		t.Fatal(err)
	}
	hub.Close()
	if _, ok := <-sub.Events(); ok {
		t.Fatal("expected close to disconnect subscriber")
	}
	if _, err := hub.Subscribe(testJobID); err != ErrHubClosed {
		t.Fatalf("subscribe after close error = %v", err)
	}
}

func TestHubResetDisconnectsSubscribers(t *testing.T) {
	hub := NewHub(2, 1)
	sub, err := hub.Subscribe(testJobID)
	if err != nil {
		t.Fatal(err)
	}
	hub.Reset(testJobID)
	if _, ok := <-sub.Events(); ok {
		t.Fatal("expected reset to close subscriber")
	}
}
