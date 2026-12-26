package room

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	CodeInvalidParams = -32602
	CodeServerError   = -32000

	DataInvalidParams      = "invalid_params"
	DataNotFound           = "not_found"
	DataPathNotAllowed     = "path_not_allowed"
	DataBusy               = "busy"
	DataPlacementStale     = "placement_stale"
	DataUnavailable        = "unavailable"
	DataServiceUnavailable = "service_unavailable"
)

const (
	HarnessPoo    = "poo"
	HarnessAgy    = "agy"
	HarnessClaude = "claude"
	HarnessCodex  = "codex"

	StatusIdle    = "idle"
	StatusWorking = "working"
	StatusWaiting = "waiting"
	StatusErrored = "errored"

	KindHumanInput = "human_input"
	KindHeadOutput = "head_output"
	KindGovernor   = "governor"
	KindSystem     = "system"

	AuthorHuman     = "human"
	AuthorRoom      = "room"
	AuthorSystem    = "system"
	ModeAnswer      = "answer"
	ModeReact       = "react"
	DeliveryStarted = "started"
	DeliverySteered = "steered"
	DeliveryQueued  = "queued"
	PhaseStart      = "start"
	PhaseDelta      = "delta"
	PhaseTool       = "tool"
	PhaseEnd        = "end"
	EventHuman      = "derby/room.event"
	EventStream     = "derby/room.stream"
	EventState      = "derby/room.state"
	DefaultMaxDepth = 2
	DefaultMaxAuto  = 6
)

// EngineError is one JSON-RPC refusal produced by the room engine.
type EngineError struct {
	Code     int
	DataCode string
	Message  string
}

func (e *EngineError) Error() string { return e.Message }

func newEngineError(code int, dataCode, format string, args ...any) *EngineError {
	return &EngineError{Code: code, DataCode: dataCode, Message: fmt.Sprintf(format, args...)}
}

func invalidParamsError(format string, args ...any) *EngineError {
	return newEngineError(CodeInvalidParams, DataInvalidParams, format, args...)
}

func notFoundError(format string, args ...any) *EngineError {
	return newEngineError(CodeServerError, DataNotFound, format, args...)
}

func busyError(format string, args ...any) *EngineError {
	return newEngineError(CodeServerError, DataBusy, format, args...)
}

func serviceUnavailableError(format string, args ...any) *EngineError {
	return newEngineError(CodeServerError, DataServiceUnavailable, format, args...)
}

func asEngineError(err error, dataCode string) *EngineError {
	if err == nil {
		return nil
	}
	if typed, ok := err.(*EngineError); ok {
		return typed
	}
	return newEngineError(CodeServerError, dataCode, "%s", err.Error())
}

var roomIDPattern = regexp.MustCompile(`^rm-[0-9A-HJKMNP-TV-Z]{26}$`)

// ValidHarness reports whether h is a harness a room head can use.
func ValidHarness(h string) bool {
	switch h {
	case HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex:
		return true
	default:
		return false
	}
}

// IsAvenorHarness reports whether h is backed by an Avenor session.
func IsAvenorHarness(h string) bool {
	switch h {
	case HarnessAgy, HarnessClaude, HarnessCodex:
		return true
	default:
		return false
	}
}

// ValidRoomID reports whether id is an rm- prefixed Crockford ULID.
func ValidRoomID(id string) bool { return roomIDPattern.MatchString(id) }

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func newRoomID(now time.Time) string {
	var raw [16]byte
	ms := uint64(now.UTC().UnixMilli())
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	if _, err := rand.Read(raw[6:]); err != nil {
		binary.BigEndian.PutUint64(raw[8:], uint64(now.UnixNano()))
	}
	var out [26]byte
	out[0] = crockford[(raw[0]>>5)&0x07]
	out[1] = crockford[raw[0]&0x1f]
	out[2] = crockford[(raw[1]>>3)&0x1f]
	out[3] = crockford[((raw[1]&0x07)<<2)|((raw[2]>>6)&0x03)]
	out[4] = crockford[(raw[2]>>1)&0x1f]
	out[5] = crockford[((raw[2]&0x01)<<4)|((raw[3]>>4)&0x0f)]
	out[6] = crockford[((raw[3]&0x0f)<<1)|((raw[4]>>7)&0x01)]
	out[7] = crockford[(raw[4]>>2)&0x1f]
	out[8] = crockford[((raw[4]&0x03)<<3)|((raw[5]>>5)&0x07)]
	out[9] = crockford[raw[5]&0x1f]
	var tail [10]byte
	copy(tail[:], raw[6:])
	out[10] = crockford[(tail[0]>>3)&0x1f]
	out[11] = crockford[((tail[0]&0x07)<<2)|((tail[1]>>6)&0x03)]
	out[12] = crockford[(tail[1]>>1)&0x1f]
	out[13] = crockford[((tail[1]&0x01)<<4)|((tail[2]>>4)&0x0f)]
	out[14] = crockford[((tail[2]&0x0f)<<1)|((tail[3]>>7)&0x01)]
	out[15] = crockford[(tail[3]>>2)&0x1f]
	out[16] = crockford[((tail[3]&0x03)<<3)|((tail[4]>>5)&0x07)]
	out[17] = crockford[tail[4]&0x1f]
	out[18] = crockford[(tail[5]>>3)&0x1f]
	out[19] = crockford[((tail[5]&0x07)<<2)|((tail[6]>>6)&0x03)]
	out[20] = crockford[(tail[6]>>1)&0x1f]
	out[21] = crockford[((tail[6]&0x01)<<4)|((tail[7]>>4)&0x0f)]
	out[22] = crockford[((tail[7]&0x0f)<<1)|((tail[8]>>7)&0x01)]
	out[23] = crockford[(tail[8]>>2)&0x1f]
	out[24] = crockford[((tail[8]&0x03)<<3)|((tail[9]>>5)&0x07)]
	out[25] = crockford[tail[9]&0x1f]
	return "rm-" + string(out[:])
}

