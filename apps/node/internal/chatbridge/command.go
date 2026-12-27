package chatbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"aetherhub/node/internal/chathistory"
)

var (
	requestIDPattern = regexp.MustCompile(`^chreq_[a-f0-9]{48}$`)
	accountIDPattern = regexp.MustCompile(`^cha_[a-f0-9]{64}$`)
	localIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	cursorPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	dateTimePattern  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
)

const (
	opList   = "list"
	opGet    = "get"
	opCreate = "create"
	opAppend = "append"
	opRename = "rename"
	opDelete = "delete"
)

type command struct {
	requestID, accountID, operation, conversationID, title string
	assistant                                              chathistory.Assistant
	expiresAt                                              time.Time
	page                                                   chathistory.Page
	mutation                                               chathistory.Mutation
	messages                                               []chathistory.NewMessage
	messageTooLarge                                        bool
}

func parseCommand(raw []byte) (command, bool) {
	var cmd command
	if len(raw) > MaxCommandBytes || !utf8.Valid(raw) || !validUnicodeEscapes(raw) {
		return cmd, false
	}
	fields, ok := decodeObject(raw, 9) // Five base fields and at most four operation fields.
	var expires string
	if !ok || !take(fields, "request_id", &cmd.requestID) || !requestIDPattern.MatchString(cmd.requestID) ||
		!take(fields, "account_id", &cmd.accountID) || !accountIDPattern.MatchString(cmd.accountID) ||
		!take(fields, "assistant", &cmd.assistant) || !validAssistant(cmd.assistant) ||
		!take(fields, "operation", &cmd.operation) ||
		!take(fields, "expires_at", &expires) || !dateTimePattern.MatchString(expires) {
		return cmd, false
	}
	var err error
	cmd.expiresAt, err = time.Parse(time.RFC3339Nano, expires)
	if err != nil || cmd.expiresAt.IsZero() {
		return cmd, false
	}

	switch cmd.operation {
	case opList, opGet:
		maxLimit := chathistory.MaxListPageSize
		if cmd.operation == opGet {
			maxLimit = chathistory.MaxMessagePageSize
			if !take(fields, "conversation_id", &cmd.conversationID) || !localIDPattern.MatchString(cmd.conversationID) {
				return cmd, false
			}
		}
		if !take(fields, "limit", &cmd.page.Limit) || cmd.page.Limit < 1 || cmd.page.Limit > maxLimit {
			return cmd, false
		}
		if _, present := fields["cursor"]; present &&
			(!take(fields, "cursor", &cmd.page.Cursor) || !validCursor(cmd.page.Cursor)) {
			return cmd, false
		}
	case opCreate, opAppend, opRename, opDelete:
		if !take(fields, "operation_id", &cmd.mutation.OperationID) || !localIDPattern.MatchString(cmd.mutation.OperationID) {
			return cmd, false
		}
		if cmd.operation != opCreate &&
			(!take(fields, "conversation_id", &cmd.conversationID) || !localIDPattern.MatchString(cmd.conversationID) ||
				!take(fields, "expected_version", &cmd.mutation.ExpectedVersion) || cmd.mutation.ExpectedVersion < 1 ||
				cmd.mutation.ExpectedVersion > chathistory.MaxVersion) {
			return cmd, false
		}
		_, hasTitle := fields["title"]
		if cmd.operation == opRename || (cmd.operation == opCreate && hasTitle) {
			if !take(fields, "title", &cmd.title) || !validText(cmd.title, chathistory.MaxTitleBytes) {
				return cmd, false
			}
		}
		if cmd.operation == opAppend {
			cmd.messages, ok = takeMessages(fields)
			if !ok {
				return cmd, false
			}
			for _, msg := range cmd.messages {
				cmd.messageTooLarge = cmd.messageTooLarge || len(msg.Content) > chathistory.MaxMessageBytes
			}
		}
	default:
		return cmd, false
	}
	return cmd, len(fields) == 0
}

func takeMessages(fields map[string]json.RawMessage) ([]chathistory.NewMessage, bool) {
	var items []json.RawMessage
	if !take(fields, "messages", &items) || len(items) < 1 || len(items) > chathistory.MaxAppendMessages {
		return nil, false
	}
	messages := make([]chathistory.NewMessage, 0, len(items))
	for _, item := range items {
		fields, ok := decodeObject(item, 2)
		var msg chathistory.NewMessage
		if !ok || !take(fields, "role", &msg.Role) || (msg.Role != chathistory.User && msg.Role != chathistory.AssistantReply) ||
			!take(fields, "content", &msg.Content) || !validText(msg.Content, MaxCommandBytes) {
			return nil, false
		}
		messages = append(messages, msg)
	}
	return messages, true
}

func take[T any](fields map[string]json.RawMessage, key string, dst *T) bool {
	raw, ok := fields[key]
	delete(fields, key)
	return ok && json.Unmarshal(raw, dst) == nil
}

// decodeObject keeps field names case-sensitive and rejects duplicate decoded
// keys, null values and trailing data. Callers consume only their own fields.
func decodeObject(raw []byte, maxFields int) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, maxFields)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil || len(fields) == maxFields {
			return nil, false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return nil, false
		}
		fields[key] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	_, err = d.Token()
	return fields, err == io.EOF
}

// encoding/json silently substitutes U+FFFD for lone UTF-16 surrogates. Reject
// them before decoding so malformed text cannot turn into a different write.
func validUnicodeEscapes(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return false
		}
		if raw[i] != 'u' {
			continue
		}
		unit, ok := hexUnit(raw[i+1:])
		if !ok || unit >= 0xdc00 && unit <= 0xdfff {
			return false
		}
		i += 4
		if unit >= 0xd800 && unit <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, ok := hexUnit(raw[i+3:])
			if !ok || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func hexUnit(raw []byte) (uint64, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	unit, err := strconv.ParseUint(string(raw[:4]), 16, 16)
	return unit, err == nil
}

func validAssistant(a chathistory.Assistant) bool {
	switch a {
	case chathistory.GPT, chathistory.Gemini, chathistory.Claude, chathistory.General:
		return true
	}
	return false
}

func validCursor(v string) bool {
	return len(v) <= chathistory.MaxCursorBytes && cursorPattern.MatchString(v)
}

func validText(v string, maxBytes int) bool {
	return len(v) <= maxBytes && !strings.ContainsRune(v, 0) && strings.TrimSpace(v) != ""
}
