package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/room"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func roomHeadKey(head room.Head) string { return head.Name + "\x00" + head.SessionID }

func newRoomSubmissionID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "room-" + hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("room-%d", time.Now().UnixNano())
}

func roomDriverError(dataCode, format string, args ...any) *room.EngineError {
	code := room.CodeServerError
	if dataCode == room.DataInvalidParams {
		code = room.CodeInvalidParams
	}
	return &room.EngineError{Code: code, DataCode: dataCode, Message: fmt.Sprintf(format, args...)}
}

func mapHarnessError(err *harness.EngineError) *room.EngineError {
	if err == nil {
		return nil
	}
	dataCode := room.DataServiceUnavailable
	switch err.DataCode {
	case harness.DataInvalidParams, harness.DataUnknownField:
		dataCode = room.DataInvalidParams
	case harness.DataSessionNotFound, harness.DataRunNotFound:
		dataCode = room.DataNotFound
	case harness.DataBusy, harness.DataSubmissionConflict:
		dataCode = room.DataBusy
	case harness.DataPlacementStale:
		dataCode = room.DataPlacementStale
	case harness.DataPlacementUnavailable, harness.DataUnavailable, harness.DataNotInitialized, harness.DataSessionClosed, harness.DataSessionBroken, harness.DataUnsupported:
		dataCode = room.DataUnavailable
	default:
		if err.DataCode != "" {
			dataCode = room.DataServiceUnavailable
		}
	}
	code := room.CodeServerError
	if dataCode == room.DataInvalidParams {
		code = room.CodeInvalidParams
	}
	return &room.EngineError{Code: code, DataCode: dataCode, Message: err.Message}
}

func mapPooError(rerr *rpcError, fallback string) *room.EngineError {
	if rerr == nil {
		return nil
	}
	dataCode := fallback
	var data rpcErrorData
	if len(rerr.Data) > 0 && json.Unmarshal(rerr.Data, &data) == nil && data.Code != "" {
		dataCode = data.Code
	}
	mapped := mapPooDataCode(dataCode)
	message := rerr.Message
	if message == "" && data.Detail != "" {
		message = data.Detail
	}
	if message == "" {
		message = "poo server refused the request"
	}
	code := room.CodeServerError
	if mapped == room.DataInvalidParams {
		code = room.CodeInvalidParams
	}
	return &room.EngineError{Code: code, DataCode: mapped, Message: message}
}

func mapPooDataCode(code string) string {
	switch code {
	case "invalid_params", "unknown_field", "invalid_settings", "unsupported_mode":
		return room.DataInvalidParams
	case "session_not_found", "run_not_found", "not_running":
		return room.DataNotFound
	case "busy", "submission_conflict":
		return room.DataBusy
	case "placement_stale":
		return room.DataPlacementStale
	case "unavailable", "not_initialized", "unsupported", "session_closed", "session_broken", "method_not_found":
		return room.DataUnavailable
	case room.DataNotFound, room.DataPathNotAllowed, room.DataServiceUnavailable:
		return code
	default:
		return room.DataServiceUnavailable
	}
}

// compositeHeadDriver routes room head operations to poo or Avenor heads.
type compositeHeadDriver struct {
	poo    *pooHeadDriver
	avenor *avenorHeadDriver
}

func newCompositeHeadDriver(poo *pooHeadDriver, avenor *avenorHeadDriver) compositeHeadDriver {
	return compositeHeadDriver{poo: poo, avenor: avenor}
}

func (d compositeHeadDriver) CreateHead(ctx context.Context, workingDir, projectID, roomID string, spec room.HeadSpec) (string, error) {
	if spec.Harness == room.HarnessPoo {
		if d.poo == nil {
			return "", roomDriverError(room.DataUnavailable, "poo head driver is unavailable")
		}
		return d.poo.CreateHead(ctx, workingDir, projectID, roomID, spec)
	}
	if room.IsAvenorHarness(spec.Harness) {
		if d.avenor == nil {
			return "", roomDriverError(room.DataUnavailable, "avenor head driver is unavailable")
		}
		return d.avenor.CreateHead(ctx, workingDir, projectID, roomID, spec)
	}
	return "", roomDriverError(room.DataInvalidParams, "head harness must be %q, %q, %q, or %q",
		room.HarnessPoo, room.HarnessAgy, room.HarnessClaude, room.HarnessCodex)
}

func (d compositeHeadDriver) BindSessionToRoom(sessionID, roomID string) error {
	if strings.HasPrefix(sessionID, "av-") {
		if d.avenor != nil && d.avenor.bindings != nil {
			return d.avenor.bindings.SetRoom(sessionID, roomID)
		}
		return nil
	}
	if d.poo != nil && d.poo.bindings != nil {
		return d.poo.bindings.SetRoom(sessionID, roomID)
	}
	return nil
}

func (d compositeHeadDriver) ValidateExistingSession(ctx context.Context, sessionID string) (string, string, error) {
	if strings.HasPrefix(sessionID, "av-") {
		if d.avenor == nil {
			return "", "", roomDriverError(room.DataUnavailable, "avenor head driver is unavailable")
		}
		return d.avenor.ValidateExistingSession(ctx, sessionID)
	}
	if d.poo == nil {
		return "", "", roomDriverError(room.DataUnavailable, "poo head driver is unavailable")
	}
	return d.poo.ValidateExistingSession(ctx, sessionID)
}

