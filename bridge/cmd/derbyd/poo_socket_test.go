package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

func TestPooSubmissionLookupInitializesAndCalls(t *testing.T) {
	resultReply := func(body string) func(json.RawMessage) []byte {
		return func(id json.RawMessage) []byte {
			return []byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + body + `}`)
		}
	}
	errorReply := func(code string) func(json.RawMessage) []byte {
		return func(id json.RawMessage) []byte {
			return []byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32000,"message":"lookup failed","data":{"code":"` + code + `"}}}`)
		}
	}
	cases := []struct {
		name  string
		reply func(json.RawMessage) []byte
		want  api.SubmissionResult
	}{
		{
			name:  "accepted",
			reply: resultReply(`{"status":"accepted","run_id":"run-1"}`),
			want:  api.SubmissionResult{Status: "accepted", RunID: "run-1"},
		},
		{
			name:  "refused",
			reply: resultReply(`{"status":"refused","error_code":"invalid_params"}`),
			want:  api.SubmissionResult{Status: "refused", ErrorCode: "invalid_params"},
		},
		{
			name:  "not_initialized_error",
			reply: errorReply("not_initialized"),
			want:  api.SubmissionResult{Status: "unknown"},
		},
		{
			name:  "session_not_found_error",
			reply: errorReply("session_not_found"),
			want:  api.SubmissionResult{Status: "unknown"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "poo.sock")
			ln, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for _, want := range []string{"poo/initialize", "session/submission"} {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						done <- err
						return
					}
					var request struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if err := json.Unmarshal(line, &request); err != nil {
						done <- err
						return
					}
					if request.Method != want {
						done <- errUnexpectedMethod{want: want, got: request.Method}
						return
					}
					var reply []byte
					if want == "poo/initialize" {
						reply, err = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"protocol_version": 1}})
						if err != nil {
							done <- err
							return
						}
					} else {
						reply = tc.reply(request.ID)
					}
					if _, err := conn.Write(append(reply, '\n')); err != nil {
						done <- err
						return
					}
				}
				_, err = reader.ReadByte()
				done <- err
			}()
			lookup := pooSubmissionLookup(socket, "test")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result, err := lookup(ctx, "session", "submission")
			if err != nil {
				t.Fatalf("lookup: %v", err)
			}
			if result != tc.want {
				t.Fatalf("lookup result = %+v, want %+v", result, tc.want)
			}
			select {
			case err := <-done:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("server read after lookup = %v, want EOF", err)
				}
			case <-ctx.Done():
				t.Fatal("lookup did not close the poo connection")
			}
		})
	}
	t.Run("transport_failure", func(t *testing.T) {
		lookup := pooSubmissionLookup(filepath.Join(t.TempDir(), "missing.sock"), "test")
		result, err := lookup(t.Context(), "session", "submission")
		if err != nil || result.Status != "unknown" {
			t.Fatalf("lookup on missing socket = %+v, %v, want unknown", result, err)
		}
	})
}

func TestLookupErrorKeepsReservation(t *testing.T) {
	fixture := newProxyUploadFixture(t, nil)
	blobs := make([]string, 2)
	for i := range blobs {
		blobs[i] = fixture.putImage(t, "lookup-error-"+string(rune('a'+i)), "image/png", testPNG)
	}
	codes := map[string]string{"not-init": "not_initialized", "session-missing": "session_not_found"}
	for submissionID, blob := range map[string]string{"not-init": blobs[0], "session-missing": blobs[1]} {
		if _, err := fixture.catalog.ReserveAttempt(api.SubmissionReservationInput{
			SessionID:    "session-" + submissionID,
			SubmissionID: submissionID,
			Method:       "run/prompt",
			Fingerprint:  strings.Repeat("a", 64),
			BlobIDs:      []string{blob},
		}); err != nil {
			t.Fatalf("reserve %s: %v", submissionID, err)
		}
	}
	socket := filepath.Join(t.TempDir(), "poo.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	seen := make(chan string, len(codes))
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				line, err := reader.ReadBytes('\n')
				if err != nil {
					return
				}
				var initReq struct {
					ID json.RawMessage `json:"id"`
				}
				if json.Unmarshal(line, &initReq) != nil {
					return
				}
				initReply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": initReq.ID, "result": map[string]any{"protocol_version": 1}})
				if _, err := conn.Write(append(initReply, '\n')); err != nil {
					return
				}
				line, err = reader.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						SubmissionID string `json:"submission_id"`
					} `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil || req.Method != "session/submission" {
					return
				}
				seen <- req.Params.SubmissionID
				code := codes[req.Params.SubmissionID]
				body := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32000,"message":"lookup failed","data":{"code":"` + code + `"}}}`
				_, _ = conn.Write(append([]byte(body), '\n'))
			}(conn)
		}
	}()
	if err := fixture.catalog.ReconcileSubmissions(t.Context(), pooSubmissionLookup(socket, "test")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got := len(seen); got != len(codes) {
		t.Fatalf("session/submission lookups = %d, want %d", got, len(codes))
	}
	state := fixture.state(t)
	if len(state.SubmissionReservations) != len(codes) {
		t.Fatalf("reservations = %+v, want %d kept", state.SubmissionReservations, len(codes))
	}
}

type errUnexpectedMethod struct{ want, got string }

func (e errUnexpectedMethod) Error() string { return e.want + " != " + e.got }
