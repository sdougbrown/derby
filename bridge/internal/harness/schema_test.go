package harness

import (
	"strings"
	"testing"
)

// TestTranslatedOutputValidatesAgainstSchema keeps the checked-in translation
// in lockstep with the reducer; scripts/validate_contract_schemas.py validates
// every event and history row in that file against the poo schema.
func validateTranslatedFixture(t *testing.T, fixture translatedFixture) {
	t.Helper()
	if fixture.Name == "" || len(fixture.Events) == 0 || len(fixture.History) == 0 {
		t.Fatalf("incomplete translated fixture: %+v", fixture)
	}
	for index, event := range fixture.Events {
		if event.Type == "" || event.SessionID == "" || event.RunID == "" ||
			event.Seq <= 0 || event.At == "" {
			t.Fatalf("%s event %d missing required envelope: %+v", fixture.Name, index, event)
		}
		if event.RunID == "a4cdc6d0418f1b4f" {
			t.Fatalf("%s event %d used Avenor run_id", fixture.Name, index)
		}
		if !strings.HasPrefix(event.SessionID, "av-") {
			t.Fatalf("%s event %d session_id = %q, want av- prefix", fixture.Name, index, event.SessionID)
		}
	}
	for index, item := range fixture.History {
		if item.Type == "" || item.Seq <= 0 {
			t.Fatalf("%s history %d missing required fields: %+v", fixture.Name, index, item)
		}
		if item.RunID == nil || *item.RunID != fixture.Events[0].RunID {
			t.Fatalf("%s history %d run_id = %v, want %s", fixture.Name, index, item.RunID, fixture.Events[0].RunID)
		}
	}
}

func TestTranslatedOutputValidatesAgainstSchema(t *testing.T) {
	live := translateFixtures(t)
	golden := loadGolden(t)
	assertJSONEqual(t, "checked-in translated.json", golden, live)

	if len(golden.Fixtures) != 2 {
		t.Fatalf("translated fixtures = %d, want 2", len(golden.Fixtures))
	}
	for _, fixture := range golden.Fixtures {
		validateTranslatedFixture(t, fixture)
	}
}

func TestClaudeAndCodexTranslatedOutputValidatesSchema(t *testing.T) {
	for _, fixture := range []translatedFixture{
		translateHarnessFixture(t, "claude", claudeFixtureEvents(t)),
		translateHarnessFixture(t, "codex", codexFixtureEvents(t)),
	} {
		validateTranslatedFixture(t, fixture)
	}
}
