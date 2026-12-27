package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"aetherhub/node/internal/chathistory"
)

const (
	accountA     = "cha_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	accountB     = "cha_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	requestA     = "chreq_0123456789abcdef0123456789abcdef0123456789abcdef"
	requestB     = "chreq_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	appendFields = `,"conversation_id":"c_example","operation_id":"op_append_1","expected_version":1,"messages":[{"role":"user","content":"Example"}]`
)

type fakeTransport struct {
	poll   func(context.Context, PollRequest) ([]byte, error)
	result func(context.Context, []byte) error
}

func (f fakeTransport) Poll(ctx context.Context, p PollRequest) ([]byte, error) {
	return f.poll(ctx, p)
}

func (f fakeTransport) Result(ctx context.Context, body []byte) error {
	return f.result(ctx, body)
}

type fakeArchive struct {
	list   func(context.Context, chathistory.Assistant, chathistory.Page) (chathistory.ConversationPage, error)
	get    func(context.Context, chathistory.Assistant, string, chathistory.Page) (chathistory.MessagePage, error)
	create func(context.Context, chathistory.Assistant, chathistory.Mutation, string) (chathistory.WriteResult, error)
	append func(context.Context, chathistory.Assistant, string, chathistory.Mutation, []chathistory.NewMessage) (chathistory.WriteResult, error)
	rename func(context.Context, chathistory.Assistant, string, chathistory.Mutation, string) (chathistory.WriteResult, error)
	delete func(context.Context, chathistory.Assistant, string, chathistory.Mutation) (chathistory.WriteResult, error)
}

func (f fakeArchive) List(ctx context.Context, a chathistory.Assistant, p chathistory.Page) (chathistory.ConversationPage, error) {
	return f.list(ctx, a, p)
}

func (f fakeArchive) Get(ctx context.Context, a chathistory.Assistant, id string, p chathistory.Page) (chathistory.MessagePage, error) {
	return f.get(ctx, a, id, p)
}

func (f fakeArchive) Create(ctx context.Context, a chathistory.Assistant, m chathistory.Mutation, title string) (chathistory.WriteResult, error) {
	return f.create(ctx, a, m, title)
}

func (f fakeArchive) Append(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation, messages []chathistory.NewMessage) (chathistory.WriteResult, error) {
	return f.append(ctx, a, id, m, messages)
}

func (f fakeArchive) Rename(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation, title string) (chathistory.WriteResult, error) {
	return f.rename(ctx, a, id, m, title)
}

func (f fakeArchive) Delete(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation) (chathistory.WriteResult, error) {
	return f.delete(ctx, a, id, m)
}

func testDevice(account string) DeviceState {
	return DeviceState{Enabled: true, Authorized: true, AccountID: account, ExpiresAt: time.Now().Add(time.Minute)}
}

func wireCommand(request, account, op string, expires time.Time, fields string) []byte {
	return []byte(fmt.Sprintf(`{"request_id":%q,"account_id":%q,"assistant":"gpt","operation":%q,"expires_at":%q%s}`,
		request, account, op, expires.UTC().Format(time.RFC3339Nano), fields))
}

func fixture(store archive, device *DeviceState, wire []byte, result func(context.Context, []byte) error) *Bridge {
	b := New(fakeTransport{
		poll: func(context.Context, PollRequest) ([]byte, error) { return bytes.Clone(wire), nil }, result: result,
	}, func() DeviceState { return *device })
	b.open = func(context.Context, string) (archive, error) { return store, nil }
	return b
}

func assertJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("unexpected protocol JSON shape or field values")
	}
}