func (d compositeHeadDriver) Prompt(ctx context.Context, head room.Head, prompt string, cb room.HeadCallbacks) (room.PromptResult, error) {
	if head.Harness == room.HarnessPoo {
		if d.poo == nil {
			return room.PromptResult{}, roomDriverError(room.DataUnavailable, "poo head driver is unavailable")
		}
		return d.poo.Prompt(ctx, head, prompt, cb)
	}
	if room.IsAvenorHarness(head.Harness) {
		if d.avenor == nil {
			return room.PromptResult{}, roomDriverError(room.DataUnavailable, "avenor head driver is unavailable")
		}
		return d.avenor.Prompt(ctx, head, prompt, cb)
	}
	return room.PromptResult{}, roomDriverError(room.DataInvalidParams, "unknown head harness %q", head.Harness)
}

func (d compositeHeadDriver) Cancel(ctx context.Context, head room.Head) error {
	if head.Harness == room.HarnessPoo {
		if d.poo == nil {
			return nil
		}
		return d.poo.Cancel(ctx, head)
	}
	if room.IsAvenorHarness(head.Harness) {
		if d.avenor == nil {
			return nil
		}
		return d.avenor.Cancel(ctx, head)
	}
	return nil
}

func (d compositeHeadDriver) AnswerPermission(ctx context.Context, head room.Head, askID, decision string) (bool, error) {
	if head.Harness == room.HarnessPoo {
		if d.poo == nil {
			return false, nil
		}
		return d.poo.AnswerPermission(ctx, head, askID, decision)
	}
	if room.IsAvenorHarness(head.Harness) {
		if d.avenor == nil {
			return false, nil
		}
		return d.avenor.AnswerPermission(ctx, head, askID, decision)
	}
	return false, nil
}

func (d compositeHeadDriver) CanSteer(head room.Head) bool {
	if head.Harness == room.HarnessPoo && d.poo != nil {
		return d.poo.CanSteer(head)
	}
	if room.IsAvenorHarness(head.Harness) && d.avenor != nil {
		return d.avenor.CanSteer(head)
	}
	return false
}

func (d compositeHeadDriver) Steer(ctx context.Context, head room.Head, text string) error {
	if head.Harness == room.HarnessPoo {
		if d.poo == nil {
			return roomDriverError(room.DataUnavailable, "poo head driver is unavailable")
		}
		return d.poo.Steer(ctx, head, text)
	}
	if room.IsAvenorHarness(head.Harness) {
		if d.avenor == nil {
			return roomDriverError(room.DataUnavailable, "avenor head driver is unavailable")
		}
		return d.avenor.Steer(ctx, head, text)
	}
	return roomDriverError(room.DataUnavailable, "harness %q does not support steering", head.Harness)
}

func (d compositeHeadDriver) ReadSessionHandoff(ctx context.Context, sessionID, harnessName, workingDir string) (string, error) {
	if strings.HasPrefix(sessionID, "av-") {
		if d.avenor == nil {
			return "", nil
		}
		return d.avenor.ReadSessionHandoff(ctx, sessionID, harnessName, workingDir)
	}
	if d.poo == nil {
		return "", nil
	}
	return d.poo.ReadSessionHandoff(ctx, sessionID, harnessName, workingDir)
}

func (d compositeHeadDriver) CloseHeadSession(ctx context.Context, harnessName, sessionID string) error {
	if strings.HasPrefix(sessionID, "av-") || room.IsAvenorHarness(harnessName) {
		if d.avenor == nil {
			return nil
		}
		return d.avenor.CloseHeadSession(ctx, harnessName, sessionID)
	}
	if d.poo == nil {
		return nil
	}
	return d.poo.CloseHeadSession(ctx, harnessName, sessionID)
}

const (
	handoffHistoryLimit = 200
	handoffMaxBytes     = 12 << 10
	handoffItemMaxBytes = 1200
)

type handoffHistoryItem struct {
	Seq     int64  `json:"seq"`
	Type    string `json:"type"`
	Role    string `json:"role"`
	Origin  string `json:"origin"`
	Text    string `json:"text"`
	Summary string `json:"summary"`
	Tool    string `json:"tool"`
}

func truncateHandoffUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	cut := maxBytes - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\n\r") + ellipsis
}

// formatSessionHandoff builds a bounded deterministic context digest from
// already-stored session history with zero extra LLM calls.
func formatSessionHandoff(sessionID, harnessName, workingDir string, items []handoffHistoryItem) string {
	if len(items) == 0 {
		return ""
	}
	var compactions []string
	var turns []string
	var tools []string
	seenTools := map[string]bool{}
	for _, item := range items {
		t := strings.TrimSpace(item.Text)
		if t == "" {
			t = strings.TrimSpace(item.Summary)
		}
		if item.Tool != "" && !seenTools[item.Tool] {
			seenTools[item.Tool] = true
			tools = append(tools, item.Tool)
		}
		if item.Type == "compaction.ended" || strings.EqualFold(item.Origin, "compaction") {
			if t != "" {
				compactions = append(compactions, truncateHandoffUTF8(t, handoffItemMaxBytes))
			}
			continue
		}
		if t == "" {
			continue
		}
		switch {
		case item.Role == "user" || item.Type == "message.user" || item.Type == "input.user" || item.Type == "prompt":
			turns = append(turns, "User: "+truncateHandoffUTF8(t, handoffItemMaxBytes))
		case item.Role == "assistant" || item.Type == "message.assistant" || item.Type == "assistant":
			turns = append(turns, "Assistant: "+truncateHandoffUTF8(t, handoffItemMaxBytes))
		}
	}
	if len(compactions) == 0 && len(turns) == 0 && len(tools) == 0 {
		return ""
	}
	var header strings.Builder
	fmt.Fprintf(&header, "Attached session handoff (session %s", sessionID)
	if harnessName != "" {
		fmt.Fprintf(&header, ", harness %s", harnessName)
	}
	if workingDir != "" {
		fmt.Fprintf(&header, ", dir %s", workingDir)
	}
	header.WriteString("):")
	if len(tools) > 0 {
		header.WriteString("\nTools used: " + strings.Join(tools, ", "))
	}
	if len(compactions) > 0 {
		header.WriteString("\nPrior compaction:\n" + compactions[len(compactions)-1])
	}
	const recentHeader = "\nRecent turns:\n"
	budget := handoffMaxBytes - header.Len() - len(recentHeader)
	if budget <= 0 {
		return truncateHandoffUTF8(header.String(), handoffMaxBytes)
	}
	var selected []string
	used := 0
	for i := len(turns) - 1; i >= 0; i-- {
		line := turns[i]
		need := len(line)
		if len(selected) > 0 {
			need++
		}
		if used+need > budget {
			if len(selected) == 0 && budget > 16 {
				selected = append(selected, truncateHandoffUTF8(line, budget))
			}
			break
		}
		selected = append(selected, line)
		used += need
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	if len(selected) > 0 {
		header.WriteString(recentHeader)
		header.WriteString(strings.Join(selected, "\n"))
	}
	return truncateHandoffUTF8(header.String(), handoffMaxBytes)
}

type pooClientCapabilities struct {
	PermissionAnswers bool `json:"permission_answers,omitempty"`
}

type pooRoomClient struct {
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Capabilities *pooClientCapabilities `json:"capabilities,omitempty"`
}

type pooRoomInitializeParams struct {
	ProtocolVersions []int         `json:"protocol_versions"`
	Client           pooRoomClient `json:"client"`
}

type pooActiveRun struct {
	key  string
	conn upstreamConn

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]json.RawMessage
	runID   string
}

