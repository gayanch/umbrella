// Package llm is a hand-rolled client for OpenAI-compatible Chat
// Completions endpoints (docs/architecture.md: internal/llm, no SDK —
// keeping the dependency tree small and the binary static).
//
// It speaks exactly one shape: a system prompt and a user message in, the
// assistant text out. That is all umbrella needs — analysis reports are
// plain JSON in the content, validated by the hook engine.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gayanch/umbrella/internal/config"
)

// DefaultTemperature matches the config default (docs/configuration.md):
// low by design — analysis should be deterministic-ish. Used when the
// provider config leaves temperature unset.
const DefaultTemperature = 0.2

// defaultTimeout matches the provider config default.
const defaultTimeout = 120 * time.Second

// Client is one configured provider endpoint. Safe for concurrent use.
type Client struct {
	endpoint    string
	http        *http.Client
	model       string
	apiKey      string
	temperature float64
	maxTokens   *int
	jsonMode    bool
	headers     map[string]string
}

// NewClient builds a client from provider config. The API key resolves
// here: inline api_key wins (config validation already warns when both are
// set); api_key_env names an environment variable that must exist. A
// provider with neither needs no auth (typical for local servers).
func NewClient(p config.Provider) (*Client, error) {
	if p.BaseURL == "" {
		return nil, errors.New("llm: provider has no base_url")
	}
	if p.Model == "" {
		return nil, errors.New("llm: provider has no model")
	}

	apiKey := p.APIKey
	if apiKey == "" && p.APIKeyEnv != "" {
		v, ok := os.LookupEnv(p.APIKeyEnv)
		if !ok || v == "" {
			return nil, fmt.Errorf("llm: api_key_env %q is not set", p.APIKeyEnv)
		}
		apiKey = v
	}

	timeout := p.Timeout.D()
	if timeout == 0 {
		timeout = defaultTimeout
	}
	temperature := DefaultTemperature
	if p.Temperature != nil {
		temperature = *p.Temperature
	}

	return &Client{
		endpoint:    strings.TrimSuffix(p.BaseURL, "/") + "/chat/completions",
		http:        &http.Client{Timeout: timeout},
		model:       p.Model,
		apiKey:      apiKey,
		temperature: temperature,
		maxTokens:   p.MaxTokens,
		jsonMode:    p.JSONMode,
		headers:     p.Headers,
	}, nil
}

// ChatRequest is one analysis query.
type ChatRequest struct {
	System string // the (rendered) system prompt; omitted when empty
	User   string // the payload-bearing user message
}

// ChatResponse is the assistant's answer plus metadata for audit records.
type ChatResponse struct {
	Content          string
	FinishReason     string
	PromptTokens     int
	CompletionTokens int

	// RetriedWithoutJSONMode records that the server rejected
	// response_format and the request succeeded without it. Audit-relevant:
	// the model saw no JSON contract beyond the prompt.
	RetriedWithoutJSONMode bool
}

// request is the wire format.
type request struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      *int            `json:"max_tokens,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type string `json:"type"`
}

// apiResponse is the subset of the wire response umbrella reads.
type apiResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Complete runs one Chat Completions request. When json_mode is enabled
// and the server rejects the request (400/422), it retries once without
// response_format — per docs/configuration.md, falling back to prompt +
// schema validation instead of failing.
func (c *Client) Complete(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if req.User == "" {
		return nil, errors.New("llm: empty user message")
	}

	build := func(withJSONMode bool) ([]byte, error) {
		r := request{
			Model:       c.model,
			Temperature: c.temperature,
			MaxTokens:   c.maxTokens,
		}
		if req.System != "" {
			r.Messages = append(r.Messages, message{Role: "system", Content: req.System})
		}
		r.Messages = append(r.Messages, message{Role: "user", Content: req.User})
		if withJSONMode && c.jsonMode {
			r.ResponseFormat = &responseFormat{Type: "json_object"}
		}
		return json.Marshal(r)
	}

	payload, err := build(true)
	if err != nil {
		return nil, fmt.Errorf("llm: encode request: %w", err)
	}
	status, body, err := c.post(ctx, payload)
	if err != nil {
		return nil, err
	}

	// post reports non-200s as data; the json_mode fallback is decided here.
	if c.jsonMode && isRejection(status) {
		payload, err := build(false)
		if err != nil {
			return nil, fmt.Errorf("llm: encode request: %w", err)
		}
		status, body, err = c.post(ctx, payload)
		if err != nil {
			return nil, err
		}
		out, err := c.decode(status, body)
		if err != nil {
			return nil, err
		}
		out.RetriedWithoutJSONMode = true
		return out, nil
	}
	return c.decode(status, body)
}

// post sends one request and returns the raw status and body. Errors are
// wrapped with context; a non-200 is returned as data, not an error, so
// the caller can decide on the json_mode fallback.
func (c *Client) post(ctx context.Context, payload []byte) (int, []byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, fmt.Errorf("llm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	for k, v := range c.headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return 0, nil, fmt.Errorf("llm: %s: %w", c.endpoint, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("llm: %s: read response: %w", c.endpoint, err)
	}
	return resp.StatusCode, body, nil
}

// decode turns a successful response into ChatResponse; any non-200 is an
// error carrying a body excerpt.
func (c *Client) decode(status int, body []byte) (*ChatResponse, error) {
	if status != http.StatusOK {
		return nil, fmt.Errorf("llm: %s: HTTP %d: %s", c.endpoint, status, excerpt(body))
	}
	var api apiResponse
	if err := json.Unmarshal(body, &api); err != nil {
		return nil, fmt.Errorf("llm: %s: decode response: %w", c.endpoint, err)
	}
	if len(api.Choices) == 0 {
		return nil, fmt.Errorf("llm: %s: response has no choices", c.endpoint)
	}
	out := &ChatResponse{
		Content:          api.Choices[0].Message.Content,
		FinishReason:     api.Choices[0].FinishReason,
		PromptTokens:     api.Usage.PromptTokens,
		CompletionTokens: api.Usage.CompletionTokens,
	}
	return out, nil
}

// isRejection reports whether a status means "the server refused this
// request shape" — the only case json_mode falls back on. Auth and server
// errors are real failures and are not retried.
func isRejection(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnprocessableEntity
}

// excerpt caps an error body at one line, 256 bytes.
func excerpt(body []byte) string {
	s := string(body)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 256 {
		s = s[:256]
	}
	return s
}
