package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeChatRenameReplayPrecision(t *testing.T) {
	cmd := chatHistoryCommand{Operation: chatOpRename, Assistant: "gpt", ConversationID: "c_test", Title: "synthetic", ExpectedVersion: 2}
	for _, tc := range []struct{ in, out string }{
		{".120", ".12"}, {".000", ""}, {".123", ".123"}, {".123000001", ".123000001"},
	} {
		raw := fmt.Sprintf(`{"id":"c_test","assistant":"gpt","title":"synthetic","version":3,"created_at":"2026-01-01T00:00:00%sZ","updated_at":"2026-01-01T00:00:01%sZ"}`, tc.in, tc.in)
		value, ok := normalizeChatResult(cmd, json.RawMessage(raw))
		if !ok {
			t.Fatal("valid rename rejected")
		}
		out, err := json.Marshal(value)
		if err != nil || string(out) != strings.ReplaceAll(raw, tc.in+"Z", tc.out+"Z") {
			t.Fatalf("unexpected rename serialization for precision %s", tc.in)
		}
	}
}

const (
	chatTestPrimary = "/api/chat/primary-device"
	chatTestBase    = "/api/chat/conversations"
	chatTestGuard   = "X-Chat-Primary-Device"
	chatTestPoll    = "/api/node/chat/poll"
	chatTestResult  = "/api/node/chat/result"
	chatTestTitle   = "Synthetic P4 title marker"
	chatTestContent = "Synthetic P4 content marker"
)

type chatTestDevice struct {
	id, token string
}

func addChatTestDevice(s *State, label string, owner account, platform, version string, at time.Time) chatTestDevice {
	d := chatTestDevice{id: "node_" + strings.Repeat(label, 48), token: "nkey_" + strings.Repeat(label, 47) + "9"}
	s.Nodes[d.id] = nodeRecord{ID: d.id, Owner: owner.Username, Tenant: owner.Tenant, Name: "Synthetic node",
		Platform: platform, Arch: "amd64", Version: version, TokenTag: nodeTag("key", d.token),
		CreatedAt: at, ExpiresAt: at.Add(time.Hour)}
	return d
}

type chatTestFixture struct {
	api                    *API
	h                      http.Handler
	clock                  atomic.Int64
	alice, bob             *http.Cookie
	base, cuda, other, nix chatTestDevice
	origin                 map[string]string
}

func (f *chatTestFixture) now() time.Time {
	return time.Unix(0, f.clock.Load()).UTC()
}

