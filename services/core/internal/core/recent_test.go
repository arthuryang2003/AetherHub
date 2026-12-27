package core

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const recentTestPath = "/api/recent"

func pairEmailTestDevice(t *testing.T, h http.Handler, owner *http.Cookie) chatTestDevice {
	t.Helper()
	origin := map[string]string{"Origin": emailTestOrigin}
	w := req(h, "POST", "/api/node/device/start", nil,
		`{"name":"Synthetic Windows computer","platform":"windows","arch":"amd64","version":"0.2.0"}`, origin)
	expect(t, w, 201)
	pair := unpack[struct {
		Secret string `json:"device_secret"`
		Code   string `json:"user_code"`
	}](t, w)
	expect(t, req(h, "POST", "/api/nodes/pair/approve", owner, gpuTestJSON(t, map[string]string{"user_code": pair.Code}), origin), 200)
	w = req(h, "POST", "/api/node/device/poll", nil, gpuTestJSON(t, map[string]string{"device_secret": pair.Secret}), origin)
	expect(t, w, 200)
	device := unpack[struct {
		ID    string `json:"node_id"`
		Token string `json:"node_token"`
	}](t, w)
	return chatTestDevice{device.ID, device.Token}
}

func TestPostgresEmailRecentActivity(t *testing.T) {
	f := setupEmailAuth(t)
	owner, account := f.login(t, "recent-owner@example.test")
	other, foreign := f.login(t, "recent-other@example.test")
	node := pairEmailTestDevice(t, f.h, owner)
	device := node.headers()
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	ctx := context.Background()
	const privateMarker = "Synthetic private P3/P4 payload"
	const runID = "run_recent_copy"
	if err := f.pg.Update(ctx, func(s *State) error {
		// Sub-microsecond precision exercises the merge against PostgreSQL's
		// microsecond device timestamps. Old updates cannot move these rows.
		at := f.now.Add(100 * time.Nanosecond)
		s.Runs[runID] = Run{ID: runID, Tenant: account.Tenant, AppID: "copywriter", Status: succeeded,
			CreatedAt: at, UpdatedAt: at, Config: Config{Product: privateMarker}, Result: &RunResult{Text: privateMarker}}
		s.Runs["run_foreign"] = Run{ID: "run_foreign", Tenant: foreign.Tenant, AppID: "copywriter", Status: succeeded, CreatedAt: at, UpdatedAt: at}
		s.Runs["run_assistant"] = Run{ID: "run_assistant", Tenant: account.Tenant, AppID: "copywriter", Status: succeeded,
			CreatedAt: at, UpdatedAt: at, ChatID: "chat_fixture"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type page struct {
		Items []recentItem `json:"items"`
		Next  *string      `json:"next_cursor"`
	}
	get := func(h http.Handler, path string, cookie *http.Cookie) page {
		t.Helper()
		w := req(h, "GET", path, cookie, "", nil)
		expect(t, w, 200)
		if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), privateMarker) {
			t.Fatal("feed can be cached or contains private fixture content")
		}
		return unpack[page](t, w)
	}
	create := func(key string, status int) appSessionStatus {
		t.Helper()
		w := req(f.h, "POST", ownedGPUSessionsURL, owner, "{}", map[string]string{"Origin": emailTestOrigin, "Idempotency-Key": key})
		expect(t, w, status)
		return unpack[appSessionStatus](t, w)
	}
	requireEmailError(t, req(f.h, "GET", recentTestPath, nil, "", nil), 401, "unauthenticated")
	requireEmailError(t, req(f.h, "GET", recentTestPath, owner, "", map[string]string{"Origin": "https://foreign.example.test"}), 403, "origin_forbidden")
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=1&limit=2", "?cursor=", "?cursor=bad"} {
		requireEmailError(t, req(f.h, "GET", recentTestPath+query, owner, "", nil), 400, "invalid_pagination")
	}

	media := create("recent-1", 201)
	if create("recent-1", 200).ID != media.ID {
		t.Fatal("idempotent reservation returned a different id")
	}
	var firstRevision int64
	if err := f.pg.pool.QueryRow(ctx, "SELECT revision FROM core_device_session_history WHERE session_id=$1", media.ID).Scan(&firstRevision); err != nil || firstRevision != 1 {
		t.Fatal("reservation was not durably recorded exactly once")
	}
	p1 := get(f.h, recentTestPath+"?limit=1", owner)
	if p1.Next == nil || len(p1.Items) != 1 || p1.Items[0].ID != runID || p1.Items[0].Kind != "run" {
		t.Fatal("ordinary run was not the newest item")
	}
	next := recentTestPath + "?limit=1&cursor=" + url.QueryEscape(*p1.Next)
	requireEmailError(t, req(f.h, "GET", next, other, "", nil), 400, "invalid_pagination")
	requireEmailError(t, req(f.h, "GET", "/api/runs?limit=1&cursor="+url.QueryEscape(*p1.Next), owner, "", nil), 400, "invalid_pagination")
	if got := get(f.h, recentTestPath, other); len(got.Items) != 1 || got.Items[0].ID != "run_foreign" {
		t.Fatal("recent data crossed the account boundary")
	}
	w := req(f.h, "GET", "/api/runs/"+runID, owner, "", nil)
	expect(t, w, 200)
	if unpack[runDetail](t, w).Config.Product != privateMarker {
		t.Fatal("existing run detail lost its input")
	}
	expect(t, req(f.h, "GET", "/api/runs/"+runID, other, "", nil), 404)
	expect(t, req(f.h, "GET", "/api/runs/"+media.ID, owner, "", nil), 404)

	claim := func(id string) map[string]string {
		t.Helper()
		w := req(f.h, "POST", "/api/node/session/claim", nil, "{}", device)
		expect(t, w, 200)
		claim := unpack[appSessionClaim](t, w)
		if claim.SessionID != id {
			t.Fatal("claimed the wrong reservation")
		}
		return ownedGPULease(device, claim.Lease)
	}
	lease := claim(media.ID)
	f.advance(time.Second)
	started := f.now
	machine := "/api/node/session/" + media.ID
	expect(t, req(f.h, "POST", machine+"/ready", nil, "{}", lease), 204)
	f.advance(time.Second)
	expect(t, req(f.h, "POST", machine+"/ready", nil, "{}", lease), 204)
	active := get(f.h, next, owner)
	if active.Next != nil || len(active.Items) != 1 || active.Items[0].ID != media.ID || active.Items[0].Kind != "device_session" ||
		active.Items[0].StartedAt == nil || !active.Items[0].StartedAt.Equal(started) || active.Items[0].Status != "READY" {
		t.Fatal("READY did not preserve the first start time and stable page")
	}

	path := "/api/app-sessions/" + media.ID
	tag := digest(owner.Value)
	var p appSessionPrincipal
	if err := f.pg.Read(ctx, func(s *State) error {
		session := s.Sessions[tag]
		p = appSessionPrincipal{TenantID: session.Tenant, AccountID: session.Username, CredentialID: tag, ExpiresAt: session.Expires}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, events, detach, err := f.api.appSessions().Attach(p, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	w = req(f.h, "POST", path+"/speak", owner, gpuTestJSON(t, map[string]string{"text": privateMarker}), f.origin)
	expect(t, w, 200)
	generation := unpack[appSessionStatus](t, w).Generation
	w = req(f.h, "POST", machine+"/command", nil, "{}", lease)
	expect(t, w, 200)
	if cmd := unpack[appSessionCommandResponse](t, w).Command; cmd == nil || cmd.Text != privateMarker {
		t.Fatal("synthetic speech did not reach the live node command")
	}
	expect(t, req(f.h, "POST", machine+"/chunk", nil, gpuTestJSON(t, appSessionEvent{
		Type: "audio", Generation: generation, Seq: 1, Data: "AQI=",
	}), lease), 204)
	for _, want := range []string{"state", "audio"} {
		select {
		case event := <-events:
			if event.Type != want || (want == "audio" && event.Data != "AQI=") {
				t.Fatal("incorrect synthetic media event")
			}
		case <-time.After(time.Second):
			t.Fatal("synthetic media event was not forwarded")
		}
	}
	if err := f.api.appSessions().flushHistory(ctx, f.pg); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.pool.QueryRow(ctx, "SELECT revision FROM core_device_session_history WHERE session_id=$1", media.ID).Scan(&firstRevision); err != nil || firstRevision != 3 {
		t.Fatal("repeated READY, speech, renewal or audio altered history")
	}

	f.advance(time.Second)
	stoppedAt := f.now
	expect(t, req(f.h, "POST", path+"/stop", owner, "{}", f.origin), 200)
	item := get(f.h, next, owner).Items[0]
	if item.Status != "STOPPED" || item.Release != "pending" || item.StoppedAt == nil || !item.StoppedAt.Equal(stoppedAt) || item.ReleasedAt != nil {
		t.Fatal("stop incorrectly reported release")
	}
	expect(t, req(f.h, "POST", machine+"/command", nil, "{}", lease), 410)
	f.advance(time.Second)
	released := f.now
	expect(t, req(f.h, "POST", machine+"/end", nil, `{"reason":"stopped"}`, lease), 204)
	f.advance(time.Second)
	expect(t, req(f.h, "POST", machine+"/end", nil, `{"reason":"stopped"}`, lease), 204)
	if err := f.api.appSessions().flushHistory(ctx, f.pg); err != nil {
		t.Fatal(err)
	}
	expect(t, req(f.h, "DELETE", "/api/session", owner, "", f.origin), 204)
	requireEmailError(t, req(f.h, "GET", next, owner, "", nil), 401, "unauthenticated")
	f.advance(emailResend + time.Second)
	owner, _ = f.login(t, "recent-owner@example.test")
	confirmed := get(f.h, next, owner).Items[0]
	if confirmed.Release != "confirmed" || confirmed.ReleasedAt == nil || !confirmed.ReleasedAt.Equal(released) ||
		confirmed.StoppedAt == nil || !confirmed.StoppedAt.Equal(stoppedAt) {
		t.Fatal("re-login or receipt replay changed confirmed times")
	}

	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	lost := create("recent-lost", 201)
	_ = claim(lost.ID)
	f.advance(gpuDurableFence + time.Second)
	unconfirmed := get(f.h, recentTestPath, owner).Items[0]
	if unconfirmed.ID != lost.ID || unconfirmed.Status != "FAILED" || unconfirmed.Release != "unconfirmed" ||
		unconfirmed.StartedAt != nil || unconfirmed.StoppedAt == nil || unconfirmed.ReleasedAt != nil {
		t.Fatal("lost node incorrectly reported startup or release")
	}
	if err := f.api.appSessions().flushHistory(ctx, f.pg); err != nil {
		t.Fatal(err)
	}
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	ongoing := create("recent-restart", 201)
	oldLease := claim(ongoing.ID)
	machine = "/api/node/session/" + ongoing.ID
	f.advance(time.Second)
	expect(t, req(f.h, "POST", machine+"/ready", nil, "{}", oldLease), 204)
	historyCtx, stopHistory := context.WithCancel(ctx)
	historyDone := make(chan struct{})
	go func() {
		defer close(historyDone)
		f.api.runDeviceSessionHistory(historyCtx, f.pg)
	}()
	deadline := time.Now().Add(5 * time.Second)
	saved := false
	for time.Now().Before(deadline) {
		var status string
		if err := f.pg.pool.QueryRow(ctx, "SELECT status FROM core_device_session_history WHERE session_id=$1", ongoing.ID).Scan(&status); err == nil && status == "READY" {
			saved = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stopHistory()
	<-historyDone
	if !saved {
		t.Fatal("background worker did not persist READY")
	}

	pg := f.open()
	defer pg.Close()
	restarted := &API{Origin: emailTestOrigin, PrivateAccounts: f.api.PrivateAccounts, EmailAuth: f.api.EmailAuth,
		NodesEnabled: true, NodeOperator: f.api.NodeOperator, Engine: &Engine{Now: func() time.Time { return f.now }, Store: pg, emailCookie: true}}
	h := restarted.Handler()
	items := get(h, recentTestPath, owner).Items
	if len(items) != 4 || items[0].ID != ongoing.ID || items[0].Status != "INTERRUPTED" ||
		items[0].Release != "unconfirmed" || items[0].StartedAt == nil || items[0].StoppedAt != nil ||
		items[0].ReleasedAt != nil || items[1].Release != "unconfirmed" || items[3].Release != "confirmed" {
		t.Fatal("restart lost evidence or inferred release or stop")
	}
	expect(t, req(h, "POST", machine+"/command", nil, "{}", oldLease), 404)
	expect(t, req(h, "POST", machine+"/end", nil, `{"reason":"stopped"}`, oldLease), 404)
	expect(t, req(h, "POST", "/api/app-sessions/"+ongoing.ID+"/stop", owner, "{}", f.origin), 404)

	var row string
	err = pg.pool.QueryRow(ctx, "SELECT row_to_json(h)::text FROM core_device_session_history h WHERE session_id=$1", media.ID).Scan(&row)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{privateMarker, "AQI=", node.id, node.token, lease["Node-Lease"], `"lease"`, "credential", "script", "config", "title", "command", "media"} {
		if strings.Contains(row, forbidden) {
			t.Fatal("summary persisted data outside its allowlist")
		}
	}
}
