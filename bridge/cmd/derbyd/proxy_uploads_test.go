package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

var (
	testPNG  = []byte("\x89PNG\r\n\x1a\nproxy-png")
	testJPEG = []byte("\xff\xd8\xff\xe0proxy-jpeg")
)

type mutableClock struct {
	nanos atomic.Int64
}

func newMutableClock(at time.Time) *mutableClock {
	c := &mutableClock{}
	c.set(at)
	return c
}

func (c *mutableClock) now() time.Time {
	return time.Unix(0, c.nanos.Load()).UTC()
}

func (c *mutableClock) set(at time.Time) {
	c.nanos.Store(at.UnixNano())
}

func (c *mutableClock) advance(d time.Duration) {
	c.nanos.Add(int64(d))
}

type proxyUploadFixture struct {
	catalog   *api.CatalogService
	stateRoot string
	exchange  func(method, path string, body io.Reader, headers map[string]string) (int, []byte)
}

func newProxyUploadFixture(t *testing.T, now func() time.Time) *proxyUploadFixture {
	t.Helper()
	cfg := readFixtureConfig(t, privateTestRoot(t))
	root := cfg.Roots.StateRoot
	mustReadFixture(t, store.PrepareV2Root(root))
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Now: now})
	mustReadFixture(t, err)
	mustReadFixture(t, catalog.ReconcileInterruptedUploads())
	mux := http.NewServeMux()
	catalog.BindUploadRoutes(mux)
	handler := api.WithRequestID(mux)
	exchange := func(method, path string, body io.Reader, headers map[string]string) (int, []byte) {
		req := httptest.NewRequest(method, path, body)
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}
	return &proxyUploadFixture{catalog: catalog, stateRoot: root, exchange: exchange}
}

func (f *proxyUploadFixture) putImage(t *testing.T, key, mediaType string, content []byte) string {
	t.Helper()
	body := fmt.Sprintf(`{"filename":"photo","media_type":%q,"size_bytes":%d}`, mediaType, len(content))
	status, response := f.exchange(http.MethodPost, "/api/v1/uploads", strings.NewReader(body), map[string]string{
		"Idempotency-Key": key,
	})
	if status != http.StatusCreated {
		t.Fatalf("reserve image: %d %s", status, response)
	}
	var reserved struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response, &reserved); err != nil || reserved.Data.ID == "" {
		t.Fatalf("decode reserve response %s: %v", response, err)
	}
	status, response = f.exchange(http.MethodPut, "/api/v1/uploads/"+reserved.Data.ID, bytes.NewReader(content), map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if status != http.StatusCreated {
		t.Fatalf("put image: %d %s", status, response)
	}
	return reserved.Data.ID
}

type proxyUploadRecord struct {
	UploadID   string `json:"upload_id"`
	State      string `json:"state"`
	ByteLength int64  `json:"byte_length"`
	Retention  *struct {
		SessionID    string `json:"session_id"`
		SubmissionID string `json:"submission_id"`
		RunID        string `json:"run_id"`
		InputID      string `json:"input_id"`
	} `json:"retention"`
}

type proxySubmissionReservation struct {
	AttemptID    string   `json:"attempt_id"`
	SessionID    string   `json:"session_id"`
	SubmissionID string   `json:"submission_id"`
	Method       string   `json:"method"`
	Fingerprint  string   `json:"fingerprint"`
	BlobIDs      []string `json:"blob_ids"`
	ReservedAt   string   `json:"reserved_at"`
	ExpiresAt    string   `json:"expires_at"`
	Receipt      *struct {
		RunID   string `json:"run_id"`
		InputID string `json:"input_id"`
	} `json:"receipt"`
}

type proxyUploadCatalogState struct {
	Uploads                []proxyUploadRecord          `json:"uploads"`
	SubmissionReservations []proxySubmissionReservation `json:"submission_reservations"`
}

func (f *proxyUploadFixture) state(t *testing.T) proxyUploadCatalogState {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.stateRoot, "uploads.json"))
	if err != nil {
		t.Fatalf("read upload catalog: %v", err)
	}
	var state proxyUploadCatalogState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("decode upload catalog %s: %v", raw, err)
	}
	return state
}

