package core

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatHistoryHeartbeatAuthenticatesAccountAndPrimary(t *testing.T) {
	f := setupChatHistory(t, chatTestStore(t))
	const heartbeat = "/api/node/heartbeat"
	const optIn = `{"capabilities":["chat-history-v1"]}`
	type fields struct {
		AccountID string `json:"account_id"`
		Primary   *bool  `json:"chat_primary"`
	}
	checked := func(node chatTestDevice, wantPrimary bool) string {
		t.Helper()
		w := f.machine(node, heartbeat, optIn)
		expect(t, w, 200)
		got := unpack[fields](t, w)
		if !strings.HasPrefix(got.AccountID, "cha_") || len(got.AccountID) != 68 || got.Primary == nil || *got.Primary != wantPrimary {
			t.Fatal("eligible heartbeat did not return the authenticated account and current binding")
		}
		return got.AccountID
	}
	absent := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		expect(t, w, status)
		if strings.Contains(w.Body.String(), `"account_id"`) || strings.Contains(w.Body.String(), `"chat_primary"`) {
			t.Fatal("chat identity leaked through an ineligible request")
		}
	}
	absent(f.machine(f.base, heartbeat, `{"capabilities":["cpu-summary-v1"]}`), 200)
	aliceID := checked(f.base, false)
	if aliceID != chatAccountID("tenant_alice", "alice") || checked(f.other, false) == aliceID {
		t.Fatal("heartbeat mixed device owners")
	}
	f.bind(t, f.alice, f.base)
	checked(f.base, true)
	pending := f.start(t, "GET", chatTestBase+"?assistant=gpt", f.alice, f.base, "")
	cmd := f.claim(t, f.base)
	if cmd.AccountID != aliceID {
		t.Fatal("poll account differs from authenticated heartbeat")
	}
	expect(t, f.reply(f.base, cmd, `"result":{"items":[],"next_cursor":null}`), 204)
	expect(t, chatTestResponse(t, pending), 200)

	repaired := pairEmailTestDevice(t, f.h, f.alice)
	if checked(repaired, false) != aliceID {
		t.Fatal("same-account re-pair changed the chat storage account")
	}
	switched := pairEmailTestDevice(t, f.h, f.bob)
	if checked(switched, false) == aliceID {
		t.Fatal("pairing under another account reused the old storage account")
	}
	f.bind(t, f.alice, repaired)
	checked(f.base, false)
	checked(repaired, true)
	absent(f.machine(f.base, chatTestPoll, `{"wait_seconds":0}`), 404)
	expect(t, f.machine(repaired, chatTestPoll, `{"wait_seconds":0}`), 204)
	absent(f.machine(repaired, heartbeat, `{}`), 200)
	checked(repaired, true)
	absent(f.machine(repaired, "/api/node/pause", `{}`), 200)
	absent(f.machine(repaired, heartbeat, optIn), 200)
	absent(f.machine(repaired, "/api/node/resume", `{}`), 200)
	checked(repaired, true)
	absent(f.machine(repaired, heartbeat, `{"capabilities":["chat-history-v1"],"account_id":"client-supplied"}`), 400)
	absent(f.machine(f.nix, heartbeat, optIn), 400)
	absent(f.browser("POST", heartbeat, f.alice, optIn), 403)
	absent(f.browser("GET", "/api/nodes", f.alice, ""), 200)
	absent(f.browser("GET", "/api/node/downloads", nil, ""), 200)

	legacy := &API{Origin: emailTestOrigin, PrivateAccounts: f.api.PrivateAccounts, Engine: f.api.Engine,
		NodesEnabled: true, PublicBearer: true}
	h := legacy.Handler()
	absent(req(h, "POST", heartbeat, nil, optIn, f.base.headers()), 400)
	absent(req(h, "POST", heartbeat, nil, `{}`, f.base.headers()), 200)
	absent(req(h, "GET", recentTestPath, nil, "", nil), 404)

	absent(f.machine(repaired, "/api/node/logout", `{}`), 200)
	absent(f.machine(repaired, heartbeat, optIn), 401)
	f.clock.Add(int64(2 * time.Hour))
	absent(f.machine(f.base, heartbeat, optIn), 401)
}
