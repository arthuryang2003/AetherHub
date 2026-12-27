package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const (
	chatHistoryCapability = "chat-history-v1"
	chatBrowserBodyLimit  = 256 * 1024
	chatResultBodyLimit   = 2 * 1024 * 1024
	chatMaxVersion        = 1<<53 - 1
	chatMaxTitle          = 240
	chatMaxMessage        = 24 * 1024
)

const (
	chatOpList   = "list"
	chatOpGet    = "get"
	chatOpCreate = "create"
	chatOpAppend = "append"
	chatOpRename = "rename"
	chatOpDelete = "delete"
)

var (
	chatLocalID    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	chatPageCursor = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)
)

type chatHistoryMessageInput struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatHistoryCommand struct {
	RequestID       string                    `json:"request_id"`
	AccountID       string                    `json:"account_id"`
	Assistant       string                    `json:"assistant"`
	Operation       string                    `json:"operation"`
	ConversationID  string                    `json:"conversation_id,omitempty"`
	OperationID     string                    `json:"operation_id,omitempty"`
	ExpectedVersion int64                     `json:"expected_version,omitempty"`
	Title           string                    `json:"title,omitempty"`
	Messages        []chatHistoryMessageInput `json:"messages,omitempty"`
	Limit           int                       `json:"limit,omitempty"`
	Cursor          string                    `json:"cursor,omitempty"`
	ExpiresAt       time.Time                 `json:"expires_at"`
}

