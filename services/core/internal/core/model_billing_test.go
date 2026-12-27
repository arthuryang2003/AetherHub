package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/pressly/goose/v3"
)

func TestPostgresPlatformBillingWalletAuthorizationAndRecovery(t *testing.T) {
	f := setupEmailAuth(t)
	ctx := context.Background()
	owner := f.api.PrivateAccounts.users["operator-a"]
	f.api.EmailAuth.operatorUsername = owner.Username
	if err := f.pg.provisionEmailOperator(ctx, "billing-owner@example.test", owner, f.now); err != nil {
		t.Fatal(err)
	}
	admin, _ := f.login(t, "billing-owner@example.test")
	alex, alexAccount := f.login(t, "billing-alex@example.test")
	bea, _ := f.login(t, "billing-bea@example.test")
	if alexAccount.Balance != 30 {
		t.Fatal("isolated registration grant changed")
	}
	const personal = "/api/model-services"
	const platform = "/api/platform/model-services"
	const catalog = "/api/platform/model-catalog"
	const inference = "/api/model-inference"
	const key = "synthetic-billing-test-key"
	const reply = "fixture answer"
	started := make(chan struct{})
	unblock := make(chan struct{})
	decoded := make(chan struct{})
	var calls atomic.Int32
	f.api.ModelServices = &modelServicesConfig{
		cipher: registryCipher(t, strings.Repeat("ab", 32)), platformOwner: owner.Username,
		platformBilling: true, reviewTTL: time.Minute,
		inference: draftChatMock(func(callCtx context.Context, ep providernet.Endpoint, in providernet.ChatRequest) (providernet.ChatResponse, error) {
			calls.Add(1)
			if ep.APIKey != key || (ep.Preset != "openai" && ep.Preset != "hops" && ep.Preset != "gemini") {
				t.Error("fixture received wrong model channel or credential")
				return providernet.ChatResponse{}, errors.New("invalid fixture target")
			}
			result := providernet.ChatResponse{Text: reply, Usage: &providernet.Usage{InputTokens: 200, OutputTokens: 50, TotalTokens: 250}}
			switch in.Messages[len(in.Messages)-1].Content {
			case "snapshot":
				close(started)
				select {
				case <-unblock:
				case <-callCtx.Done():
					return providernet.ChatResponse{}, callCtx.Err()
				}
				result.Usage = &providernet.Usage{InputTokens: 2000, OutputTokens: 1000, TotalTokens: 3000}
			case "missing-usage":
				result.Usage = nil
			case "bad-usage":
				result.Usage.TotalTokens++
			case "over-budget":
				result.Usage = &providernet.Usage{InputTokens: 30_000, OutputTokens: 50, TotalTokens: 30_050}
			case "gemini-combined-over-cap":
				if !in.PlatformBilling || in.MaxOutputTokens != modelShortOutputTokens {
					t.Error("Gemini platform request did not carry its budget cap")
				}
				// 590 candidate tokens plus 11 thoughts, normalized by the adapter.
				result.Usage = &providernet.Usage{InputTokens: 200, OutputTokens: 601, TotalTokens: 801}
			case "complete-on-disconnect":
				// The full reply is decoded before cancellation, but the handler
				// only gets it back after the browser context has been canceled.
				close(decoded)
				<-callCtx.Done()
			case "timeout":
				return providernet.ChatResponse{}, context.DeadlineExceeded
			case "rejected":
				return providernet.ChatResponse{}, &providernet.Error{Code: "provider_rejected"}
			}
			return result, nil
		}),
	}
	f.h = f.api.Handler()
	call := func(method, path string, cookie *http.Cookie, data any) *httptest.ResponseRecorder {
		var body string
		if data != nil {
			body = gpuTestJSON(t, data)
		}
		return req(f.h, method, path, cookie, body, f.origin)
	}
	create := func(path, preset, remote string, cookie *http.Cookie) modelServiceProjection {
		t.Helper()
		w := call("POST", path, cookie, ginMap("name", "Fixture", "provider_kind", preset, "api_key", key))
		expect(t, w, 201)
		rec := unpack[modelServiceProjection](t, w)
		w = call("POST", path+"/"+rec.ID+"/models", cookie, ginMap("revision", 1, "name", "Fixture Chat", "model", remote))
		expect(t, w, 201)
		return unpack[modelServiceProjection](t, w)
	}
	wallet := func(cookie *http.Cookie, balance, available int64) walletView {
		t.Helper()
		w := call("GET", "/api/wallet", cookie, nil)
		expect(t, w, 200)
		got := unpack[walletView](t, w)
		if got.Precision.Balance != balance || got.Precision.Available != available || got.Precision.Held != balance-available ||
			got.Precision.Scale != 100 || got.BalancePoints != balance/100 || got.AvailablePoints != available/100 {
			t.Fatalf("wallet has %+v, want balance %d and available %d minor", got.Precision, balance, available)
		}
		w = call("GET", "/api/session", cookie, nil)
		expect(t, w, 200)
		session := unpack[struct{ Precision walletPrecision }](t, w)
		if session.Precision != got.Precision {
			t.Fatalf("session and wallet precision differ: %+v / %+v", session, got.Precision)
		}
		return got
	}
	configure := func(path string, revision, input, output, requests int) *httptest.ResponseRecorder {
		return call("PUT", path, admin, ginMap("revision", revision, "input_minor_per_1k", input,
			"output_minor_per_1k", output, "daily_request_limit", requests, "daily_budget_minor", 2000))
	}
	item := func(rec modelServiceProjection, rev int) map[string]any {
		return ginMap("scope", rec.Scope, "service_id", rec.ID, "model_id", rec.Models[0].ID, "revision", rev)
	}
	authorize := func(cookie *http.Cookie, selection map[string]any, version, cap int) string {
		t.Helper()
		w := call("POST", inference+"/authorizations", cookie, ginMap("model_service", selection, "conversation_id", "test-conversation",
			"consent", true, "price_version", version, "max_charge_minor", cap))
		expect(t, w, 201)
		return unpack[struct{ ID string }](t, w).ID
	}
	attempt := func(n int, ref map[string]any, purpose, text, auth string, price, cap int) map[string]any {
		body := ginMap("purpose", purpose, "model_service", ref, "conversation_id", "test-conversation", "consent", true,
			"idempotency_key", testInferenceKey(f.now, n), "messages", []providernet.Message{{Role: "user", Content: text}})
		if auth != "" {
			body["authorization"] = ginMap("id", auth, "price_version", price, "max_charge_minor", cap)
		}
		return body
	}
	receipt := func(cookie *http.Cookie, request map[string]any, state, billing string, held int64, charge *int64) *modelBillingReceipt {
		t.Helper()
		w := call("GET", inference+"/"+request["idempotency_key"].(string), cookie, nil)
		expect(t, w, 200)
		out := unpack[modelDispatchStatus](t, w)
		got := out.Billing
		if out.Status != state || got == nil || got.Status != billing || got.Held != held ||
			(got.Charged == nil) != (charge == nil) || (charge != nil && *got.Charged != *charge) ||
			(out.Usage != nil) != (billing == "settled") || out.WalletPointsCharged != nil || strings.Contains(w.Body.String(), reply) {
			t.Fatalf("incorrect billing receipt %+v, state %s", got, out.Status)
		}
		return got
	}

	p := create(platform, "openai", "fixture-chat", admin)
	q := create(platform, "openai", "fixture-chat", admin)
	platPrice := func(rec modelServiceProjection) string {
		return platform + "/" + rec.ID + "/models/" + rec.Models[0].ID + "/pricing"
	}
	if body := call("GET", catalog, alex, nil).Body.String(); !strings.Contains(body, `"available":false`) {
		t.Fatal("unpriced platform models advertised")
	}
	expect(t, call("GET", catalog, nil, nil), 401)
	expect(t, call("GET", platform, alex, nil), 404)
	expect(t, call("PUT", platPrice(p), alex, ginMap("revision", 2)), 404)
	expect(t, configure(platPrice(p), 2, 100, 300, 1), 200)
	expect(t, configure(platPrice(q), 2, 100, 300, 20), 200)
	w := call("GET", catalog, alex, nil)
	expect(t, w, 200)
	if data := w.Body.String(); strings.Contains(data, key) || strings.Contains(data, "credential_configured") ||
		!strings.Contains(data, `"price_version":1`) || !strings.Contains(data, `"available":true`) {
		t.Fatal("invalid public catalog projection")
	}
	w = call("GET", platform+"/"+p.ID, admin, nil)
	expect(t, w, 200)
	detail := unpack[modelServiceProjection](t, w)
	if detail.Models[0].Pricing == nil || detail.Models[0].Pricing.Version != 1 {
		t.Fatal("pricing missing in administrator registry")
	}
	f.api.ModelServices.platformBilling = false
	if body := call("GET", catalog, alex, nil).Body.String(); !strings.Contains(body, `"available":false`) {
		t.Fatal("catalog ignored disabled billing")
	}
	f.api.ModelServices.platformBilling = true

	ref := item(p, 3)
	a := authorize(alex, ref, 1, 600)
	b := authorize(bea, ref, 1, 600)
	if a == b || !nodeOpaque(a, "ma_") {
		t.Fatal("invalid authorization ID")
	}
	reqA := attempt(1, ref, "chat", "snapshot", a, 1, 600)
	requireEmailError(t, call("POST", inference, bea, reqA), 403, "model_authorization_required")
	requireEmailError(t, call("POST", inference, alex, attempt(2, ref, "chat", "missing-auth", "", 1, 600)), 403, "model_authorization_required")
	altered := attempt(2, ref, "chat", "different-context", a, 1, 600)
	altered["conversation_id"] = "different-conversation"
	requireEmailError(t, call("POST", inference, alex, altered), 403, "model_authorization_required")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- call("POST", inference, alex, reqA) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("paid dispatch never reached isolated provider")
	}
	wallet(alex, 3000, 2400)
	wallet(bea, 3000, 3000)
	receipt(alex, reqA, "pending", "pending", 600, nil)
	expect(t, call("GET", inference+"/"+reqA["idempotency_key"].(string), bea, nil), 404)
	requireEmailError(t, call("POST", inference, alex, reqA), 409, "model_dispatch_used")
	changed := attempt(1, ref, "chat", "different-body", a, 1, 600)
	requireEmailError(t, call("POST", inference, alex, changed), 409, "idempotency_conflict")
	requireEmailError(t, call("POST", inference, alex, attempt(2, ref, "chat", "another-active", a, 1, 600)), 429, "model_dispatch_limited")
	expect(t, configure(platPrice(p), 3, 200, 600, 1), 200)
	close(unblock)
	select {
	case w = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("paid completion did not return")
	}
	expect(t, w, 200)
	first := unpack[modelInferenceOutput](t, w)
	if first.Billing == nil || first.Billing.Version != 1 || first.Billing.Charged == nil || *first.Billing.Charged != 500 || first.WalletPointsCharged != nil {
		t.Fatalf("in-flight price snapshot changed: %+v", first.Billing)
	}
	wallet(alex, 2500, 2500)
	charge500 := int64(500)
	receipt(alex, reqA, "confirmed", "settled", 0, &charge500)
	requireEmailError(t, call("POST", inference, bea, attempt(3, ref, "copy", "stale", b, 1, 600)), 409, "model_revision_conflict")
	refNew := item(p, 4)
	w = call("POST", inference+"/authorizations", alex, ginMap("model_service", refNew, "consent", true,
		"conversation_id", "test-conversation", "price_version", 1, "max_charge_minor", 600))
	requireEmailError(t, w, 409, "model_price_version_conflict")
	authNew := authorize(alex, refNew, 2, 600)
	requireEmailError(t, call("POST", inference, alex, attempt(4, refNew, "chat", "request-limit", authNew, 2, 600)), 429, "model_quota_exceeded")

	qRef := item(q, 3)
	authQuarter := authorize(bea, qRef, 1, 600)
	request35 := attempt(5, qRef, "copy", "fractional", authQuarter, 1, 600)
	expect(t, call("POST", inference, bea, request35), 200)
	charge35 := int64(35)
	receipt(bea, request35, "confirmed", "settled", 0, &charge35)
	view := wallet(bea, 2965, 2965)
	if len(view.ItemsMinor) != 4 || view.ItemsMinor[1].Type != "charge" || view.ItemsMinor[1].Amount != 35 ||
		len(view.Items) != 2 || view.Items[1].AmountPoints != 30 {
		t.Fatalf("legacy / exact ledgers disagree: %+v / %+v", view.Items, view.ItemsMinor)
	}
	large := authorize(bea, qRef, 1, 3000)
	requireEmailError(t, call("POST", inference, bea, attempt(6, qRef, "chat", "cannot-afford", large, 1, 3000)), 409, "insufficient_balance")
	tiny := authorize(bea, qRef, 1, 1)
	requireEmailError(t, call("POST", inference, bea, attempt(7, qRef, "chat", "too-small", tiny, 1, 1)), 409, "model_budget_too_low")
	if calls.Load() != 2 {
		t.Fatal("rejected requests reached the provider")
	}

	// A provider timeout, contradictory usage and a charge above the
	// reservation must never turn into estimated charges or eligible retries.
	var pending []map[string]any
	for i, text := range []string{"timeout", "missing-usage", "bad-usage"} {
		payload := attempt(10+i, qRef, "livetalking_text", text, authQuarter, 1, 600)
		requireEmailError(t, call("POST", inference, bea, payload), 502, "model_inference_outcome_unknown")
		receipt(bea, payload, "unknown", "pending_review", 600, nil)
		pending = append(pending, payload)
	}
	requireEmailError(t, call("POST", inference, bea, attempt(13, qRef, "chat", "daily-held", authQuarter, 1, 600)), 429, "model_quota_exceeded")
	f.advance(modelDispatchPending + time.Minute + time.Second)
	f.pg.Close()
	f.pg = f.open()
	f.api.Engine.Store = f.pg
	if n, err := f.pg.releaseExpiredModelBilling(ctx, f.now); err != nil || n != 3 {
		t.Fatalf("expiry after restart released %d: %v", n, err)
	}
	if n, err := f.pg.releaseExpiredModelBilling(ctx, f.now); err != nil || n != 0 {
		t.Fatalf("expiry returned a second release: %d %v", n, err)
	}
	zero := int64(0)
	for _, payload := range pending {
		receipt(bea, payload, "unknown", "released", 0, &zero)
		requireEmailError(t, call("POST", inference, bea, payload), 409, "model_dispatch_used")
	}
	wallet(bea, 2965, 2965)
	above := attempt(14, qRef, "copy", "over-budget", authQuarter, 1, 600)
	requireEmailError(t, call("POST", inference, bea, above), 502, "model_inference_outcome_unknown")
	receipt(bea, above, "unknown", "pending_review", 600, nil)
	rejected := attempt(15, qRef, "copy", "rejected", authQuarter, 1, 600)
	requireEmailError(t, call("POST", inference, bea, rejected), 502, "model_connection_failed")
	receipt(bea, rejected, "unknown", "released", 0, &zero)
	wallet(bea, 2965, 2365)

	mine := create(personal, "hops", "fixture-chat", admin)
	wallet(admin, 0, 0)
	w = call("POST", inference, admin, attempt(16, item(mine, 2), "copy", "BYOK works", "", 0, 0))
	expect(t, w, 200)
	byok := unpack[modelInferenceOutput](t, w)
	if byok.Billing != nil || byok.WalletPointsCharged == nil || *byok.WalletPointsCharged != 0 || len(wallet(admin, 0, 0).ItemsMinor) != 0 {
		t.Fatal("personal inference accessed the wallet flow")
	}

	unsupported := create(platform, "gemini", "gemini-2.5-pro", admin)
	gemini := create(platform, "gemini", "gemini-2.5-flash-lite", admin)
	expect(t, configure(platPrice(unsupported), 2, 100, 300, 10), 200)
	expect(t, configure(platPrice(gemini), 2, 100, 300, 10), 200)
	listing := call("GET", catalog, alex, nil).Body.String()
	if strings.Contains(listing, unsupported.ID) || !strings.Contains(listing, gemini.ID) {
		t.Fatal("catalog did not filter unbounded paid Gemini models")
	}
	before := calls.Load()
	requireEmailError(t, call("POST", inference+"/authorizations", alex, ginMap("model_service", item(unsupported, 3),
		"conversation_id", "test-conversation", "consent", true, "price_version", 1, "max_charge_minor", 600)), 503, "platform_model_unavailable")
	if calls.Load() != before {
		t.Fatal("unsupported paid configuration contacted provider")
	}
	personalGemini := create(personal, "gemini", "gemini-2.5-pro", admin)
	expect(t, call("POST", inference, admin, attempt(17, item(personalGemini, 2), "copy", "personal-gemini", "", 0, 0)), 200)
	geminiRef := item(gemini, 3)
	geminiAuth := authorize(alex, geminiRef, 1, 600)
	for i, prompt := range []string{"gemini-combined-over-cap", "missing-usage"} {
		payload := attempt(20+i, geminiRef, "copy", prompt, geminiAuth, 1, 600)
		requireEmailError(t, call("POST", inference, alex, payload), 502, "model_inference_outcome_unknown")
		receipt(alex, payload, "unknown", "pending_review", 600, nil)
		requireEmailError(t, call("POST", inference, alex, payload), 409, "model_dispatch_used")
	}
	geminiOK := attempt(22, geminiRef, "copy", "gemini-normal", geminiAuth, 1, 600)
	expect(t, call("POST", inference, alex, geminiOK), 200)
	receipt(alex, geminiOK, "confirmed", "settled", 0, &charge35)
	wallet(alex, 2465, 1265)

	disconnectedAuth := authorize(alex, qRef, 1, 600)
	disconnected := attempt(23, qRef, "copy", "complete-on-disconnect", disconnectedAuth, 1, 600)
	requestCtx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	r := httptest.NewRequest("POST", inference, strings.NewReader(gpuTestJSON(t, disconnected))).WithContext(requestCtx)
	r.Header.Set("Origin", f.origin["Origin"])
	r.AddCookie(alex)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		done <- w
	}()
	select {
	case <-decoded:
		disconnect()
	case <-time.After(5 * time.Second):
		t.Fatal("isolated reply was not decoded")
	}
	select {
	case w = <-done:
		requireEmailError(t, w, 502, "model_inference_outcome_unknown")
		if strings.Contains(w.Body.String(), reply) {
			t.Fatal("disconnected browser received reply text")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnected request did not finalize")
	}
	receipt(alex, disconnected, "confirmed", "settled", 0, &charge35)
	requireEmailError(t, call("POST", inference, alex, disconnected), 409, "model_dispatch_used")
	wallet(alex, 2430, 1230)
	t.Log("HTTP and PostgreSQL: 3000→2500 and 3000→2965 minor; freeze, exact charge, release, expiry and account isolation verified")
}

