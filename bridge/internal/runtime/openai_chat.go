package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// OpenAIChatClient is the first ChatClient implementation: an OpenAI-compatible
// chat-completions endpoint. It owns provider authentication; the direct
// runtime only ever sees the prompt and the answer text.
type OpenAIChatClient struct {
	BaseURL string
	APIKey  string
	// DefaultModel answers "runtime-default" model selections when the
	// deployment configures one; empty means runtime-default is refused.
	DefaultModel string
	HTTP         *http.Client
}

const openAIResponseLimit = 2 << 20

type openAIChatRequest struct {
	Model    string              `json:"model"`
	Messages []openAIChatMessage `json:"messages"`
}

type openAIChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func openAIChatContent(prompt string, images []string) (json.RawMessage, error) {
	if len(images) == 0 {
		encoded, err := json.Marshal(prompt)
		return encoded, err
	}
	parts := make([]map[string]any, 0, len(images)+1)
	for _, image := range images {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": image}})
	}
	parts = append(parts, map[string]any{"type": "text", "text": prompt})
	return json.Marshal(parts)
}

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *OpenAIChatClient) Complete(ctx context.Context, request DirectChatRequest) (string, error) {
	if c == nil || c.BaseURL == "" {
		return "", fmt.Errorf("direct backend provider is not configured")
	}
	model := request.Model
	if model == "" || model == "runtime-default" {
		if c.DefaultModel == "" {
			return "", fmt.Errorf("direct backend requires an explicit model selection")
		}
		model = c.DefaultModel
	}
	endpoint := strings.TrimSuffix(c.BaseURL, "/") + "/chat/completions"
	content, err := openAIChatContent(request.Prompt, request.Images)
	if err != nil {
		return "", fmt.Errorf("encode direct chat content: %w", err)
	}
	body, err := json.Marshal(openAIChatRequest{Model: model, Messages: []openAIChatMessage{{Role: "user", Content: content}}})
	if err != nil {
		return "", fmt.Errorf("encode direct chat request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build direct chat request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpResponse, err := c.http().Do(httpRequest)
	if err != nil {
		return "", fmt.Errorf("direct chat request: %w", err)
	}
	defer httpResponse.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(httpResponse.Body, openAIResponseLimit))
	if err != nil {
		return "", fmt.Errorf("read direct chat response: %w", err)
	}
	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		return "", fmt.Errorf("direct chat provider returned status %d", httpResponse.StatusCode)
	}
	var parsed openAIChatResponse
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return "", fmt.Errorf("decode direct chat response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("direct chat response has no answer")
	}
	answer := parsed.Choices[0].Message.Content
	if !utf8.ValidString(answer) {
		return "", fmt.Errorf("direct chat answer is not UTF-8")
	}
	return answer, nil
}

func (c *OpenAIChatClient) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

var _ ChatClient = (*OpenAIChatClient)(nil)
