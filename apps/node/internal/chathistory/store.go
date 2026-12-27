// Package chathistory stores the authorized account's chat history locally on Windows.
package chathistory

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	Capability = "chat-history-v1"

	DefaultListPageSize          = 20
	MaxListPageSize              = 50
	DefaultMessagePageSize       = 10
	MaxMessagePageSize           = 20
	MaxCursorBytes               = 512
	MaxVersion                   = 1<<53 - 1
	MaxTitleBytes                = 240
	MaxMessageBytes              = 24 << 10
	MaxAppendMessages            = 2
	MaxMessagesPerConversation   = 2048
	MaxConversationsPerAssistant = 256
	MaxOperationsPerAssistant    = 16384
	MaxArchiveBytes              = 16 << 20
	MaxDetailResultBytes         = 2 << 20
)

var (
	ErrInvalid           = errors.New("invalid chat history input")
	ErrNotFound          = errors.New("chat conversation not found")
	ErrConflict          = errors.New("chat conversation version conflict")
	ErrOperationConflict = errors.New("chat operation ID already used for different input")
	ErrInvalidCursor     = errors.New("invalid chat history cursor")
	ErrStaleCursor       = errors.New("chat history changed; restart pagination")
	ErrLimit             = errors.New("chat history limit reached")
	ErrBusy              = errors.New("chat history is busy")
	ErrUnsafe            = errors.New("unsafe chat history filesystem entry")
	ErrCorrupt           = errors.New("committed chat history is unavailable or damaged")
	ErrUnavailable       = errors.New("local chat history is unavailable")
	ErrUnsupported       = errors.New("local chat history requires Windows")
	ErrFormat            = errors.New("unsupported local chat history format")
)

type Assistant string

const (
	GPT     Assistant = "gpt"
	Gemini  Assistant = "gemini"
	Claude  Assistant = "claude"
	General Assistant = "general"
)

func (a Assistant) valid() bool {
	switch a {
	case GPT, Gemini, Claude, General:
		return true
	}
	return false
}

type Role string

const (
	User           Role = "user"
	AssistantReply Role = "assistant"
)

type NewMessage struct {
	Role    Role
	Content string
}

type Message struct {
	ID        string
	Sequence  int
	Role      Role
	Content   string
	CreatedAt time.Time
}

type Conversation struct {
	ID           string
	Assistant    Assistant
	Title        string
	Version      uint64
	CreatedAt    time.Time
	UpdatedAt    time.Time
	MessageCount int
}

type Page struct {
	Limit  int
	Cursor string
}

type ConversationPage struct {
	Items      []Conversation
	NextCursor string
}

type MessagePage struct {
	Conversation Conversation
	Messages     []Message
	NextCursor   string
}

// Mutation identifies a write scoped to this account and assistant.
// Create requires ExpectedVersion zero. Other writes require a positive version.
type Mutation struct {
	OperationID     string
	ExpectedVersion uint64
}

// WriteResult is the original committed receipt, including on an exact replay.
// Delete returns the version the deletion advanced to.
type WriteResult struct {
	Conversation
}

// Store is bound to the opaque account ID provided by the authorized Core.
// It is safe for concurrent use. The client owns the authorization lifetime.
type Store struct {
	base    string
	account [sha256.Size]byte
}

