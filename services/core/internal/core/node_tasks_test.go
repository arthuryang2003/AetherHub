package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestNodeTaskSealedRoutes(t *testing.T) {
	a := &API{}
	router := gin.New()
	a.mountNodeTasks(router.Group("/api/nodes"), router.Group("/api/node"))
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/nodes/node_x/tasks"}, {"POST", "/api/nodes/node_x/tasks"},
		{"POST", "/api/nodes/node_x/tasks/ntask_x/cancel"}, {"POST", "/api/node/task/claim"},
		{"GET", "/api/node/task/ntask_x"}, {"POST", "/api/node/task/ntask_x/complete"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(route.method, route.path, strings.NewReader("{}")))
			if w.Code != http.StatusNotFound {
				t.Fatalf("sealed handler returned %d, want 404", w.Code)
			}
		})
	}
}

func TestNodeTaskWatchdogAndInvalidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	queued := nodeTask{ID: "queued", NodeID: "node_a", Status: nodeTaskQueued, Text: "sensitive source", ExpiresAt: now.Add(nodeTaskTTL)}
	leased := nodeTask{ID: "leased", NodeID: "node_a", Status: nodeTaskLeased, Challenge: strings.Repeat("00", 32), LeaseTag: "lease-tag", ExpiresAt: now.Add(nodeTaskTTL), LeaseExpiresAt: now.Add(nodeTaskLeaseTTL)}
	other := queued
	other.ID, other.NodeID = "other", "node_b"
	state := &State{NodeTasks: map[string]nodeTask{"queued": queued, "leased": leased, "other": other}}
	pre := leased
	pre.expire(leased.LeaseExpiresAt.Add(-time.Nanosecond))
	if pre.Status != nodeTaskLeased {
		t.Fatal("live lease expired early")
	}
	pre.expire(leased.LeaseExpiresAt)
	if pre.Status != nodeTaskReconciling || pre.Challenge != "" || pre.LeaseTag != "lease-tag" {
		t.Fatalf("lease expiry not projected correctly: %+v", pre)
	}
	if state.NodeTasks["leased"].Status != nodeTaskLeased {
		t.Fatal("read projection wrote to storage")
	}
	pre = queued
	pre.expire(queued.ExpiresAt)
	if pre.Status != nodeTaskExpired || pre.Text != "" {
		t.Fatalf("queued TTL did not expire and redact: %+v", pre)
	}

	invalidateNodeTasks(state, "node_a", now)
	if task := state.NodeTasks["queued"]; task.Status != nodeTaskCanceled || task.Text != "" {
		t.Fatalf("cancel: %+v", task)
	}
	if task := state.NodeTasks["leased"]; task.Status != nodeTaskReconciling || task.Challenge != "" {
		t.Fatalf("invalidate lease: %+v", task)
	}
	if state.NodeTasks["other"].Status != nodeTaskQueued {
		t.Fatal("task from unrelated node changed")
	}
	sweepNodeTasks(state, queued.ExpiresAt.Add(nodeTaskHistoryTTL).Add(-time.Nanosecond))
	if len(state.NodeTasks) != 3 || state.NodeTasks["other"].Status != nodeTaskExpired {
		t.Fatal("history should last through retention interval")
	}
	sweepNodeTasks(state, queued.ExpiresAt.Add(nodeTaskHistoryTTL))
	if len(state.NodeTasks) != 0 {
		t.Fatal("expired history was retained past its bound")
	}
}

func TestNodeTaskStrictInput(t *testing.T) {
	for _, bad := range []string{
		`null`, `[]`, `{"kind":null}`, `{"kind":1}`, `{"kind":"cpu-render-v1","kind":"cpu-summary-v1"}`,
		`{"Kind":"cpu-render-v1"}`, `{"kind":"cpu-render-v1","seed":"0"}`, `{} {}`, `{} null`, `{"kind":"cpu-render-v1",}`,
	} {
		if _, ok := decodeNodeTaskFields([]byte(bad), []string{"kind", "text"}); ok {
			t.Errorf("accepted invalid request %q", bad)
		}
	}
	for _, good := range []string{`{}`, `{"kind":"cpu-summary-v1","text":"你好\n世界"}`} {
		if _, ok := decodeNodeTaskFields([]byte(good), []string{"kind", "text"}); !ok {
			t.Errorf("rejected %q", good)
		}
	}
	if !validNodeTaskInput("Headline\r\nBody with\tspacing") || validNodeTaskInput("\t\n ") || validNodeTaskInput("bad\x1b") || validNodeTaskInput(strings.Repeat("你", 1334)) {
		t.Fatal("invalid UTF-8 input byte length or control policy")
	}
}

