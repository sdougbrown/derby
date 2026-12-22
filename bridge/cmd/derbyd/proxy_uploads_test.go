package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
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
	if string(forwarded["method"]) != `"run/prompt"` || string(forwarded["id"]) != `"p1"` {
		t.Fatalf("forwarded request = %v", forwarded)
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

	conn.send(t, `{"jsonrpc":"2.0","id":"p1","result":{"run_id":"run-1"}}`)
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
