package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gayanch/umbrella/internal/config"
)

// newFake returns a client backed by a fake Chat Completions server.
func newFake(t *testing.T, p config.Provider, handler http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p.BaseURL = srv.URL
	c, err := NewClient(p)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return srv, c
}

func okJSON(t *testing.T, content string) string {
	t.Helper()
	resp := map[string]any{
		"choices": []map[string]any{
			{"message": map[string]any{"content": content}, "finish_reason": "stop"},
		},
		"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 42},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func complete(t *testing.T, c *Client) (*ChatResponse, error) {
	t.Helper()
	return c.Complete(context.Background(), ChatRequest{System: "sys", User: "usr"})
}

func TestHappyPath(t *testing.T) {
	var gotBody map[string]any
	var gotPath string
	_, c := newFake(t, config.Provider{Model: "qwen2.5-coder:14b", Temperature: ptr(0.2)},
		func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, okJSON(t, `{"verdict":"pass"}`))
		})

	out, err := complete(t, c)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("path = %q, want /chat/completions", gotPath)
	}
	if gotBody["model"] != "qwen2.5-coder:14b" {
		t.Errorf("model = %v", gotBody["model"])
	}
	if gotBody["response_format"] != nil {
		t.Errorf("response_format sent without json_mode: %v", gotBody["response_format"])
	}
	if out.Content != `{"verdict":"pass"}` {
		t.Errorf("content = %q", out.Content)
	}
	if out.FinishReason != "stop" {
		t.Errorf("finish_reason = %q", out.FinishReason)
	}
	if out.PromptTokens != 100 || out.CompletionTokens != 42 {
		t.Errorf("usage = %d/%d", out.PromptTokens, out.CompletionTokens)
	}

	// messages: system then user, nothing else
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v", msgs)
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "sys" {
		t.Errorf("first message = %v", first)
	}
	second, _ := msgs[1].(map[string]any)
	if second["role"] != "user" || second["content"] != "usr" {
		t.Errorf("second message = %v", second)
	}
}

// ptr is a tiny helper for *float64 config fields.
func ptr(v float64) *float64 { return &v }

func TestEmptySystemOmitted(t *testing.T) {
	var gotBody map[string]any
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		fmt.Fprint(w, okJSON(t, "x"))
	})
	if _, err := c.Complete(context.Background(), ChatRequest{User: "usr"}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v, want user-only", msgs)
	}
	if m, _ := msgs[0].(map[string]any); m["role"] != "user" {
		t.Errorf("message = %v", m)
	}
}

func TestAuthFromAPIKey(t *testing.T) {
	var auth string
	_, c := newFake(t, config.Provider{Model: "m", APIKey: "sk-inline"}, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		fmt.Fprint(w, okJSON(t, "x"))
	})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if auth != "Bearer sk-inline" {
		t.Errorf("Authorization = %q", auth)
	}
}

func TestAuthFromEnv(t *testing.T) {
	t.Setenv("UMBRELLA_TEST_KEY", "sk-from-env")
	var auth string
	_, c := newFake(t, config.Provider{Model: "m", APIKeyEnv: "UMBRELLA_TEST_KEY"},
		func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Authorization")
			fmt.Fprint(w, okJSON(t, "x"))
		})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if auth != "Bearer sk-from-env" {
		t.Errorf("Authorization = %q", auth)
	}
}

func TestInlineKeyWins(t *testing.T) {
	t.Setenv("UMBRELLA_TEST_KEY", "sk-from-env")
	var auth string
	_, c := newFake(t, config.Provider{Model: "m", APIKey: "sk-inline", APIKeyEnv: "UMBRELLA_TEST_KEY"},
		func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Authorization")
			fmt.Fprint(w, okJSON(t, "x"))
		})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if auth != "Bearer sk-inline" {
		t.Errorf("Authorization = %q, want inline key to win", auth)
	}
}

func TestMissingEnvKeyFailsAtConstruction(t *testing.T) {
	if _, err := NewClient(config.Provider{BaseURL: "http://x/v1", Model: "m", APIKeyEnv: "UMBRELLA_DEFINITELY_UNSET"}); err == nil {
		t.Fatal("NewClient succeeded with unset api_key_env")
	}
	// belt and braces: the variable really was never set in this env
	if _, ok := os.LookupEnv("UMBRELLA_DEFINITELY_UNSET"); ok {
		t.Skip("environment actually defines the key")
	}
}

func TestNoAuthWhenUnset(t *testing.T) {
	var sawAuth bool
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		_, sawAuth = r.Header["Authorization"]
		fmt.Fprint(w, okJSON(t, "x"))
	})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if sawAuth {
		t.Error("Authorization sent without any key configured")
	}
}