func TestCoreCommandAndResultExamples(t *testing.T) {
	stamp := time.Date(2026, 12, 26, 8, 1, 0, 0, time.UTC)
	item := chathistory.Conversation{ID: "c_example", Assistant: chathistory.GPT, Title: "Example", Version: 2, CreatedAt: stamp, UpdatedAt: stamp, MessageCount: 1}
	write := chathistory.WriteResult{Conversation: item}
	summaryJSON := `"id":"c_example","assistant":"gpt","title":"Example","version":2,"created_at":"2026-12-26T08:01:00Z","updated_at":"2026-12-26T08:01:00Z"`
	for _, tt := range []struct {
		op, fields, want string
	}{
		{opList, `,"limit":20,"cursor":"prev_page"`, `{"items":[{` + summaryJSON + `}],"next_cursor":"next_page"}`},
		{opGet, `,"limit":10,"conversation_id":"c_example"`, `{` + summaryJSON + `,"messages":[{"id":"m_example","role":"user","content":"Example","created_at":"2026-12-26T08:01:00Z"}],"next_cursor":null}`},
		{opCreate, `,"operation_id":"op_create_1"`, `{` + strings.Replace(summaryJSON, `"version":2`, `"version":1`, 1) + `}`},
		{opAppend, appendFields, `{` + summaryJSON + `}`},
		{opRename, `,"conversation_id":"c_example","operation_id":"op_rename_1","expected_version":1,"title":"Example"`, `{` + summaryJSON + `}`},
		{opDelete, `,"conversation_id":"c_example","operation_id":"op_delete_1","expected_version":2`, `{}`},
	} {
		t.Run(tt.op, func(t *testing.T) {
			calls := 0
			check := func(ctx context.Context, a chathistory.Assistant, op string) {
				calls++
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second || ctx.Err() != nil || a != chathistory.GPT || op != tt.op {
					t.Fatal("operation, assistant or deadline did not match")
				}
			}
			checkWrite := func(ctx context.Context, a chathistory.Assistant, op, id string, m chathistory.Mutation, expected uint64) {
				check(ctx, a, op)
				if id != item.ID || m.OperationID != "op_"+op+"_1" || m.ExpectedVersion != expected {
					t.Fatal("incorrect mutation arguments")
				}
			}
			store := fakeArchive{
				list: func(ctx context.Context, a chathistory.Assistant, p chathistory.Page) (chathistory.ConversationPage, error) {
					check(ctx, a, opList)
					if p != (chathistory.Page{Limit: 20, Cursor: "prev_page"}) {
						t.Fatal("incorrect list pagination")
					}
					return chathistory.ConversationPage{Items: []chathistory.Conversation{item}, NextCursor: "next_page"}, nil
				},
				get: func(ctx context.Context, a chathistory.Assistant, id string, p chathistory.Page) (chathistory.MessagePage, error) {
					check(ctx, a, opGet)
					if id != item.ID || p != (chathistory.Page{Limit: 10}) {
						t.Fatal("incorrect detail arguments")
					}
					return chathistory.MessagePage{Conversation: item, Messages: []chathistory.Message{{ID: "m_example", Role: chathistory.User, Content: "Example", CreatedAt: stamp, Sequence: 1}}}, nil
				},
				create: func(ctx context.Context, a chathistory.Assistant, m chathistory.Mutation, title string) (chathistory.WriteResult, error) {
					checkWrite(ctx, a, opCreate, item.ID, m, 0)
					if title != "" {
						t.Fatal("omitted title should be left to storage")
					}
					created := write
					created.Version = 1
					return created, nil
				},
				append: func(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation, messages []chathistory.NewMessage) (chathistory.WriteResult, error) {
					checkWrite(ctx, a, opAppend, id, m, 1)
					if !reflect.DeepEqual(messages, []chathistory.NewMessage{{Role: chathistory.User, Content: "Example"}}) {
						t.Fatal("append changed the input messages")
					}
					return write, nil
				},
				rename: func(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation, title string) (chathistory.WriteResult, error) {
					checkWrite(ctx, a, opRename, id, m, 1)
					if title != item.Title {
						t.Fatal("rename changed the input title")
					}
					return write, nil
				},
				delete: func(ctx context.Context, a chathistory.Assistant, id string, m chathistory.Mutation) (chathistory.WriteResult, error) {
					checkWrite(ctx, a, opDelete, id, m, 2)
					return write, nil
				},
			}
			device := testDevice(accountA)
			receipts := 0
			b := fixture(store, &device, wireCommand(requestA, accountA, tt.op, time.Now().Add(10*time.Second), tt.fields), func(ctx context.Context, body []byte) error {
				receipts++
				if calls != 1 || ctx.Err() != nil {
					t.Fatal("receipt sent without operation completion or live context")
				}
				assertJSON(t, body, `{"request_id":"`+requestA+`","result":`+tt.want+`}`)
				return nil
			})
			if b.exchange(context.Background(), device) != nil || receipts != 1 {
				t.Fatal("operation receipt was not accepted once")
			}
		})
	}
}