func (f *proxyUploadFixture) uploadState(t *testing.T, id string) proxyUploadRecord {
	t.Helper()
	for _, upload := range f.state(t).Uploads {
		if upload.UploadID == id {
			return upload
		}
	}
	t.Fatalf("upload %s not found in catalog", id)
	return proxyUploadRecord{}
}

func (f *proxyUploadFixture) uploadContentPath(id string) string {
	return filepath.Join(f.stateRoot, "uploads", id+".bin")
}

func TestProxyResolvesBlobAttachmentsInOrder(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	right := fixture.putImage(t, "ordered-right", "image/jpeg", testJPEG)
	left := fixture.putImage(t, "ordered-left", "image/png", testPNG)
	inline := []byte("\x89PNG\r\n\x1a\ninline")

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":"p1","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"look","attachments":[{"blob_id":%q},{"data":%q,"media_type":"image/png"},{"blob_id":%q,"media_type":"image/png"}]}}`,
		right, base64.StdEncoding.EncodeToString(inline), left)
	writeWSFrame(t, ws, request)

	forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	var forwardedKey string
	if err := json.Unmarshal(forwarded["id"], &forwardedKey); err != nil || !strings.HasPrefix(forwardedKey, "c1-") || string(forwarded["method"]) != `"run/prompt"` {
		t.Fatalf("forwarded request = %v, want a proxy-minted c1-* id", forwarded)
	}
	params := decodeRawMap(t, forwarded["params"])
	if string(params["session_id"]) != `"session"` || string(params["submission_id"]) != `"submission"` || string(params["text"]) != `"look"` {
		t.Fatalf("forwarded params lost fields: %v", params)
	}
	var attachments []struct {
		Data      string `json:"data"`
		MediaType string `json:"media_type"`
		BlobID    string `json:"blob_id"`
	}
	if err := json.Unmarshal(params["attachments"], &attachments); err != nil {
		t.Fatalf("decode forwarded attachments %s: %v", params["attachments"], err)
	}
	if len(attachments) != 3 {
		t.Fatalf("forwarded attachments = %d, want 3", len(attachments))
	}
	want := []struct {
		data      []byte
		mediaType string
	}{
		{testJPEG, "image/jpeg"},
		{inline, "image/png"},
		{testPNG, "image/png"},
	}
	for i, item := range attachments {
		if item.BlobID != "" {
			t.Fatalf("attachment %d still has blob_id %q", i, item.BlobID)
		}
		got, err := base64.StdEncoding.DecodeString(item.Data)
		if err != nil {
			t.Fatalf("attachment %d data %q: %v", i, item.Data, err)
		}
		if !bytes.Equal(got, want[i].data) || item.MediaType != want[i].mediaType {
			t.Fatalf("attachment %d = %s %q, want %x %q", i, got, item.MediaType, want[i].data, want[i].mediaType)
		}
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"run_id":"run-1"}}`, forwarded["id"]))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"p1"` || string(reply.Result) != `{"run_id":"run-1"}` {
		t.Fatalf("prompt reply = %+v", reply)
	}
}

func TestProxyBlobWithoutSubmissionIDRefused(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	blob := fixture.putImage(t, "no-submission", "image/png", testPNG)

	for name, submissionID := range map[string]string{
		"missing":  "",
		"blank":    "  ",
		"too long": strings.Repeat("a", maxSubmissionIDBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			up := newFakeUpstream()
			p := newProxy(up, derbyExtension{}, "test-version")
			p.uploads = fixture.catalog
			ws, _ := startTestProxy(t, p)
			conn := awaitFakeConn(t, up)

			submissionField := ""
			if submissionID != "" {
				submissionField = fmt.Sprintf(`,"submission_id":%q`, submissionID)
			}
			request := fmt.Sprintf(`{"jsonrpc":"2.0","id":"p1","method":"run/prompt","params":{"session_id":"session"%s,"text":"look","attachments":[{"blob_id":%q}]}}`, submissionField, blob)
			writeWSFrame(t, ws, request)

			reply := decodeTestFrame(t, readWSFrame(t, ws))
			if reply.Error == nil || reply.Error.Code != codeInvalidParams || rpcDataCode(reply.Error.Data) != dataInvalidParams {
				t.Fatalf("reply = %+v, want invalid_params", reply)
			}
			const want = "submission_id must be nonblank and at most 128 bytes"
			if reply.Error.Message != want || rpcDataDetail(reply.Error.Data) != want {
				t.Fatalf("error = %q detail=%q, want %q", reply.Error.Message, rpcDataDetail(reply.Error.Data), want)
			}
			if writes := conn.written(); len(writes) != 0 {
				t.Fatalf("refused prompt reached upstream: %q", writes)
			}
			if reservations := fixture.state(t).SubmissionReservations; len(reservations) != 0 {
				t.Fatalf("refused prompt wrote reservations: %+v", reservations)
			}
		})
	}
}

func TestProxyRetainsUploadsOnAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name      string
		method    string
		result    string
		wantRun   string
		wantInput string
	}{
		{name: "prompt", method: "run/prompt", result: `{"run_id":"run-1"}`, wantRun: "run-1"},
		{name: "message", method: "run/message", result: `{"input_id":"input-1"}`, wantInput: "input-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
			fixture := newProxyUploadFixture(t, clock.now)
			blob := fixture.putImage(t, "accept-"+tc.name, "image/png", testPNG)

			up := newFakeUpstream()
			p := newProxy(up, derbyExtension{}, "test-version")
			p.uploads = fixture.catalog
			ws, _ := startTestProxy(t, p)
			conn := awaitFakeConn(t, up)

			request := fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":%q,"params":{"session_id":"session","submission_id":"submission","text":"look","attachments":[{"blob_id":%q}]}}`, tc.method, blob)
			writeWSFrame(t, ws, request)
			forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))

			state := fixture.state(t)
			if len(state.SubmissionReservations) != 1 {
				t.Fatalf("reservations before response = %+v, want 1", state.SubmissionReservations)
			}
			if len(state.SubmissionReservations[0].BlobIDs) != 1 || state.SubmissionReservations[0].BlobIDs[0] != blob {
				t.Fatalf("reservation blob_ids = %v, want [%s]", state.SubmissionReservations[0].BlobIDs, blob)
			}

			conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, forwarded["id"], tc.result))
			reply := decodeTestFrame(t, readWSFrame(t, ws))
			if reply.Error != nil || string(reply.ID) != `"req"` || string(reply.Result) != tc.result {
				t.Fatalf("reply = %+v", reply)
			}

			state = fixture.state(t)
			if len(state.SubmissionReservations) != 0 {
				t.Fatalf("reservations after acceptance = %+v, want none", state.SubmissionReservations)
			}
			upload := fixture.uploadState(t, blob)
			if upload.Retention == nil {
				t.Fatal("accepted upload was not retained")
			}
			if upload.Retention.SessionID != "session" || upload.Retention.SubmissionID != "submission" ||
				upload.Retention.RunID != tc.wantRun || upload.Retention.InputID != tc.wantInput {
				t.Fatalf("retention = %+v", upload.Retention)
			}
			if _, err := os.Stat(fixture.uploadContentPath(blob)); err != nil {
				t.Fatalf("retained upload content missing: %v", err)
			}
		})
	}
}