func setupChatHistory(t *testing.T, store Store) *chatTestFixture {
	t.Helper()
	f := &chatTestFixture{origin: map[string]string{"Origin": emailTestOrigin}}
	f.clock.Store(time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC).UnixNano())
	f.api = &API{Origin: emailTestOrigin, EmailAuth: &emailAuthConfig{}, NodesEnabled: true,
		PrivateAccounts: &accountSet{users: map[string]account{}},
		Engine:          &Engine{Now: f.now, Store: store, emailCookie: true}}
	at := f.now()
	err := store.Update(context.Background(), func(s *State) error {
		makeUser := func(username string) *http.Cookie {
			acc := account{Username: username, Tenant: "tenant_" + username, PasswordHash: "synthetic-" + username}
			s.Registered[username] = registeredAccount{account: acc, CredentialVersion: 1}
			raw, err := newID("")
			if err != nil {
				t.Fatal(err)
			}
			absolute := at.Add(2 * time.Hour)
			s.Sessions[digest(raw)] = Session{Username: username, Tenant: acc.Tenant, CredentialTag: credentialTag(acc),
				Transport: authModeEmailCookie, CredentialVersion: 1, Expires: at.Add(time.Hour), AbsoluteExpires: &absolute}
			return &http.Cookie{Name: httpsCookieName, Value: raw}
		}
		f.alice, f.bob = makeUser("alice"), makeUser("bob")
		alice, bob := s.Registered["alice"].account, s.Registered["bob"].account
		f.base = addChatTestDevice(s, "a", alice, "windows", "0.1.0", at)
		f.cuda = addChatTestDevice(s, "b", alice, "windows", "0.2.0", at)
		f.other = addChatTestDevice(s, "c", bob, "windows", "0.1.0", at)
		f.nix = addChatTestDevice(s, "d", alice, "linux", "0.1.0", at)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.h = f.api.Handler()
	return f
}

func chatTestStore(t *testing.T) *FileStore {
	t.Helper()
	store, err := OpenFileStore(filepath.Join(t.TempDir(), "p4-core.json"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func (f *chatTestFixture) browser(method, path string, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	return req(f.h, method, path, cookie, body, f.origin)
}

func (f *chatTestFixture) guarded(method, path string, cookie *http.Cookie, body string, confirmed ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Origin", emailTestOrigin)
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for _, value := range confirmed {
		r.Header.Add(chatTestGuard, value)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (d chatTestDevice) headers() map[string]string {
	return map[string]string{"Origin": emailTestOrigin, "Authorization": "Bearer " + d.token}
}

func (f *chatTestFixture) machine(d chatTestDevice, path, body string) *httptest.ResponseRecorder {
	return req(f.h, "POST", path, nil, body, d.headers())
}

func (f *chatTestFixture) bind(t *testing.T, cookie *http.Cookie, d chatTestDevice) {
	t.Helper()
	w := f.browser("PUT", chatTestPrimary, cookie, fmt.Sprintf(`{"node_id":%q}`, d.id))
	expect(t, w, 200)
	if w.Header().Get(chatTestGuard) != "required" {
		t.Fatal("primary device selection did not advertise the guard")
	}
}

func (f *chatTestFixture) waitFor(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		f.api.nodeExecGate.Lock()
		done := ready()
		f.api.nodeExecGate.Unlock()
		if done {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("relay did not enter expected state")
}

func (f *chatTestFixture) start(t *testing.T, method, path string, cookie *http.Cookie, device chatTestDevice, body string) <-chan *httptest.ResponseRecorder {
	t.Helper()
	sessionTag := digest(cookie.Value)
	pendingCount := func() int {
		count := 0
		for _, job := range f.api.chatRelay.jobs {
			if job.sessionTag == sessionTag && !job.resolved {
				count++
			}
		}
		return count
	}
	f.api.nodeExecGate.Lock()
	before := pendingCount()
	f.api.nodeExecGate.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	r.AddCookie(cookie)
	r.Header.Set("Origin", emailTestOrigin)
	r.Header.Set(chatTestGuard, device.id)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		result <- w
	}()
	f.waitFor(t, func() bool { return pendingCount() > before })
	return result
}

func chatTestResponse(t *testing.T, ch <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-ch:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("chat request did not complete")
		return nil
	}
}

func (f *chatTestFixture) claim(t *testing.T, d chatTestDevice) chatHistoryCommand {
	t.Helper()
	w := f.machine(d, chatTestPoll, `{"wait_seconds":0}`)
	expect(t, w, 200)
	if w.Header().Get(chatTestGuard) != "" || strings.Contains(w.Body.String(), d.id) {
		t.Fatal("browser device confirmation entered the machine protocol")
	}
	return unpack[chatHistoryCommand](t, w)
}

func (f *chatTestFixture) reply(d chatTestDevice, cmd chatHistoryCommand, result string) *httptest.ResponseRecorder {
	return f.machine(d, chatTestResult, fmt.Sprintf(`{"request_id":%q,%s}`, cmd.RequestID, result))
}

func chatTestSummary(assistant string, version int) string {
	return fmt.Sprintf(`{"id":"c_example","assistant":%q,"title":%q,"version":%d,"created_at":"2026-12-26T08:00:00Z","updated_at":"2026-12-26T08:00:01Z"}`,
		assistant, chatTestTitle, version)
}

func TestChatHistoryPrimaryDeviceAndAccountIsolation(t *testing.T) {
	store := chatTestStore(t)
	f := setupChatHistory(t, store)
	const heartbeat = "/api/node/heartbeat"
	capability := `{"capabilities":["chat-history-v1"]}`
	expect(t, f.machine(f.nix, heartbeat, capability), 400)
	expect(t, f.machine(f.base, heartbeat, `{"capabilities":["chat-history-v1","chat-history-v1"]}`), 400)
	expect(t, f.machine(f.base, heartbeat, `{"capabilities":["cpu-summary-v1"]}`), 200)
	requireEmailError(t, f.browser("PUT", chatTestPrimary, f.alice, fmt.Sprintf(`{"node_id":%q}`, f.base.id)), 409, "chat_device_not_eligible")
	requireEmailError(t, f.browser("GET", chatTestBase+"?assistant=gpt", f.alice, ""), 409, "chat_primary_required")
	for _, d := range []chatTestDevice{f.base, f.other} {
		expect(t, f.machine(d, heartbeat, capability), 200)
	}
	expect(t, f.machine(f.cuda, heartbeat, `{"capabilities":["livetalking-cuda-v1","chat-history-v1"]}`), 200)
	expect(t, f.machine(f.base, chatTestPoll, "{}"), 404)
	expect(t, f.browser("PUT", chatTestPrimary, f.bob, fmt.Sprintf(`{"node_id":%q}`, f.base.id)), 404)
	expect(t, req(f.h, "PUT", chatTestPrimary, f.alice, fmt.Sprintf(`{"node_id":%q}`, f.base.id), nil), 403)
	f.bind(t, f.alice, f.base)
	f.bind(t, f.bob, f.other)
	for _, check := range []struct {
		cookie *http.Cookie
		id     string
	}{{f.alice, f.base.id}, {f.bob, f.other.id}} {
		w := f.browser("GET", chatTestPrimary, check.cookie, "")
		expect(t, w, 200)
		view := unpack[chatPrimaryView](t, w)
		if view.NodeID == nil || *view.NodeID != check.id || view.Status != "available" || w.Header().Get(chatTestGuard) != "required" {
			t.Fatal("primary device ownership or status differs")
		}
	}
	gpt := "?assistant=gpt"
	browser := f.start(t, "POST", chatTestBase+gpt, f.alice, f.base, fmt.Sprintf(`{"operation_id":"create_1","title":%q}`, chatTestTitle))
	expect(t, f.machine(f.cuda, chatTestPoll, `{"wait_seconds":0}`), 404)
	expect(t, f.machine(f.other, chatTestPoll, `{"wait_seconds":0}`), 204)
	cmd := f.claim(t, f.base)
	if cmd.Operation != chatOpCreate || cmd.Assistant != "gpt" || cmd.Title != chatTestTitle ||
		cmd.AccountID != chatAccountID("tenant_alice", "alice") || !nodeOpaque(cmd.RequestID, "chreq_") {
		t.Fatal("channel did not issue the normalized account-scoped create")
	}
	expect(t, f.reply(f.other, cmd, `"result":`+chatTestSummary("gpt", 1)), 404)
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gemini", 1)), 400)
	expect(t, f.reply(f.base, cmd, `"result":`+strings.Replace(chatTestSummary("gpt", 1), `"assistant":"gpt"`, `"assistant":"gemini","assistant":"gpt"`, 1)), 400)
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 2)), 400)
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 1)), 204)
	w := chatTestResponse(t, browser)
	expect(t, w, 201)
	if w.Header().Get("Cache-Control") != "no-store" || unpack[chatHistorySummary](t, w).Title != chatTestTitle {
		t.Fatal("confirmed summary or cache policy differs")
	}
	requireEmailError(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 1)), 404, "chat_request_gone")
	browser = f.start(t, "GET", chatTestBase+"/c_example?assistant=gemini", f.alice, f.base, "")
	cmd = f.claim(t, f.base)
	if cmd.Assistant != "gemini" || cmd.Operation != chatOpGet || cmd.Limit != 10 {
		t.Fatal("read command lost its assistant scope or limit")
	}
	expect(t, f.reply(f.base, cmd, `"result":`+strings.TrimSuffix(chatTestSummary("gpt", 1), "}")+`,"messages":[],"next_cursor":null}`), 400)
	expect(t, f.reply(f.base, cmd, `"error":{"code":"not_found"}`), 204)
	expect(t, chatTestResponse(t, browser), 404)
	browser = f.start(t, "GET", chatTestBase+"?assistant=general&limit=1&cursor=first_page", f.bob, f.other, "")
	cmd = f.claim(t, f.other)
	if cmd.AccountID == chatAccountID("tenant_alice", "alice") || cmd.Assistant != "general" || cmd.Limit != 1 || cmd.Cursor != "first_page" {
		t.Fatal("another account received incorrect namespace or pagination")
	}
	expect(t, f.reply(f.other, cmd, `"result":{"items":[],"next_cursor":null}`), 204)
	expect(t, chatTestResponse(t, browser), 200)
	f.bind(t, f.alice, f.cuda)
	browser = f.start(t, "GET", chatTestBase+gpt, f.alice, f.cuda, "")
	cmd = f.claim(t, f.cuda)
	if cmd.AccountID != chatAccountID("tenant_alice", "alice") {
		t.Fatal("binding another device credential changed the local account scope")
	}
	expect(t, f.reply(f.cuda, cmd, `"result":{"items":[],"next_cursor":null}`), 204)
	expect(t, chatTestResponse(t, browser), 200)
	persisted, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persisted), chatTestTitle) || strings.Contains(string(persisted), cmd.RequestID) {
		t.Fatal("chat history leaked into the platform state file")
	}
}