func TestExtraHeaders(t *testing.T) {
	var custom string
	_, c := newFake(t, config.Provider{Model: "m", Headers: map[string]string{"X-Custom": "value"}},
		func(w http.ResponseWriter, r *http.Request) {
			custom = r.Header.Get("X-Custom")
			fmt.Fprint(w, okJSON(t, "x"))
		})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if custom != "value" {
		t.Errorf("X-Custom = %q", custom)
	}
}

func TestJSONModeSendsResponseFormat(t *testing.T) {
	var gotBody map[string]any
	_, c := newFake(t, config.Provider{Model: "m", JSONMode: true}, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&gotBody)
		fmt.Fprint(w, okJSON(t, "x"))
	})
	if _, err := complete(t, c); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	rf, _ := gotBody["response_format"].(map[string]any)
	if rf == nil || rf["type"] != "json_object" {
		t.Errorf("response_format = %v", gotBody["response_format"])
	}
}

func TestJSONModeRetryOnRejection(t *testing.T) {
	var attempts []map[string]any
	_, c := newFake(t, config.Provider{Model: "m", JSONMode: true}, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		attempts = append(attempts, body)
		if len(attempts) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"response_format is not supported"}}`)
			return
		}
		fmt.Fprint(w, okJSON(t, `{"verdict":"warn"}`))
	})

	out, err := complete(t, c)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("made %d attempts, want 2", len(attempts))
	}
	if attempts[0]["response_format"] == nil {
		t.Error("first attempt should carry response_format")
	}
	if attempts[1]["response_format"] != nil {
		t.Error("retry should drop response_format")
	}
	if !out.RetriedWithoutJSONMode {
		t.Error("RetriedWithoutJSONMode = false, want true (audit-relevant)")
	}
}

func TestJSONModeNoRetryOnAuthError(t *testing.T) {
	var attempts int
	_, c := newFake(t, config.Provider{Model: "m", JSONMode: true}, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
	})
	_, err := complete(t, c)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want HTTP 401 error", err)
	}
	if attempts != 1 {
		t.Errorf("made %d attempts, want 1 (auth errors are not retried)", attempts)
	}
}

func TestNon200SurfacesBody(t *testing.T) {
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "upstream exploded\nsecond line ignored")
	})
	_, err := complete(t, c)
	if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "upstream exploded") {
		t.Errorf("err = %v, want status and body excerpt", err)
	}
}

func TestNoChoices(t *testing.T) {
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[],"usage":{}}`)
	})
	if _, err := complete(t, c); err == nil {
		t.Fatal("Complete succeeded with zero choices")
	}
}

func TestBrokenJSON(t *testing.T) {
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not json at all")
	})
	if _, err := complete(t, c); err == nil {
		t.Fatal("Complete succeeded on garbage")
	}
}

func TestEmptyUserMessage(t *testing.T) {
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request should be made")
	})
	if _, err := c.Complete(context.Background(), ChatRequest{}); err == nil {
		t.Fatal("Complete accepted an empty user message")
	}
}

func TestConstructionValidation(t *testing.T) {
	if _, err := NewClient(config.Provider{Model: "m"}); err == nil {
		t.Error("missing base_url accepted")
	}
	if _, err := NewClient(config.Provider{BaseURL: "http://x/v1"}); err == nil {
		t.Error("missing model accepted")
	}
}

func TestMaxTokensOmittedUnlessSet(t *testing.T) {
	var with, without map[string]any
	h := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if with == nil {
			with = body
		} else {
			without = body
		}
		fmt.Fprint(w, okJSON(t, "x"))
	}
	srv := httptest.NewServer(http.HandlerFunc(h))
	defer srv.Close()

	c1, _ := NewClient(config.Provider{BaseURL: srv.URL, Model: "m", MaxTokens: intPtr(512)})
	if _, err := complete(t, c1); err != nil {
		t.Fatal(err)
	}
	c2, _ := NewClient(config.Provider{BaseURL: srv.URL, Model: "m"})
	if _, err := complete(t, c2); err != nil {
		t.Fatal(err)
	}

	if with["max_tokens"] != float64(512) {
		t.Errorf("max_tokens = %v, want 512", with["max_tokens"])
	}
	if _, present := without["max_tokens"]; present {
		t.Error("max_tokens sent although unset")
	}
}

func intPtr(v int) *int { return &v }

func TestContextCancellation(t *testing.T) {
	_, c := newFake(t, config.Provider{Model: "m"}, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Complete(ctx, ChatRequest{User: "u"}); err == nil {
		t.Fatal("Complete succeeded with a cancelled context")
	}
}
