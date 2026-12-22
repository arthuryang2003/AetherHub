package core

import (
	"errors"
	"time"
)

const (
	chatApp              = "ai-chat"
	chatMaxConversations = 40
	chatMaxTurns         = 80
	chatMaxMessageBytes  = 4000
	chatMaxHistoryBytes  = 12000
	chatMaxPairs         = 4
)

type chatTurn struct{ RunID, Text string }
type chatConversation struct {
	ID, Tenant, Owner, Title     string
	CreatedAt, UpdatedAt         time.Time
	CreateKey, CreateFingerprint string
	Turns                        []chatTurn
}
type chatSummary struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (t chatConversation) summary(s *State) chatSummary {
	out := chatSummary{t.ID, t.Title, t.CreatedAt, t.UpdatedAt}
	if n := len(t.Turns); n > 0 {
		if r, ok := s.Runs[t.Turns[n-1].RunID]; ok && r.UpdatedAt.After(out.UpdatedAt) {
			out.UpdatedAt = r.UpdatedAt
		}
	}
	return out
}

type chatMessageView struct {
	ID           string    `json:"id"`
	Role         string    `json:"role"`
	Text         string    `json:"text"`
	CreatedAt    time.Time `json:"created_at"`
	RunID        string    `json:"run_id"`
	Status       string    `json:"status,omitempty"`
	Error        string    `json:"error,omitempty"`
	Provider     string    `json:"provider"`
	BudgetPoints *int64    `json:"budget_points,omitempty"`
	SpentPoints  *int64    `json:"spent_points,omitempty"`
}
type chatDetail struct {
	chatSummary
	Messages []chatMessageView `json:"messages"`
}

func (t chatConversation) detail(s *State) chatDetail {
	out := chatDetail{t.summary(s), make([]chatMessageView, 0, len(t.Turns)*2)}
	for _, turn := range t.Turns {
		r, ok := s.Runs[turn.RunID]
		if !ok || r.ChatID != t.ID || r.Tenant != t.Tenant || r.ProviderActor != t.Owner {
			continue
		}
		out.Messages = append(out.Messages, chatMessageView{r.ID + "_user", "user", turn.Text, r.CreatedAt, r.ID, r.Status, r.Error, r.Mode, &r.Budget, &r.Spent})
		if r.Status == succeeded && r.Result != nil {
			out.Messages = append(out.Messages, chatMessageView{ID: r.ID + "_assistant", Role: "assistant", Text: r.Result.Text, CreatedAt: r.UpdatedAt, RunID: r.ID, Provider: r.Mode})
		}
	}
	return out
}

// Build from the durable conversation under the same transaction as dispatch.
// Only complete pairs from this conversation enter context; failed/uncertain turns
// are never supplied as synthetic messages. Newest pairs are kept whole.
func chatHistory(s *State, r Run) ([]ChatMessage, error) {
	t, ok := s.Chats[r.ChatID]
	if !ok || t.Tenant != r.Tenant || t.Owner != r.ProviderActor || r.AppID != chatApp || len(t.Turns) == 0 {
		return nil, errors.New("chat ownership or state missing")
	}
	newest := t.Turns[len(t.Turns)-1]
	if newest.RunID != r.ID {
		return nil, errors.New("chat turn is no longer current")
	}
	history := []ChatMessage{{Role: "user", Content: newest.Text}}
	bytes := len(newest.Text)
	for i := len(t.Turns) - 2; i >= 0 && len(history) < 1+2*chatMaxPairs; i-- {
		old, ok := s.Runs[t.Turns[i].RunID]
		if !ok || old.ChatID != t.ID || old.Tenant != t.Tenant || old.ProviderActor != t.Owner {
			return nil, errors.New("invalid chat history")
		}
		if old.Status != succeeded || old.Result == nil {
			continue
		}
		prompt, answer := t.Turns[i].Text, old.Result.Text
		if len(prompt) > chatMaxMessageBytes || len(answer) > chatMaxMessageBytes || bytes+len(prompt)+len(answer) > chatMaxHistoryBytes {
			break
		}
		history = append(history, ChatMessage{Role: "assistant", Content: answer}, ChatMessage{Role: "user", Content: prompt})
		bytes += len(prompt) + len(answer)
	}
	for l, h := 0, len(history)-1; l < h; l, h = l+1, h-1 {
		history[l], history[h] = history[h], history[l]
	}
	return history, ValidateChatHistory(history)
}

func modelQuota(s *State, mode string, at time.Time, includeQueued bool) int {
	day := at.UTC().Truncate(24 * time.Hour)
	used := 0
	for _, r := range s.Runs {
		if r.Mode != mode {
			continue
		}
		if !r.ProviderDispatchedAt.IsZero() {
			if !r.ProviderDispatchedAt.Before(day) {
				used++
			}
		} else if includeQueued && (r.Status == pending || r.Status == preparing) {
			used++
		}
	}
	return used
}
