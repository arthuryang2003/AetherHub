package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestChatLegacyCookieConversationWithoutPrimaryDevice(t *testing.T) {
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	h := (&API{Engine: f.engine, PrivateAccounts: accounts, Origin: emailTestOrigin}).Handler()
	w := req(h, "POST", "/api/session", nil, `{"username":"operator-a","password":"test-private-password"}`, nil)
	expect(t, w, 200)
	cookie := emailTestCookie(t, w)
	w = req(h, "POST", chatTestBase, cookie, `{"title":"Synthetic legacy conversation"}`, nil)
	expect(t, w, 201)
	id := unpack[chatDetail](t, w).ID
	expect(t, req(h, "GET", chatTestBase+"/"+id, cookie, "", map[string]string{chatTestGuard: "ignored"}), 200)
	expect(t, req(h, "GET", chatTestPrimary, cookie, "", nil), 404)
}

type conversationAdapter struct {
	calls     int
	histories [][]ChatMessage
	fail      error
}

func (p *conversationAdapter) Complete(context.Context, string, Config) (HopsCompletion, error) {
	return HopsCompletion{}, errors.New("chat leaked to copywriter method")
}
func (p *conversationAdapter) CompleteChat(_ context.Context, id string, history []ChatMessage) (ModelCompletion, error) {
	p.calls++
	p.histories = append(p.histories, append([]ChatMessage{}, history...))
	if p.fail != nil {
		return ModelCompletion{}, p.fail
	}
	return ModelCompletion{RunResult: RunResult{Source: "hopsapi", Text: "Fixture answer"}, ProviderID: "test-" + id, PromptTokens: 100, CompletionTokens: 20}, nil
}
func chatTest(t *testing.T, adapter *conversationAdapter, limit int) (*gpuFixture, string, map[string]string) {
	f := setupGPU(t, nil)
	f.engine.Hops, f.engine.HopsModel, f.engine.HopsDailyLimit = adapter, "fixture-model", limit
	f.engine.publicModelMode = true
	f.engine.hopsAccess = modelAccess{owner: "operator-a", notBefore: f.at, armed: true}
	// Model authorization and conversation privacy also apply to a second user
	// sharing the same tenant and available points.
	sibling := f.api.PrivateAccounts.users["operator-a"]
	sibling.Username = "sibling-a"
	f.api.PrivateAccounts.users[sibling.Username] = sibling
	w := req(f.h, "POST", "/api/session", nil, `{"username":"sibling-a","password":"test-private-password"}`, map[string]string{"Origin": gpuTestOrigin})
	expect(t, w, 200)
	token := unpack[struct {
		Token string `json:"session_token"`
	}](t, w).Token
	h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": "create-1"}
	w = req(f.h, "POST", "/api/chat/conversations", nil, `{}`, h)
	expect(t, w, 201)
	id := unpack[chatDetail](t, w).ID
	w = req(f.h, "POST", "/api/chat/conversations", nil, `{}`, h)
	expect(t, w, 200)
	if unpack[chatDetail](t, w).ID != id {
		t.Fatal("conversation idempotency changed resource")
	}
	other := map[string]string{"Authorization": "Bearer " + token, "Origin": gpuTestOrigin, "Idempotency-Key": "same-tenant-sibling"}
	return f, id, other
}
func TestChatConversationContextOwnershipAndDeletion(t *testing.T) {
	p := new(conversationAdapter)
	f, id, sibling := chatTest(t, p, 2)
	path := "/api/chat/conversations/" + id
	w := req(f.h, "GET", "/api/chat/conversations", nil, "", sibling)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("same tenant can list private chat")
	}
	for _, m := range []string{"GET", "DELETE"} {
		expect(t, req(f.h, m, path, nil, "", sibling), 404)
		expect(t, req(f.h, m, path, nil, "", f.other), 404)
	}
	send := func(text, key string, status int) runView {
		t.Helper()
		h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": key}
		w := req(f.h, "POST", path+"/messages", nil, gpuTestJSON(t, map[string]string{"text": text, "provider": "hopsapi"}), h)
		expect(t, w, status)
		if status >= 400 {
			return runView{}
		}
		return unpack[struct {
			Run runView `json:"run"`
		}](t, w).Run
	}
	first := send("What is the blue mug?", "send-one", 201)
	if retry := send("What is the blue mug?", "send-one", 200); retry.ID != first.ID {
		t.Fatal("send replay queued twice")
	}
	send("Changed payload", "send-one", 409)
	send("Early follow-up", "early", 409)
	for _, route := range []string{"", "/events", "/logs", "/stop"} {
		method := "GET"
		if route == "/stop" {
			method = "POST"
		}
		expect(t, req(f.h, method, "/api/runs/"+first.ID+route, nil, "", sibling), 404)
	}
	step(t, f.fixture)
	second := send("And what color was it?", "send-two", 201)
	step(t, f.fixture)
	if p.calls != 2 || len(p.histories[1]) != 3 || p.histories[1][0].Content != "What is the blue mug?" || p.histories[1][1] != (ChatMessage{Role: "assistant", Content: "Fixture answer"}) || p.histories[1][2].Role != "user" {
		t.Fatalf("history was not forwarded in role order: %+v", p.histories)
	}
	w = req(f.h, "GET", path, nil, "", f.operator)
	expect(t, w, 200)
	if v := unpack[chatDetail](t, w); len(v.Messages) != 4 || v.Messages[0].Status != succeeded || v.Messages[1].Role != "assistant" {
		t.Fatal("stored messages were not projected correctly")
	}
	expect(t, req(f.h, "DELETE", path, nil, "", f.operator), 204)
	expect(t, req(f.h, "GET", path, nil, "", f.operator), 404)
	expect(t, req(f.h, "GET", "/api/runs/"+second.ID, nil, "", f.operator), 404)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Chats) != 0 || s.Runs[first.ID].Result != nil || s.Runs[second.ID].Result != nil || modelQuota(s, "hopsapi", f.at, false) != 2 {
			t.Fatal("deletion damaged quota or preserved user content")
		}
		if total, available := s.balance("private-a"); total != 1220 || available != 1220 {
			t.Fatalf("expected two seven-point settlements, got %d/%d", total, available)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestChatDeletionOfAmbiguousTurnDoesNotEraseDispatchOrRetry(t *testing.T) {
	p := &conversationAdapter{fail: errors.New("unknown outcome")}
	f, id, _ := chatTest(t, p, 1)
	path := "/api/chat/conversations/" + id
	h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": "ambiguous"}
	w := req(f.h, "POST", path+"/messages", nil, `{"text":"One uncertain test","provider":"hopsapi"}`, h)
	expect(t, w, 201)
	r := unpack[struct {
		Run runView `json:"run"`
	}](t, w).Run
	step(t, f.fixture)
	w = req(f.h, "GET", "/api/runs/"+r.ID, nil, "", f.operator)
	expect(t, w, 200)
	if unpack[runView](t, w).Status != reconciling {
		t.Fatal("ambiguous call reported success or failure")
	}
	expect(t, req(f.h, "DELETE", path, nil, "", f.operator), 204)
	f.at = f.at.Add(time.Minute)
	step(t, f.fixture)
	if p.calls != 1 {
		t.Fatal("ambiguous call retried after deletion")
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		v := s.Runs[r.ID]
		if v.Status != reconciling || v.held() != 7 || modelQuota(s, "hopsapi", f.at, false) != 1 {
			t.Fatal("deletion erased open accounting")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