func (r *pooActiveRun) setRunID(id string) {
	r.mu.Lock()
	r.runID = id
	r.mu.Unlock()
}

func (r *pooActiveRun) getRunID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runID
}

func (r *pooActiveRun) addPending(askID string, requestID json.RawMessage) {
	r.mu.Lock()
	if r.pending == nil {
		r.pending = map[string]json.RawMessage{}
	}
	r.pending[askID] = requestID
	r.mu.Unlock()
}

func (r *pooActiveRun) removePending(askID string) bool {
	r.mu.Lock()
	_, ok := r.pending[askID]
	if ok {
		delete(r.pending, askID)
	}
	r.mu.Unlock()
	return ok
}

func (r *pooActiveRun) writeLine(ctx context.Context, line []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.conn.WriteLine(ctx, line)
}

func (r *pooActiveRun) answer(ctx context.Context, askID, decision string) (bool, error) {
	r.mu.Lock()
	requestID, ok := r.pending[askID]
	r.mu.Unlock()
	if !ok {
		return false, nil
	}
	result, err := json.Marshal(struct {
		Decision string `json:"decision"`
	}{Decision: decision})
	if err != nil {
		return false, err
	}
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{JSONRPC: "2.0", ID: requestID, Result: result})
	if err != nil {
		return false, err
	}
	if err := r.writeLine(ctx, line); err != nil {
		return false, err
	}
	r.removePending(askID)
	return true, nil
}

func (r *pooActiveRun) replyError(ctx context.Context, requestID json.RawMessage, code int, message string) {
	encodedMessage, _ := json.Marshal(message)
	errorPayload := fmt.Sprintf(`{"code":%d,"message":%s}`, code, encodedMessage)
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   json.RawMessage `json:"error"`
	}{JSONRPC: "2.0", ID: requestID, Error: json.RawMessage(errorPayload)})
	if err != nil {
		return
	}
	_ = r.writeLine(ctx, line)
}

type pooHeadDriver struct {
	socket   string
	version  string
	bindings *store.Bindings
	up       upstream

	mu     sync.Mutex
	active map[string]*pooActiveRun
}

func (d *pooHeadDriver) dial(ctx context.Context) (upstreamConn, error) {
	if d.up != nil {
		return d.up.Dial(ctx)
	}
	if strings.TrimSpace(d.socket) == "" {
		return nil, errors.New("poo server socket is not configured")
	}
	return (unixUpstream{path: d.socket}).Dial(ctx)
}

func (d *pooHeadDriver) initialize(ctx context.Context, conn upstreamConn, permissionAnswers bool) error {
	client := pooRoomClient{Name: "derbyd-room", Version: d.version}
	if permissionAnswers {
		client.Capabilities = &pooClientCapabilities{PermissionAnswers: true}
	}
	_, rerr, err := pooCall(ctx, conn, "poo/initialize", pooRoomInitializeParams{
		ProtocolVersions: []int{1},
		Client:           client,
	})
	if err != nil {
		return roomDriverError(room.DataUnavailable, "initialize poo server: %v", err)
	}
	if rerr != nil {
		return mapPooError(rerr, room.DataUnavailable)
	}
	return nil
}

