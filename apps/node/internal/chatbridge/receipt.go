package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"aetherhub/node/internal/chathistory"
)

// The bridge can only invoke the six protocol operations on an account store.
type archive interface {
	List(context.Context, chathistory.Assistant, chathistory.Page) (chathistory.ConversationPage, error)
	Get(context.Context, chathistory.Assistant, string, chathistory.Page) (chathistory.MessagePage, error)
	Create(context.Context, chathistory.Assistant, chathistory.Mutation, string) (chathistory.WriteResult, error)
	Append(context.Context, chathistory.Assistant, string, chathistory.Mutation, []chathistory.NewMessage) (chathistory.WriteResult, error)
	Rename(context.Context, chathistory.Assistant, string, chathistory.Mutation, string) (chathistory.WriteResult, error)
	Delete(context.Context, chathistory.Assistant, string, chathistory.Mutation) (chathistory.WriteResult, error)
}

type summary struct {
	ID        string                `json:"id"`
	Assistant chathistory.Assistant `json:"assistant"`
	Title     string                `json:"title"`
	Version   uint64                `json:"version"`
	CreatedAt time.Time             `json:"created_at"`
	UpdatedAt time.Time             `json:"updated_at"`
}

type message struct {
	ID        string           `json:"id"`
	Role      chathistory.Role `json:"role"`
	Content   string           `json:"content"`
	CreatedAt time.Time        `json:"created_at"`
}

type listPage struct {
	Items      []summary `json:"items"`
	NextCursor *string   `json:"next_cursor"`
}

type detailPage struct {
	summary
	Messages   []message `json:"messages"`
	NextCursor *string   `json:"next_cursor"`
}

func summaryOf(c chathistory.Conversation) summary {
	return summary{ID: c.ID, Assistant: c.Assistant, Title: c.Title, Version: c.Version, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

func nextCursor(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (cmd command) execute(ctx context.Context, store archive) (any, error) {
	switch cmd.operation {
	case opList:
		page, err := store.List(ctx, cmd.assistant, cmd.page)
		if err != nil {
			return nil, err
		}
		out := listPage{Items: make([]summary, 0, len(page.Items)), NextCursor: nextCursor(page.NextCursor)}
		for _, item := range page.Items {
			out.Items = append(out.Items, summaryOf(item))
		}
		return out, nil
	case opGet:
		page, err := store.Get(ctx, cmd.assistant, cmd.conversationID, cmd.page)
		if err != nil {
			return nil, err
		}
		out := detailPage{summary: summaryOf(page.Conversation), Messages: make([]message, 0, len(page.Messages)), NextCursor: nextCursor(page.NextCursor)}
		for _, item := range page.Messages {
			out.Messages = append(out.Messages, message{ID: item.ID, Role: item.Role, Content: item.Content, CreatedAt: item.CreatedAt})
		}
		return out, nil
	case opCreate:
		written, err := store.Create(ctx, cmd.assistant, cmd.mutation, cmd.title)
		return summaryOf(written.Conversation), err
	case opAppend:
		written, err := store.Append(ctx, cmd.assistant, cmd.conversationID, cmd.mutation, cmd.messages)
		return summaryOf(written.Conversation), err
	case opRename:
		written, err := store.Rename(ctx, cmd.assistant, cmd.conversationID, cmd.mutation, cmd.title)
		return summaryOf(written.Conversation), err
	case opDelete:
		_, err := store.Delete(ctx, cmd.assistant, cmd.conversationID, cmd.mutation)
		return struct{}{}, err
	default:
		return nil, chathistory.ErrInvalid
	}
}

const deviceFailure = "chat_device_failure"

type receipt struct {
	RequestID string        `json:"request_id"`
	Result    any           `json:"result,omitempty"`
	Error     *receiptError `json:"error,omitempty"`
}

type receiptError struct {
	Code string `json:"code"`
}

func (cmd command) receipt(value any, storeErr error) []byte {
	if storeErr == nil {
		body, err := json.Marshal(receipt{RequestID: cmd.requestID, Result: value})
		if err == nil && len(body) <= MaxResultBytes {
			return body
		}
		clear(body)
	}
	// Core accepts only these fixed codes in the operations below. Underlying
	// errors may carry private data and never enter the wire representation.
	body, _ := json.Marshal(receipt{RequestID: cmd.requestID, Error: &receiptError{Code: cmd.errorCode(storeErr)}})
	return body
}

func (cmd command) errorCode(err error) string {
	switch {
	case errors.Is(err, chathistory.ErrInvalidCursor), errors.Is(err, chathistory.ErrStaleCursor):
		if cmd.operation == opList || cmd.operation == opGet {
			return "invalid_cursor"
		}
	case errors.Is(err, chathistory.ErrNotFound):
		if cmd.operation != opList && cmd.operation != opCreate {
			return "not_found"
		}
	case errors.Is(err, chathistory.ErrConflict):
		if cmd.operation == opAppend || cmd.operation == opRename || cmd.operation == opDelete {
			return "version_conflict"
		}
	case errors.Is(err, chathistory.ErrOperationConflict):
		if cmd.operation != opList && cmd.operation != opGet {
			return "operation_conflict"
		}
	}
	return deviceFailure
}