func TestProxyReleasesReservationOnRefusal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		errorBody string
		wantKept  bool
	}{
		{
			name:      "refused",
			errorBody: `{"code":-32000,"message":"the session is not open","data":{"code":"session_not_found","detail":"the session is not open"}}`,
		},
		{
			name:      "busy",
			errorBody: `{"code":-32000,"message":"submission admission is still in progress or at capacity","data":{"code":"busy","detail":"submission admission is still in progress or at capacity"}}`,
			wantKept:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
			fixture := newProxyUploadFixture(t, clock.now)
			blob := fixture.putImage(t, "refusal-"+tc.name, "image/png", testPNG)

			up := newFakeUpstream()
			p := newProxy(up, derbyExtension{}, "test-version")
			p.uploads = fixture.catalog
			ws, _ := startTestProxy(t, p)
			conn := awaitFakeConn(t, up)

			writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"look","attachments":[{"blob_id":%q}]}}`, blob))
			forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
			conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":%s}`, forwarded["id"], tc.errorBody))
			reply := decodeTestFrame(t, readWSFrame(t, ws))
			if reply.Error == nil || reply.Error.Code != codeServerError || string(reply.ID) != `"req"` {
				t.Fatalf("reply = %+v", reply)
			}

			state := fixture.state(t)
			if tc.wantKept {
				if len(state.SubmissionReservations) != 1 {
					t.Fatalf("busy response deleted reservation: %+v", state.SubmissionReservations)
				}
			} else if len(state.SubmissionReservations) != 0 {
				t.Fatalf("refusal kept reservations: %+v", state.SubmissionReservations)
			}
			upload := fixture.uploadState(t, blob)
			if upload.Retention != nil {
				t.Fatalf("refusal retained upload: %+v", upload.Retention)
			}

			clock.advance(48 * time.Hour)
			if err := fixture.catalog.SweepExpiredUploads(); err != nil {
				t.Fatalf("sweep: %v", err)
			}
			_, statErr := os.Stat(fixture.uploadContentPath(blob))
			if tc.wantKept {
				if statErr != nil {
					t.Fatalf("reserved upload was swept: %v", statErr)
				}
				if got := fixture.uploadState(t, blob); got.State != "claimable" {
					t.Fatalf("reserved upload state = %s, want claimable", got.State)
				}
			} else if !os.IsNotExist(statErr) {
				t.Fatalf("refused upload content still exists: %v", statErr)
			}
		})
	}
}