func reservedHeadName(name string) bool {
	switch strings.ToLower(name) {
	case "all", "room", "human", "system":
		return true
	}
	return false
}

// ValidHeadName reports whether name is an acceptable head name.
func ValidHeadName(name string) bool {
	count := utf8.RuneCountInString(name)
	if count < 1 || count > 32 || reservedHeadName(name) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
		if i == 0 && !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// HeadSpec is the room head creation/attach request shape.
type HeadSpec struct {
	Name      string `json:"name"`
	Harness   string `json:"harness"`
	Model     string `json:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Placement string `json:"placement,omitempty"`
	Role      string `json:"role,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// Head is one room participant backed by a real Derby session.
type Head struct {
	Name        string `json:"name"`
	SessionID   string `json:"session_id"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	Reasoning   string `json:"reasoning,omitempty"`
	Placement   string `json:"placement,omitempty"`
	Role        string `json:"role,omitempty"`
	Status      string `json:"status"`
	ActiveTool  string `json:"active_tool,omitempty"`
	Steer       bool   `json:"steer,omitempty"`
	QueuedCount int    `json:"queued_count,omitempty"`
}

// SendDelivery records how one targeted head received a human room message.
type SendDelivery struct {
	Head   string `json:"head"`
	Action string `json:"action"`
}

// PendingAsk is one head permission request waiting on the operator.
type PendingAsk struct {
	Head      string `json:"head"`
	SessionID string `json:"session_id"`
	AskID     string `json:"ask_id"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
}

// Event is one durable room journal entry.
type Event struct {
	ID         string         `json:"id"`
	Seq        int64          `json:"seq"`
	At         string         `json:"at"`
	Author     string         `json:"author"`
	Kind       string         `json:"kind"`
	Body       string         `json:"body"`
	Targets    []string       `json:"targets,omitempty"`
	Parents    []string       `json:"parents,omitempty"`
	Depth      int            `json:"depth"`
	Mode       string         `json:"mode,omitempty"`
	StopReason string         `json:"stop_reason,omitempty"`
	Deliveries []SendDelivery `json:"deliveries,omitempty"`
}

// Summary is the list-row view of one room.
type Summary struct {
	RoomID             string `json:"room_id"`
	Name               string `json:"name"`
	ProjectID          string `json:"project_id,omitempty"`
	WorkingDir         string `json:"working_dir"`
	HeadCount          int    `json:"head_count"`
	Heads              []Head `json:"heads"`
	TurnActive         bool   `json:"turn_active"`
	PendingPermissions int    `json:"pending_permissions"`
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"updated_at"`
}

// Detail is the full room view.
type Detail struct {
	RoomID         string       `json:"room_id"`
	Name           string       `json:"name"`
	ProjectID      string       `json:"project_id,omitempty"`
	WorkingDir     string       `json:"working_dir"`
	MaxDepth       int          `json:"max_depth"`
	MaxAuto        int          `json:"max_auto"`
	ParallelFanout bool         `json:"parallel_fanout"`
	Heads          []Head       `json:"heads"`
	TurnActive     bool         `json:"turn_active"`
	ActiveHeads    []string     `json:"active_heads"`
	PendingAsks    []PendingAsk `json:"pending_asks"`
	CreatedAt      string       `json:"created_at"`
	UpdatedAt      string       `json:"updated_at"`
}

// EventNotification is the derby/room.event payload.
type EventNotification struct {
	RoomID string `json:"room_id"`
	Event  Event  `json:"event"`
}

// StreamNotification is the derby/room.stream payload.
type StreamNotification struct {
	RoomID     string `json:"room_id"`
	Head       string `json:"head"`
	Phase      string `json:"phase"`
	Text       string `json:"text,omitempty"`
	Tool       string `json:"tool,omitempty"`
	ToolStatus string `json:"tool_status,omitempty"`
}

// StateNotification is the derby/room.state payload.
type StateNotification struct {
	RoomID      string       `json:"room_id"`
	Heads       []Head       `json:"heads"`
	TurnActive  bool         `json:"turn_active"`
	ActiveHeads []string     `json:"active_heads"`
	PendingAsks []PendingAsk `json:"pending_asks"`
}

// GetPage is the room.get result.
type GetPage struct {
	Room    Detail  `json:"room"`
	Events  []Event `json:"events"`
	NextSeq int64   `json:"next_seq"`
	HasMore bool    `json:"has_more"`
}
