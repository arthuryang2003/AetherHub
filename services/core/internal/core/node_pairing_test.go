package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNodeDevicePairingSingleDeliveryStrictScopeAndRevocation(t *testing.T) {
	f := setupGPU(t, nil)
	machine := map[string]string{"Origin": gpuTestOrigin}
	const startPath = "/api/node/device/start"
	const pollPath = "/api/node/device/poll"
	const device = `{"name":"Fixture workstation","platform":"windows","arch":"amd64","version":"0.1.0"}`
	expect(t, req(f.h, "POST", startPath, nil, device, machine), 503)
	f.api.NodesEnabled, f.api.NodeOperator = true, "operator-a"
	f.h = f.api.Handler()
	expect(t, req(f.h, "POST", startPath, nil, device, nil), 403)
	expect(t, req(f.h, "POST", startPath, nil, device, f.operator), 403)
	w := req(f.h, "POST", startPath, nil, device, machine)
	expect(t, w, 201)
	p := unpack[struct {
		Secret string `json:"device_secret"`
		Code   string `json:"user_code"`
		URI    string `json:"verification_uri"`
	}](t, w)
	if !nodeOpaque(p.Secret, "ndev_") || normalizeNodeUserCode(p.Code) != p.Code || p.URI != gpuTestOrigin+"/?node=pair" {
		t.Fatal("invalid pairing challenge")
	}
	input := `{"device_secret":"` + p.Secret + `"}`
	w = req(f.h, "POST", pollPath, nil, input, machine)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"pending"`) {
		t.Fatal("pending pairing unexpectedly approved")
	}
	expect(t, req(f.h, "POST", pollPath, nil, input, machine), 429)
	approval := `{"user_code":"` + p.Code + `"}`
	expect(t, req(f.h, "POST", "/api/nodes/pair/approve", nil, approval, f.other), 404)
	w = req(f.h, "POST", "/api/nodes/pair/inspect", nil, approval, f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), p.Secret) {
		t.Fatal("inspection exposed device secret")
	}
	w = req(f.h, "POST", "/api/nodes/pair/approve", nil, approval, f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), "node_token") {
		t.Fatal("browser received node bearer")
	}
	f.at = f.at.Add(nodePollInterval)
	type result struct {
		Status string `json:"status"`
		Token  string `json:"node_token"`
		Node   string `json:"node_id"`
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := req(f.h, "POST", pollPath, nil, input, machine)
			expect(t, w, 200)
			results[i] = unpack[result](t, w)
		}(i)
	}
	wg.Wait()
	var node result
	winners := 0
	for _, v := range results {
		if v.Status == "approved" {
			node = v
			winners++
		} else if v.Token != "" {
			t.Fatal("denial included token")
		}
	}
	if winners != 1 || !nodeOpaque(node.Token, "nkey_") || !nodeOpaque(node.Node, "node_") {
		t.Fatal("pairing delivered zero or multiple credentials")
	}
	expect(t, req(f.h, "GET", "/api/session", nil, "", map[string]string{"Authorization": "Bearer " + node.Token}), 401)
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, `{}`, f.operator), 401)
	bearer := map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + node.Token}
	w = req(f.h, "POST", "/api/node/heartbeat", nil, `{"capabilities":["cpu-summary-v1","cpu-render-v1"]}`, bearer)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"online"`) {
		t.Fatal("heartbeat failed")
	}
	w = req(f.h, "GET", "/api/nodes", nil, "", f.other)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("another operator saw node")
	}
	expect(t, req(f.h, "POST", "/api/nodes/"+node.Node+"/revoke", nil, `{}`, f.other), 404)
	f.at = f.at.Add(nodeOnlineTTL)
	w = req(f.h, "GET", "/api/nodes", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"offline"`) || strings.Contains(w.Body.String(), node.Token) {
		t.Fatal("stale online or browser token leak")
	}
	disk, e := os.ReadFile(f.path)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(disk), node.Token) || strings.Contains(string(disk), p.Secret) || strings.Contains(string(disk), p.Code) {
		t.Fatal("plaintext node/pairing secret persisted")
	}
	f.store.Close()
	store, e := OpenFileStore(f.path)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	f.store, f.engine.Store = store, store
	expect(t, req(f.h, "POST", "/api/node/pause", nil, `{}`, bearer), 200)
	expect(t, req(f.h, "POST", "/api/nodes/"+node.Node+"/revoke", nil, `{}`, f.operator), 204)
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, `{}`, bearer), 401)
	if e := store.Read(context.Background(), func(s *State) error {
		if len(s.Nodes) != 1 || s.Nodes[node.Node].RevokedAt.IsZero() || len(s.Ledger) != 1 || len(s.Runs) != 0 {
			t.Fatal("node lifecycle affected account funding")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}

func TestNodeDownloadOnlyServesExactVerifiedBytes(t *testing.T) {
	f := setupGPU(t, nil)
	dir := t.TempDir()
	artifact := []byte{'P', 'K', 3, 4, 1, 2, 3}
	sum := sha256.Sum256(artifact)
	manifest := `{"version":"0.2.0","artifacts":[{"platform":"windows","sha256":"` + hex.EncodeToString(sum[:]) + `","size_bytes":7}]}`
	p := filepath.Join(dir, nodeArtifactNames["windows"])
	if e := os.WriteFile(p, artifact, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0600); e != nil {
		t.Fatal(e)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(strings.Replace(manifest, "0.2.0", "0.1.0", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNodeDownloads(dir); err == nil {
		t.Fatal("historical CPU-only package accepted for publication")
	}
	if err := os.WriteFile(manifestPath, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, e := loadNodeDownloads(dir)
	if e != nil {
		t.Fatal(e)
	}
	f.api.NodeDownloads = loaded
	f.h = f.api.Handler()
	if e := os.WriteFile(p, []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadNodeDownloads(dir); e == nil {
		t.Fatal("modified artifact accepted")
	}
	w := req(f.h, "GET", "/api/node/downloads/windows", nil, "", nil)
	expect(t, w, 401)
	if bytes.Contains(w.Body.Bytes(), artifact) || w.Header().Get("Content-Disposition") != "" || !bytes.Equal(loaded["windows"].content, artifact) {
		t.Fatal("legacy ZIP exposed or verified bytes changed")
	}
	expect(t, req(f.h, "GET", "/api/node/downloads/linux", nil, "", nil), 404)
	expect(t, req(f.h, "GET", "/api/node/downloads/windows?file=foo", nil, "", nil), 401)
}

func TestPostgresNodePairAndRevocationPersist(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	store, err := OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	err = store.Update(ctx, func(s *State) error {
		s.NodePairings["tag"] = nodePairing{Status: "used", CodeTag: "code", ExpiresAt: at.Add(time.Minute)}
		s.Nodes["node_fixture"] = nodeRecord{ID: "node_fixture", Tenant: "tenant", Owner: "owner", TokenTag: "credential-tag", RevokedAt: at, ExpiresAt: at.Add(time.Hour)}
		return nil
	})
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err = OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Read(ctx, func(s *State) error {
		if s.NodePairings["tag"].Status != "used" || !s.Nodes["node_fixture"].RevokedAt.Equal(at) {
			t.Fatal("node security state lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if e := store.Update(ctx, func(s *State) error {
		p := s.NodePairings["tag"]
		p.Status = "approved"
		s.NodePairings["tag"] = p
		return nil
	}); e == nil {
		t.Fatal("used pairing rearmed")
	}
	if e := store.Update(ctx, func(s *State) error {
		p := s.Nodes["node_fixture"]
		p.RevokedAt = time.Time{}
		s.Nodes[p.ID] = p
		return nil
	}); e == nil {
		t.Fatal("revoked node rearmed")
	}
}
