package core

import (
	"aetherhub/core/internal/providernet"
	"context"
	"strings"
)

type modelInferenceUse string

const (
	modelInferenceTest     modelInferenceUse = "inference_test"
	modelInferenceChat     modelInferenceUse = "chat"
	modelInferenceCopy     modelInferenceUse = "copy"
	modelInferenceLiveText modelInferenceUse = "livetalking_text"
	modelChatOutputTokens                    = 4096
	modelShortOutputTokens                   = 600
	modelChatTurnBytes                       = 24 * 1024
	modelChatContextBytes                    = 60 * 1024
	modelChatReplyBytes                      = 24 * 1024
)

type modelInferenceSelection struct {
	Scope              ModelServiceScope
	ServiceID, ModelID string
	ReviewedRevision   uint64
}

// This profile contains no credential and cannot select a different model or
// destination after approval. Default preferences deliberately do not resolve
// implicitly; the human must review the exact immutable selection.
type modelInferencePlan struct {
	Selection          modelInferenceSelection
	Target             ModelServiceCredentialTarget
	RemoteModel        string
	CredentialRevision uint64
	Use                modelInferenceUse
}

type modelInferenceNetwork interface {
	Chat(context.Context, providernet.Endpoint, providernet.ChatRequest) (providernet.ChatResponse, error)
}

func modelInferenceSystem(use modelInferenceUse) string {
	switch use {
	case modelInferenceTest:
		return "Reply briefly to the supplied test text. Use plain text only; do not call tools."
	case modelInferenceChat:
		return "Respond directly in plain text. Do not call tools or claim to have used tools."
	case modelInferenceCopy:
		return "Draft concise marketing copy using only facts the user supplied. Return plain text."
	case modelInferenceLiveText:
		return "Write one short plain-text line for the user's narration. Do not control devices."
	default:
		return ""
	}
}

func readModelInferencePlan(s *State, selection modelInferenceSelection, use modelInferenceUse) (modelInferencePlan, ModelServiceRecord, error) {
	if !selection.Scope.valid() || !modelRevision(selection.ReviewedRevision) || !nodeOpaque(selection.ServiceID, "ms_") || !nodeOpaque(selection.ModelID, "mm_") || modelInferenceSystem(use) == "" {
		return modelInferencePlan{}, ModelServiceRecord{}, modelServiceInvalid()
	}
	rec, ok := s.ModelServices[selection.ServiceID]
	if !ok || rec.ID != selection.ServiceID || rec.Scope != selection.Scope {
		return modelInferencePlan{}, ModelServiceRecord{}, missing()
	}
	if rec.Revision != selection.ReviewedRevision {
		return modelInferencePlan{}, ModelServiceRecord{}, modelRevisionConflict()
	}
	m, ok := rec.Models[selection.ModelID]
	if !ok || m.ID != selection.ModelID || !m.Enabled || !rec.Enabled || !rec.Credential.Configured() ||
		!modelUpstreamID(m.Model) || !providernet.ValidTextModelID(rec.ProviderKind, m.Model) {
		return modelInferencePlan{}, ModelServiceRecord{}, missing()
	}
	canonical, err := providernet.ValidateEndpoint(rec.ProviderKind, rec.BaseURL)
	if err != nil || canonical != rec.BaseURL || rec.ProviderKind == "" {
		return modelInferencePlan{}, ModelServiceRecord{}, modelServiceInvalid()
	}
	return modelInferencePlan{Selection: selection, Target: rec.CredentialTarget(), RemoteModel: m.Model, CredentialRevision: rec.Credential.Revision, Use: use}, rec, nil
}

func modelInferenceMessages(use modelInferenceUse, turns []providernet.Message) ([]providernet.Message, bool) {
	if len(turns) < 1 || len(turns) > 9 || (use != modelInferenceChat && len(turns) != 1) || len(turns)%2 == 0 {
		return nil, false
	}
	system := modelInferenceSystem(use)
	if system == "" {
		return nil, false
	}
	out := []providernet.Message{{Role: "system", Content: system}}
	contextLimit := modelChatContextBytes
	if use != modelInferenceChat {
		contextLimit = 4000
	}
	total := 0
	for i, t := range turns {
		want := "user"
		if i%2 == 1 {
			want = "assistant"
		}
		if t.Role != want || strings.TrimSpace(t.Content) == "" || !validText(t.Content, modelChatTurnBytes) {
			return nil, false
		}
		total += len(t.Content)
		if total > contextLimit {
			return nil, false
		}
		out = append(out, t)
	}
	return out, true
}