func TestChatHistoryWritesConflictPaginationAndValidation(t *testing.T) {
	f := setupChatHistory(t, chatTestStore(t))
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	f.bind(t, f.alice, f.base)
	detail := chatTestBase + "/c_example?assistant=gpt"
	appendPath := chatTestBase + "/c_example/messages?assistant=gpt"
	firstBody := fmt.Sprintf(`{"operation_id":"message_1","expected_version":1,"messages":[{"role":"user","content":%q}]}`, chatTestContent)
	otherBody := strings.Replace(firstBody, "message_1", "message_2", 1)
	first := f.start(t, "POST", appendPath, f.alice, f.base, firstBody)
	cmd := f.claim(t, f.base)
	second := f.start(t, "POST", appendPath, f.alice, f.base, otherBody)
	expect(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 204)
	if cmd.Operation != chatOpAppend || cmd.ExpectedVersion != 1 || len(cmd.Messages) != 1 || cmd.Messages[0].Content != chatTestContent {
		t.Fatal("append request fields differ")
	}
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 2)), 204)
	expect(t, chatTestResponse(t, first), 200)
	secondCmd := f.claim(t, f.base)
	if secondCmd.ExpectedVersion != 1 || secondCmd.OperationID == cmd.OperationID {
		t.Fatal("concurrent request lost its original precondition")
	}
	expect(t, f.reply(f.base, secondCmd, `"error":{"code":"version_conflict"}`), 204)
	requireEmailError(t, chatTestResponse(t, second), 409, "version_conflict")
	first = f.start(t, "POST", appendPath, f.alice, f.base, firstBody)
	retry := f.claim(t, f.base)
	if retry.RequestID == cmd.RequestID || retry.OperationID != cmd.OperationID || retry.ExpectedVersion != cmd.ExpectedVersion {
		t.Fatal("retry lost the original operation ID or reused a relay request ID")
	}
	expect(t, f.reply(f.base, retry, `"result":`+chatTestSummary("gpt", 2)), 204)
	expect(t, chatTestResponse(t, first), 200)

	read := f.start(t, "GET", detail+"&limit=1", f.alice, f.base, "")
	cmd = f.claim(t, f.base)
	result := fmt.Sprintf(`"result":%s,"messages":[{"id":"m_example","role":"user","content":%q,"created_at":"2026-12-26T08:00:01Z"}],"next_cursor":"next_page"}`,
		strings.TrimSuffix(chatTestSummary("gpt", 2), "}"), chatTestContent)
	expect(t, f.reply(f.base, cmd, result), 204)
	w := chatTestResponse(t, read)
	expect(t, w, 200)
	page := unpack[chatHistoryDetailPage](t, w)
	if len(page.Messages) != 1 || page.Messages[0].Content != chatTestContent || string(page.NextCursor) != `"next_page"` {
		t.Fatal("message page was not forwarded")
	}
	rename := f.start(t, "PATCH", detail, f.alice, f.base, fmt.Sprintf(`{"operation_id":"rename_1","title":%q,"expected_version":2}`, chatTestTitle))
	cmd = f.claim(t, f.base)
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 3)), 204)
	expect(t, chatTestResponse(t, rename), 200)
	remove := f.start(t, "DELETE", detail, f.alice, f.base, `{"operation_id":"delete_1","expected_version":3}`)
	cmd = f.claim(t, f.base)
	expect(t, f.reply(f.base, cmd, `"result":{"deleted":true}`), 400)
	expect(t, f.reply(f.base, cmd, `"result":{}`), 204)
	expect(t, chatTestResponse(t, remove), 204)

	for _, tc := range []struct{ method, path, body string }{
		{"GET", detail + "&limit=21", ""},
		{"GET", detail + "&assistant=claude", ""},
		{"GET", detail + "&account_id=alice", ""},
		{"GET", detail + "&cursor=+invalid", ""},
		{"POST", appendPath, `{"operation_id":"op","expected_version":0,"messages":[{"role":"user","content":"fixture"}]}`},
		{"POST", appendPath, `{"operation_id":"op","expected_version":1,"messages":[{"role":"user","role":"assistant","content":"fixture"}]}`},
		{"POST", appendPath, `{"operation_id":"op","expected_version":1,"messages":[{"role":"system","content":"fixture"}]}`},
		{"POST", appendPath, strings.Replace(firstBody, chatTestContent, strings.Repeat("a", chatMaxMessage+1), 1)},
		{"POST", chatTestBase + "?assistant=gpt", `{"operation_id":"op","command":"read-file"}`},
		{"DELETE", detail, ""},
	} {
		requireEmailError(t, f.browser(tc.method, tc.path, f.alice, tc.body), 400, "invalid_chat_request")
	}
	expect(t, f.browser("POST", appendPath, f.alice, strings.Repeat(" ", chatBrowserBodyLimit+1)), 413)
	expect(t, f.machine(f.base, chatTestResult, strings.Repeat(" ", chatResultBodyLimit+1)), 413)
	for _, header := range []string{"Sec-Fetch-Dest", "Sec-Fetch-Mode", "Node-Lease", "Cookie"} {
		h := f.base.headers()
		h[header] = "synthetic"
		requireEmailError(t, req(f.h, "POST", chatTestPoll, nil, "{}", h), 403, "node_transport_required")
	}
	expect(t, f.machine(f.base, chatTestPoll+"?wait_seconds=0", "{}"), 403)
	expect(t, req(f.h, "POST", chatTestPoll, nil, "{}", map[string]string{"Authorization": "Bearer " + f.base.token}), 403)
	expect(t, req(f.h, "POST", chatTestPoll, nil, "{}", map[string]string{"Origin": emailTestOrigin, "Authorization": "Bearer " + f.alice.Value}), 401)
}