func (d *pooHeadDriver) CreateHead(ctx context.Context, workingDir, projectID, roomID string, spec room.HeadSpec) (string, error) {
	if spec.Placement != "" {
		return "", roomDriverError(room.DataInvalidParams, "placement for poo heads is not supported")
	}
	if strings.TrimSpace(workingDir) == "" {
		return "", roomDriverError(room.DataInvalidParams, "working_dir is required")
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return "", roomDriverError(room.DataUnavailable, "connect poo server: %v", err)
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return "", err
	}
	params := map[string]any{"working_dir": workingDir}
	if spec.Model != "" {
		params["models"] = map[string]string{"chat": spec.Model}
	}
	raw, rerr, err := pooCall(ctx, conn, "session/create", params)
	if err != nil {
		return "", roomDriverError(room.DataUnavailable, "session/create: %v", err)
	}
	if rerr != nil {
		return "", mapPooError(rerr, room.DataServiceUnavailable)
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.SessionID == "" {
		return "", roomDriverError(room.DataServiceUnavailable, "session/create named no session")
	}
	if spec.Reasoning != "" {
		_, rerr, err := pooCall(ctx, conn, "session/configure", map[string]any{
			"session_id": created.SessionID,
			"reasoning":  spec.Reasoning,
		})
		if err != nil {
			return "", roomDriverError(room.DataUnavailable, "session/configure: %v", err)
		}
		if rerr != nil {
			pooCloseBestEffort(conn, created.SessionID)
			return "", mapPooError(rerr, room.DataInvalidParams)
		}
	}
	if d.bindings != nil {
		if err := d.bindings.PublishForRoom(created.SessionID, projectID, workingDir, room.HarnessPoo, "", roomID); err != nil {
			pooCloseBestEffort(conn, created.SessionID)
			return "", roomDriverError(room.DataServiceUnavailable, "publish session binding: %v", err)
		}
	}
	return created.SessionID, nil
}

func pooCloseBestEffort(conn upstreamConn, sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, _ = pooCall(ctx, conn, "session/close", map[string]any{"session_id": sessionID})
}

func (d *pooHeadDriver) ValidateExistingSession(ctx context.Context, sessionID string) (string, string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", "", roomDriverError(room.DataInvalidParams, "session_id is required")
	}
	if d.bindings != nil {
		if row, ok := d.bindings.Lookup(sessionID); ok && row.Deleted {
			return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
		}
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return "", "", roomDriverError(room.DataUnavailable, "connect poo server: %v", err)
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return "", "", err
	}
	before := ""
	for {
		params := map[string]any{"limit": pooSessionListLimit}
		if before != "" {
			params["before"] = before
		}
		raw, rerr, err := pooCall(ctx, conn, "session/list", params)
		if err != nil {
			return "", "", roomDriverError(room.DataUnavailable, "look up poo session: %v", err)
		}
		if rerr != nil {
			return "", "", mapPooError(rerr, room.DataUnavailable)
		}
		var page struct {
			Sessions []pooListedSession `json:"sessions"`
			HasMore  bool               `json:"has_more"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return "", "", roomDriverError(room.DataServiceUnavailable, "decode poo session list: %v", err)
		}
		for _, row := range page.Sessions {
			if row.SessionID == sessionID {
				return room.HarnessPoo, row.WorkingDir, nil
			}
		}
		if !page.HasMore || len(page.Sessions) == 0 {
			return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
		}
		last := page.Sessions[len(page.Sessions)-1].SessionID
		if last == "" || last == before {
			return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
		}
		before = last
	}
}

func (d *pooHeadDriver) attachSession(ctx context.Context, conn upstreamConn, sessionID string) error {
	_, rerr, err := pooCall(ctx, conn, "session/attach", map[string]any{"session_id": sessionID, "after_seq": 0})
	if err == nil && rerr == nil {
		return nil
	}
	if err != nil {
		return roomDriverError(room.DataUnavailable, "session/attach: %v", err)
	}
	// The poo server restarted or no longer holds the session; reload it from
	// durable storage and attach to the fresh opening.
	_, loadErr, err := pooCall(ctx, conn, "session/load", map[string]any{"session_id": sessionID})
	if err != nil {
		return roomDriverError(room.DataUnavailable, "session/load: %v", err)
	}
	if loadErr != nil {
		return mapPooError(loadErr, room.DataNotFound)
	}
	_, rerr, err = pooCall(ctx, conn, "session/attach", map[string]any{"session_id": sessionID, "after_seq": 0})
	if err != nil {
		return roomDriverError(room.DataUnavailable, "session/attach: %v", err)
	}
	if rerr != nil {
		return mapPooError(rerr, room.DataServiceUnavailable)
	}
	return nil
}

type pooWireEvent struct {
	Type   string `json:"type"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Tool   string `json:"tool"`
	Handle string `json:"handle"`
	Reason string `json:"reason"`
	Detail *struct {
		Text string `json:"text"`
	} `json:"detail"`
}

func toolName(tool, handle string) string {
	if tool != "" {
		return tool
	}
	if handle != "" {
		return handle
	}
	return "tool"
}

func (d *pooHeadDriver) registerActive(run *pooActiveRun) {
	d.mu.Lock()
	if d.active == nil {
		d.active = map[string]*pooActiveRun{}
	}
	d.active[run.key] = run
	d.mu.Unlock()
}

func (d *pooHeadDriver) unregisterActive(run *pooActiveRun) {
	d.mu.Lock()
	if d.active[run.key] == run {
		delete(d.active, run.key)
	}
	d.mu.Unlock()
}

func (d *pooHeadDriver) lookupActive(head room.Head) *pooActiveRun {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active[roomHeadKey(head)]
}

func (d *pooHeadDriver) Prompt(ctx context.Context, head room.Head, prompt string, cb room.HeadCallbacks) (room.PromptResult, error) {
	if head.SessionID == "" {
		return room.PromptResult{}, roomDriverError(room.DataInvalidParams, "head has no session")
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return room.PromptResult{}, roomDriverError(room.DataUnavailable, "connect poo server: %v", err)
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, true); err != nil {
		return room.PromptResult{}, err
	}
	if err := d.attachSession(ctx, conn, head.SessionID); err != nil {
		return room.PromptResult{}, err
	}
	run := &pooActiveRun{
		key:     roomHeadKey(head),
		conn:    conn,
		pending: map[string]json.RawMessage{},
	}
	d.registerActive(run)
	defer d.unregisterActive(run)
	requestID := "room-prompt"
	params, err := json.Marshal(map[string]any{
		"session_id":    head.SessionID,
		"text":          prompt,
		"submission_id": newRoomSubmissionID(),
	})
	if err != nil {
		return room.PromptResult{}, err
	}
	idRaw, err := json.Marshal(requestID)
	if err != nil {
		return room.PromptResult{}, err
	}
	line, err := encodeRPCRequest(idRaw, "run/prompt", params)
	if err != nil {
		return room.PromptResult{}, err
	}
	if err := conn.WriteLine(ctx, line); err != nil {
		return room.PromptResult{}, roomDriverError(room.DataUnavailable, "run/prompt: %v", err)
	}
	var final strings.Builder
	accepted := false
	var settled *pooWireEvent
	for !accepted || settled == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			d.cancelRunBestEffort(head.SessionID, run.getRunID())
			return room.PromptResult{FinalText: final.String(), StopReason: "aborted", Blocked: true}, ctxErr
		}
		rawLine, readErr := conn.ReadLine(ctx)
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				d.cancelRunBestEffort(head.SessionID, run.getRunID())
				return room.PromptResult{FinalText: final.String(), StopReason: "aborted", Blocked: true}, ctxErr
			}
			if errors.Is(readErr, io.EOF) {
				readErr = errors.New("poo server closed the connection")
			}
			return room.PromptResult{FinalText: final.String()}, roomDriverError(room.DataUnavailable, "read poo event: %v", readErr)
		}
		var env rpcEnvelope
		if json.Unmarshal(rawLine, &env) != nil {
			continue
		}
		if env.Method == "" && len(env.ID) > 0 {
			var id string
			if json.Unmarshal(env.ID, &id) != nil || id != requestID {
				continue
			}
			if len(env.Error) > 0 && !isJSONNull(env.Error) {
				var rerr rpcError
				if json.Unmarshal(env.Error, &rerr) == nil {
					return room.PromptResult{FinalText: final.String()}, mapPooError(&rerr, room.DataServiceUnavailable)
				}
				return room.PromptResult{FinalText: final.String()}, roomDriverError(room.DataServiceUnavailable, "run/prompt refused")
			}
			var result struct {
				RunID string `json:"run_id"`
			}
			if len(env.Result) > 0 && json.Unmarshal(env.Result, &result) == nil {
				run.setRunID(result.RunID)
			}
			accepted = true
			continue
		}
		if env.Method != "" && len(env.ID) > 0 && string(env.ID) != "null" {
			if env.Method == "permission/ask" {
				var ask struct {
					SessionID string `json:"session_id"`
					AskID     string `json:"ask_id"`
					Tool      string `json:"tool"`
					Summary   string `json:"summary"`
				}
				if json.Unmarshal(env.Params, &ask) == nil && ask.AskID != "" {
					run.addPending(ask.AskID, append(json.RawMessage(nil), env.ID...))
					if cb.OnPermission != nil {
						cb.OnPermission(room.PendingAsk{
							Head:      head.Name,
							SessionID: head.SessionID,
							AskID:     ask.AskID,
							Tool:      ask.Tool,
							Summary:   ask.Summary,
						})
					}
				}
			} else {
				run.replyError(ctx, env.ID, -32601, "unsupported server request")
			}
			continue
		}
		switch env.Method {
		case "event":
			var ev pooWireEvent
			if json.Unmarshal(env.Params, &ev) != nil {
				continue
			}
			switch ev.Type {
			case "message.delta":
				if ev.Kind == "" || ev.Kind == "text" {
					if ev.Text != "" {
						final.WriteString(ev.Text)
						if cb.OnDelta != nil {
							cb.OnDelta(ev.Text)
						}
					}
				}
			case "tool.call":
				if cb.OnTool != nil {
					cb.OnTool(toolName(ev.Tool, ev.Handle), "call")
				}
			case "tool.result":
				if cb.OnTool != nil {
					cb.OnTool(toolName(ev.Tool, ev.Handle), "result")
				}
			case "run.settled":
				settled = &ev
			}
		case "permission/resolved":
			var resolved struct {
				AskID string `json:"ask_id"`
			}
			if json.Unmarshal(env.Params, &resolved) == nil && resolved.AskID != "" {
				run.removePending(resolved.AskID)
				if cb.OnPermissionResolved != nil {
					cb.OnPermissionResolved(resolved.AskID)
				}
			}
		}
	}
	text := final.String()
	if text == "" && settled != nil && settled.Detail != nil {
		text = settled.Detail.Text
	}
	reason := ""
	if settled != nil {
		reason = settled.Reason
	}
	blocked := reason != "" && reason != "end_turn" && reason != "stop" && reason != "completed"
	return room.PromptResult{FinalText: text, StopReason: reason, Blocked: blocked}, nil
}