func TestProxyKeepsReservationOnDisconnect(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	blob := fixture.putImage(t, "disconnect", "image/png", testPNG)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"look","attachments":[{"blob_id":%q}]}}`, blob))
	_ = awaitUpstreamWrite(t, conn)
	if err := conn.Close(); err != nil {
		t.Fatalf("close upstream: %v", err)
	}
	readCtx, cancel := context.WithTimeout(context.Background(), testProxyWait)
	defer cancel()
	if _, _, err := ws.Read(readCtx); err == nil {
		t.Fatal("websocket remained open after the upstream connection dropped")
	}

	state := fixture.state(t)
	if len(state.SubmissionReservations) != 1 {
		t.Fatalf("disconnect reservations = %+v, want 1", state.SubmissionReservations)
	}
	clock.advance(48 * time.Hour)
	if err := fixture.catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(blob)); err != nil {
		t.Fatalf("upload reserved across disconnect was swept: %v", err)
	}
	if got := fixture.uploadState(t, blob); got.State != "claimable" {
		t.Fatalf("reserved upload state = %s, want claimable", got.State)
	}
}

func TestConflictingRetryKeepsEarlierReservation(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	earlierBlob := fixture.putImage(t, "conflict-earlier", "image/png", testPNG)
	conflictingBlob := fixture.putImage(t, "conflict-other", "image/jpeg", testJPEG)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"one","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"first","attachments":[{"blob_id":%q}]}}`, earlierBlob))
	oneForwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	state := fixture.state(t)
	if len(state.SubmissionReservations) != 1 {
		t.Fatalf("initial reservations = %+v, want 1", state.SubmissionReservations)
	}
	earlier := state.SubmissionReservations[0]

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"two","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"second","attachments":[{"blob_id":%q}]}}`, conflictingBlob))
	twoForwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	state = fixture.state(t)
	if len(state.SubmissionReservations) != 2 {
		t.Fatalf("conflicting reservations = %+v, want two attempts", state.SubmissionReservations)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"the submission ID names different input","data":{"code":"submission_conflict","detail":"the submission ID names different input"}}}`, twoForwarded["id"]))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error == nil || rpcDataCode(reply.Error.Data) != "submission_conflict" || string(reply.ID) != `"two"` {
		t.Fatalf("conflict reply = %+v", reply)
	}

	state = fixture.state(t)
	if len(state.SubmissionReservations) != 1 {
		t.Fatalf("reservations after conflict = %+v, want earlier only", state.SubmissionReservations)
	}
	if got := state.SubmissionReservations[0]; got.Fingerprint != earlier.Fingerprint || len(got.BlobIDs) != 1 || got.BlobIDs[0] != earlierBlob {
		t.Fatalf("earlier reservation changed: %+v, want %+v", got, earlier)
	}

	clock.advance(48 * time.Hour)
	if err := fixture.catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(earlierBlob)); err != nil {
		t.Fatalf("earlier reserved blob was swept: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(conflictingBlob)); !os.IsNotExist(err) {
		t.Fatalf("conflicting retry blob content remains: %v", err)
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"run_id":"run-1"}}`, oneForwarded["id"]))
	accepted := decodeTestFrame(t, readWSFrame(t, ws))
	if accepted.Error != nil || string(accepted.Result) != `{"run_id":"run-1"}` {
		t.Fatalf("earlier acceptance reply = %+v", accepted)
	}
	state = fixture.state(t)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("accepted earlier reservation remained: %+v", state.SubmissionReservations)
	}
	upload := fixture.uploadState(t, earlierBlob)
	if upload.Retention == nil || upload.Retention.RunID != "run-1" || upload.Retention.SubmissionID != "submission" {
		t.Fatalf("earlier retention = %+v", upload.Retention)
	}
}

