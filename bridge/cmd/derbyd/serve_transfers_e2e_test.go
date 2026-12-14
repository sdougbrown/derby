//go:build derby_e2e

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/poo/wire/conformance"
	"github.com/sdougbrown/poo/wire/protocol"
)

func TestLoopbackUploadRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "received image"})
	defer model.Close()
	settings := filepath.Join(t.TempDir(), "poo.json")
	mustReadFixture(t, model.WriteSettings(settings, "fixture", 32768, map[string]any{
		"profile": "base",
		"session": map[string]string{"dir": filepath.Join(filepath.Dir(settings), "poo")},
		"models": map[string]any{"fixture": map[string]any{
			"endpoint": "fake", "model_id": "fixture", "api": "chat_completions", "tools_mode": "native",
			"ops": []string{"chat"}, "context_limit": 32768, "inputs": []string{"text", "image"},
		}},
	}))
	cfg := readFixtureConfig(t, privateTestRoot(t))
	const owner = "transfer-test"
	start := func(cfg config.Config) (string, func()) {
		ready := make(chan string, 1)
		done := make(chan error, 1)
		life, end := context.WithCancel(ctx)
		go func() {
			done <- serveV2(life, cfg, "test", serveOptions{settingsPath: settings, listen: func(context.Context) (ingress, error) {
				entry, err := loopbackIngress("127.0.0.1:0", loopbackTestOwnerCheck{value: owner})
				if err == nil {
					ready <- entry.url
				}
				return entry, err
			}}, io.Discard)
		}()
		select {
		case addr := <-ready:
			stop := sync.OnceFunc(func() { end(); mustReadFixture(t, <-done) })
			t.Cleanup(stop)
			return addr, stop
		case err := <-done:
			end()
			t.Fatalf("serve: %v", err)
		case <-ctx.Done():
			end()
			t.Fatal(ctx.Err())
		}
		return "", nil
	}
	addr, stop := start(cfg)
	exchange := func(method, path string, body io.Reader, headers map[string]string) (int, []byte) {
		r, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, body)
		mustReadFixture(t, err)
		r.Header.Set("X-Test-Owner", owner)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(r)
		mustReadFixture(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		mustReadFixture(t, err)
		return resp.StatusCode, data
	}
	image, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jdhkAAAAASUVORK5CYII=")
	mustReadFixture(t, err)
	id := reserveImage(t, exchange, "ws-image", image)
	pathname := "/api/v1/uploads/" + id
	status, body := exchange("PUT", pathname, bytes.NewReader(image), map[string]string{"Content-Type": "application/octet-stream"})
	if status != 201 || !bytes.Contains(body, []byte(`"state":"published"`)) {
		t.Fatalf("put image: %d %s", status, body)
	}
	contentType := map[string]string{"Content-Type": "application/octet-stream"}
	bad := bytes.Repeat([]byte("x"), len(image))
	wrong := reserveImage(t, exchange, "wrong-mime", image)
	status, body = exchange("PUT", "/api/v1/uploads/"+wrong, io.NopCloser(bytes.NewReader(bad)), contentType)
	if status != 415 || !bytes.Contains(body, []byte(`"code":"unsupported_media_type"`)) {
		t.Fatalf("wrong MIME: %d %s", status, body)
	}
	chunked := reserveImage(t, exchange, "chunked-image", image)
	status, body = exchange("PUT", "/api/v1/uploads/"+chunked, io.NopCloser(bytes.NewReader(image)), contentType)
	if status != 201 || !bytes.Contains(body, []byte(`"state":"published"`)) {
		t.Fatalf("chunked image: %d %s", status, body)
	}
	dropped := reserveImage(t, exchange, "drop-image", image)
	partial := "/api/v1/uploads/" + dropped
	tcp, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	mustReadFixture(t, err)
	defer tcp.Close()
	if deadline, ok := ctx.Deadline(); ok {
		mustReadFixture(t, tcp.SetDeadline(deadline))
	}
	_, err = fmt.Fprintf(tcp, "PUT %s HTTP/1.1\r\nHost: %s\r\nX-Test-Owner: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\npartial", partial, addr, owner, len(image))
	mustReadFixture(t, err)
	mustReadFixture(t, tcp.(*net.TCPConn).CloseWrite())
	response, err := http.ReadResponse(bufio.NewReader(tcp), &http.Request{Method: "PUT"})
	mustReadFixture(t, err)
	response.Body.Close()
	status, body = exchange("GET", partial, nil, nil)
	if status != 200 || !bytes.Contains(body, []byte(`"state":"write_failed"`)) {
		t.Fatalf("interrupted PUT status: %d %s", status, body)
	}
	status, _ = exchange("GET", "/api/v1/media/med_"+dropped[4:], nil, nil)
	if status != 404 {
		t.Fatalf("interrupted PUT media status: %d", status)
	}
	conn, _, err := ws.Dial(ctx, "ws://"+addr+"/ws", &ws.DialOptions{HTTPHeader: http.Header{"X-Test-Owner": []string{owner}}})
	mustReadFixture(t, err)
	defer conn.CloseNow()
	requestID := 0
	call := func(method string, params, result any) {
		requestID++
		encoded, err := json.Marshal(params)
		mustReadFixture(t, err)
		id, err := json.Marshal(requestID)
		mustReadFixture(t, err)
		mustReadFixture(t, wsjson.Write(ctx, conn, protocol.Request{JSONRPC: "2.0", ID: id, Method: method, Params: encoded}))
		for {
			var resp protocol.Response
			mustReadFixture(t, wsjson.Read(ctx, conn, &resp))
			if !bytes.Equal(resp.ID, id) {
				continue
			}
			if resp.Error != nil {
				t.Fatalf("%s refused: %s", method, resp.Error.Data.Code)
			}
			mustReadFixture(t, json.Unmarshal(resp.Result, result))
			return
		}
	}
	var hello protocol.InitializeResult
	call(protocol.MethodInitialize, protocol.InitializeParams{ProtocolVersions: []int{1}, Client: protocol.Client{Name: "transfer-test", Version: "test"}}, &hello)
	if !hello.Capabilities.AttachmentRefs {
		t.Fatal("attachment_refs missing")
	}
	var session protocol.SessionInfo
	call(protocol.MethodSessionCreate, protocol.CreateParams{WorkingDir: "-"}, &session)
	params := protocol.PromptParams{SessionID: session.SessionID, SubmissionID: "image-submission", Text: "describe this", Attachments: []protocol.Attachment{{BlobID: id}}}
	var first, replay, next protocol.PromptResult
	call(protocol.MethodRunPrompt, params, &first)
	if first.RunID == "" {
		t.Fatal("no run ID")
	}
	call(protocol.MethodRunPrompt, params, &replay)
	if replay.RunID != first.RunID {
		t.Fatal("native replay started a second run")
	}
	var other protocol.SessionInfo
	call(protocol.MethodSessionCreate, protocol.CreateParams{WorkingDir: "-"}, &other)
	params.SessionID, params.SubmissionID = other.SessionID, "reuse-image"
	call(protocol.MethodRunPrompt, params, &next)
	if next.RunID == "" || next.RunID == first.RunID {
		t.Fatal("could not reuse retained bytes in another session")
	}
	check := func() {
		t.Helper()
		status, body := exchange("GET", pathname, nil, nil)
		var got struct {
			Data struct {
				State        string
				SessionID    string `json:"session_id"`
				SubmissionID string `json:"submission_id"`
				RunID        string `json:"run_id"`
			}
		}
		mustReadFixture(t, json.Unmarshal(body, &got))
		if status != 200 || got.Data.State != "retained" || got.Data.SessionID != session.SessionID || got.Data.SubmissionID != "image-submission" || got.Data.RunID != first.RunID {
			t.Fatalf("retention lost original receipt: %d %s", status, body)
		}
	}
	check()
	mustReadFixture(t, conn.Close(ws.StatusNormalClosure, ""))
	stop()
	addr, _ = start(cfg)
	check()
}
