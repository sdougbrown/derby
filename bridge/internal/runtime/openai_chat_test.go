package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIChatClientCompletesAndSendsAuthorization(t *testing.T) {
	var auth, model, prompt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = body
		var payload openAIChatRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		model, prompt = payload.Model, payload.Messages[0].Content
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello answer"}}]}`))
	}))
	defer server.Close()
	client := &OpenAIChatClient{BaseURL: server.URL, APIKey: "key-1", HTTP: server.Client()}
	answer, err := client.Complete(context.Background(), DirectChatRequest{Model: "provider/model-x", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "hello answer" {
		t.Fatalf("answer = %q", answer)
	}
	if auth != "Bearer key-1" || model != "provider/model-x" || prompt != "hi" {
		t.Fatalf("auth=%q model=%q prompt=%q", auth, model, prompt)
	}
}

func TestOpenAIChatClientMapsRuntimeDefaultAndRejectsUnset(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer server.Close()
	client := &OpenAIChatClient{BaseURL: server.URL, APIKey: "k", DefaultModel: "provider/default", HTTP: server.Client()}
	answer, err := client.Complete(context.Background(), DirectChatRequest{Model: "runtime-default", Prompt: "hi"})
	if err != nil || answer != "ok" {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
	bare := &OpenAIChatClient{BaseURL: server.URL, APIKey: "k", HTTP: server.Client()}
	if _, err := bare.Complete(context.Background(), DirectChatRequest{Model: "runtime-default", Prompt: "hi"}); err == nil {
		t.Fatal("expected runtime-default refusal without a configured default model")
	}
	if _, err := (&OpenAIChatClient{}).Complete(context.Background(), DirectChatRequest{Model: "m", Prompt: "hi"}); err == nil {
		t.Fatal("expected unconfigured client refusal")
	}
}

func TestOpenAIChatClientSurfacesProviderFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer server.Close()
	client := &OpenAIChatClient{BaseURL: server.URL, APIKey: "k", HTTP: server.Client()}
	_, err := client.Complete(context.Background(), DirectChatRequest{Model: "m", Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "status 502") {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenAIChatClientAllowsEmptyAPIKeyForLocalProviders(t *testing.T) {
	var sawAuth bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization") != ""
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"local answer"}}]}`))
	}))
	defer server.Close()
	client := &OpenAIChatClient{BaseURL: server.URL, HTTP: server.Client()}
	answer, err := client.Complete(context.Background(), DirectChatRequest{Model: "gemma4", Prompt: "hi"})
	if err != nil || answer != "local answer" {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
	if sawAuth {
		t.Fatal("empty API key must not send an Authorization header")
	}
}