func TestRejectCommandsOutsideLocalArchiveBoundary(t *testing.T) {
	valid := func(op, fields string) string {
		return string(wireCommand(requestA, accountA, op, time.Now().Add(10*time.Second), fields))
	}
	listing := valid(opList, `,"limit":20`)
	appending := valid(opAppend, appendFields)
	for _, tt := range []struct{ name, raw string }{
		{"clear", valid("clear", "")},
		{"unknown_operation", valid("export", "")},
		{"path_field", valid(opList, `,"limit":20,"path":"C:\\Windows"`)},
		{"local_path_as_id", valid(opGet, `,"limit":10,"conversation_id":"../example"`)},
		{"device_scope_field", valid(opList, `,"limit":20,"node_id":"node_example"`)},
		{"wrong_operation_field", valid(opList, `,"limit":20,"conversation_id":"c_example"`)},
		{"missing_limit", valid(opList, "")},
		{"null_limit", valid(opList, `,"limit":null`)},
		{"zero_limit", valid(opList, `,"limit":0`)},
		{"fractional_limit", valid(opList, `,"limit":1.0`)},
		{"list_limit", valid(opList, `,"limit":51`)},
		{"get_limit", valid(opGet, `,"limit":21,"conversation_id":"c_example"`)},
		{"empty_cursor", valid(opList, `,"limit":20,"cursor":""`)},
		{"non_url_cursor", valid(opList, `,"limit":20,"cursor":"a+/="`)},
		{"long_cursor", valid(opList, `,"limit":20,"cursor":"`+strings.Repeat("a", 513)+`"`)},
		{"unknown_assistant", strings.Replace(listing, `"gpt"`, `"other"`, 1)},
		{"wrong_case_field", strings.Replace(listing, `"assistant"`, `"Assistant"`, 1)},
		{"other_account", strings.Replace(listing, accountA, accountB, 1)},
		{"tenant_as_account", strings.Replace(listing, accountA, "tenant_example", 1)},
		{"bad_request_id", strings.Replace(listing, requestA, "chreq_example", 1)},
		{"bad_operation_id", strings.Replace(appending, "op_append_1", "op/append", 1)},
		{"zero_version", strings.Replace(appending, `"expected_version":1`, `"expected_version":0`, 1)},
		{"large_version", strings.Replace(appending, `"expected_version":1`, `"expected_version":9007199254740992`, 1)},
		{"create_version", valid(opCreate, `,"operation_id":"op_create","expected_version":1`)},
		{"rename_missing_title", valid(opRename, `,"conversation_id":"c_example","operation_id":"op_rename","expected_version":1`)},
		{"null_title", valid(opCreate, `,"operation_id":"op_create","title":null`)},
		{"blank_title", valid(opCreate, `,"operation_id":"op_create","title":" \t"`)},
		{"oversized_title", valid(opCreate, `,"operation_id":"op_create","title":"`+strings.Repeat("你", 81)+`"`)},
		{"two_objects", listing + `{}`},
		{"duplicate_field", valid(opList, `,"limit":20,"\u006cimit":20`)},
		{"message_extra_field", strings.Replace(appending, `"role":`, `"path":"x","role":`, 1)},
		{"message_duplicate_field", strings.Replace(appending, `"role":`, `"role":"user","role":`, 1)},
		{"unknown_role", strings.Replace(appending, `"user"`, `"system"`, 1)},
		{"no_messages", strings.Replace(appending, `[{"role":"user","content":"Example"}]`, `[]`, 1)},
		{"null_byte", strings.Replace(appending, "Example", `a\u0000b`, 1)},
		{"invalid_utf8", strings.Replace(appending, "Example", "\xff", 1)},
		{"unpaired_surrogate", strings.Replace(appending, "Example", `\uD800`, 1)},
		{"oversized_wire", listing + strings.Repeat(" ", MaxCommandBytes)},
		{"invalid_expiration", strings.Replace(listing, `T`, ` `, 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			device := testDevice(accountA)
			b := fixture(nil, &device, []byte(tt.raw), func(context.Context, []byte) error {
				t.Fatal("rejected command sent a result")
				return nil
			})
			b.open = func(context.Context, string) (archive, error) {
				t.Fatal("rejected command touched local storage")
				return nil, nil
			}
			if b.exchange(context.Background(), device) == nil {
				t.Fatal("unsupported command accepted")
			}
		})
	}
}

func TestAppendUTF8MessageBoundary(t *testing.T) {
	for _, suffix := range []string{"", "!"} {
		device := testDevice(accountA)
		content := strings.Repeat("文", 8192) + suffix
		fields := strings.Replace(appendFields, "Example", content, 1)
		store := fakeArchive{append: func(_ context.Context, _ chathistory.Assistant, _ string,
			_ chathistory.Mutation, messages []chathistory.NewMessage) (chathistory.WriteResult, error) {
			if suffix != "" || len(messages) != 1 || messages[0].Content != content {
				t.Fatal("bridge changed or accepted an oversized message")
			}
			return chathistory.WriteResult{Conversation: chathistory.Conversation{ID: "c_example", Version: 2}}, nil
		}}
		var receipts int
		b := fixture(store, &device, wireCommand(requestA, accountA, opAppend, time.Now().Add(10*time.Second), fields), func(_ context.Context, body []byte) error {
			receipts++
			if suffix != "" {
				assertJSON(t, body, `{"request_id":"`+requestA+`","error":{"code":"chat_device_failure"}}`)
			} else if !bytes.Contains(body, []byte(`"result":`)) {
				t.Fatal("24576-byte message did not produce a successful receipt")
			}
			return nil
		})
		if suffix != "" {
			b.open = func(context.Context, string) (archive, error) {
				t.Fatal("oversized message touched DPAPI storage")
				return nil, nil
			}
		}
		if b.exchange(context.Background(), device) != nil || receipts != 1 {
			t.Fatal("expected one scoped result at the UTF-8 boundary")
		}
	}
}