var (
	opaqueID         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	accountIDPattern = regexp.MustCompile(`^cha_[a-f0-9]{64}$`)
	epochID          = regexp.MustCompile(`^[a-f0-9]{32}$`)
	cursorPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// Open checks and, when possible, repairs the account's local archive.
// accountID must come from Core's authorized identity, independently of pairing.
func Open(ctx context.Context, accountID string) (*Store, error) {
	if !accountIDPattern.MatchString(accountID) {
		return nil, ErrInvalid
	}
	base, err := localBase()
	if err != nil {
		return nil, err
	}
	return OpenIn(ctx, base, accountID)
}

// ClearLocal removes the selected account's local history and receipts for all
// assistants. Call it only from an explicitly confirmed local action after
// stopping admission of chat requests for this account. It also accepts a
// damaged archive. It does not change pairing or other accounts.
func ClearLocal(ctx context.Context, accountID string) error {
	if !accountIDPattern.MatchString(accountID) {
		return ErrInvalid
	}
	base, err := localBase()
	if err != nil {
		return err
	}
	return ClearIn(ctx, base, accountID)
}

// ClearIn is the explicit-directory counterpart of ClearLocal for isolated tests.
func ClearIn(ctx context.Context, base, accountID string) error {
	if !accountIDPattern.MatchString(accountID) {
		return ErrInvalid
	}
	return storeAt(base, accountID).clear(ctx)
}

func storeAt(base, accountID string) *Store {
	return &Store{base: base, account: sha256.Sum256([]byte(Capability + "/account/" + accountID))}
}

// OpenIn uses an explicit local base directory, for isolated host tests.
func OpenIn(ctx context.Context, base, accountID string) (*Store, error) {
	if !accountIDPattern.MatchString(accountID) {
		return nil, ErrInvalid
	}
	s := storeAt(base, accountID)
	if err := s.use(ctx, func(*archive) (bool, error) { return false, nil }); err != nil {
		return nil, err
	}
	return s, nil
}

const diskFormat = 1

type archive struct {
	Format  int
	Epoch   string
	Buckets map[Assistant]*assistantArchive
}

type assistantArchive struct {
	Revision      uint64
	Conversations map[string]*storedConversation
	Receipts      map[string]receipt
}

type storedConversation struct {
	Summary  Conversation
	Messages []Message
}

type receipt struct {
	Fingerprint [sha256.Size]byte
	Result      WriteResult
}

func (s *Store) List(ctx context.Context, assistant Assistant, page Page) (ConversationPage, error) {
	result := ConversationPage{Items: []Conversation{}}
	limit, err := pageLimit(page, DefaultListPageSize, MaxListPageSize)
	if err != nil {
		return ConversationPage{}, err
	}
	if !assistant.valid() {
		return ConversationPage{}, ErrInvalid
	}
	err = s.use(ctx, func(a *archive) (bool, error) {
		bucket := a.Buckets[assistant]
		var revision uint64
		if bucket != nil {
			revision = bucket.Revision
		}
		scope := cursorScope(s, a.Epoch, assistant, "", revision)
		items := make([]Conversation, 0)
		if bucket != nil {
			for _, item := range bucket.Conversations {
				items = append(items, item.Summary)
			}
		}
		start, end, next, err := pageBounds(page.Cursor, scope, limit, len(items))
		if err != nil {
			return false, err
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
				return items[i].ID < items[j].ID
			}
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		})
		result = ConversationPage{Items: items[start:end], NextCursor: next}
		return false, nil
	})
	if err != nil {
		return ConversationPage{}, err
	}
	return result, nil
}

func (s *Store) Get(ctx context.Context, assistant Assistant, id string, page Page) (MessagePage, error) {
	var result MessagePage
	limit, err := pageLimit(page, DefaultMessagePageSize, MaxMessagePageSize)
	if err != nil {
		return result, err
	}
	if !assistant.valid() || !opaqueID.MatchString(id) {
		return result, ErrInvalid
	}
	err = s.use(ctx, func(a *archive) (bool, error) {
		bucket := a.Buckets[assistant]
		if bucket == nil || bucket.Conversations[id] == nil {
			return false, ErrNotFound
		}
		item := bucket.Conversations[id]
		scope := cursorScope(s, a.Epoch, assistant, id, item.Summary.Version)
		start, end, next, err := pageBounds(page.Cursor, scope, limit, len(item.Messages))
		if err != nil {
			return false, err
		}
		if trimmed := start + detailPageLength(item.Messages[start:end]); trimmed < end {
			end, next = trimmed, pageCursor(scope, trimmed)
		}
		result = MessagePage{Conversation: item.Summary, Messages: append([]Message{}, item.Messages[start:end]...), NextCursor: next}
		return false, nil
	})
	return result, err
}

// A legal UTF-8 page can exceed the receipt cap once JSON escapes its text.
// Reserve space for the envelope, summary, cursor, and each message's metadata.
func detailPageLength(messages []Message) int {
	remaining := MaxDetailResultBytes - 4096
	for i, item := range messages {
		content, _ := json.Marshal(item.Content)
		remaining -= len(content) + 512
		clear(content)
		if remaining < 0 {
			return i
		}
	}
	return len(messages)
}