func (d *pooHeadDriver) cancelRunBestEffort(sessionID, runID string) {
	if runID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = d.cancelRun(ctx, sessionID, runID)
}

func (d *pooHeadDriver) cancelRun(ctx context.Context, sessionID, runID string) error {
	if runID == "" {
		return nil
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return roomDriverError(room.DataUnavailable, "connect poo server: %v", err)
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return err
	}
	_, rerr, err := pooCall(ctx, conn, "run/cancel", map[string]any{
		"session_id": sessionID,
		"run_id":     runID,
	})
	if err != nil {
		return roomDriverError(room.DataUnavailable, "run/cancel: %v", err)
	}
	if rerr != nil {
		var data rpcErrorData
		if rerr.Data != nil && json.Unmarshal(rerr.Data, &data) == nil && data.Code == "run_not_found" {
			return nil
		}
		return mapPooError(rerr, room.DataServiceUnavailable)
	}
	return nil
}

func (d *pooHeadDriver) Cancel(ctx context.Context, head room.Head) error {
	run := d.lookupActive(head)
	if run == nil {
		return nil
	}
	return d.cancelRun(ctx, head.SessionID, run.getRunID())
}

func (d *pooHeadDriver) AnswerPermission(ctx context.Context, head room.Head, askID, decision string) (bool, error) {
	run := d.lookupActive(head)
	if run == nil {
		return false, nil
	}
	resolved, err := run.answer(ctx, askID, decision)
	if err != nil {
		return false, roomDriverError(room.DataUnavailable, "answer permission: %v", err)
	}
	return resolved, nil
}

