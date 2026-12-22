package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const ownedGPUSessionsURL = "/api/apps/livetalking/sessions"
const ownedGPUHeartbeat = `{"capabilities":["livetalking-cuda-v1","cpu-summary-v1"]}`

func ownedGPUFixture(t *testing.T, f *gpuFixture) {
	t.Helper()
	f.api.NodesEnabled, f.api.NodeOperator = true, "operator-a"
	f.api.Wallet = &walletConfig{owner: "operator-a"}
	f.api.RegistrationEnabled = true
	f.h = f.api.Handler()
}

func ownedGPUEnroll(t *testing.T, f *gpuFixture, username string) map[string]string {
	t.Helper()
	w := req(f.h, "POST", "/api/owner/invites", nil, `{}`, f.operator)
	expect(t, w, 201)
	creds := `"username":"` + username + `","password":"synthetic-owned-gpu-pass"`
	origin := map[string]string{"Origin": gpuTestOrigin}
	invite := unpack[issuedWalletCode](t, w).Code
	expect(t, req(f.h, "POST", "/api/register", nil, `{`+creds+`,"invite_code":"`+invite+`"}`, origin), 201)
	w = req(f.h, "POST", "/api/session", nil, `{`+creds+`}`, origin)
	expect(t, w, 200)
	return map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + unpack[struct {
		Token string `json:"session_token"`
	}](t, w).Token}
}

func ownedGPUPair(t *testing.T, f *gpuFixture, owner map[string]string, version string) (string, map[string]string) {
	t.Helper()
	origin := map[string]string{"Origin": gpuTestOrigin}
	w := req(f.h, "POST", "/api/node/device/start", nil, `{"name":"Synthetic GPU","platform":"windows","arch":"amd64","version":"`+version+`"}`, origin)
	expect(t, w, 201)
	p := unpack[struct {
		Secret string `json:"device_secret"`
		Code   string `json:"user_code"`
	}](t, w)
	expect(t, req(f.h, "POST", "/api/nodes/pair/approve", nil, `{"user_code":"`+p.Code+`"}`, owner), 200)
	w = req(f.h, "POST", "/api/node/device/poll", nil, `{"device_secret":"`+p.Secret+`"}`, origin)
	expect(t, w, 200)
	m := unpack[struct {
		ID    string `json:"node_id"`
		Token string `json:"node_token"`
	}](t, w)
	if m.ID == "" || m.Token == "" {
		t.Fatal("pairing did not establish a device")
	}
	return m.ID, map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + m.Token}
}

func ownedGPUCreate(t *testing.T, f *gpuFixture, actor map[string]string, key, node string, expected int) appSessionStatus {
	t.Helper()
	actor["Idempotency-Key"] = key
	body := `{}`
	if node != "" {
		body = `{"node_id":"` + node + `"}`
	}
	w := req(f.h, "POST", ownedGPUSessionsURL, nil, body, actor)
	expect(t, w, expected)
	if expected == 200 || expected == 201 {
		return unpack[appSessionStatus](t, w)
	}
	return appSessionStatus{}
}

func ownedGPUClaim(t *testing.T, f *gpuFixture, device map[string]string) appSessionClaim {
	t.Helper()
	w := req(f.h, "POST", "/api/node/session/claim", nil, `{}`, device)
	expect(t, w, 200)
	out := unpack[appSessionClaim](t, w)
	if !appSessionID(out.SessionID) || !nodeOpaque(out.Lease, "ngpu_") || out.LeaseMS != 10000 || out.Capability != ownedLiveTalkingCapability {
		t.Fatal("invalid GPU lease scope")
	}
	return out
}

func ownedGPULease(device map[string]string, key string) map[string]string {
	return map[string]string{"Authorization": device["Authorization"], "Origin": device["Origin"], "Node-Lease": key}
}