func pageLimit(page Page, defaultSize, maxSize int) (int, error) {
	if len(page.Cursor) > MaxCursorBytes || (page.Cursor != "" && !cursorPattern.MatchString(page.Cursor)) {
		return 0, ErrInvalidCursor
	}
	if page.Limit < 0 || page.Limit > maxSize {
		return 0, ErrInvalid
	}
	if page.Limit == 0 {
		return defaultSize, nil
	}
	return page.Limit, nil
}

func cursorScope(s *Store, epoch string, assistant Assistant, id string, version uint64) [sha256.Size]byte {
	hash := sha256.New()
	hash.Write(s.account[:])
	hash.Write([]byte(epoch + "/" + string(assistant) + "/" + id + "/" + strconv.FormatUint(version, 10)))
	return [sha256.Size]byte(hash.Sum(nil))
}

func cursorMAC(scope [sha256.Size]byte, offset string) []byte {
	mac := hmac.New(sha256.New, scope[:])
	mac.Write([]byte(offset))
	return mac.Sum(nil)
}

func pageCursor(scope [sha256.Size]byte, end int) string {
	offset := strconv.Itoa(end)
	return base64.RawURLEncoding.EncodeToString(append([]byte(offset+"/"), cursorMAC(scope, offset)...))
}

func pageBounds(cursor string, scope [sha256.Size]byte, limit, size int) (start, end int, next string, err error) {
	if cursor != "" {
		raw, decodeErr := base64.RawURLEncoding.Strict().DecodeString(cursor)
		offset, signature, ok := strings.Cut(string(raw), "/")
		decoded, parseErr := strconv.Atoi(offset)
		if decodeErr != nil || !ok || len(signature) != sha256.Size || parseErr != nil || decoded <= 0 {
			return 0, 0, "", ErrInvalidCursor
		}
		if !hmac.Equal([]byte(signature), cursorMAC(scope, offset)) || decoded >= size {
			return 0, 0, "", ErrStaleCursor
		}
		start = decoded
	}
	end = min(start+limit, size)
	if end < size {
		next = pageCursor(scope, end)
	}
	return start, end, next, nil
}

type operation struct {
	Kind     string
	Target   string
	Version  uint64
	Title    string
	Messages []NewMessage
}

func (s *Store) Create(ctx context.Context, assistant Assistant, m Mutation, title string) (WriteResult, error) {
	if (title != "" && !validText(title, MaxTitleBytes)) || m.ExpectedVersion != 0 {
		return WriteResult{}, ErrInvalid
	}
	return s.mutate(ctx, assistant, m, operation{Kind: "create", Title: title})
}

func (s *Store) Append(ctx context.Context, assistant Assistant, id string, m Mutation, messages []NewMessage) (WriteResult, error) {
	if len(messages) == 0 || len(messages) > MaxAppendMessages {
		return WriteResult{}, ErrInvalid
	}
	for _, message := range messages {
		if !validMessage(message.Role, message.Content) {
			return WriteResult{}, ErrInvalid
		}
	}
	return s.mutate(ctx, assistant, m, operation{Kind: "append", Target: id, Messages: messages})
}

func (s *Store) Rename(ctx context.Context, assistant Assistant, id string, m Mutation, title string) (WriteResult, error) {
	if !validText(title, MaxTitleBytes) {
		return WriteResult{}, ErrInvalid
	}
	return s.mutate(ctx, assistant, m, operation{Kind: "rename", Target: id, Title: title})
}

func (s *Store) Delete(ctx context.Context, assistant Assistant, id string, m Mutation) (WriteResult, error) {
	return s.mutate(ctx, assistant, m, operation{Kind: "delete", Target: id})
}