func (d *pooHeadDriver) CanSteer(head room.Head) bool {
	return head.Harness == room.HarnessPoo
}

func (d *pooHeadDriver) Steer(ctx context.Context, head room.Head, text string) error {
	if head.SessionID == "" {
		return roomDriverError(room.DataInvalidParams, "head has no session")
	}
	if d.lookupActive(head) == nil {
		return roomDriverError(room.DataNotFound, "head %q has no active run", head.Name)
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return roomDriverError(room.DataUnavailable, "connect poo server: %v", err)
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return err
	}
	_, rerr, err := pooCall(ctx, conn, "run/message", map[string]any{
		"session_id":    head.SessionID,
		"text":          text,
		"mode":          "steer",
		"submission_id": newRoomSubmissionID(),
	})
	if err != nil {
		return roomDriverError(room.DataUnavailable, "run/message: %v", err)
	}
	if rerr != nil {
		return mapPooError(rerr, room.DataServiceUnavailable)
	}
	return nil
}

func (d *pooHeadDriver) ReadSessionHandoff(ctx context.Context, sessionID, harnessName, workingDir string) (string, error) {
	conn, err := d.dial(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return "", err
	}
	params := map[string]any{
		"session_id":       sessionID,
		"limit":            handoffHistoryLimit,
		"include_thinking": false,
	}
	raw, rerr, err := pooCall(ctx, conn, "session/history", params)
	if err != nil {
		return "", err
	}
	if rerr != nil {
		if mapped := mapPooError(rerr, room.DataServiceUnavailable); mapped.DataCode == room.DataNotFound {
			if _, loadErr, lErr := pooCall(ctx, conn, "session/load", map[string]any{"session_id": sessionID}); lErr == nil && loadErr == nil {
				raw, rerr, err = pooCall(ctx, conn, "session/history", params)
				if err != nil {
					return "", err
				}
			}
		}
		if rerr != nil {
			return "", mapPooError(rerr, room.DataServiceUnavailable)
		}
	}
	var result struct {
		Items []handoffHistoryItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	return formatSessionHandoff(sessionID, harnessName, workingDir, result.Items), nil
}

func (d *pooHeadDriver) CloseHeadSession(ctx context.Context, _, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := d.initialize(ctx, conn, false); err != nil {
		return err
	}
	_, rerr, err := pooCall(ctx, conn, "session/close", map[string]any{"session_id": sessionID})
	if err != nil {
		return err
	}
	if rerr != nil {
		return mapPooError(rerr, room.DataServiceUnavailable)
	}
	return nil
}

// avenorHeadDriver adapts in-process Avenor sessions to the room HeadDriver.
type avenorHeadDriver struct {
	engine   *harness.Manager
	bindings *store.Bindings

	mu     sync.Mutex
	active map[string]*avenorActiveRun
}

type avenorActiveRun struct {
	target *roomHarnessTarget
	mu     sync.Mutex
	runID  string
}

func (r *avenorActiveRun) setRunID(id string) {
	r.mu.Lock()
	r.runID = id
	r.mu.Unlock()
}

func (r *avenorActiveRun) getRunID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runID
}

func (d *avenorHeadDriver) registerActive(run *avenorActiveRun, key string) {
	d.mu.Lock()
	if d.active == nil {
		d.active = map[string]*avenorActiveRun{}
	}
	d.active[key] = run
	d.mu.Unlock()
}

func (d *avenorHeadDriver) unregisterActive(key string, run *avenorActiveRun) {
	d.mu.Lock()
	if d.active[key] == run {
		delete(d.active, key)
	}
	d.mu.Unlock()
}

func (d *avenorHeadDriver) lookupActive(head room.Head) *avenorActiveRun {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active[roomHeadKey(head)]
}

func (d *avenorHeadDriver) CreateHead(ctx context.Context, workingDir, projectID, roomID string, spec room.HeadSpec) (string, error) {
	if d.engine == nil {
		return "", roomDriverError(room.DataUnavailable, "avenor session engine is unavailable")
	}
	info, rerr := d.engine.Create(ctx, harness.CreateRequest{
		Harness:    spec.Harness,
		WorkingDir: workingDir,
		ProjectID:  projectID,
		Model:      spec.Model,
		Thinking:   spec.Reasoning,
		Placement:  spec.Placement,
	}, nil)
	if rerr != nil {
		return "", mapHarnessError(rerr)
	}
	if d.bindings != nil {
		if err := d.bindings.PublishForRoom(info.SessionID, projectID, workingDir, spec.Harness, spec.Placement, roomID); err != nil {
			closeParams, _ := json.Marshal(map[string]string{"session_id": info.SessionID})
			_, _ = d.engine.Dispatch("session/close", closeParams, nil)
			return "", roomDriverError(room.DataServiceUnavailable, "publish session binding: %v", err)
		}
	}
	return info.SessionID, nil
}