func TestChatHistoryPrimaryGuardValidation(t *testing.T) {
	f := setupChatHistory(t, chatTestStore(t))
	path := chatTestBase + "?assistant=gpt"
	w := f.browser("GET", chatTestPrimary, f.alice, "")
	expect(t, w, 200)
	if w.Header().Get(chatTestGuard) != "required" || unpack[chatPrimaryView](t, w).Status != "unbound" {
		t.Fatal("unbound primary device response did not advertise the guard")
	}
	w = f.browser("GET", chatTestPrimary, nil, "")
	expect(t, w, 401)
	if w.Header().Get(chatTestGuard) != "" {
		t.Fatal("unauthenticated response advertised the guard")
	}
	requireEmailError(t, f.guarded("GET", path, f.alice, "", "bad", "bad"), 409, "chat_primary_required")
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	f.bind(t, f.alice, f.base)
	for _, tc := range []struct {
		name   string
		values []string
	}{
		{"missing", nil},
		{"empty", []string{""}},
		{"repeated equal", []string{f.base.id, f.base.id}},
		{"repeated with empty", []string{f.base.id, ""}},
		{"comma joined", []string{f.base.id + ", " + f.base.id}},
		{"trailing comma", []string{f.base.id + ","}},
		{"malformed", []string{strings.ToUpper(f.base.id)}},
		{"other owned node", []string{f.cuda.id}},
		{"cross account", []string{f.other.id}},
		{"response marker", []string{"required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := f.guarded("GET", path, f.alice, "", tc.values...)
			requireEmailError(t, w, 409, "chat_primary_changed")
			if w.Header().Get(chatTestGuard) != "" || w.Body.String() != `{"error":{"code":"chat_primary_changed","message":"Primary device has changed"}}` {
				t.Fatal("guard rejection did not return the generic binding error")
			}
			expect(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 204)
		})
	}
	requireEmailError(t, f.guarded("POST", path, f.alice, `{}`, f.other.id), 400, "invalid_chat_request")
	expect(t, f.guarded("GET", path, nil, "", f.base.id), 401)
	expect(t, req(f.h, "POST", path, f.alice, `{"operation_id":"origin_check"}`, map[string]string{chatTestGuard: f.base.id}), 403)
	expect(t, f.machine(f.base, "/api/node/pause", "{}"), 200)
	requireEmailError(t, f.guarded("GET", path, f.alice, "", f.other.id), 409, "chat_primary_changed")
	requireEmailError(t, f.guarded("GET", path, f.alice, "", f.base.id), 503, "chat_device_unavailable")
}