func TestProxyRetainsBlobAttachmentAgainstPooServer(t *testing.T) {
	vision := false
	fixture := startPooServerFixtureWith(t, func(settings string) string {
		updated := strings.Replace(settings, "inputs: [text]", "inputs: [text, image]", 1)
		vision = updated != settings
		return updated
	})
	if !vision {
		t.Fatal("fixture settings did not enable image input")
	}

	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	uploads := newProxyUploadFixture(t, clock.now)
	blob := uploads.putImage(t, "e2e-blob", "image/png", testPNG)

	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, t.TempDir(), "")
	p := newProxy(unixUpstream{path: fixture.socket}, derbyExtension{}, "test-version")
	p.gate = gate
	p.uploads = uploads.catalog
	ws, _ := startTestProxy(t, p)

	readFrame := func() []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read websocket frame: %v", err)
		}
		if kind != websocket.MessageText {
			t.Fatalf("frame kind = %v, want text", kind)
		}
		return data
	}
	readReply := func(id string) testFrame {
		t.Helper()
		for {
			frame := decodeTestFrame(t, readFrame())
			if string(frame.ID) == quoteJSON(t, id) {
				return frame
			}
		}
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-proxy-test","version":"1"},"protocol_versions":[1]}}`)
	if reply := readReply("init"); reply.Error != nil {
		t.Fatalf("initialize error = %+v", reply.Error)
	}
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"create","method":"session/create","params":{"working_dir":"-"}}`)
	create := readReply("create")
	if create.Error != nil {
		t.Fatalf("create error = %+v", create.Error)
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(create.Result, &created); err != nil || created.SessionID == "" {
		t.Fatalf("decode create result %s: %v", create.Result, err)
	}

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"prompt","method":"run/prompt","params":{"session_id":%q,"submission_id":"e2e-submission","text":"describe this","attachments":[{"blob_id":%q}]}}`, created.SessionID, blob))
	prompt := readReply("prompt")
	if prompt.Error != nil {
		t.Fatalf("prompt error = %+v (session %s)", prompt.Error, created.SessionID)
	}
	var result struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(prompt.Result, &result); err != nil || result.RunID == "" {
		t.Fatalf("decode prompt result %s: %v", prompt.Result, err)
	}

	state := uploads.state(t)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("reservations after acceptance = %+v, want none", state.SubmissionReservations)
	}
	upload := uploads.uploadState(t, blob)
	if upload.Retention == nil {
		t.Fatal("accepted upload was not retained")
	}
	if upload.Retention.SessionID != created.SessionID || upload.Retention.SubmissionID != "e2e-submission" || upload.Retention.RunID != result.RunID {
		t.Fatalf("retention = %+v, want session %s submission e2e-submission run %s", upload.Retention, created.SessionID, result.RunID)
	}
}