func TestNodeTaskCompletionKinds(t *testing.T) {
	t.Run("known SHA-256 answer", func(t *testing.T) {
		task := nodeTask{Kind: nodeTaskSHA, Challenge: strings.Repeat("00", 32)}
		known := "66687aadf862bd776c8fc18b8e9f8e20089714856ee233b3902a591d0d5f2925"
		if got, ok := task.completion(map[string]string{"outcome": "succeeded", "sha256": known}); !ok || got.SHA256 != known {
			t.Fatal("known answer did not verify")
		}
		for _, bad := range []string{strings.Repeat("0", 64), strings.ToUpper(known), known + "0", ""} {
			if _, ok := task.completion(map[string]string{"outcome": "succeeded", "sha256": bad}); ok {
				t.Errorf("accepted incorrect digest %q", bad)
			}
		}
	})
	t.Run("plain verbatim ordered excerpts", func(t *testing.T) {
		source := "第一件事。 Python runs locally. Unrelated detail. Last sentence."
		task := nodeTask{Kind: nodeTaskSummary, Text: source}
		summary := "第一件事。\nPython runs locally.\nLast sentence."
		if got, ok := task.completion(map[string]string{"outcome": "succeeded", "summary": summary}); !ok || got.Summary != summary {
			t.Fatal("verbatim summary rejected")
		}
		for _, bad := range []string{"Invented sentence.", "Last sentence.\n第一件事。", "Python runs\nruns locally", "Python runs\nPython runs", "Python runs\n", " Python runs", "", "\u0000", "Python\nruns\nlocally\ndetail", strings.Repeat("界", 342)} {
			if _, ok := task.completion(map[string]string{"outcome": "succeeded", "summary": bad}); ok {
				t.Errorf("accepted non-verbatim, unordered, overlapping or oversized summary %q", bad)
			}
		}
		for _, bad := range []map[string]string{
			{"outcome": "succeeded", "summary": summary, "sha256": ""}, {"outcome": "failed", "summary": "untrusted note"},
			{"outcome": "succeeded", "png": ""}, {"outcome": "other"},
		} {
			if _, ok := task.completion(bad); ok {
				t.Errorf("accepted incorrectly shaped result %v", bad)
			}
		}
		if result, ok := task.completion(map[string]string{"outcome": "failed"}); !ok || result != nil {
			t.Fatal("explicit fixed failure outcome rejected")
		}
	})
}

func TestNodeTaskPNGValidation(t *testing.T) {
	pngFixture := func(w, h int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		img.Set(0, 0, color.RGBA{R: 40, G: 80, B: 120, A: 255})
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	encode := base64.StdEncoding.EncodeToString
	valid := pngFixture(160, 90)
	clean, ok := normalizeNodeTaskPNG(encode(valid))
	if !ok {
		t.Fatal("valid fixed PNG was rejected")
	}
	cleanBytes, err := base64.StdEncoding.Strict().DecodeString(clean)
	if err != nil || !nodeTaskPNGChunks(cleanBytes) {
		t.Fatal("result was not clean base64 PNG")
	}
	img, err := png.Decode(bytes.NewReader(cleanBytes))
	if err != nil || img.At(0, 0) != (color.NRGBA{R: 40, G: 80, B: 120, A: 255}) {
		t.Fatalf("unexpected normalized pixels: %v; %v", img, err)
	}
	metadata := []byte("comment\x00untrusted metadata")
	chunk := make([]byte, 12+len(metadata))
	binary.BigEndian.PutUint32(chunk[:4], uint32(len(metadata)))
	copy(chunk[4:], "tEXt")
	copy(chunk[8:], metadata)
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	withMetadata := append(append(append([]byte{}, valid[:len(valid)-12]...), chunk...), valid[len(valid)-12:]...)
	badCRC := append([]byte{}, valid...)
	badCRC[len(badCRC)-1]++
	for name, bad := range map[string]string{
		"dimensions": encode(pngFixture(161, 90)), "oversize": strings.Repeat("A", nodeTaskPNGLimit+1),
		"non-base64": "not a PNG", "newlines": encode(valid) + "\n", "trailing data": encode(append(valid, 0)),
		"text metadata": encode(withMetadata), "bad CRC": encode(badCRC), "incomplete": encode(valid[:len(valid)-12]),
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := normalizeNodeTaskPNG(bad); ok {
				t.Fatal("bad PNG accepted")
			}
		})
	}
}

