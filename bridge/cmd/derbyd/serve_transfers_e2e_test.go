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
	"strings"
	"sync"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/sdougbrown/derby/bridge/internal/config"
)

func TestLoopbackUploadRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	model := newScriptedModel(scriptedAnswer{Text: "received image"})
	t.Cleanup(model.Close)
	fixture := startPooServerFixtureWith(t, func(settings string) string {
		settings = strings.Replace(settings, "http://127.0.0.1:9/v1", model.URL()+"/v1", 1)
		return strings.Replace(settings, "inputs: [text]", "inputs: [text, image]", 1)
	})
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: fixture.socket}
	const owner = "transfer-test"
	start := func(cfg config.Config) (string, func()) {
		ready := make(chan string, 1)
		done := make(chan error, 1)
		life, end := context.WithCancel(ctx)
		go func() {
			done <- serveV2(life, cfg, "test", serveOptions{lookupEnv: testPooLookupForConfig(cfg), listen: func(context.Context) (ingress, error) {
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
		message := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": json.RawMessage(encoded)}
		mustReadFixture(t, wsjson.Write(ctx, conn, message))
		for {
			var resp struct {
				e2eResponse
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			mustReadFixture(t, wsjson.Read(ctx, conn, &resp))
			if resp.Method != "" || !bytes.Equal(resp.ID, id) {
				continue
			}
			if resp.Error != nil {
				t.Fatalf("%s refused: %v (%s)", method, resp.Error, resp.Error.Data)
			}
			if result != nil {
				mustReadFixture(t, json.Unmarshal(resp.Result, result))
			}
			return
		}
	}
	var hello struct {
		Capabilities struct {
			AttachmentRefs bool `json:"attachment_refs"`
		} `json:"capabilities"`
	}
	call(methodInitialize, map[string]any{"protocol_versions": []int{1}, "client": map[string]any{"name": "transfer-test", "version": "test"}}, &hello)
	if !hello.Capabilities.AttachmentRefs {
		t.Fatal("attachment_refs missing")
	}
	var session e2eSessionInfo
	call(methodCreate, map[string]any{"working_dir": "-"}, &session)
	params := map[string]any{"session_id": session.SessionID, "submission_id": "image-submission", "text": "describe this", "attachments": []map[string]any{{"blob_id": id}}}
	var first, replay, next e2ePromptResult
	call(methodPrompt, params, &first)
	if first.RunID == "" {
		t.Fatal("no run ID")
	}
	call(methodPrompt, params, &replay)
	if replay.RunID != first.RunID {
		t.Fatal("native replay started a second run")
	}
	var other e2eSessionInfo
	call(methodCreate, map[string]any{"working_dir": "-"}, &other)
	params["session_id"], params["submission_id"] = other.SessionID, "reuse-image"
	call(methodPrompt, params, &next)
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
