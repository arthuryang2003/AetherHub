package providernet

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

func geminiModelID(name string) string {
	id := strings.TrimPrefix(name, "models/")
	if !validModel(id) || id == "." || id == ".." || strings.ContainsAny(id, "/:") {
		return ""
	}
	return id
}

// GeminiPlatformOutputBound selects the reviewed Developer API model with
// explicitly disabled thinking. Do not infer a hard limit from model aliases,
// preview variants or the qualitative thinking levels used by newer models.
func GeminiPlatformOutputBound(model string) bool {
	return geminiModelID(model) == "gemini-2.5-flash-lite"
}

func geminiModels(data []byte, key string, start time.Time) (Connection, error) {
	var wire struct {
		Models *[]struct {
			Name    string   `json:"name"`
			Methods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if !strictResponse(data, &wire) || wire.Models == nil || len(*wire.Models) > maxModels {
		return Connection{}, errCode("provider_bad_response")
	}
	models := []string{}
	seen := map[string]bool{}
	for _, m := range *wire.Models {
		id := geminiModelID(m.Name)
		if id == "" || strings.Contains(id, key) || seen[id] {
			continue
		}
		for _, method := range m.Methods {
			if method == "generateContent" {
				models = append(models, id)
				seen[id] = true
				break
			}
		}
	}
	sort.Strings(models)
	return Connection{Models: models, LatencyMillis: time.Since(start).Milliseconds(), Status: "reachable"}, nil
}

type geminiPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

func (c *Client) geminiChat(ctx context.Context, cfg Endpoint, in ChatRequest) (ChatResponse, error) {
	model := geminiModelID(in.Model)
	if model == "" {
		return ChatResponse{}, errCode("provider_invalid")
	}
	body := struct {
		System   *geminiContent  `json:"systemInstruction,omitempty"`
		Contents []geminiContent `json:"contents"`
		Config   struct {
			MaxOutputTokens int `json:"maxOutputTokens"`
			CandidateCount  int `json:"candidateCount,omitempty"`
			Thinking        *struct {
				Budget int `json:"thinkingBudget"`
			} `json:"thinkingConfig,omitempty"`
		} `json:"generationConfig"`
	}{}
	body.Config.MaxOutputTokens = in.MaxOutputTokens
	if in.PlatformBilling {
		if !GeminiPlatformOutputBound(model) {
			return ChatResponse{}, errCode("provider_invalid")
		}
		body.Config.CandidateCount = 1
		body.Config.Thinking = &struct {
			Budget int `json:"thinkingBudget"`
		}{Budget: 0}
	}
	for i, msg := range in.Messages {
		content := geminiContent{Parts: []geminiPart{{Text: msg.Content}}}
		switch msg.Role {
		case "system":
			if i != 0 {
				return ChatResponse{}, errCode("provider_invalid")
			}
			body.System = &content
		case "assistant":
			content.Role = "model"
			body.Contents = append(body.Contents, content)
		case "user":
			content.Role = "user"
			body.Contents = append(body.Contents, content)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil || len(payload) > 400<<10 {
		return ChatResponse{}, errCode("provider_invalid")
	}
	data, err := c.transport(ctx, cfg, http.MethodPost, "/models/"+model+":generateContent", payload)
	if err != nil {
		return ChatResponse{}, err
	}
	var wire struct {
		Candidates []struct {
			Content struct {
				Role  string            `json:"role"`
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
			Finish string `json:"finishReason"`
		} `json:"candidates"`
		Usage json.RawMessage `json:"usageMetadata"`
	}
	if !strictResponse(data, &wire) || len(wire.Candidates) != 1 {
		return ChatResponse{}, errCode("provider_bad_response")
	}
	candidate := wire.Candidates[0]
	if candidate.Content.Role != "model" || (candidate.Finish != "STOP" && candidate.Finish != "MAX_TOKENS") {
		return ChatResponse{}, errCode("provider_bad_response")
	}
	var reply strings.Builder
	for _, raw := range candidate.Content.Parts {
		var part geminiPart
		if !strictResponse(raw, &part) || part.Text == "" {
			return ChatResponse{}, errCode("provider_bad_response")
		}
		if !part.Thought {
			reply.WriteString(part.Text)
		}
	}
	if !validText(reply.String()) || strings.Contains(reply.String(), cfg.APIKey) {
		return ChatResponse{}, errCode("provider_bad_response")
	}
	finish := "stop"
	if candidate.Finish == "MAX_TOKENS" {
		finish = "length"
	}
	usage := geminiUsage(wire.Usage, in.MaxOutputTokens)
	if in.PlatformBilling && usage != nil && usage.OutputTokens > in.MaxOutputTokens {
		usage = nil
	}
	return ChatResponse{Text: reply.String(), FinishReason: finish, Usage: usage}, nil
}

func geminiUsage(raw json.RawMessage, outputCap int) *Usage {
	var u struct {
		Input      *int `json:"promptTokenCount"`
		Candidates *int `json:"candidatesTokenCount"`
		Thoughts   int  `json:"thoughtsTokenCount"`
		ToolInput  int  `json:"toolUsePromptTokenCount"`
		Cached     int  `json:"cachedContentTokenCount"`
		Total      *int `json:"totalTokenCount"`
	}
	// Cached tokens are already included in prompt tokens. Thinking tokens
	// are billable output. This adapter sends no tools or explicit caches.
	if !strictResponse(raw, &u) || u.Input == nil || u.Candidates == nil || u.Total == nil ||
		*u.Input <= 0 || *u.Input > 1_000_000 || *u.Candidates <= 0 || *u.Candidates > outputCap ||
		u.Thoughts < 0 || u.Thoughts > 32_768 || u.ToolInput != 0 || u.Cached < 0 || u.Cached > *u.Input ||
		*u.Total != *u.Input+*u.Candidates+u.Thoughts {
		return nil
	}
	return &Usage{InputTokens: *u.Input, OutputTokens: *u.Candidates + u.Thoughts, TotalTokens: *u.Total}
}