func TestProxyAttachmentValidationMatchesPoo(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	blob := fixture.putImage(t, "validation-valid", "image/png", testPNG)
	many := strings.Repeat(fmt.Sprintf(`{"blob_id":%q},`, blob), 10000) + fmt.Sprintf(`{"blob_id":%q}`, blob)

	cases := []struct {
		name        string
		attachments string
		code        int
		dataCode    string
		message     string
	}{
		{
			name:        "too many attachments",
			attachments: "[" + many + "]",
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     "too many images in one input",
		},
		{
			name:        "mixed inline and blob in one item",
			attachments: fmt.Sprintf(`[{"data":"`+base64.StdEncoding.EncodeToString(testPNG)+`","blob_id":%q}]`, blob),
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     "an attachment takes only one of data or blob_id",
		},
		{
			name:        "unresolvable blob",
			attachments: `[{"blob_id":"upl_0000000000000000"}]`,
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     "could not resolve the attachments",
		},
		{
			name:        "declared media type is not an image",
			attachments: fmt.Sprintf(`[{"blob_id":%q,"media_type":"application/pdf"}]`, blob),
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     "the attachment does not declare an accepted image type",
		},
		{
			name:        "null blob id",
			attachments: `[{"blob_id":null}]`,
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     `the field "attachments[0].blob_id" is null`,
		},
		{
			name:        "blank blob id",
			attachments: `[{"blob_id":"  "}]`,
			code:        codeInvalidParams,
			dataCode:    dataInvalidParams,
			message:     "blob_id must be a nonblank string",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := newFakeUpstream()
			p := newProxy(up, derbyExtension{}, "test-version")
			p.uploads = fixture.catalog
			ws, _ := startTestProxy(t, p)
			conn := awaitFakeConn(t, up)

			writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":"run/prompt","params":{"session_id":"session","submission_id":"submission","text":"look","attachments":%s}}`, tc.attachments))
			reply := decodeTestFrame(t, readWSFrame(t, ws))
			if reply.Error == nil || reply.Error.Code != tc.code || rpcDataCode(reply.Error.Data) != tc.dataCode || reply.Error.Message != tc.message {
				t.Fatalf("reply error = %+v, want code=%d data=%q message=%q", reply.Error, tc.code, tc.dataCode, tc.message)
			}
			if writes := conn.written(); len(writes) != 0 {
				t.Fatalf("invalid attachments reached upstream: %q", writes)
			}
			if reservations := fixture.state(t).SubmissionReservations; len(reservations) != 0 {
				t.Fatalf("invalid attachments wrote reservations: %+v", reservations)
			}
		})
	}
}

type blockingUploadBackend struct {
	uploadBackend
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingUploadBackend) ReadAttemptUploads(ctx context.Context, attemptID string) ([]api.ResolvedAttachment, error) {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.uploadBackend.ReadAttemptUploads(ctx, attemptID)
}

func TestAttemptsNeverShareClaims(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	firstBlob := fixture.putImage(t, "attempts-first", "image/png", testPNG)
	secondBlob := fixture.putImage(t, "attempts-second", "image/png", testPNG)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	forwardedIDs := make([]json.RawMessage, 2)
	for i, blob := range []string{firstBlob, secondBlob} {
		writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"req-%d","method":"run/prompt","params":{"session_id":"session","submission_id":"shared-submission","text":"look","attachments":[{"blob_id":%q}]}}`, i, blob))
		forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
		forwardedIDs[i] = forwarded["id"]
	}
	state := fixture.state(t)
	if len(state.SubmissionReservations) != 2 {
		t.Fatalf("attempt reservations = %+v, want two", state.SubmissionReservations)
	}
	seen := map[string]bool{}
	for _, blob := range []string{firstBlob, secondBlob} {
		found := false
		for _, reservation := range state.SubmissionReservations {
			if len(reservation.BlobIDs) == 1 && reservation.BlobIDs[0] == blob {
				seen[reservation.AttemptID] = true
				found = true
			}
		}
		if !found {
			t.Fatalf("attempt for %s missing from %+v", blob, state.SubmissionReservations)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("attempt ids = %v, want two distinct attempts", seen)
	}

	for i, forwardedID := range forwardedIDs {
		conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"run_id":"run-shared"}}`, forwardedID))
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error != nil || string(reply.ID) != fmt.Sprintf(`"req-%d"`, i) {
			t.Fatalf("reply %d = %+v", i, reply)
		}
	}
	state = fixture.state(t)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("reservations after acceptance = %+v, want none", state.SubmissionReservations)
	}
	for _, blob := range []string{firstBlob, secondBlob} {
		upload := fixture.uploadState(t, blob)
		if upload.Retention == nil || upload.Retention.RunID != "run-shared" || upload.Retention.SubmissionID != "shared-submission" {
			t.Fatalf("upload %s retention = %+v", blob, upload.Retention)
		}
		if _, err := os.Stat(fixture.uploadContentPath(blob)); err != nil {
			t.Fatalf("upload %s content missing: %v", blob, err)
		}
	}
}