func (d *avenorHeadDriver) ValidateExistingSession(ctx context.Context, sessionID string) (string, string, error) {
	if d.engine == nil {
		return "", "", roomDriverError(room.DataUnavailable, "avenor session engine is unavailable")
	}
	if !strings.HasPrefix(sessionID, "av-") {
		return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
	}
	if d.bindings != nil {
		if row, ok := d.bindings.Lookup(sessionID); ok && row.Deleted {
			return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
		}
	}
	for _, row := range d.engine.ListRows() {
		if row.SessionID == sessionID {
			harnessName := harness.HarnessAgy
			if actual, ok := d.engine.SessionHarness(sessionID); ok && actual != "" {
				harnessName = actual
			} else if d.bindings != nil {
				if binding, ok := d.bindings.Lookup(sessionID); ok && binding.Harness != "" {
					harnessName = binding.Harness
				}
			}
			return harnessName, row.WorkingDir, nil
		}
	}
	return "", "", roomDriverError(room.DataNotFound, "session %q not found", sessionID)
}

type harnessSettlement struct {
	reason     string
	detailText string
}

type roomHarnessTarget struct {
	head room.Head
	cb   room.HeadCallbacks

	mu          sync.Mutex
	armed       bool
	text        strings.Builder
	pending     map[string]func(harness.EngineResponse)
	settled     chan harnessSettlement
	settledOnce sync.Once
}

func newRoomHarnessTarget(head room.Head, cb room.HeadCallbacks) *roomHarnessTarget {
	return &roomHarnessTarget{
		head:    head,
		cb:      cb,
		pending: map[string]func(harness.EngineResponse){},
		settled: make(chan harnessSettlement, 1),
	}
}

func (t *roomHarnessTarget) setArmed(armed bool) {
	t.mu.Lock()
	t.armed = armed
	t.mu.Unlock()
}

func (t *roomHarnessTarget) finalText() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.text.String()
}

func (t *roomHarnessTarget) PermissionAnswers() bool { return true }

func (t *roomHarnessTarget) Notify(method string, params any) error {
	switch method {
	case "event":
		event, ok := eventFromAny(params)
		if !ok {
			return nil
		}
		t.handleEvent(event)
	case "permission/resolved":
		var resolved struct {
			AskID string `json:"ask_id"`
		}
		data, err := json.Marshal(params)
		if err != nil || json.Unmarshal(data, &resolved) != nil || resolved.AskID == "" {
			return nil
		}
		t.mu.Lock()
		delete(t.pending, resolved.AskID)
		armed := t.armed
		t.mu.Unlock()
		if armed && t.cb.OnPermissionResolved != nil {
			t.cb.OnPermissionResolved(resolved.AskID)
		}
	}
	return nil
}

func eventFromAny(params any) (harness.Event, bool) {
	switch value := params.(type) {
	case harness.Event:
		return value, true
	case *harness.Event:
		if value != nil {
			return *value, true
		}
		return harness.Event{}, false
	default:
		data, err := json.Marshal(params)
		if err != nil {
			return harness.Event{}, false
		}
		var event harness.Event
		if err := json.Unmarshal(data, &event); err != nil {
			return harness.Event{}, false
		}
		return event, true
	}
}

func (t *roomHarnessTarget) handleEvent(event harness.Event) {
	switch event.Type {
	case "message.delta":
		if event.Kind != nil && *event.Kind != "text" {
			return
		}
		if event.Text == nil || *event.Text == "" {
			return
		}
		text := *event.Text
		t.mu.Lock()
		t.text.WriteString(text)
		t.mu.Unlock()
		if t.cb.OnDelta != nil {
			t.cb.OnDelta(text)
		}
	case "tool.call":
		tool := ""
		if event.Tool != nil {
			tool = *event.Tool
		}
		if tool == "" && event.Handle != nil {
			tool = *event.Handle
		}
		if tool == "" {
			tool = "tool"
		}
		if t.cb.OnTool != nil {
			t.cb.OnTool(tool, "call")
		}
	case "tool.result":
		tool := ""
		if event.Tool != nil {
			tool = *event.Tool
		}
		if tool == "" && event.Handle != nil {
			tool = *event.Handle
		}
		if tool == "" {
			tool = "tool"
		}
		if t.cb.OnTool != nil {
			t.cb.OnTool(tool, "result")
		}
	case "run.settled":
		t.mu.Lock()
		armed := t.armed
		t.mu.Unlock()
		if !armed {
			return
		}
		reason := ""
		if event.Reason != nil {
			reason = *event.Reason
		}
		detailText := ""
		if event.Detail != nil && event.Detail.Text != nil {
			detailText = *event.Detail.Text
		}
		t.settledOnce.Do(func() {
			t.settled <- harnessSettlement{reason: reason, detailText: detailText}
		})
	}
}

func (t *roomHarnessTarget) Request(method string, params any, done func(harness.EngineResponse)) error {
	if method != "permission/ask" {
		encoded, _ := json.Marshal(map[string]any{
			"code":    -32601,
			"message": "unsupported server request",
		})
		done(harness.EngineResponse{Error: encoded})
		return nil
	}
	var ask struct {
		SessionID string `json:"session_id"`
		RunID     string `json:"run_id"`
		AskID     string `json:"ask_id"`
		Tool      string `json:"tool"`
		Summary   string `json:"summary"`
	}
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &ask); err != nil {
		return err
	}
	if ask.AskID == "" {
		return errors.New("permission ask has no ask_id")
	}
	t.mu.Lock()
	if t.pending == nil {
		t.pending = map[string]func(harness.EngineResponse){}
	}
	t.pending[ask.AskID] = done
	t.mu.Unlock()
	if t.cb.OnPermission != nil {
		t.cb.OnPermission(room.PendingAsk{
			Head:      t.head.Name,
			SessionID: t.head.SessionID,
			AskID:     ask.AskID,
			Tool:      ask.Tool,
			Summary:   ask.Summary,
		})
	}
	return nil
}