func (s *Store) mutate(ctx context.Context, assistant Assistant, m Mutation, op operation) (WriteResult, error) {
	if !assistant.valid() || !opaqueID.MatchString(m.OperationID) || m.ExpectedVersion > MaxVersion ||
		(op.Kind != "create" && (!opaqueID.MatchString(op.Target) || m.ExpectedVersion == 0)) {
		return WriteResult{}, ErrInvalid
	}
	op.Version = m.ExpectedVersion
	encoded, err := json.Marshal(op)
	if err != nil {
		return WriteResult{}, ErrInvalid
	}
	fingerprint := sha256.Sum256(encoded)
	var result WriteResult
	err = s.use(ctx, func(a *archive) (bool, error) {
		bucket := a.Buckets[assistant]
		if bucket == nil {
			bucket = &assistantArchive{Conversations: map[string]*storedConversation{}, Receipts: map[string]receipt{}}
			a.Buckets[assistant] = bucket
		}
		if previous, ok := bucket.Receipts[m.OperationID]; ok {
			if previous.Fingerprint != fingerprint {
				return false, ErrOperationConflict
			}
			result = previous.Result
			return false, nil
		}
		applied, applyErr := bucket.apply(assistant, op)
		if applyErr != nil {
			return false, applyErr
		}
		result = applied
		bucket.Receipts[m.OperationID] = receipt{Fingerprint: fingerprint, Result: result}
		bucket.Revision++
		return true, nil
	})
	if err != nil {
		return WriteResult{}, err
	}
	return result, nil
}

func (b *assistantArchive) apply(assistant Assistant, op operation) (WriteResult, error) {
	if op.Kind == "create" {
		if len(b.Conversations) >= MaxConversationsPerAssistant || len(b.Receipts)+len(b.Conversations)+2 > MaxOperationsPerAssistant {
			return WriteResult{}, ErrLimit
		}
		suffix, err := randomID()
		if err != nil {
			return WriteResult{}, err
		}
		id := "c_" + suffix
		if b.Conversations[id] != nil {
			return WriteResult{}, ErrUnavailable
		}
		now := time.Now().UTC()
		title := op.Title
		if title == "" {
			title = "新对话"
		}
		b.Conversations[id] = &storedConversation{Summary: Conversation{
			ID: id, Assistant: assistant, Title: title, Version: 1, CreatedAt: now, UpdatedAt: now,
		}}
		return WriteResult{Conversation: b.Conversations[id].Summary}, nil
	}
	item := b.Conversations[op.Target]
	if item == nil {
		return WriteResult{}, ErrNotFound
	}
	if item.Summary.Version != op.Version {
		return WriteResult{}, ErrConflict
	}
	if op.Version == MaxVersion {
		return WriteResult{}, ErrLimit
	}
	version := op.Version + 1
	if op.Kind == "delete" {
		delete(b.Conversations, op.Target)
		return WriteResult{Conversation: Conversation{ID: op.Target, Assistant: assistant, Version: version}}, nil
	}
	if len(b.Receipts)+len(b.Conversations) >= MaxOperationsPerAssistant {
		return WriteResult{}, ErrLimit
	}
	now := time.Now().UTC()
	if !now.After(item.Summary.UpdatedAt) {
		now = item.Summary.UpdatedAt.Add(time.Nanosecond)
	}
	switch op.Kind {
	case "append":
		if len(item.Messages)+len(op.Messages) > MaxMessagesPerConversation {
			return WriteResult{}, ErrLimit
		}
		for _, message := range op.Messages {
			sequence := len(item.Messages) + 1
			item.Messages = append(item.Messages, Message{
				ID: messageID(item.Summary.ID, sequence), Sequence: sequence, Role: message.Role, Content: message.Content, CreatedAt: now,
			})
		}
	case "rename":
		item.Summary.Title = op.Title
	}
	item.Summary.Version = version
	item.Summary.UpdatedAt = now
	item.Summary.MessageCount = len(item.Messages)
	return WriteResult{Conversation: item.Summary}, nil
}

func messageID(conversation string, sequence int) string {
	return "m_" + strings.TrimPrefix(conversation, "c_") + "_" + strconv.Itoa(sequence)
}

func randomID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", ErrUnavailable
	}
	return hex.EncodeToString(id[:]), nil
}

func validText(text string, maxBytes int) bool {
	return len(text) <= maxBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0) && strings.TrimSpace(text) != ""
}

func validMessage(role Role, content string) bool {
	return (role == User || role == AssistantReply) && validText(content, MaxMessageBytes)
}