func TestRetryRefusalKeepsEarlierAttempt(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	earlierBlob := fixture.putImage(t, "retry-earlier", "image/png", testPNG)
	retryBlob := fixture.putImage(t, "retry-later", "image/png", testPNG)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"one","method":"run/prompt","params":{"session_id":"session","submission_id":"retry-submission","text":"look","attachments":[{"blob_id":%q}]}}`, earlierBlob))
	oneForwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"two","method":"run/prompt","params":{"session_id":"session","submission_id":"retry-submission","text":"look","attachments":[{"blob_id":%q}]}}`, retryBlob))
	twoForwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))

	state := fixture.state(t)
	if len(state.SubmissionReservations) != 2 {
		t.Fatalf("attempt reservations = %+v, want two", state.SubmissionReservations)
	}
	earlierAttempt := ""
	for _, reservation := range state.SubmissionReservations {
		if len(reservation.BlobIDs) == 1 && reservation.BlobIDs[0] == earlierBlob {
			earlierAttempt = reservation.AttemptID
		}
	}
	if earlierAttempt == "" {
		t.Fatalf("earlier attempt missing from %+v", state.SubmissionReservations)
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"the session is not open","data":{"code":"session_not_found","detail":"the session is not open"}}}`, twoForwarded["id"]))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error == nil || rpcDataCode(reply.Error.Data) != "session_not_found" || string(reply.ID) != `"two"` {
		t.Fatalf("retry refusal reply = %+v", reply)
	}
	state = fixture.state(t)
	if len(state.SubmissionReservations) != 1 {
		t.Fatalf("reservations after retry refusal = %+v, want earlier only", state.SubmissionReservations)
	}
	remaining := state.SubmissionReservations[0]
	if remaining.AttemptID != earlierAttempt || len(remaining.BlobIDs) != 1 || remaining.BlobIDs[0] != earlierBlob {
		t.Fatalf("remaining attempt = %+v, want attempt %s with %s", remaining, earlierAttempt, earlierBlob)
	}

	clock.advance(48 * time.Hour)
	if err := fixture.catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(earlierBlob)); err != nil {
		t.Fatalf("earlier reserved blob was swept: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(retryBlob)); !os.IsNotExist(err) {
		t.Fatalf("refused retry blob content remains: %v", err)
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"run_id":"run-1"}}`, oneForwarded["id"]))
	accepted := decodeTestFrame(t, readWSFrame(t, ws))
	if accepted.Error != nil || string(accepted.Result) != `{"run_id":"run-1"}` {
		t.Fatalf("earlier acceptance reply = %+v", accepted)
	}
	state = fixture.state(t)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("reservations after earlier acceptance = %+v, want none", state.SubmissionReservations)
	}
	earlierUpload := fixture.uploadState(t, earlierBlob)
	if earlierUpload.Retention == nil || earlierUpload.Retention.RunID != "run-1" {
		t.Fatalf("earlier retention = %+v", earlierUpload.Retention)
	}
	if retryUpload := fixture.uploadState(t, retryBlob); retryUpload.Retention != nil {
		t.Fatalf("retry blob retained: %+v", retryUpload.Retention)
	}
}

func TestUploadFrameOrderPreserved(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	blob := fixture.putImage(t, "frame-order", "image/png", testPNG)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	blocker := &blockingUploadBackend{
		uploadBackend: fixture.catalog,
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	p.uploads = blocker
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"prompt","method":"run/prompt","params":{"session_id":"session","submission_id":"frame-order","text":"look","attachments":[{"blob_id":%q}]}}`, blob))
	<-blocker.entered
	if reservations := fixture.state(t).SubmissionReservations; len(reservations) != 1 {
		t.Fatalf("reservations while preparing = %+v, want one", reservations)
	}
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"cancel","method":"run/cancel","params":{"session_id":"session"}}`)
	close(blocker.release)

	first := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	if string(first["method"]) != `"run/prompt"` {
		t.Fatalf("first upstream frame = %s, want run/prompt", first["method"])
	}
	second := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	if string(second["method"]) != `"run/cancel"` {
		t.Fatalf("second upstream frame = %s, want run/cancel", second["method"])
	}
}