func TestOwnedGPUHTTPIsolatedAccountsMediaAndRelease(t *testing.T) {
	f := setupGPU(t, nil)
	ownedGPUFixture(t, f)
	a, b := ownedGPUEnroll(t, f, "gpu-member-a"), ownedGPUEnroll(t, f, "gpu-member-b")
	idA, nodeA := ownedGPUPair(t, f, a, "0.2.0")
	idB, nodeB := ownedGPUPair(t, f, b, "0.2.0")
	_, old := ownedGPUPair(t, f, a, "0.1.0")
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, old), 400)
	w := req(f.h, "GET", "/api/apps", nil, "", nil)
	expect(t, w, 200)
	catalog := unpack[struct {
		Items []appView `json:"items"`
	}](t, w).Items
	if len(catalog) != 4 || catalog[0].ID != ownedLiveTalkingApp || catalog[0].Execution != "user_node" || catalog[0].MinimumBudget != 0 || catalog[0].FeePoints != 0 {
		t.Fatal("normal catalog did not select owned-node media")
	}
	expect(t, req(f.h, "GET", "/api/gpu/jobs", nil, "", f.operator), 404)
	expect(t, req(f.h, "GET", "/api/live-trial", nil, "", f.operator), 404)
	for _, device := range []map[string]string{nodeA, nodeB} {
		expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	}
	ownedGPUCreate(t, f, a, "foreign", idB, 409)
	sa := ownedGPUCreate(t, f, a, "mine-a", idA, 201)
	if again := ownedGPUCreate(t, f, a, "mine-a", idA, 200); again.ID != sa.ID {
		t.Fatal("same request created another session")
	}
	sb := ownedGPUCreate(t, f, b, "mine-b", "", 201)
	if sa.NodeID != idA || sb.NodeID != idB {
		t.Fatal("account scope not applied to selection")
	}
	ca, cb := ownedGPUClaim(t, f, nodeA), ownedGPUClaim(t, f, nodeB)
	if ca.SessionID != sa.ID || cb.SessionID != sb.ID {
		t.Fatal("cross-account work issued")
	}
	aURL := "/api/app-sessions/" + sa.ID
	nURL := "/api/node/session/" + sa.ID
	aLease := ownedGPULease(nodeA, ca.Lease)
	expect(t, req(f.h, "GET", aURL, nil, "", b), 404)
	expect(t, req(f.h, "POST", nURL+"/ready", nil, `{}`, ownedGPULease(nodeB, ca.Lease)), 404)
	expect(t, req(f.h, "POST", nURL+"/ready", nil, `{}`, ownedGPULease(nodeA, cb.Lease)), 401)
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, aLease), 403)

	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", server.URL+aURL+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", a["Authorization"])
	stream, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != 200 || !strings.HasPrefix(stream.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatal("invalid stream response")
	}
	lines := bufio.NewScanner(stream.Body)
	lines.Buffer(make([]byte, 4096), 96*1024)
	next := func() appSessionEvent {
		t.Helper()
		if !lines.Scan() {
			t.Fatalf("missing media/state event: %v", lines.Err())
		}
		var ev appSessionEvent
		if json.Unmarshal(lines.Bytes(), &ev) != nil {
			t.Fatal("invalid strict NDJSON event")
		}
		return ev
	}
	if ev := next(); ev.Status != "STARTING" || ev.Generation != 1 {
		t.Fatal("invalid initial stream state")
	}
	expect(t, req(f.h, "GET", aURL+"/stream", nil, "", a), 409)
	expect(t, req(f.h, "POST", nURL+"/ready", nil, `{}`, aLease), 204)
	if ev := next(); ev.Status != "READY" {
		t.Fatal("readiness did not flush")
	}
	if ev := next(); ev.Status != "READY" {
		t.Fatal("idle heartbeat did not survive bounded write deadline")
	}
	expect(t, req(f.h, "POST", aURL+"/speak", nil, `{"text":"bad\ntext"}`, a), 400)
	w = req(f.h, "POST", aURL+"/speak", nil, `{"text":"合成测试"}`, a)
	expect(t, w, 200)
	if unpack[appSessionStatus](t, w).Generation != 2 || next().Generation != 2 {
		t.Fatal("speak did not advance media generation")
	}
	w = req(f.h, "POST", nURL+"/command", nil, `{}`, aLease)
	expect(t, w, 200)
	cmd := unpack[appSessionCommandResponse](t, w)
	if cmd.Generation != 2 || cmd.Command == nil || cmd.Command.Type != "speak" || cmd.Command.Text != "合成测试" {
		t.Fatal("authorized command not delivered")
	}
	expect(t, req(f.h, "POST", nURL+"/chunk", nil, `{"type":"audio","generation":1,"seq":1,"data":"AAE="}`, aLease), 409)
	expect(t, req(f.h, "POST", nURL+"/chunk", nil, `{"type":"audio","generation":2,"seq":1,"data":"AAE="}`, aLease), 204)
	if ev := next(); ev.Type != "audio" || ev.Seq != 1 || ev.Data != "AAE=" {
		t.Fatal("transient PCM not relayed")
	}
	expect(t, req(f.h, "POST", aURL+"/interrupt", nil, `{}`, a), 200)
	if next().Generation != 3 {
		t.Fatal("interrupt did not flush generation transition")
	}
	expect(t, req(f.h, "DELETE", "/api/session", nil, "", a), 204)
	if ev := next(); ev.Status != "STOPPED" {
		t.Fatal("logout did not emit terminal stream state")
	}
	expect(t, req(f.h, "POST", nURL+"/command", nil, `{}`, aLease), 410)
	expect(t, req(f.h, "POST", nURL+"/end", nil, `{"reason":"stopped"}`, aLease), 204)
	expect(t, req(f.h, "GET", aURL, nil, "", a), 401)
	bPath := "/api/app-sessions/" + sb.ID
	bCommand := "/api/node/session/" + sb.ID + "/command"
	bLease := ownedGPULease(nodeB, cb.Lease)
	expect(t, req(f.h, "POST", bCommand, nil, `{}`, bLease), 200)
	bCtx, bCancel := context.WithCancel(ctx)
	defer bCancel()
	bRequest, err := http.NewRequestWithContext(bCtx, "GET", server.URL+bPath+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	bRequest.Header.Set("Authorization", b["Authorization"])
	bStream, err := server.Client().Do(bRequest)
	if err != nil || bStream.StatusCode != 200 {
		t.Fatalf("second independent stream failed: %v", err)
	}
	bCancel()
	bStream.Body.Close()
	until := time.NewTimer(time.Second)
	defer until.Stop()
	recheck := time.NewTicker(5 * time.Millisecond)
	defer recheck.Stop()
waitDisconnect:
	for {
		select {
		case <-until.C:
			t.Fatal("stream disconnect did not terminate broker lease")
		case <-recheck.C:
			w := req(f.h, "GET", bPath, nil, "", b)
			expect(t, w, 200)
			if state := unpack[appSessionStatus](t, w); state.Status == "STOPPED" && state.Reason == "stream_disconnected" {
				break waitDisconnect
			}
		}
	}
	expect(t, req(f.h, "POST", bCommand, nil, `{}`, bLease), 410)
	expect(t, req(f.h, "POST", "/api/owner/accounts/gpu-member-b/revoke", nil, `{}`, f.operator), 204)
	expect(t, req(f.h, "POST", "/api/node/session/"+sb.ID+"/command", nil, `{}`, ownedGPULease(nodeB, cb.Lease)), 401)
	expect(t, req(f.h, "GET", "/api/wallet", nil, "", f.operator), 200)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Runs) != 0 || len(s.Jobs) != 0 || len(s.Ledger) != 3 || s.Nodes[idA].GPUFenceID != "" {
			t.Fatal("session changed billing state or retained confirmed fence")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func ownedGPUFenceFixture(t *testing.T, f *gpuFixture, reopen func() Store) {
	t.Helper()
	ownedGPUFixture(t, f)
	id, device := ownedGPUPair(t, f, f.operator, "0.2.0")
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	before := ownedGPUCreate(t, f, f.operator, "before-restart", id, 201)
	claim := ownedGPUClaim(t, f, device)
	lease := ownedGPULease(device, claim.Lease)
	expect(t, req(f.h, "POST", "/api/node/session/"+before.ID+"/command", nil, `{}`, lease), 200)
	f.operator["Idempotency-Key"] = "queued-cpu"
	expect(t, req(f.h, "POST", "/api/nodes/"+id+"/tasks", nil, `{"kind":"cpu-summary-v1","text":"Fixed fixture."}`, f.operator), 201)
	expect(t, req(f.h, "POST", "/api/node/task/claim", nil, `{}`, device), 204)
	f.store.Close()
	f.store = reopen()
	f.engine.Store = f.store
	f.api = &API{Engine: f.engine, PrivateAccounts: f.api.PrivateAccounts, PublicBearer: true, Origin: gpuTestOrigin}
	ownedGPUFixture(t, f)
	expect(t, req(f.h, "GET", "/api/app-sessions/"+before.ID, nil, "", f.operator), 404)
	expect(t, req(f.h, "POST", "/api/node/session/"+before.ID+"/command", nil, `{}`, lease), 404)
	ownedGPUCreate(t, f, f.operator, "fenced-restart", id, 409)
	expect(t, req(f.h, "POST", "/api/node/task/claim", nil, `{}`, device), 204)
	f.at = f.at.Add(gpuDurableFence)
	w := req(f.h, "POST", "/api/node/task/claim", nil, `{}`, device)
	expect(t, w, 200)
	cpu := unpack[nodeTaskClaimView](t, w)
	ownedGPUCreate(t, f, f.operator, "cpu-exclusive", id, 409)
	expect(t, req(f.h, "POST", "/api/node/task/"+cpu.TaskID+"/complete", nil, `{"outcome":"succeeded","summary":"Fixed fixture."}`, ownedGPULease(device, cpu.LeaseToken)), 200)
	after := ownedGPUCreate(t, f, f.operator, "fresh-session", id, 201)
	if before.ID == after.ID {
		t.Fatal("restarted broker reused old session ID")
	}
}

func TestOwnedGPUFenceSurvivesFileStoreRestart(t *testing.T) {
	f := setupGPU(t, nil)
	ownedGPUFenceFixture(t, f, func() Store {
		s, err := OpenFileStore(f.path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	})
}

func TestPostgresOwnedGPUFenceSurvivesRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	f := setupGPU(t, nil)
	open := func() Store {
		s, err := OpenPGStoreMode(ctx, dsn, modePrivate)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	pg := open()
	t.Cleanup(func() { f.store.Close() })
	// Carry only fixture account/session funding state to the isolated PG store.
	if err := f.store.Read(ctx, func(s *State) error {
		return pg.Update(ctx, func(p *State) error { p.Sessions, p.Ledger = s.Sessions, s.Ledger; return nil })
	}); err != nil {
		pg.Close()
		t.Fatal(err)
	}
	f.engine.Store, f.store = pg, pg
	ownedGPUFenceFixture(t, f, open)
}
