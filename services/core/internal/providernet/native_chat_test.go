package providernet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeChatThreeChannelsLocalTLS(t *testing.T) {
	for _, preset := range []string{"openai", "gemini", "hops"} {
		t.Run(preset, func(t *testing.T) {
			model := "fixture-model"
			if preset == "gemini" {
				model = "gemini-2.5-fixture"
			}
			longReply := strings.Repeat("Long synthetic answer. ", 440)
			var rounds atomic.Int32
			client, calls := newFixture(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if preset == "gemini" {
					if req.Header.Get("x-goog-api-key") != fixtureKey || req.Header.Get("Authorization") != "" || req.URL.RawQuery != "" {
						t.Error("Gemini key was not confined to its native auth header")
					}
					if req.Method == http.MethodGet && req.URL.Path == "/v1beta/models" {
						fmt.Fprintf(w, `{"models":[{"name":%q,"supportedGenerationMethods":["countTokens","generateContent"]},{"name":"models/embedding-model","supportedGenerationMethods":["embedContent"]}]}`, "models/"+model)
						return
					}
				} else {
					if req.Header.Get("Authorization") != "Bearer "+fixtureKey || req.Header.Get("x-goog-api-key") != "" {
						t.Error("unexpected API key header")
					}
					if req.Method == http.MethodGet && req.URL.Path == "/v1/models" {
						if (preset == "hops" && req.URL.RawQuery != "protocol=openai-completions") || (preset == "openai" && req.URL.RawQuery != "") {
							t.Error("wrong model discovery protocol")
						}
						fmt.Fprint(w, `{"data":[{"id":"fixture-model"}]}`)
						return
					}
				}
				round := int(rounds.Add(1))
				var body map[string]json.RawMessage
				if req.Method != http.MethodPost || json.NewDecoder(req.Body).Decode(&body) != nil {
					t.Error("invalid generation request")
					w.WriteHeader(400)
					return
				}
				reply := longReply + fmt.Sprint(round)
				if preset == "gemini" {
					var history []geminiContent
					if req.URL.Path != "/v1beta/models/"+model+":generateContent" || len(body) != 3 ||
						!strings.Contains(string(body["systemInstruction"]), "local system") ||
						string(body["generationConfig"]) != `{"maxOutputTokens":4096}` ||
						json.Unmarshal(body["contents"], &history) != nil || len(history) != 2*round-1 {
						t.Error("Gemini request format mismatch")
					} else if round > 1 && (history[len(history)-2].Role != "model" || history[len(history)-2].Parts[0].Text != longReply+fmt.Sprint(round-1)) {
						t.Error("Gemini lost previous answer")
					}
					total := 3050
					if round == 3 {
						total++ // a contradictory total must never become usage
					}
					fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"hidden","thought":true},{"text":%q}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2000,"cachedContentTokenCount":500,"candidatesTokenCount":1000,"thoughtsTokenCount":50,"totalTokenCount":%d}}`, reply, total)
					return
				}
				field := "max_completion_tokens"
				if preset == "hops" {
					field = "max_tokens"
				}
				var history []Message
				if req.URL.Path != "/v1/chat/completions" || req.URL.RawQuery != "" || len(body) != 4 ||
					string(body[field]) != "4096" || string(body["model"]) != `"fixture-model"` ||
					json.Unmarshal(body["messages"], &history) != nil || len(history) != 2*round {
					t.Error("Chat Completions request format mismatch")
				} else if round > 1 && (history[len(history)-2].Role != "assistant" || history[len(history)-2].Content != longReply+fmt.Sprint(round-1)) {
					t.Error("Chat Completions lost previous answer")
				}
				total := 3000
				if round == 3 {
					total++
				}
				fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":2000,"prompt_tokens_details":{"cached_tokens":500},"completion_tokens":1000,"completion_tokens_details":{"reasoning_tokens":50},"total_tokens":%d}}`, reply, total)
			})
			ctx := context.Background()
			endpoint := Endpoint{Preset: preset, BaseURL: fixedPresetBase(preset), APIKey: fixtureKey}
			if err := client.CheckModel(ctx, endpoint, model); err != nil {
				t.Fatal(err)
			}
			messages := []Message{{Role: "system", Content: "local system"}}
			for turn := 1; turn <= 3; turn++ {
				messages = append(messages, Message{Role: "user", Content: "Follow-up " + fmt.Sprint(turn)})
				out, err := client.Chat(ctx, endpoint, ChatRequest{Model: model, Messages: messages, MaxOutputTokens: 4096})
				if err != nil || out.Text != longReply+fmt.Sprint(turn) {
					t.Fatalf("turn %d text length %d, err %v", turn, len(out.Text), err)
				}
				if turn == 3 {
					if out.Usage != nil {
						t.Fatal("contradictory usage was accepted")
					}
				} else {
					want := 1000
					if preset == "gemini" {
						want += 50
					}
					if out.Usage == nil || out.Usage.InputTokens != 2000 || out.Usage.OutputTokens != want {
						t.Fatalf("normalized usage: %+v", out.Usage)
					}
				}
				messages = append(messages, Message{Role: "assistant", Content: out.Text})
			}
			if calls.Load() != 4 {
				t.Fatalf("expected one metadata request and three generation requests, got %d", calls.Load())
			}
		})
	}
}