func TestCombinedAttachmentBytesRefused(t *testing.T) {
	clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	fixture := newProxyUploadFixture(t, clock.now)
	blobData := make([]byte, maxImageBytes-1024)
	copy(blobData, testPNG)
	blob := fixture.putImage(t, "combined-blob", "image/png", blobData)
	inlineData := make([]byte, 2048)
	copy(inlineData, testPNG)
	total := len(blobData) + len(inlineData)

	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.uploads = fixture.catalog
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":"run/prompt","params":{"session_id":"session","submission_id":"combined","text":"look","attachments":[{"data":%q,"media_type":"image/png"},{"blob_id":%q}]}}`,
		base64.StdEncoding.EncodeToString(inlineData), blob)
	writeWSFrame(t, ws, request)
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	wantMessage := fmt.Sprintf("poo: the attachments are %d bytes in total, larger than the %d a model takes", total, maxImageBytes)
	if reply.Error == nil || reply.Error.Code != codeInvalidParams || rpcDataCode(reply.Error.Data) != dataInvalidParams || reply.Error.Message != wantMessage {
		t.Fatalf("reply error = %+v, want invalid_params %q", reply.Error, wantMessage)
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("over-budget prompt reached upstream: %q", writes)
	}
	state := fixture.state(t)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("over-budget attempt kept reservation: %+v", state.SubmissionReservations)
	}
	if upload := fixture.uploadState(t, blob); upload.Retention != nil {
		t.Fatalf("over-budget upload retained: %+v", upload.Retention)
	}
	clock.advance(48 * time.Hour)
	if err := fixture.catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(fixture.uploadContentPath(blob)); !os.IsNotExist(err) {
		t.Fatalf("over-budget upload content remains: %v", err)
	}
}

func TestUnknownErrorKeepsReservation(t *testing.T) {
	cases := []struct {
		name      string
		errorBody string
	}{
		{
			name:      "unknown data code",
			errorBody: `{"code":-32603,"message":"internal failure","data":{"code":"internal_error","detail":"internal failure"}}`,
		},
		{
			name:      "missing data",
			errorBody: `{"code":-32603,"message":"internal failure"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newMutableClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
			fixture := newProxyUploadFixture(t, clock.now)
			blob := fixture.putImage(t, "unknown-error", "image/png", testPNG)

			up := newFakeUpstream()
			p := newProxy(up, derbyExtension{}, "test-version")
			p.uploads = fixture.catalog
			ws, _ := startTestProxy(t, p)
			conn := awaitFakeConn(t, up)

			writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":"req","method":"run/prompt","params":{"session_id":"session","submission_id":"unknown-error","text":"look","attachments":[{"blob_id":%q}]}}`, blob))
			forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
			conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":%s}`, forwarded["id"], tc.errorBody))
			reply := decodeTestFrame(t, readWSFrame(t, ws))
			if reply.Error == nil || string(reply.ID) != `"req"` {
				t.Fatalf("reply = %+v", reply)
			}
			state := fixture.state(t)
			if len(state.SubmissionReservations) != 1 {
				t.Fatalf("unknown error deleted reservation: %+v", state.SubmissionReservations)
			}
			if upload := fixture.uploadState(t, blob); upload.Retention != nil {
				t.Fatalf("unknown error retained upload: %+v", upload.Retention)
			}
			clock.advance(48 * time.Hour)
			if err := fixture.catalog.SweepExpiredUploads(); err != nil {
				t.Fatalf("sweep: %v", err)
			}
			if _, err := os.Stat(fixture.uploadContentPath(blob)); err != nil {
				t.Fatalf("reserved upload was swept: %v", err)
			}
			if got := fixture.uploadState(t, blob); got.State != "claimable" {
				t.Fatalf("reserved upload state = %s, want claimable", got.State)
			}
		})
	}
}
