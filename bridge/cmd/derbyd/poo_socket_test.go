package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestPooSubmissionLookupInitializesAndCalls(t *testing.T) {
	run := func(t *testing.T, response string) {
		t.Helper()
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
				result := json.RawMessage(`{"protocol_version":1}`)
				if want == "session/submission" {
					result = json.RawMessage(response)
				}
				reply, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
				if err != nil {
					done <- err
					return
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
		if result.Status != "accepted" || result.RunID != "run-1" {
			t.Fatalf("lookup result = %+v", result)
		}
		select {
		case err := <-done:
			if !errors.Is(err, io.EOF) {
				t.Fatalf("server read after lookup = %v, want EOF", err)
			}
		case <-ctx.Done():
			t.Fatal("lookup did not close the poo connection")
		}
	}
	t.Run("accepted", func(t *testing.T) {
		run(t, `{"status":"accepted","run_id":"run-1"}`)
	})
}

type errUnexpectedMethod struct{ want, got string }

func (e errUnexpectedMethod) Error() string { return e.want + " != " + e.got }