type chatHistorySummary struct {
	ID        string    `json:"id"`
	Assistant string    `json:"assistant"`
	Title     string    `json:"title"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type chatHistoryMessage struct {
	chatHistoryMessageInput
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// A raw cursor distinguishes a missing field from the explicit end-of-page null.
type chatHistoryListPage struct {
	Items      []chatHistorySummary `json:"items"`
	NextCursor json.RawMessage      `json:"next_cursor"`
}

type chatHistoryDetailPage struct {
	chatHistorySummary
	Messages   []chatHistoryMessage `json:"messages"`
	NextCursor json.RawMessage      `json:"next_cursor"`
}

func chatBadRequest() error {
	return problem(400, "invalid_chat_request", "Invalid chat history request")
}

func chatBadResult() error {
	return problem(400, "invalid_chat_result", "Invalid chat history result")
}

func chatReadObject(c *gin.Context, limit int64, invalid error, fields ...string) (map[string]json.RawMessage, error) {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) {
		return nil, problem(413, "chat_payload_too_large", "Chat history payload is too large")
	}
	if err == nil && utf8.Valid(b) {
		if obj, ok := decodeUniqueJSONObject(b, fields); ok {
			return obj, nil
		}
	}
	return nil, invalid
}

func validChatAssistant(v string) bool {
	switch v {
	case "gpt", "gemini", "claude", "general":
		return true
	}
	return false
}

func validChatMessage(v chatHistoryMessageInput) bool {
	return (v.Role == "user" || v.Role == "assistant") && validChatText(v.Content, chatMaxMessage)
}

func validChatText(v string, size int) bool {
	return len(v) <= size && !strings.ContainsRune(v, 0) && strings.TrimSpace(v) != ""
}

func chatPageParameters(q url.Values, operation string) (int, string, bool) {
	defaultLimit, maxLimit := 20, 50
	if operation == chatOpGet {
		defaultLimit, maxLimit = 10, 20
	}
	cursor := q.Get("cursor")
	if q.Has("cursor") && !chatPageCursor.MatchString(cursor) {
		return 0, "", false
	}
	if !q.Has("limit") {
		return defaultLimit, cursor, true
	}
	limit, err := strconv.Atoi(q.Get("limit"))
	return limit, cursor, err == nil && limit >= 1 && limit <= maxLimit && strconv.Itoa(limit) == q.Get("limit")
}

func parseChatBrowserCommand(c *gin.Context, operation string) (chatHistoryCommand, error) {
	cmd := chatHistoryCommand{Operation: operation, ConversationID: c.Param("id")}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(c.Request.URL.RawQuery) > 1024 || len(c.Request.Header.Values("Node-Lease")) != 0 {
		return cmd, chatBadRequest()
	}
	read := operation == chatOpList || operation == chatOpGet
	for key, values := range query {
		if len(values) != 1 || (key != "assistant" && (!read || (key != "limit" && key != "cursor"))) {
			return cmd, chatBadRequest()
		}
	}
	cmd.Assistant = query.Get("assistant")
	if !validChatAssistant(cmd.Assistant) ||
		(operation != chatOpList && operation != chatOpCreate && !chatLocalID.MatchString(cmd.ConversationID)) {
		return cmd, chatBadRequest()
	}
	if read {
		var ok bool
		cmd.Limit, cmd.Cursor, ok = chatPageParameters(query, operation)
		if !ok || c.Request.ContentLength != 0 {
			return cmd, chatBadRequest()
		}
		return cmd, nil
	}

	fields := []string{"operation_id"}
	if operation != chatOpCreate {
		fields = append(fields, "expected_version")
	}
	switch operation {
	case chatOpCreate, chatOpRename:
		fields = append(fields, "title")
	case chatOpAppend:
		fields = append(fields, "messages")
	}
	obj, err := chatReadObject(c, chatBrowserBodyLimit, chatBadRequest(), fields...)
	if err != nil {
		return cmd, err
	}
	if json.Unmarshal(obj["operation_id"], &cmd.OperationID) != nil || !chatLocalID.MatchString(cmd.OperationID) {
		return cmd, chatBadRequest()
	}
	if operation != chatOpCreate && (json.Unmarshal(obj["expected_version"], &cmd.ExpectedVersion) != nil ||
		cmd.ExpectedVersion < 1 || cmd.ExpectedVersion > chatMaxVersion) {
		return cmd, chatBadRequest()
	}
	if title := obj["title"]; title != nil || operation == chatOpRename {
		if json.Unmarshal(title, &cmd.Title) != nil || !validChatText(cmd.Title, chatMaxTitle) {
			return cmd, chatBadRequest()
		}
	}
	if operation == chatOpAppend {
		var messages []json.RawMessage
		if json.Unmarshal(obj["messages"], &messages) != nil || len(messages) < 1 || len(messages) > 2 {
			return cmd, chatBadRequest()
		}
		for _, raw := range messages {
			fields, ok := decodeUniqueJSONObject(raw, []string{"role", "content"})
			var msg chatHistoryMessageInput
			if !ok || json.Unmarshal(fields["role"], &msg.Role) != nil ||
				json.Unmarshal(fields["content"], &msg.Content) != nil || !validChatMessage(msg) {
				return cmd, chatBadRequest()
			}
			cmd.Messages = append(cmd.Messages, msg)
		}
	}
	return cmd, nil
}

func validChatSummary(v chatHistorySummary, cmd chatHistoryCommand) bool {
	return chatLocalID.MatchString(v.ID) && v.Assistant == cmd.Assistant &&
		(cmd.ConversationID == "" || v.ID == cmd.ConversationID) && validChatText(v.Title, chatMaxTitle) &&
		v.Version >= 1 && v.Version <= chatMaxVersion && !v.CreatedAt.IsZero() &&
		!v.UpdatedAt.IsZero() && !v.UpdatedAt.Before(v.CreatedAt)
}

func validChatNextCursor(raw json.RawMessage, requestCursor string, items int) bool {
	if bytes.Equal(raw, []byte("null")) {
		return true
	}
	var cursor string
	return items != 0 && json.Unmarshal(raw, &cursor) == nil && cursor != requestCursor && chatPageCursor.MatchString(cursor)
}

var (
	chatSummaryFields = []string{"id", "assistant", "title", "version", "created_at", "updated_at"}
	chatDetailFields  = slices.Concat(chatSummaryFields, []string{"messages", "next_cursor"})
)

func normalizeChatResult(cmd chatHistoryCommand, raw json.RawMessage) (any, bool) {
	switch cmd.Operation {
	case chatOpList:
		fields, ok := decodeUniqueJSONObjectNullable(raw, []string{"items", "next_cursor"}, "next_cursor")
		var items []json.RawMessage
		if !ok || json.Unmarshal(fields["items"], &items) != nil || items == nil || len(items) > cmd.Limit ||
			!validChatNextCursor(fields["next_cursor"], cmd.Cursor, len(items)) {
			return nil, false
		}
		page := chatHistoryListPage{Items: make([]chatHistorySummary, 0, len(items)), NextCursor: fields["next_cursor"]}
		seen := make(map[string]struct{}, len(items))
		for _, raw := range items {
			_, ok := decodeUniqueJSONObject(raw, chatSummaryFields)
			var item chatHistorySummary
			if !ok || json.Unmarshal(raw, &item) != nil || !validChatSummary(item, cmd) {
				return nil, false
			}
			if _, duplicate := seen[item.ID]; duplicate {
				return nil, false
			}
			seen[item.ID] = struct{}{}
			page.Items = append(page.Items, item)
		}
		return page, true
	case chatOpGet:
		fields, ok := decodeUniqueJSONObjectNullable(raw, chatDetailFields, "next_cursor")
		var summary chatHistorySummary
		var messages []json.RawMessage
		if !ok || json.Unmarshal(raw, &summary) != nil || !validChatSummary(summary, cmd) ||
			json.Unmarshal(fields["messages"], &messages) != nil || messages == nil || len(messages) > cmd.Limit ||
			!validChatNextCursor(fields["next_cursor"], cmd.Cursor, len(messages)) {
			return nil, false
		}
		page := chatHistoryDetailPage{chatHistorySummary: summary, Messages: make([]chatHistoryMessage, 0, len(messages)), NextCursor: fields["next_cursor"]}
		seen := make(map[string]struct{}, len(messages))
		for _, raw := range messages {
			_, ok := decodeUniqueJSONObject(raw, []string{"id", "role", "content", "created_at"})
			var msg chatHistoryMessage
			if !ok || json.Unmarshal(raw, &msg) != nil || !chatLocalID.MatchString(msg.ID) ||
				msg.CreatedAt.IsZero() || !validChatMessage(msg.chatHistoryMessageInput) {
				return nil, false
			}
			if _, duplicate := seen[msg.ID]; duplicate {
				return nil, false
			}
			seen[msg.ID] = struct{}{}
			page.Messages = append(page.Messages, msg)
		}
		return page, true
	case chatOpCreate, chatOpAppend, chatOpRename:
		_, ok := decodeUniqueJSONObject(raw, chatSummaryFields)
		var summary chatHistorySummary
		if !ok || json.Unmarshal(raw, &summary) != nil || !validChatSummary(summary, cmd) ||
			summary.Version != cmd.ExpectedVersion+1 || (cmd.Title != "" && summary.Title != cmd.Title) {
			return nil, false
		}
		return summary, true
	case chatOpDelete:
		_, ok := decodeUniqueJSONObject(raw, nil)
		return nil, ok
	}
	return nil, false
}

func chatNodeFailure(raw json.RawMessage, operation string) (error, bool) {
	fields, ok := decodeUniqueJSONObject(raw, []string{"code"})
	var code string
	if !ok || json.Unmarshal(fields["code"], &code) != nil {
		return nil, false
	}
	switch code {
	case "chat_device_failure":
		return problem(502, code, "The device could not access its chat history"), true
	case "invalid_cursor":
		if operation == chatOpList || operation == chatOpGet {
			return problem(400, code, "Chat history cursor is invalid or expired"), true
		}
	case "not_found":
		if operation != chatOpList && operation != chatOpCreate {
			return missing(), true
		}
	case "version_conflict":
		if operation == chatOpAppend || operation == chatOpRename || operation == chatOpDelete {
			return problem(409, code, "Conversation version has changed"), true
		}
	case "operation_conflict":
		if operation != chatOpList && operation != chatOpGet {
			return problem(409, code, "Operation ID was already used with different fields"), true
		}
	}
	return nil, false
}