func TestGeminiPlatformOutputBoundsLocalTLS(t *testing.T) {
	var generations atomic.Int32
	client, calls := newFixture(t, func(w http.ResponseWriter, req *http.Request) {
		var body map[string]json.RawMessage
		if json.NewDecoder(req.Body).Decode(&body) != nil || req.Method != http.MethodPost ||
			req.URL.Path != "/v1beta/models/gemini-2.5-flash-lite:generateContent" ||
			string(body["generationConfig"]) != `{"maxOutputTokens":50,"candidateCount":1,"thinkingConfig":{"thinkingBudget":0}}` {
			t.Error("paid Gemini did not use the reviewed text-only generation bound")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"Synthetic reply"}]},"finishReason":"STOP"}]`)
		switch generations.Add(1) {
		case 1:
			fmt.Fprint(w, `,"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":45,"thoughtsTokenCount":6,"totalTokenCount":61}`)
		case 2:
			fmt.Fprint(w, `,"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":45,"thoughtsTokenCount":5,"totalTokenCount":60}`)
		}
		fmt.Fprint(w, "}")
	})
	endpoint := Endpoint{Preset: "gemini", BaseURL: fixedPresetBase("gemini"), APIKey: fixtureKey}
	in := ChatRequest{Model: "gemini-2.5-flash-lite", Messages: []Message{{Role: "user", Content: "fixture only"}},
		MaxOutputTokens: 50, PlatformBilling: true}
	for _, model := range []string{"gemini-2.5-pro", "gemini-3.1-pro-preview", "gemini-flash-lite-latest"} {
		unsupported := in
		unsupported.Model = model
		if _, err := client.Chat(context.Background(), endpoint, unsupported); err == nil {
			t.Fatalf("unreviewed platform model %s was accepted", model)
		}
	}
	for i, name := range []string{"combined output too large", "combined output at cap", "missing usage"} {
		out, err := client.Chat(context.Background(), endpoint, in)
		if err != nil || out.Text != "Synthetic reply" {
			t.Fatalf("%s: invalid response (%v)", name, err)
		}
		if i == 1 {
			if out.Usage == nil || *out.Usage != (Usage{InputTokens: 10, OutputTokens: 50, TotalTokens: 60}) {
				t.Fatalf("%s: thoughts were not counted exactly once: %+v", name, out.Usage)
			}
		} else if out.Usage != nil {
			t.Fatalf("%s: unexpected usable receipt: %+v", name, out.Usage)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("unsupported model made an outbound request, got %d total", calls.Load())
	}
}