func TestNodeTaskPublicViewNeverDisclosesClaimSecrets(t *testing.T) {
	task := nodeTask{ID: "ntask_test", NodeID: "node_test", Tenant: "tenantSecret", Owner: "ownerSecret", Status: nodeTaskLeased, LeaseTag: "leaseSecret", Challenge: "challengeSecret", Text: "inputSecret", IdempotencyKey: "keySecret", RequestTag: "requestSecret"}
	raw, err := json.Marshal(task.public())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Secret") {
		t.Fatalf("public projection leaked storage inputs: %s", raw)
	}
	zero := 0
	claim, err := json.Marshal(nodeTaskClaimView{Kind: nodeTaskRender, Seed: &zero})
	if err != nil || !strings.Contains(string(claim), `"seed":0`) || strings.Contains(string(claim), "challenge") || strings.Contains(string(claim), "text") {
		t.Fatalf("render seed zero lost or wrong field leaked: %s; %v", claim, err)
	}
}

func TestNodeTaskHTTPAtomicLifecycle(t *testing.T) {
	accountPath, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(accountPath)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	if err := accounts.grantInitialPoints(context.Background(), f.store, f.at); err != nil {
		t.Fatal(err)
	}
	const origin, owner = "https://192.0.2.10:18443", "operator-a"
	h := (&API{Engine: f.engine, Origin: origin, PrivateAccounts: accounts, PublicBearer: true, NodesEnabled: true, NodeOperator: owner}).Handler()
	firstID, firstKey := "node_"+strings.Repeat("1", 48), "nkey_"+strings.Repeat("a", 48)
	otherID, otherKey := "node_"+strings.Repeat("2", 48), "nkey_"+strings.Repeat("b", 48)
	if err := f.store.Update(context.Background(), func(s *State) error {
		for _, pair := range [][2]string{{firstID, firstKey}, {otherID, otherKey}} {
			s.Nodes[pair[0]] = nodeRecord{ID: pair[0], Owner: owner, Tenant: accounts.users[owner].Tenant, TokenTag: nodeTag("key", pair[1]), Name: "Task fixture", Platform: "windows", Arch: "amd64", Version: "0.1.0", CreatedAt: f.at, LastSeenAt: f.at, ExpiresAt: f.at.Add(time.Hour), Capabilities: []string{nodeTaskSummary, nodeTaskSHA}}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	loginResponse := req(h, "POST", "/api/session", nil, `{"username":"operator-a","password":"test-private-password"}`, map[string]string{"Origin": origin})
	expect(t, loginResponse, 200)
	browserToken := unpack[struct {
		Token string `json:"session_token"`
	}](t, loginResponse).Token
	call := func(method, path, body, token, lease, nonce string) *httptest.ResponseRecorder {
		headers := map[string]string{"Origin": origin, "Authorization": "Bearer " + token}
		if lease != "" {
			headers["Node-Lease"] = lease
		}
		if nonce != "" {
			headers["Idempotency-Key"] = nonce
		}
		return req(h, method, path, nil, body, headers)
	}
	const claimPath = "/api/node/task/claim"
	listPath := "/api/nodes/" + firstID + "/tasks"
	makeTask := func(kindBody, nonce string) nodeTaskView {
		w := call("POST", listPath, kindBody, browserToken, "", nonce)
		expect(t, w, 201)
		return unpack[nodeTaskView](t, w)
	}
	claim := func() nodeTaskClaimView {
		w := call("POST", claimPath, `{}`, firstKey, "", "")
		expect(t, w, 200)
		return unpack[nodeTaskClaimView](t, w)
	}
	const summaryBody = `{"kind":"cpu-summary-v1","text":"  First sentence. Extra details. Last sentence.  "}`
	expect(t, call("POST", listPath, `{"kind":"cpu-render-v1"}`, browserToken, "", "capability"), 409)
	expect(t, call("POST", listPath, summaryBody, browserToken, "", ""), 400)
	first := makeTask(summaryBody, "first-key")
	if first.Status != nodeTaskQueued || first.Result != nil {
		t.Fatalf("created task is not queued: %+v", first)
	}
	w := call("POST", listPath, summaryBody, browserToken, "", "first-key")
	expect(t, w, 200)
	if unpack[nodeTaskView](t, w).ID != first.ID {
		t.Fatal("same key created a second task")
	}
	expect(t, call("POST", listPath, `{"kind":"cpu-summary-v1","text":"Changed body."}`, browserToken, "", "first-key"), 409)
	expect(t, call("POST", listPath, summaryBody, browserToken, "", "concurrent-key"), 409)
	expect(t, call("POST", claimPath, `{}`, browserToken, "", ""), 401)
	expect(t, call("GET", listPath, "", firstKey, "", ""), 401)
	expect(t, call("POST", claimPath, `{}`, otherKey, "", ""), 204)
	lease := claim()
	if lease.TaskID != first.ID || lease.Text != "First sentence. Extra details. Last sentence." || !nodeOpaque(lease.LeaseToken, "nlease_") || lease.Seed != nil || lease.Challenge != "" || !lease.LeaseExpiresAt.Equal(f.at.Add(30*time.Second)) {
		t.Fatalf("summary claim had invalid shape or timing (task %q)", lease.TaskID)
	}
	expect(t, call("POST", claimPath, `{}`, firstKey, "", ""), 204)
	statusPath := "/api/node/task/" + first.ID
	completionPath := statusPath + "/complete"
	expect(t, call("GET", statusPath, "", firstKey, "", ""), 404)
	expect(t, call("GET", statusPath, "", otherKey, lease.LeaseToken, ""), 404)
	expect(t, call("GET", statusPath, "", browserToken, lease.LeaseToken, ""), 401)
	expect(t, call("POST", completionPath, `{"outcome":"succeeded","summary":"Invented"}`, firstKey, lease.LeaseToken, ""), 400)
	const goodSummary = `{"outcome":"succeeded","summary":"First sentence.\nLast sentence."}`
	w = call("POST", completionPath, goodSummary, firstKey, lease.LeaseToken, "")
	expect(t, w, 200)
	if unpack[map[string]string](t, w)["status"] != nodeTaskSucceeded {
		t.Fatal("valid completion did not succeed")
	}
	expect(t, call("POST", completionPath, goodSummary, firstKey, lease.LeaseToken, ""), 409)
	w = call("GET", listPath, "", browserToken, "", "")
	expect(t, w, 200)
	for _, forbidden := range []string{lease.LeaseToken, firstKey, lease.Text, "lease_token", "Challenge", "IdempotencyKey"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatal("browser list disclosed a claim input or secret")
		}
	}
	items := unpack[struct {
		Items []nodeTaskView `json:"items"`
	}](t, w).Items
	if len(items) != 1 || items[0].Result == nil || items[0].Result.Summary != "First sentence.\nLast sentence." {
		t.Fatal("browser result snapshot missing")
	}
	w = call("POST", listPath, summaryBody, browserToken, "", "first-key")
	expect(t, w, 200)
	if unpack[nodeTaskView](t, w).Status != nodeTaskSucceeded {
		t.Fatal("replay after source scrub did not return original task")
	}

	second := makeTask(summaryBody, "second-key")
	lease = claim()
	w = call("POST", listPath+"/"+second.ID+"/cancel", `{}`, browserToken, "", "")
	expect(t, w, 200)
	if unpack[nodeTaskView](t, w).Status != nodeTaskReconciling {
		t.Fatal("cancel of leased work asserted an unknown stop")
	}
	statusPath = "/api/node/task/" + second.ID
	expect(t, call("POST", statusPath+"/complete", goodSummary, firstKey, lease.LeaseToken, ""), 409)
	expect(t, call("POST", claimPath, `{}`, firstKey, "", ""), 204)
	third := makeTask(summaryBody, "third-key")
	lease = claim()
	f.at = lease.LeaseExpiresAt
	statusPath = "/api/node/task/" + third.ID
	w = call("GET", statusPath, "", firstKey, lease.LeaseToken, "")
	expect(t, w, 200)
	if unpack[struct {
		Status string `json:"status"`
	}](t, w).Status != nodeTaskReconciling {
		t.Fatal("GET failed to project expired lease")
	}
	expect(t, call("POST", statusPath+"/complete", goodSummary, firstKey, lease.LeaseToken, ""), 409)
	expect(t, call("POST", claimPath, `{}`, firstKey, "", ""), 204)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if tsk := s.NodeTasks[third.ID]; tsk.Status != nodeTaskReconciling || tsk.Text != "" || tsk.LeaseTag == lease.LeaseToken {
			t.Fatal("claim sweep did not scrub expired source/tag")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, call("POST", "/api/nodes/"+firstID+"/revoke", `{}`, browserToken, "", ""), 204)
	expect(t, call("GET", statusPath, "", firstKey, lease.LeaseToken, ""), 401)
}
