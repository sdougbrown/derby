package room

import (
	"reflect"
	"testing"
)

func TestRoomIDAndHeadNameValidation(t *testing.T) {
	valid := []string{"rm-01ARZ3NDEKTSV4RRFFQ69G5FAV"}
	for _, id := range valid {
		if !ValidRoomID(id) {
			t.Errorf("ValidRoomID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"", "rm-", "rm-01ARZ3NDEKTSV4RRFFQ69G5FA", "av-01ARZ3NDEKTSV4RRFFQ69G5FAV", "rm-01ARZ3NDEKTSV4RRFFQ69G5FAU", "rm-../01ARZ3NDEKTSV4RRFFQ69G5FA"} {
		if ValidRoomID(id) {
			t.Errorf("ValidRoomID(%q) = true, want false", id)
		}
	}
	for _, name := range []string{"a", "A", "reviewer", "agent-1", "x_y", "01234567890123456789012345678901"} {
		if !ValidHeadName(name) {
			t.Errorf("ValidHeadName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "all", "ALL", "room", "Human", "system", "-a", "_a", "a b", "a/b", "x@y", "012345678901234567890123456789012"} {
		if ValidHeadName(name) {
			t.Errorf("ValidHeadName(%q) = true, want false", name)
		}
	}
}

func TestGovernorMarkerAndMentionParsing(t *testing.T) {
	t.Run("room marker whole line", func(t *testing.T) {
		for _, tc := range []struct {
			out  string
			want RoomMarker
			ok   bool
		}{
			{"<|room: ask-peer|>", RoomMarker{Verb: "ask-peer", Arg: ""}, true},
			{"prefix\n  <|ROOM: Ask-Peer | b |>  \nsuffix", RoomMarker{Verb: "ask-peer", Arg: "b"}, true},
			{"<|room: ask-peer | all|>", RoomMarker{Verb: "ask-peer", Arg: "all"}, true},
			{"prose <|room: ask-peer | b|> inline", RoomMarker{}, false},
			{"<|room: return|>", RoomMarker{Verb: "return", Arg: ""}, true},
		} {
			got, ok := ParseRoomMarker(tc.out)
			if ok != tc.ok || got != tc.want {
				t.Errorf("ParseRoomMarker(%q) = %+v, %v; want %+v, %v", tc.out, got, ok, tc.want, tc.ok)
			}
		}
	})

	t.Run("lone line mention", func(t *testing.T) {
		participants := []string{"a", "b"}
		for _, tc := range []struct {
			out  string
			want RoomMarker
			ok   bool
		}{
			{"@b", RoomMarker{Verb: "ask-peer", Arg: "b"}, true},
			{" @B? ", RoomMarker{Verb: "ask-peer", Arg: "b"}, true},
			{"@all", RoomMarker{Verb: "ask-peer", Arg: ""}, true},
			{"@room", RoomMarker{Verb: "ask-peer", Arg: ""}, true},
			{"@a", RoomMarker{}, false}, // speaker never echoes
			{"@unknown", RoomMarker{}, false},
			{"hi @b", RoomMarker{}, false},
			{"@b please", RoomMarker{}, false},
		} {
			got, ok := ParseMention(tc.out, participants, "a")
			if ok != tc.ok || got != tc.want {
				t.Errorf("ParseMention(%q) = %+v, %v; want %+v, %v", tc.out, got, ok, tc.want, tc.ok)
			}
		}
	})

	t.Run("trigger prefers marker", func(t *testing.T) {
		out := "@b\n<|room: ask-peer | a|>"
		got, ok := RoomTrigger(out, []string{"a", "b"}, "b")
		if !ok || got.Arg != "a" || got.Verb != "ask-peer" {
			t.Fatalf("RoomTrigger = %+v, %v", got, ok)
		}
	})

	t.Run("marker targets no echo", func(t *testing.T) {
		participants := []string{"a", "b", "c"}
		if got := MarkerTargets(RoomMarker{Verb: "ask-peer", Arg: ""}, participants, "a"); !reflect.DeepEqual(got, []string{"b", "c"}) {
			t.Fatalf("targets all = %v, want [b c]", got)
		}
		if got := MarkerTargets(RoomMarker{Verb: "ask-peer", Arg: "ALL"}, participants, "b"); !reflect.DeepEqual(got, []string{"a", "c"}) {
			t.Fatalf("targets ALL = %v, want [a c]", got)
		}
		if got := MarkerTargets(RoomMarker{Verb: "ask-peer", Arg: "a"}, participants, "a"); len(got) != 0 {
			t.Fatalf("self target = %v, want empty", got)
		}
		if got := MarkerTargets(RoomMarker{Verb: "ask-peer", Arg: "c"}, participants, "a"); !reflect.DeepEqual(got, []string{"c"}) {
			t.Fatalf("named target = %v, want [c]", got)
		}
	})
}

func TestGovernorDecisionEnvelope(t *testing.T) {
	base := GovernorState{
		Participants:    []string{"a", "b"},
		MaxDepth:        2,
		BudgetRemaining: 2,
	}
	settled := base
	settled.Settled = []Activation{
		{Participant: "a", EventID: "a1", FinalOutput: "thinking\n<|room: ask-peer | b|>", Mode: ModeAnswer},
		{Participant: "b", EventID: "b1", FinalOutput: "plain", Mode: ModeAnswer},
	}
	got := (MarkerGovernor{}).Decide(settled)
	if !reflect.DeepEqual(got.Activate, []string{"b"}) || got.SpeakerEventID != "a1" || got.Mode != ModeReact || got.Parallel {
		t.Fatalf("decide = %+v, want react b from a1 serial", got)
	}
	if got.Reason == "" {
		t.Fatal("decide reason is empty")
	}

	reacted := settled
	reacted.ReactedTo = map[string]bool{"a1": true}
	if got := (MarkerGovernor{}).Decide(reacted); len(got.Activate) != 0 {
		t.Fatalf("reacted decision = %+v, want return to human", got)
	}

	noBudget := settled
	noBudget.BudgetRemaining = 0
	if got := (MarkerGovernor{}).Decide(noBudget); len(got.Activate) != 0 || got.Reason != "budget exhausted" {
		t.Fatalf("budget decision = %+v", got)
	}

	atDepth := settled
	atDepth.Depth = 2
	if got := (MarkerGovernor{}).Decide(atDepth); len(got.Activate) != 0 || got.Reason != "peer depth cap" {
		t.Fatalf("depth decision = %+v", got)
	}

	newest := base
	newest.Settled = []Activation{
		{Participant: "a", EventID: "a1", FinalOutput: "@b"},
		{Participant: "b", EventID: "b1", FinalOutput: "@a"},
	}
	if got := (MarkerGovernor{}).Decide(newest); !reflect.DeepEqual(got.Activate, []string{"a"}) || got.SpeakerEventID != "b1" {
		t.Fatalf("newest decision = %+v, want react a from b1", got)
	}

	mention := base
	mention.Settled = []Activation{{Participant: "a", EventID: "a1", FinalOutput: "@b"}}
	if got := (MarkerGovernor{}).Decide(mention); !reflect.DeepEqual(got.Activate, []string{"b"}) || got.Mode != ModeReact {
		t.Fatalf("mention decision = %+v", got)
	}

	selfOnly := base
	selfOnly.Settled = []Activation{{Participant: "a", EventID: "a1", FinalOutput: "<|room: ask-peer | a|>"}}
	if got := (MarkerGovernor{}).Decide(selfOnly); len(got.Activate) != 0 {
		t.Fatalf("self-only decision = %+v, want no activation", got)
	}
}

func TestParseHumanTargets(t *testing.T) {
	participants := []string{"a", "b", "c"}
	if got := ParseHumanTargets("hello", participants); !reflect.DeepEqual(got, participants) {
		t.Fatalf("default targets = %v, want all", got)
	}
	if got := ParseHumanTargets("@b please look", participants); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("@b targets = %v, want [b]", got)
	}
	if got := ParseHumanTargets("ask @b and @a please", participants); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Fatalf("multi targets = %v, want [b a]", got)
	}
	if got := ParseHumanTargets("everyone @all help", participants); !reflect.DeepEqual(got, participants) {
		t.Fatalf("@all targets = %v, want all", got)
	}
	if got := ParseHumanTargets("email me@nowhere.com", participants); !reflect.DeepEqual(got, participants) {
		t.Fatalf("inline email targets = %v, want all", got)
	}
}
