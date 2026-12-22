package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestProviderChatMultiRoleContract(t *testing.T) {
	for _, tt := range []struct {
		name, endpoint, capField, apiVersion string
		profile                              openAIProfile
	}{
		{"hopsapi", hopsEndpoint, "max_tokens", "", profileHops},
		{"k1kn", k1knCompatEndpoint, "max_completion_tokens", k1knCompatVersion, profileK1KN},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key := "fixture-secret-used-for-tests"
			history := []ChatMessage{{"user", "我的杯子是绿色的"}, {"assistant", "我记住了"}, {"user", "是什么颜色？"}}
			want := append([]ChatMessage{{"system", chatSystemPrompt}}, history...)
			calls := 0
			var p ChatModelProvider = &hopsProvider{key: key, model: "fixture-model", profile: tt.profile, client: &http.Client{Transport: fixtureHopsTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != tt.endpoint || r.Method != http.MethodPost || r.GetBody != nil || r.Header.Get("Accept-Encoding") != "identity" ||
					r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Idempotency-Key") != "chat_run_abc123" || r.Header.Get("K1KN-API-Version") != tt.apiVersion {
					t.Fatal("unexpected transport contract")
				}
				data, err := io.ReadAll(r.Body)
				var req map[string]json.RawMessage
				if err != nil || json.Unmarshal(data, &req) != nil || len(req) != 4 || string(req["model"]) != `"fixture-model"` ||
					string(req["stream"]) != "false" || string(req[tt.capField]) != "256" || strings.Contains(string(data), key) {
					t.Fatal("unexpected bounded chat request")
				}
				var got []ChatMessage
				if json.Unmarshal(req["messages"], &got) != nil || !reflect.DeepEqual(got, want) || strings.Contains(got[0].Content, "电商") {
					t.Fatalf("wrong role order or system prompt: %+v", got)
				}
				return fixtureHopsResponse(200, `{"id":"chatcmpl_fixture","object":"chat.completion","model":"fixture-model","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"是**绿色**。 fixture-secret-used-for-tests","tool_calls":[]}}],"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`), nil
			})}}
			got, err := p.CompleteChat(context.Background(), "chat_run_abc123", history)
			if err != nil || calls != 1 || got.Source != tt.name || got.ProviderID != "chatcmpl_fixture" || got.PromptTokens != 30 || got.CompletionTokens != 12 ||
				got.OccurredAt.IsZero() || got.Text != "是**绿色**。 [已隐藏]" || history[0].Content != "我的杯子是绿色的" {
				t.Fatalf("unexpected measured/sanitized receipt %v, %v (calls %d)", got, err, calls)
			}
		})
	}
}

func TestProviderChatValidationStopsBeforeTransport(t *testing.T) {
	const key = "fixture-runtime-key-only"
	p := &hopsProvider{key: key, model: "fixture", client: &http.Client{Transport: fixtureHopsTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid turn reached upstream fixture")
		return nil, nil
	})}}
	large := strings.Repeat("a", ChatMaxTurnBytes)
	tests := []struct {
		name    string
		history []ChatMessage
	}{
		{"empty", nil},
		{"system", []ChatMessage{{"system", "own instructions"}}},
		{"developer", []ChatMessage{{"developer", "own instructions"}}},
		{"tool", []ChatMessage{{"user", "hello"}, {"tool", "payload"}, {"user", "prompt"}}},
		{"assistant first", []ChatMessage{{"assistant", "hello"}}},
		{"assistant last", []ChatMessage{{"user", "hello"}, {"assistant", "hello"}}},
		{"duplicate user", []ChatMessage{{"user", "one"}, {"user", "two"}, {"user", "three"}}},
		{"per-turn bytes", []ChatMessage{{"user", strings.Repeat("语", ChatMaxTurnBytes/3+1)}}},
		{"total bytes", []ChatMessage{{"user", large}, {"assistant", large}, {"user", large}, {"assistant", "four"}, {"user", "five"}}},
		{"blank", []ChatMessage{{"user", " \r\n\t"}}},
		{"bad encoding", []ChatMessage{{"user", "x\xff"}}},
		{"control", []ChatMessage{{"user", "x\x00"}}},
		{"known key shape", []ChatMessage{{"user", "bearer abcdefghijklmnop"}}},
		{"actual adapter key in history", []ChatMessage{{"user", "Safe"}, {"assistant", key}, {"user", "What next?"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := p.CompleteChat(context.Background(), "run_safe", tt.history); !errors.Is(err, ErrHopsRejected) {
				t.Fatalf("not a preflight rejection: %v", err)
			}
		})
	}
	var tooMany []ChatMessage
	for i := 0; i < 11; i++ {
		tooMany = append(tooMany, ChatMessage{[]string{"user", "assistant"}[i%2], "text"})
	}
	if !errors.Is(ValidateChatHistory(tooMany), ErrHopsRejected) {
		t.Fatal("history exceeds message bound")
	}
	if err := ValidateChatHistory([]ChatMessage{{"user", large}, {"assistant", large}, {"user", large}}); err != nil {
		t.Fatalf("exact byte limits must be accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.CompleteChat(ctx, "cancelled", []ChatMessage{{"user", "hello"}}); !errors.Is(err, ErrHopsRejected) {
		t.Fatalf("pre-canceled chat not rejected: %v", err)
	}
}

func TestProviderChatUnexpectedOutcomeNeverClaimsSuccessOrRetries(t *testing.T) {
	const valid = `{"id":"chatcmpl_fixture","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`
	for _, tt := range []struct {
		name, body   string
		status       int
		transportErr error
	}{
		{"role injection", strings.Replace(valid, `"assistant"`, `"system"`, 1), 200, nil},
		{"tool surprise", strings.Replace(valid, `"content":"ok"`, `"content":"ok","tool_calls":[{"type":"function"}]`, 1), 200, nil},
		{"function surprise", strings.Replace(valid, `"content":"ok"`, `"content":"ok","function_call":{}`, 1), 200, nil},
		{"truncated", strings.Replace(valid, `"stop"`, `"length"`, 1), 200, nil},
		{"unmetered", strings.Replace(valid, `"completion_tokens":1`, `"output_tokens":1`, 1), 200, nil},
		{"redirect", "{}", 307, nil},
		{"quota upstream", "{}", 429, nil},
		{"ambiguous socket", "", 0, errors.New("do not reveal sensitive fixture")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			p := &hopsProvider{key: "fixture-chat-key", model: "fixture", client: &http.Client{Transport: fixtureHopsTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if tt.transportErr != nil {
					return nil, tt.transportErr
				}
				return fixtureHopsResponse(tt.status, tt.body), nil
			})}}
			got, err := p.CompleteChat(context.Background(), "ru_fixture", []ChatMessage{{"user", "help"}})
			if !errors.Is(err, errHopsUnconfirmed) || calls != 1 || got.Text != "" || got.ProviderID != "" {
				t.Fatalf("one attempt and no receipt expected: %+v, %v: calls=%d", got, err, calls)
			}
		})
	}
}
