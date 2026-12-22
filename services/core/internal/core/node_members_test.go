package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestInvitedMembersOwnNodesAndAccountRevocationInvalidatesLeases(t *testing.T) {
	f := setupGPU(t, nil)
	f.api.Wallet = &walletConfig{owner: "operator-a"}
	f.api.RegistrationEnabled = true
	f.api.NodesEnabled, f.api.NodeOperator = true, "operator-a"
	f.h = f.api.Handler()
	machine := map[string]string{"Origin": gpuTestOrigin}
	enroll := func(user string) map[string]string {
		t.Helper()
		w := req(f.h, "POST", "/api/owner/invites", nil, `{}`, f.operator)
		expect(t, w, 201)
		invite := unpack[issuedWalletCode](t, w).Code
		creds := `"username":"` + user + `","password":"fixture-members-only-password"`
		expect(t, req(f.h, "POST", "/api/register", nil, `{`+creds+`,"invite_code":"`+invite+`"}`, machine), 201)
		w = req(f.h, "POST", "/api/session", nil, `{`+creds+`}`, machine)
		expect(t, w, 200)
		token := unpack[struct {
			Token string `json:"session_token"`
		}](t, w).Token
		h := map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + token}
		w = req(f.h, "GET", "/api/nodes/capabilities", nil, "", h)
		expect(t, w, 200)
		if !strings.Contains(w.Body.String(), `"pairing_available":true`) {
			t.Fatal("invited account cannot pair its own node")
		}
		w = req(f.h, "GET", "/api/runtime", nil, "", h)
		expect(t, w, 200)
		for _, field := range []string{`"first_party_live_trial_available":false`, `"hopsapi_available":false`, `"gpu_job_available":false`} {
			if !strings.Contains(w.Body.String(), field) {
				t.Fatal("node membership escalated external permissions")
			}
		}
		return h
	}
	a := enroll("node-member-a")
	b := enroll("node-member-b")
	type nodePair struct {
		Secret string `json:"device_secret"`
		Code   string `json:"user_code"`
	}
	start := func(owner map[string]string) nodePair {
		t.Helper()
		w := req(f.h, "POST", "/api/node/device/start", nil, `{"name":"Invited fixture","platform":"linux","arch":"amd64","version":"0.1.0"}`, machine)
		expect(t, w, 201)
		p := unpack[nodePair](t, w)
		expect(t, req(f.h, "POST", "/api/nodes/pair/approve", nil, `{"user_code":"`+p.Code+`"}`, owner), 200)
		return p
	}
	type pairResult struct {
		ID     string `json:"node_id"`
		Token  string `json:"node_token"`
		Status string `json:"status"`
	}
	poll := func(p nodePair) pairResult {
		t.Helper()
		w := req(f.h, "POST", "/api/node/device/poll", nil, `{"device_secret":"`+p.Secret+`"}`, machine)
		expect(t, w, 200)
		return unpack[pairResult](t, w)
	}
	first := start(a)
	expect(t, req(f.h, "POST", "/api/nodes/pair/inspect", nil, `{"user_code":"`+first.Code+`"}`, b), 404)
	na, nb := poll(first), poll(start(b))
	if na.Status != "approved" || nb.Status != "approved" || na.ID == nb.ID {
		t.Fatal("pairings not separately bound")
	}
	nodeHeader := func(n pairResult) map[string]string {
		return map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + n.Token}
	}
	ha, hb := nodeHeader(na), nodeHeader(nb)
	for _, h := range []map[string]string{ha, hb} {
		expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, `{"capabilities":["cpu-summary-v1"]}`, h), 200)
	}
	for _, h := range []map[string]string{b, f.operator} {
		expect(t, req(f.h, "POST", "/api/nodes/"+na.ID+"/revoke", nil, `{}`, h), 404)
	}
	a["Idempotency-Key"] = "node-member-summary"
	expect(t, req(f.h, "POST", "/api/nodes/"+na.ID+"/tasks", nil, `{"kind":"cpu-summary-v1","text":"One exact sentence."}`, a), 201)
	w := req(f.h, "POST", "/api/node/task/claim", nil, `{}`, ha)
	expect(t, w, 200)
	task := unpack[nodeTaskClaimView](t, w)
	ha["Node-Lease"] = task.LeaseToken
	expect(t, req(f.h, "GET", "/api/node/task/"+task.TaskID, nil, "", ha), 200)
	pending := start(a)
	expect(t, req(f.h, "POST", "/api/owner/accounts/node-member-a/revoke", nil, `{}`, f.operator), 204)
	expect(t, req(f.h, "GET", "/api/nodes", nil, "", a), 401)
	expect(t, req(f.h, "POST", "/api/node/task/"+task.TaskID+"/complete", nil, `{"outcome":"succeeded","summary":"One exact sentence."}`, ha), 401)
	if p := poll(pending); p.Status != "denied" || p.Token != "" {
		t.Fatal("revoked account used existing device approval")
	}
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, `{"capabilities":["cpu-summary-v1"]}`, hb), 200)
	if e := f.store.Read(context.Background(), func(s *State) error {
		if s.Nodes[na.ID].RevokedAt.IsZero() || !s.Nodes[nb.ID].RevokedAt.IsZero() || s.NodeTasks[task.TaskID].Status != nodeTaskReconciling || s.NodeTasks[task.TaskID].Text != "" {
			t.Fatal("revocation escaped scope or retained expired authorization")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}

func TestNodePairingAccountLimitCannotDeliverAnotherCredential(t *testing.T) {
	f := setupGPU(t, nil)
	f.api.NodesEnabled, f.api.NodeOperator = true, "operator-a"
	f.h = f.api.Handler()
	const secret = "ndev_1234567890abcdef1234567890abcdef1234567890abcdef"
	if e := f.store.Update(context.Background(), func(s *State) error {
		owner := f.api.PrivateAccounts.users["operator-a"]
		for i := 0; i < nodePerOwner; i++ {
			k, _ := newID("node_")
			s.Nodes[k] = nodeRecord{ID: k, Tenant: owner.Tenant, Owner: owner.Username, ExpiresAt: f.at.Add(time.Hour)}
		}
		s.NodePairings[nodeTag("device", secret)] = nodePairing{Status: "approved", Tenant: owner.Tenant, Owner: owner.Username, ExpiresAt: f.at.Add(time.Minute)}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	w := req(f.h, "POST", "/api/node/device/poll", nil, `{"device_secret":"`+secret+`"}`, map[string]string{"Origin": gpuTestOrigin})
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"denied"`) || strings.Contains(w.Body.String(), "node_token") {
		t.Fatal("per-account node cap bypassed")
	}
}