func (t *roomHarnessTarget) AnswerPermission(askID, decision string) (bool, error) {
	t.mu.Lock()
	done, ok := t.pending[askID]
	if ok {
		delete(t.pending, askID)
	}
	t.mu.Unlock()
	if !ok {
		return false, nil
	}
	result, err := json.Marshal(struct {
		Decision string `json:"decision"`
	}{Decision: decision})
	if err != nil {
		return false, err
	}
	done(harness.EngineResponse{Result: result})
	return true, nil
}

func (d *avenorHeadDriver) Prompt(ctx context.Context, head room.Head, prompt string, cb room.HeadCallbacks) (room.PromptResult, error) {
	if d.engine == nil {
		return room.PromptResult{}, roomDriverError(room.DataUnavailable, "avenor session engine is unavailable")
	}
	if head.SessionID == "" {
		return room.PromptResult{}, roomDriverError(room.DataInvalidParams, "head has no session")
	}
	target := newRoomHarnessTarget(head, cb)
	run := &avenorActiveRun{target: target}
	key := roomHeadKey(head)
	d.registerActive(run, key)
	defer d.unregisterActive(key, run)
	detachParams, _ := json.Marshal(map[string]any{"session_id": head.SessionID})
	defer func() {
		_, _ = d.engine.Dispatch("session/detach", detachParams, target)
	}()
	attachParams, err := json.Marshal(map[string]any{
		"session_id": head.SessionID,
		"after_seq":  int64(math.MaxInt64),
	})
	if err != nil {
		return room.PromptResult{}, err
	}
	if _, rerr := d.engine.Dispatch("session/attach", attachParams, target); rerr != nil {
		return room.PromptResult{}, mapHarnessError(rerr)
	}
	target.setArmed(true)
	promptParams, err := json.Marshal(map[string]any{
		"session_id":    head.SessionID,
		"text":          prompt,
		"submission_id": newRoomSubmissionID(),
	})
	if err != nil {
		return room.PromptResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return room.PromptResult{FinalText: target.finalText(), StopReason: "aborted", Blocked: true}, err
	}
	result, rerr := d.engine.Dispatch("run/prompt", promptParams, target)
	if rerr != nil {
		return room.PromptResult{FinalText: target.finalText()}, mapHarnessError(rerr)
	}
	var promptResult struct {
		RunID string `json:"run_id"`
	}
	if data, err := json.Marshal(result); err == nil {
		_ = json.Unmarshal(data, &promptResult)
	}
	if promptResult.RunID != "" {
		run.setRunID(promptResult.RunID)
	}
	select {
	case settled := <-target.settled:
		text := target.finalText()
		if text == "" {
			text = settled.detailText
		}
		reason := settled.reason
		blocked := reason != "" && reason != "end_turn" && reason != "stop" && reason != "completed"
		return room.PromptResult{FinalText: text, StopReason: reason, Blocked: blocked}, nil
	case <-ctx.Done():
		if runID := run.getRunID(); runID != "" {
			cancelParams, _ := json.Marshal(map[string]any{
				"session_id": head.SessionID,
				"run_id":     runID,
			})
			_, _ = d.engine.Dispatch("run/cancel", cancelParams, nil)
		}
		return room.PromptResult{FinalText: target.finalText(), StopReason: "aborted", Blocked: true}, ctx.Err()
	}
}

func (d *avenorHeadDriver) Cancel(ctx context.Context, head room.Head) error {
	if d.engine == nil {
		return nil
	}
	run := d.lookupActive(head)
	if run == nil {
		return nil
	}
	runID := run.getRunID()
	if runID == "" {
		return nil
	}
	params, err := json.Marshal(map[string]any{
		"session_id": head.SessionID,
		"run_id":     runID,
	})
	if err != nil {
		return err
	}
	_, rerr := d.engine.Dispatch("run/cancel", params, nil)
	if rerr != nil {
		if rerr.DataCode == harness.DataRunNotFound {
			return nil
		}
		return mapHarnessError(rerr)
	}
	return nil
}

func (d *avenorHeadDriver) AnswerPermission(ctx context.Context, head room.Head, askID, decision string) (bool, error) {
	run := d.lookupActive(head)
	if run == nil {
		return false, nil
	}
	return run.target.AnswerPermission(askID, decision)
}

func (d *avenorHeadDriver) CanSteer(room.Head) bool { return false }

func (d *avenorHeadDriver) Steer(_ context.Context, head room.Head, _ string) error {
	return roomDriverError(room.DataUnavailable, "harness %q does not support steering", head.Harness)
}

func (d *avenorHeadDriver) ReadSessionHandoff(_ context.Context, sessionID, harnessName, workingDir string) (string, error) {
	if d.engine == nil {
		return "", nil
	}
	rawParams, err := json.Marshal(map[string]any{
		"session_id":       sessionID,
		"limit":            handoffHistoryLimit,
		"include_thinking": false,
	})
	if err != nil {
		return "", err
	}
	res, rerr := d.engine.Dispatch("session/history", rawParams, nil)
	if rerr != nil {
		return "", mapHarnessError(rerr)
	}
	data, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Items []handoffHistoryItem `json:"items"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", err
	}
	return formatSessionHandoff(sessionID, harnessName, workingDir, parsed.Items), nil
}

func (d *avenorHeadDriver) CloseHeadSession(_ context.Context, _, sessionID string) error {
	if d.engine == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	params, err := json.Marshal(map[string]string{"session_id": sessionID})
	if err != nil {
		return err
	}
	_, rerr := d.engine.Dispatch("session/close", params, nil)
	if rerr != nil {
		return mapHarnessError(rerr)
	}
	return nil
}
