package core

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/jackc/pgx/v5"
)

func testInferenceKey(at time.Time, n int) string {
	return fmt.Sprintf("mi_%012x%036x", at.UnixMilli(), n)
}

func testInferenceBody(svc, model, key, purpose, consent string, rev int, text string) string {
	return fmt.Sprintf(`{"purpose":%q,"model_service":{"scope":"personal","service_id":%q,"model_id":%q,"revision":%d},"consent":%s,"idempotency_key":%q,"messages":[{"role":"user","content":%q}]}`, purpose, svc, model, rev, consent, key, text)
}

func TestModelInferenceStrictWireAndDefaultOff(t *testing.T) {
	id, model := "ms_"+strings.Repeat("1", 48), "mm_"+strings.Repeat("a", 48)
	key := testInferenceKey(time.Now(), 1)
	good := testInferenceBody(id, model, key, "chat", "true", 1, "synthetic prompt")
	for _, tc := range []struct {
		name, body string
		allowed    bool
	}{
		{"approved", good, true},
		{"wrong scope", strings.Replace(good, `"personal"`, `"platform"`, 1), false},
		{"duplicate outer", strings.Replace(good, `"consent":true`, `"consent":false,"consent":true`, 1), false},
		{"duplicate nested", strings.Replace(good, `"revision":1`, `"revision":2,"revision":1`, 1), false},
		{"duplicate turn", strings.Replace(good, `"role":"user"`, `"role":"system","role":"user"`, 1), false},
		{"unknown nested", strings.Replace(good, `"revision":1`, `"revision":1,"fallback":"local"`, 1), false},
		{"null consent", strings.Replace(good, `"consent":true`, `"consent":null`, 1), false},
		{"string consent", strings.Replace(good, `"consent":true`, `"consent":"true"`, 1), false},
		{"blank text", strings.Replace(good, "synthetic prompt", "  ", 1), false},
		{"UTF8 at bound", strings.Replace(good, "synthetic prompt", strings.Repeat("台", 24576/3), 1), true},
		{"UTF8 over bound", strings.Replace(good, "synthetic prompt", strings.Repeat("台", 24576/3)+"x", 1), false},
		{"unknown replay token", strings.Replace(good, key, "mi_"+strings.Repeat("0", 48), 1), false},
		{"trailing object", good + `{}`, false},
		{"system untrusted", strings.Replace(good, `"role":"user"`, `"role":"system"`, 1), false},
		{"inference test only dedicated route", strings.Replace(good, `"chat"`, `"inference_test"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := httptest.NewRequest("POST", "/api/model-inference", strings.NewReader(tc.body)).Body
			input, err := modelInferenceDecode(httptest.NewRecorder(), body, "", false)
			if (err == nil) != tc.allowed {
				t.Fatalf("valid=%v err=%v", tc.allowed, err)
			}
			if err == nil && (len(input.Messages) != 2 || input.Messages[0].Role != "system" || input.ServiceID != id) {
				t.Fatal("approved content/config was not preserved")
			}
		})
	}
	f := setupGPU(t, nil)
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32)), inference: draftChatMock(func(context.Context, providernet.Endpoint, providernet.ChatRequest) (providernet.ChatResponse, error) {
		t.Fatal("non-PG dispatch reached provider")
		return providernet.ChatResponse{}, nil
	})}
	f.h = f.api.Handler()
	expect(t, req(f.h, "POST", "/api/model-inference", nil, good, f.operator), 503)
	expect(t, req(f.h, "POST", "/api/model-inference", nil, good, nil), 403)
	w := req(f.h, "GET", "/api/model-services", nil, "", f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), `"inference_available":true`) {
		t.Fatal("FileStore advertised inference")
	}
	t.Setenv("CORE_MODEL_SERVICES_ENABLED", "0")
	t.Setenv("CORE_MODEL_SERVICES_TRANSPORT_ENABLED", "0")
	t.Setenv("CORE_MODEL_SERVICES_INFERENCE_ENABLED", "1")
	if _, err := loadModelServicesConfig(f.api.PrivateAccounts, true); err == nil {
		t.Fatal("inference without registry did not fail closed")
	}
}

func TestPostgresModelDispatchAdmissionSingleSendAndReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	p, err := OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { p.Close() }()
	f := setupGPU(t, nil)
	f.api.GPU = nil
	var old *State
	if err = f.store.Read(ctx, func(s *State) error { old = s; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = p.Update(ctx, func(s *State) error { *s = *old; return nil }); err != nil {
		t.Fatal(err)
	}
	f.api.Engine.Store = p
	peer := f.api.PrivateAccounts.users["operator-a"]
	peer.Username = "qa-peer-user"
	f.api.PrivateAccounts.users[peer.Username] = peer
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	const prompt = "synthetic-unique-prompt-not-a-secret"
	const reply = "synthetic-unique-answer-not-a-secret"
	mock := draftChatMock(func(callCtx context.Context, ep providernet.Endpoint, in providernet.ChatRequest) (providernet.ChatResponse, error) {
		if ep.Preset != "openai-compatible" || ep.BaseURL != "https://reviewed.example.net/v1" || ep.APIKey != draftRouterCredential || in.Model != "approved-model" || in.MaxOutputTokens != 600 || len(in.Messages) != 2 || in.Messages[1].Content != prompt {
			return providernet.ChatResponse{}, errors.New("wrong approved scope or input")
		}
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
			case <-callCtx.Done():
				return providernet.ChatResponse{}, callCtx.Err()
			}
			return providernet.ChatResponse{Text: reply, Usage: &providernet.Usage{InputTokens: 11, OutputTokens: 9, TotalTokens: 20}}, nil
		case 2:
			return providernet.ChatResponse{}, errors.New("upstream mock sensitive fragment: " + ep.APIKey)
		default:
			return providernet.ChatResponse{Text: reply, Usage: &providernet.Usage{InputTokens: 50, OutputTokens: 700, TotalTokens: 750}}, nil
		}
	})
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32)), inference: mock, platformOwner: "operator-a"}
	f.h = f.api.Handler()
	login := func(user string) map[string]string {
		w := req(f.h, "POST", "/api/session", nil, `{"username":"`+user+`","password":"test-private-password"}`, map[string]string{"Origin": gpuTestOrigin})
		expect(t, w, 200)
		return map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + unpack[struct {
			Token string `json:"session_token"`
		}](t, w).Token}
	}
	peerHeaders := login(peer.Username)
	create := func(headers map[string]string, base string) (string, string) {
		w := req(f.h, "POST", base, nil, `{"name":"Synthetic model service","provider_kind":"openai-compatible","base_url":"https://reviewed.example.net/v1","api_key":"`+draftRouterCredential+`"}`, headers)
		expect(t, w, 201)
		svc := unpack[modelServiceProjection](t, w).ID
		w = req(f.h, "POST", base+"/"+svc+"/models", nil, `{"revision":1,"name":"Fixture","model":"approved-model"}`, headers)
		expect(t, w, 201)
		return svc, unpack[modelServiceProjection](t, w).Models[0].ID
	}
	const path = "/api/model-inference"
	const services = "/api/model-services"
	svc, model := create(f.operator, services)
	peerSvc, peerModel := create(peerHeaders, services)
	svcPath := services + "/" + svc
	plat, platModel := create(f.operator, "/api/platform/model-services")
	at := f.api.Engine.now()
	key := testInferenceKey(at, 1)
	body := func(key, purpose, consent string, rev int) string {
		return testInferenceBody(svc, model, key, purpose, consent, rev, prompt)
	}
	w := req(f.h, "GET", services, nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"inference_available":true`) || !strings.Contains(w.Body.String(), `"transport_available":false`) {
		t.Fatal("independent flags not projected")
	}
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "false", 2), f.operator), 400)
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "true", 1), f.operator), 409)
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "true", 2), peerHeaders), 404)
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "true", 2), f.other), 404)
	expect(t, req(f.h, "POST", path, nil, testInferenceBody(plat, platModel, key, "chat", "true", 2, prompt), f.operator), 404)
	expect(t, req(f.h, "POST", svcPath+"/connection", nil, `{"revision":2,"consent":true}`, f.operator), 503)
	if calls.Load() != 0 {
		t.Fatal("rejected request reached provider")
	}
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() { finished <- req(f.h, "POST", path, nil, body(key, "chat", "true", 2), f.operator) }()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("admission never reached mock")
	}
	w = req(f.h, "GET", path+"/"+key, nil, "", f.operator)
	expect(t, w, 200)
	if unpack[modelDispatchStatus](t, w).Status != "pending" {
		t.Fatal("no committed admission before network I/O")
	}
	expect(t, req(f.h, "GET", path+"/"+key, nil, "", peerHeaders), 404)
	expect(t, req(f.h, "GET", path+"/"+key, nil, "", f.other), 404)
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "true", 2), f.operator), 409)
	expect(t, req(f.h, "POST", path, nil, body(testInferenceKey(at, 20), "copy", "true", 2), f.operator), 429)
	close(release)
	select {
	case w = <-finished:
	case <-time.After(4 * time.Second):
		t.Fatal("response did not settle")
	}
	expect(t, w, 200)
	out := unpack[modelInferenceOutput](t, w)
	if out.Text != reply || out.Usage == nil || out.Usage.TotalTokens != 20 || out.WalletPointsCharged == nil || *out.WalletPointsCharged != 0 {
		t.Fatal("unexpected known usage")
	}

	ambiguous := testInferenceKey(at, 2)
	w = req(f.h, "POST", svcPath+"/test", nil, fmt.Sprintf(`{"model_id":%q,"revision":2,"consent":true,"idempotency_key":%q,"text":%q}`, model, ambiguous, prompt), f.operator)
	expect(t, w, 502)
	if strings.Contains(w.Body.String(), draftRouterCredential) || strings.Contains(w.Body.String(), "sensitive fragment") {
		t.Fatal("upstream error was exposed")
	}
	// Insert a valid admission and never finish it, modeling a process dying
	// after admission commit but before it could report upstream outcome.
	var abandonedPlan modelInferencePlan
	ghost := testInferenceKey(at, 3)
	if err = p.modelDispatchTx(ctx, true, func(tx pgx.Tx, s *State) error {
		sel := modelInferenceSelection{Scope: s.ModelServices[svc].Scope, ServiceID: svc, ModelID: model, ReviewedRevision: 2}
		var err error
		abandonedPlan, _, err = readModelInferencePlan(s, sel, modelInferenceLiveText)
		if err != nil {
			return err
		}
		return p.insertModelDispatch(ctx, tx, abandonedPlan, ghost, at.Truncate(time.Millisecond), at)
	}); err != nil {
		t.Fatal(err)
	}
	p.Close()
	p, err = OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	f.api.Engine.Store = p
	f.api.Engine.Now = func() time.Time { return at.Add(modelDispatchPending + time.Second) }
	for _, tc := range []struct{ key, status string }{{key, "confirmed"}, {ambiguous, "unknown"}, {ghost, "unknown"}} {
		w = req(f.h, "GET", path+"/"+tc.key, nil, "", f.operator)
		expect(t, w, 200)
		if unpack[modelDispatchStatus](t, w).Status != tc.status || strings.Contains(w.Body.String(), reply) {
			t.Fatal("receipt did not survive reopen or stored generated text")
		}
		expect(t, req(f.h, "POST", path, nil, body(tc.key, "copy", "true", 2), f.operator), 409)
	}
	if calls.Load() != 2 {
		t.Fatal("ambiguous/finalized attempt was replayed")
	}
	// An unrelated account (same historical tenant) uses a separate scope.
	w = req(f.h, "POST", path, nil, testInferenceBody(peerSvc, peerModel, key, "copy", "true", 2, prompt), peerHeaders)
	expect(t, w, 200)
	if unpack[modelInferenceOutput](t, w).Usage != nil {
		t.Fatal("false provider usage was reported")
	}
	w = req(f.h, "GET", svcPath+"/usage", nil, "", f.operator)
	expect(t, w, 200)
	u := unpack[struct {
		Items []modelDispatchHistoryItem `json:"items"`
	}](t, w)
	if len(u.Items) != 1 || u.Items[0].Purpose != modelInferenceChat || u.Items[0].Source != "provider_reported" || u.Items[0].TotalTokens != 20 || u.Items[0].WalletPointsCharged != 0 {
		t.Fatalf("unexpected usage: %+v", u)
	}
	expect(t, req(f.h, "GET", svcPath+"/usage", nil, "", peerHeaders), 404)
	expect(t, req(f.h, "DELETE", "/api/session", nil, "", f.operator), 204)
	expect(t, req(f.h, "POST", path, nil, body(testInferenceKey(at, 21), "chat", "true", 2), f.operator), 401)
	if calls.Load() != 3 {
		t.Fatal("logged-out caller could dispatch")
	}
	if err = p.Read(ctx, func(s *State) error {
		if len(s.Ledger) != len(old.Ledger) || len(s.Chats) != len(old.Chats) || len(s.Runs) != len(old.Runs) {
			return errors.New("wallet, chat or run changed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var data string
	if err = p.pool.QueryRow(ctx, `SELECT coalesce(string_agg(r::text,' '),'') FROM core_model_dispatches r`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{key, ambiguous, ghost, reply, prompt, draftRouterCredential, f.operator["Authorization"]} {
		if strings.Contains(data, marker) {
			t.Fatal("private fixture marker persisted in dispatch table")
		}
	}
	f.api.Engine.Now = func() time.Time { return at.Add(31 * 24 * time.Hour) }
	f.operator = login("operator-a")
	expect(t, req(f.h, "GET", path+"/"+key, nil, "", f.operator), 404)
	w = req(f.h, "POST", path, nil, body(testInferenceKey(f.api.Engine.now(), 25), "livetalking_text", "true", 2), f.operator)
	expect(t, w, 200)
	var count int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM core_model_dispatches WHERE key_digest=$1`, digest(key)).Scan(&count); err != nil || count != 0 {
		t.Fatal("bounded pruning did not erase expired receipts")
	}
	expect(t, req(f.h, "POST", path, nil, body(key, "chat", "true", 2), f.operator), 400)
	if calls.Load() != 4 {
		t.Fatal("expired key triggered a replay")
	}
}