func TestChatHistoryInvalidatesOnChangeAndCredentialLoss(t *testing.T) {
	for _, test := range []struct {
		name string
		code string
		want int
		act  func(*testing.T, *chatTestFixture)
	}{
		{"change", "chat_primary_changed", 409, func(t *testing.T, f *chatTestFixture) { f.bind(t, f.alice, f.cuda) }},
		{"unbind", "chat_primary_changed", 409, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.browser("DELETE", chatTestPrimary, f.alice, ""), 204)
		}},
		{"pause and resume", "chat_device_unavailable", 503, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.machine(f.base, "/api/node/pause", "{}"), 200)
			w := f.browser("GET", chatTestPrimary, f.alice, "")
			expect(t, w, 200)
			if unpack[chatPrimaryView](t, w).Status != "paused" {
				t.Fatal("pause was not reflected in binding status")
			}
			expect(t, f.machine(f.base, "/api/node/resume", "{}"), 200)
			expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
		}},
		{"capability withdrawal", "chat_device_unavailable", 503, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":[]}`), 200)
		}},
		{"revoke", "chat_device_unavailable", 503, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.browser("POST", "/api/nodes/"+f.base.id+"/revoke", f.alice, "{}"), 204)
		}},
		{"node logout", "chat_device_unavailable", 503, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.machine(f.base, "/api/node/logout", "{}"), 200)
		}},
		{"browser logout", "unauthenticated", 401, func(t *testing.T, f *chatTestFixture) {
			expect(t, f.browser("DELETE", "/api/session", f.alice, ""), 204)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := setupChatHistory(t, chatTestStore(t))
			for _, d := range []chatTestDevice{f.base, f.cuda} {
				expect(t, f.machine(d, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
			}
			f.bind(t, f.alice, f.base)
			path := chatTestBase + "?assistant=claude"
			browser := f.start(t, "GET", path, f.alice, f.base, "")
			cmd := f.claim(t, f.base)
			queued := f.start(t, "GET", path, f.alice, f.base, "")
			test.act(t, f)
			for _, pending := range []<-chan *httptest.ResponseRecorder{browser, queued} {
				requireEmailError(t, chatTestResponse(t, pending), test.want, test.code)
			}
			w := f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`)
			if w.Code < 400 {
				t.Fatal("invalidated result was accepted")
			}
		})
	}
}

type chatFaultStore struct {
	Store
	readFault atomic.Bool
}

func TestChatHistoryPollWakeAndBoundedQueue(t *testing.T) {
	f := setupChatHistory(t, chatTestStore(t))
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	f.bind(t, f.alice, f.base)
	pollDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { pollDone <- f.machine(f.base, chatTestPoll, `{"wait_seconds":3}`) }()
	f.waitFor(t, func() bool { return f.api.chatRelay.polls[f.base.id] != nil })
	path := chatTestBase + "?assistant=gpt"
	requests := []<-chan *httptest.ResponseRecorder{f.start(t, "GET", path, f.alice, f.base, "")}
	w := chatTestResponse(t, pollDone)
	expect(t, w, 200)
	cmd := unpack[chatHistoryCommand](t, w)
	for i := 1; i < chatNodeQueueLimit; i++ {
		requests = append(requests, f.start(t, "GET", path, f.alice, f.base, ""))
	}
	f.waitFor(t, func() bool { return len(f.api.chatRelay.jobs) == chatNodeQueueLimit })
	requireEmailError(t, f.guarded("GET", path, f.alice, "", f.base.id), 429, "chat_relay_busy")
	expect(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 204)
	expect(t, chatTestResponse(t, requests[0]), 200)
	for _, browser := range requests[1:] {
		cmd := f.claim(t, f.base)
		expect(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 204)
		expect(t, chatTestResponse(t, browser), 200)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
	r.AddCookie(f.alice)
	r.Header.Set(chatTestGuard, f.base.id)
	browserDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		browserDone <- w
	}()
	f.waitFor(t, func() bool { return len(f.api.chatRelay.jobs) == 1 })
	cancel()
	chatTestResponse(t, browserDone)
	expect(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 204)
}

func (s *chatFaultStore) Read(ctx context.Context, f func(*State) error) error {
	if s.readFault.Load() {
		return errors.New("synthetic store read failure")
	}
	return s.Store.Read(ctx, f)
}

func TestChatHistoryTimeoutPollCancellationAndRestart(t *testing.T) {
	store := &chatFaultStore{Store: chatTestStore(t)}
	f := setupChatHistory(t, store)
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	f.bind(t, f.alice, f.base)
	pollCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pollRequest := httptest.NewRequest("POST", chatTestPoll, strings.NewReader("{}")).WithContext(pollCtx)
	for k, v := range f.base.headers() {
		pollRequest.Header.Set(k, v)
	}
	pollDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, pollRequest)
		pollDone <- w
	}()
	f.waitFor(t, func() bool { return f.api.chatRelay.polls[f.base.id] != nil })
	requireEmailError(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 409, "chat_poll_active")
	cancel()
	chatTestResponse(t, pollDone)
	expect(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 204)
	start := time.Now()
	expect(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":1}`), 204)
	if time.Since(start) < 900*time.Millisecond {
		t.Fatal("long poll did not wait for its deadline")
	}

	// Queue near the original heartbeat deadline, then refresh the heartbeat.
	// The operation keeps its original short deadline even while the device is available.
	f.clock.Add(int64(nodeOnlineTTL - 500*time.Millisecond))
	path := chatTestBase + "?assistant=claude"
	browser := f.start(t, "GET", path, f.alice, f.base, "")
	cmd := f.claim(t, f.base)
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	requireEmailError(t, chatTestResponse(t, browser), 504, "chat_device_timeout")
	requireEmailError(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 404, "chat_request_gone")

	browser = f.start(t, "GET", path, f.alice, f.base, "")
	cmd = f.claim(t, f.base)
	store.readFault.Store(true)
	requireEmailError(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 503, "chat_relay_unavailable")
	store.readFault.Store(false)
	restarted := &API{Engine: f.api.Engine, Origin: f.api.Origin, PrivateAccounts: f.api.PrivateAccounts, EmailAuth: f.api.EmailAuth, NodesEnabled: true}
	w := req(restarted.Handler(), "POST", chatTestResult, nil,
		fmt.Sprintf(`{"request_id":%q,"result":{"items":[],"next_cursor":null}}`, cmd.RequestID), f.base.headers())
	requireEmailError(t, w, 404, "chat_request_gone")
	w = req(restarted.Handler(), "GET", chatTestPrimary, f.alice, "", nil)
	expect(t, w, 200)
	if view := unpack[chatPrimaryView](t, w); view.NodeID == nil || *view.NodeID != f.base.id {
		t.Fatal("relay restart lost the persisted binding")
	}
	// The original process still holds its own in-flight request in this fixture.
	f.clock.Add(int64(time.Hour))
	expect(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 401)
	f.api.nodeExecGate.Lock()
	f.api.chatRelay.invalidateNode(f.base.id, chatDeviceUnavailable())
	f.api.nodeExecGate.Unlock()
	requireEmailError(t, chatTestResponse(t, browser), 401, "unauthenticated")
}

func TestChatHistoryExpiryRejectsAClaimedResult(t *testing.T) {
	for _, principal := range []string{"browser session", "node credential"} {
		t.Run(principal, func(t *testing.T) {
			f := setupChatHistory(t, chatTestStore(t))
			expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
			f.bind(t, f.alice, f.base)
			if err := f.api.Engine.Store.Update(context.Background(), func(s *State) error {
				expires := f.now().Add(time.Second)
				if principal == "browser session" {
					key := digest(f.alice.Value)
					session := s.Sessions[key]
					session.Expires = expires
					s.Sessions[key] = session
				} else {
					node := s.Nodes[f.base.id]
					node.ExpiresAt = expires
					s.Nodes[node.ID] = node
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			browser := f.start(t, "GET", chatTestBase+"?assistant=gpt", f.alice, f.base, "")
			cmd := f.claim(t, f.base)
			f.clock.Add(int64(time.Second))
			late := f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`)
			if principal == "browser session" {
				requireEmailError(t, late, 404, "chat_request_gone")
				requireEmailError(t, chatTestResponse(t, browser), 401, "unauthenticated")
			} else {
				requireEmailError(t, late, 401, "node_authentication_required")
				requireEmailError(t, chatTestResponse(t, browser), 503, "chat_device_unavailable")
			}
		})
	}
}

func TestPostgresChatHistoryBindingPersistsWithoutContent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSNFor(t, ctx, "CORE_EMAIL_TEST_DATABASE_URL")
	pg, err := OpenPGStoreMode(ctx, dsn, authModeEmailCookie)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	f := setupChatHistory(t, pg)
	expect(t, f.machine(f.base, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	f.bind(t, f.alice, f.base)
	const marker = "history-boundary-private-canary"
	long := marker + strings.Repeat("界", (24*1024-len(marker))/3)
	long += strings.Repeat("x", 24*1024-len(long))
	mid := strings.Repeat("长", 6000)
	detail := chatTestBase + "/c_example?assistant=gpt"
	appendPath := chatTestBase + "/c_example/messages?assistant=gpt"
	appendBody := func(op string, version int, role, content string) string {
		return fmt.Sprintf(`{"operation_id":%q,"expected_version":%d,"messages":[{"role":%q,"content":%q}]}`, op, version, role, content)
	}
	requireEmailError(t, f.guarded("POST", appendPath, f.alice, appendBody("too_large", 1, "assistant", long+"x"), f.base.id), 400, "invalid_chat_request")
	batch := fmt.Sprintf(`{"operation_id":"append_synthetic","expected_version":1,"messages":[{"role":"user","content":%q},{"role":"assistant","content":%q}]}`, mid, long)
	browser := f.start(t, "POST", appendPath, f.alice, f.base, batch)
	cmd := f.claim(t, f.base)
	if len(cmd.Messages) != 2 || cmd.Messages[0].Content != mid || cmd.Messages[1].Content != long {
		t.Fatal("Core did not forward both full UTF-8 messages to the node")
	}
	expect(t, f.reply(f.base, cmd, `"result":`+chatTestSummary("gpt", 2)), 204)
	expect(t, chatTestResponse(t, browser), 200)
	follow := f.start(t, "POST", appendPath, f.alice, f.base, appendBody("short_followup", 2, "user", chatTestContent))
	short := f.claim(t, f.base)
	if len(short.Messages) != 1 || short.Messages[0].Content != chatTestContent {
		t.Fatal("Core did not forward the short follow-up")
	}
	expect(t, f.reply(f.base, short, `"result":`+chatTestSummary("gpt", 3)), 204)
	expect(t, chatTestResponse(t, follow), 200)
	read := f.start(t, "GET", detail, f.alice, f.base, "")
	readCmd := f.claim(t, f.base)
	page := func(content string) string {
		stamp := f.now().Format(time.RFC3339)
		return `"result":` + strings.TrimSuffix(chatTestSummary("gpt", 3), "}") + fmt.Sprintf(
			`,"messages":[{"id":"mid","role":"user","content":%q,"created_at":%q},{"id":"long","role":"assistant","content":%q,"created_at":%q},{"id":"short","role":"user","content":%q,"created_at":%q}],"next_cursor":null}`,
			mid, stamp, content, stamp, chatTestContent, stamp)
	}
	requireEmailError(t, f.reply(f.base, readCmd, page(long+"x")), 400, "invalid_chat_result")
	expect(t, f.reply(f.base, readCmd, page(long)), 204)
	readBack := chatTestResponse(t, read)
	expect(t, readBack, 200)
	got := unpack[chatHistoryDetailPage](t, readBack)
	if len(got.Messages) != 3 || got.Messages[0].Content != mid || got.Messages[1].Content != long || got.Messages[2].Content != chatTestContent {
		t.Fatal("Core did not return the full node history and follow-up")
	}

	reopened, err := OpenPGStoreMode(ctx, dsn, authModeEmailCookie)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Read(ctx, func(s *State) error {
		if s.ChatPrimaryDevices[cmd.AccountID] != f.base.id || len(s.ChatPrimaryDevices) != 1 ||
			len(s.Chats) != 0 || len(s.Jobs) != 0 || len(s.Runs) != 0 || len(s.Logs) != 0 {
			return errors.New("unexpected persisted chat or work state")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var persisted string
	if err := reopened.pool.QueryRow(ctx, "SELECT row_to_json(d)::text FROM core_chat_primary_devices d").Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(persisted, marker) || strings.Contains(persisted, chatTestTitle) || strings.Contains(persisted, chatTestContent) ||
		strings.Contains(persisted, cmd.RequestID) || strings.Contains(persisted, cmd.OperationID) {
		t.Fatal("binding row contains chat data")
	}
}

func TestPostgresChatHistoryGuardAcrossBrowserSessions(t *testing.T) {
	email := setupEmailAuth(t)
	const aliceAddress = "chat-alice@example.test"
	alice, session := email.login(t, aliceAddress)
	email.advance(emailResend)
	secondBrowser, secondSession := email.login(t, aliceAddress)
	bob, _ := email.login(t, "chat-bob@example.test")
	if alice.Value == secondBrowser.Value || session.Tenant != secondSession.Tenant || secondSession.New {
		t.Fatal("expected independent browser sessions for the same account")
	}
	f := &chatTestFixture{api: email.api, h: email.h, origin: email.origin}
	if err := email.pg.Update(context.Background(), func(s *State) error {
		aliceAccount := s.Registered[s.Sessions[digest(alice.Value)].Username].account
		bobAccount := s.Registered[s.Sessions[digest(bob.Value)].Username].account
		f.base = addChatTestDevice(s, "a", aliceAccount, "windows", "0.1.0", email.now)
		f.cuda = addChatTestDevice(s, "b", aliceAccount, "windows", "0.2.0", email.now)
		f.other = addChatTestDevice(s, "c", bobAccount, "windows", "0.1.0", email.now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []chatTestDevice{f.base, f.cuda, f.other} {
		expect(t, f.machine(d, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	}
	f.bind(t, alice, f.base)
	f.bind(t, bob, f.other)
	confirm := func(cookie *http.Cookie, d chatTestDevice) string {
		t.Helper()
		w := f.browser("GET", chatTestPrimary, cookie, "")
		expect(t, w, 200)
		view := unpack[chatPrimaryView](t, w)
		if w.Header().Get(chatTestGuard) != "required" || view.NodeID == nil || *view.NodeID != d.id || view.Status != "available" {
			t.Fatal("browser could not confirm its available primary device")
		}
		return *view.NodeID
	}
	confirmedA := confirm(alice, f.base)
	listPath := chatTestBase + "?assistant=gpt"
	itemPath := chatTestBase + "/c_example?assistant=gpt"
	listResult := `"result":{"items":[],"next_cursor":null}`
	dispatched := f.start(t, "GET", listPath, alice, f.base, "")
	claimedA := f.claim(t, f.base)
	queued := f.start(t, "GET", itemPath, alice, f.base, "")
	f.bind(t, secondBrowser, f.cuda)
	confirmedB := confirm(secondBrowser, f.cuda)
	for _, pending := range []<-chan *httptest.ResponseRecorder{dispatched, queued} {
		requireEmailError(t, chatTestResponse(t, pending), 409, "chat_primary_changed")
	}
	f.waitFor(t, func() bool { return len(f.api.chatRelay.jobs) == 0 })
	requireEmailError(t, f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 404, "not_found")
	requireEmailError(t, f.reply(f.base, claimedA, listResult), 404, "not_found")
	requireEmailError(t, f.reply(f.cuda, claimedA, listResult), 404, "chat_request_gone")
	requireEmailError(t, f.reply(f.other, claimedA, listResult), 404, "chat_request_gone")

	for _, tc := range []struct {
		operation, method, path, body, result string
		status                                int
	}{
		{chatOpList, "GET", listPath, "", listResult, 200},
		{chatOpGet, "GET", itemPath, "", `"result":` + strings.TrimSuffix(chatTestSummary("gpt", 1), "}") + `,"messages":[],"next_cursor":null}`, 200},
		{chatOpCreate, "POST", listPath, `{"operation_id":"create_1"}`, `"result":` + chatTestSummary("gpt", 1), 201},
		{chatOpAppend, "POST", chatTestBase + "/c_example/messages?assistant=gpt", `{"operation_id":"append_1","expected_version":1,"messages":[{"role":"user","content":"Synthetic offline message"}]}`, `"result":` + chatTestSummary("gpt", 2), 200},
		{chatOpRename, "PATCH", itemPath, fmt.Sprintf(`{"operation_id":"rename_1","expected_version":2,"title":%q}`, chatTestTitle), `"result":` + chatTestSummary("gpt", 3), 200},
		{chatOpDelete, "DELETE", itemPath, `{"operation_id":"delete_1","expected_version":3}`, `"result":{}`, 204},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			requireEmailError(t, f.guarded(tc.method, tc.path, alice, tc.body, confirmedA), 409, "chat_primary_changed")
			expect(t, f.machine(f.cuda, chatTestPoll, `{"wait_seconds":0}`), 204)
			request := f.start(t, tc.method, tc.path, secondBrowser, f.cuda, tc.body)
			cmd := f.claim(t, f.cuda)
			if cmd.Operation != tc.operation || cmd.AccountID != claimedA.AccountID {
				t.Fatal("fresh request did not reach the confirmed device with its original account and operation")
			}
			expect(t, f.reply(f.cuda, cmd, tc.result), 204)
			expect(t, chatTestResponse(t, request), tc.status)
		})
	}
	requireEmailError(t, f.guarded("GET", listPath, bob, "", confirmedB), 409, "chat_primary_changed")
	expect(t, f.machine(f.other, chatTestPoll, `{"wait_seconds":0}`), 204)
	expect(t, f.machine(f.cuda, chatTestPoll, `{"wait_seconds":0}`), 204)
	expect(t, f.browser("DELETE", "/api/session", alice, ""), 204)
	expect(t, f.guarded("GET", listPath, alice, "", confirmedB), 401)
	email.advance(publicRegistrationWindow)
	relogged, reloggedSession := email.login(t, aliceAddress)
	expect(t, f.machine(f.cuda, "/api/node/heartbeat", `{"capabilities":["chat-history-v1"]}`), 200)
	if reloggedSession.New || reloggedSession.Tenant != session.Tenant || confirm(relogged, f.cuda) != confirmedB {
		t.Fatal("sign-in did not recover the existing account binding")
	}
	requireEmailError(t, f.guarded("GET", listPath, relogged, "", confirmedA), 409, "chat_primary_changed")
	next := f.start(t, "GET", listPath, relogged, f.cuda, "")
	expect(t, f.reply(f.cuda, f.claim(t, f.cuda), listResult), 204)
	expect(t, chatTestResponse(t, next), 200)
}
