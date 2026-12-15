package uploads

import "testing"

func TestReservationTransitions(t *testing.T) {
	for _, tc := range []struct {
		from   State
		action Action
		want   State
		code   string
	}{
		{StateReserved, ActionBeginPut, StateWriting, ""},
		{StateWriting, ActionBeginPut, "", "duplicate_write"},
		{StateWriting, ActionPublishSuccess, StateClaimable, ""},
		{StateClaimable, ActionBeginPut, "", "duplicate_write"},
		{StateWriting, ActionFailShortWrite, StateWriteFailed, ""},
		{StateWriting, ActionFailLongWrite, StateWriteFailed, ""},
		{StateReserved, ActionMarkExpired, StateExpired, ""},
		{StateWriting, ActionMarkExpired, "", "put_in_progress"},
		{StateExpired, ActionSweepExpired, StateSwept, ""},
		{StateReserved, ActionSweepExpired, "", "invalid_transition"},
	} {
		got, err := ApplyTransition(tc.from, tc.action)
		if got != tc.want || (tc.code == "" && err != nil) || (tc.code != "" && err != (TransitionError{Code: tc.code})) {
			t.Errorf("%s + %s = %s, %v; want %s, %s", tc.from, tc.action, got, err, tc.want, tc.code)
		}
	}
}

func TestUploadRecordRejectsContentAboveFrozenWireLimit(t *testing.T) {
	record := Record{
		UploadID:   "upl_abcdef1234567890",
		State:      StateReserved,
		CreatedAt:  "2026-07-12T12:00:00Z",
		ExpiresAt:  "2026-07-13T12:00:00Z",
		MediaType:  "application/octet-stream",
		Filename:   "large.bin",
		ByteLength: MaxContractBytes + 1,
	}
	if err := record.Validate(); err == nil {
		t.Fatal("expected oversized upload record refusal")
	}
}