func ginMap(fields ...any) map[string]any {
	result := make(map[string]any, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		result[fields[i].(string)] = fields[i+1]
	}
	return result
}

func TestPostgresModelBillingMigrationKeepsWholeLedger(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrations, err := goose.NewProvider(goose.DialectPostgres, db, migrationFiles())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = migrations.UpTo(ctx, 13); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO core_namespaces(namespace) VALUES ('private');
		INSERT INTO core_ledger_entries(namespace,tenant_id,run_id,kind,amount,occurred_at,submicro_ns,details)
		VALUES ('private','existing','grant','credit',30,now(),412,'{}'),
		       ('private','existing','run','freeze',8,now(),413,'{}'),
		       ('private','existing','run','charge',5,now(),414,'{}'),
		       ('private','existing','run','release',3,now(),415,'{}')`); err != nil {
		t.Fatal(err)
	}
	pg, err := OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if err := pg.Read(ctx, func(s *State) error {
		view := walletSnapshot(s, "existing", "", 10, false)
		if view.Precision.Balance != 2500 || view.Precision.Available != 2500 || len(view.ItemsMinor) != 4 || view.ItemsMinor[3].Amount != 3000 ||
			len(s.Ledger) != 4 || s.Ledger[0].Minor != 0 || s.Ledger[0].At.Nanosecond()%1000 != 412 {
			return fmt.Errorf("whole-point migration was not lossless: %+v", view)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Down(ctx); err == nil {
		t.Fatal("destructive billing downgrade was allowed")
	}
	var migrated int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM core_ledger_entries WHERE amount_minor IS NULL`).Scan(&migrated); err != nil || migrated != 4 {
		t.Fatalf("rollback refusal altered old entries: %d %v", migrated, err)
	}
}
