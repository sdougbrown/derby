package room

import (
	"regexp"
	"strings"
)

var (
	roomMarkerLine = regexp.MustCompile(`(?i)^<\|room:\s*([a-z-]+)\s*(?:\|\s*([^|>]*?)\s*)?\|>$`)
	mentionLine    = regexp.MustCompile(`^@([a-zA-Z][\w-]*)\??$`)
	humanMention   = regexp.MustCompile(`@([a-zA-Z][\w-]*)`)
)

// RoomMarker is one whole-line room directive: verb plus optional argument.
type RoomMarker struct {
	Verb string
	Arg  string
}

// Activation is one settled head activation inside a human turn.
type Activation struct {
	Participant string
	EventID     string
	Mode        string
	Depth       int
	StopReason  string
	FinalOutput string
	Blocked     bool
}

// GovernorState is the policy input for one turn-decision boundary.
type GovernorState struct {
	HumanInput      string
	Participants    []string
	Settled         []Activation
	ReactedTo       map[string]bool
	Depth           int
	BudgetRemaining int
	MaxDepth        int
}

// Decision is the governor's choice of the next activation round.
type Decision struct {
	Activate       []string
	SpeakerEventID string
	Mode           string
	Reason         string
	Parallel       bool
}

// ParseRoomMarker finds the first whole-line room marker in out.
func ParseRoomMarker(out string) (RoomMarker, bool) {
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		match := roomMarkerLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		return RoomMarker{Verb: strings.ToLower(match[1]), Arg: strings.TrimSpace(match[2])}, true
	}
	return RoomMarker{}, false
}

// ParseMention resolves a lone-line @name mention against the participants.
func ParseMention(out string, participants []string, speaker string) (RoomMarker, bool) {
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		match := mentionLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name := strings.ToLower(match[1])
		if name == "all" || name == "room" {
			return RoomMarker{Verb: "ask-peer", Arg: ""}, true
		}
		for _, participant := range participants {
			if strings.ToLower(participant) == name {
				if participant == speaker {
					continue
				}
				return RoomMarker{Verb: "ask-peer", Arg: participant}, true
			}
		}
	}
	return RoomMarker{}, false
}

// RoomTrigger returns an explicit marker if present, else a resolving mention.
func RoomTrigger(out string, participants []string, speaker string) (RoomMarker, bool) {
	if marker, ok := ParseRoomMarker(out); ok {
		return marker, true
	}
	return ParseMention(out, participants, speaker)
}

// MarkerTargets resolves a marker to participant names, enforcing no-echo.
func MarkerTargets(marker RoomMarker, participants []string, speaker string) []string {
	wanted := make([]string, 0, len(participants))
	arg := strings.ToLower(strings.TrimSpace(marker.Arg))
	if arg == "" || arg == "all" {
		wanted = append(wanted, participants...)
	} else {
		for _, participant := range participants {
			if strings.ToLower(participant) == arg {
				wanted = append(wanted, participant)
			}
		}
	}
	targets := make([]string, 0, len(wanted))
	for _, participant := range wanted {
		if participant == speaker {
			continue
		}
		targets = append(targets, participant)
	}
	return targets
}

// MarkerGovernor is Ettin's deterministic marker-driven turn governor.
type MarkerGovernor struct{}

// Decide chooses the next activation round within the coordinator's envelope.
func (MarkerGovernor) Decide(state GovernorState) Decision {
	if state.BudgetRemaining <= 0 {
		return Decision{Reason: "budget exhausted"}
	}
	if state.Depth >= state.MaxDepth {
		return Decision{Reason: "peer depth cap"}
	}
	for i := len(state.Settled) - 1; i >= 0; i-- {
		activation := state.Settled[i]
		if state.ReactedTo[activation.EventID] {
			continue
		}
		marker, ok := RoomTrigger(activation.FinalOutput, state.Participants, activation.Participant)
		if !ok || marker.Verb != "ask-peer" {
			continue
		}
		targets := MarkerTargets(marker, state.Participants, activation.Participant)
		if len(targets) == 0 {
			continue
		}
		scope := "all peers"
		arg := strings.ToLower(strings.TrimSpace(marker.Arg))
		if arg != "" && arg != "all" {
			scope = "→ " + strings.Join(targets, ",")
		}
		via := "mention"
		if _, ok := ParseRoomMarker(activation.FinalOutput); ok {
			via = "marker"
		}
		return Decision{
			Activate:       targets,
			SpeakerEventID: activation.EventID,
			Mode:           ModeReact,
			Reason:         "ask-peer " + via + " in " + activation.EventID + " (" + scope + ")",
			Parallel:       false,
		}
	}
	return Decision{Reason: "no peer request"}
}

// ParseHumanTargets extracts explicit @name targets from human input, defaulting
// to every participant when no known mention resolves.
func ParseHumanTargets(text string, participants []string) []string {
	all := append([]string(nil), participants...)
	matches := humanMention.FindAllStringSubmatchIndex(text, -1)
	seen := map[string]bool{}
	targets := make([]string, 0)
	for _, match := range matches {
		start := match[0]
		if start > 0 {
			prev := text[start-1]
			if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '@' {
				continue
			}
		}
		name := strings.ToLower(text[match[2]:match[3]])
		if name == "all" || name == "room" {
			return all
		}
		for _, participant := range participants {
			if strings.ToLower(participant) != name {
				continue
			}
			key := strings.ToLower(participant)
			if seen[key] {
				break
			}
			seen[key] = true
			targets = append(targets, participant)
			break
		}
	}
	if len(targets) == 0 {
		return all
	}
	return targets
}
