package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureWindowsRoute = "/api/node/downloads/windows"

func syntheticWindowsPE() []byte {
	// Structurally backed PE fixture; the section contains only a test marker.
	// This file is never executed and has no signature.
	x := make([]byte, 1024)
	put16 := func(at int, v uint16) { binary.LittleEndian.PutUint16(x[at:], v) }
	put32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(x[at:], v) }
	copy(x, "MZ")
	put32(60, 128)
	copy(x[128:], "PE\x00\x00")
	put16(132, 0x8664)
	put16(134, 1)
	put16(148, 240)
	put16(150, 2)
	put16(152, 0x20b)
	put32(152+16, 4096)
	put32(152+56, 8192)
	put32(152+60, 512)
	put16(152+68, 2)
	put32(152+108, 16)
	section := 152 + 240
	copy(x[section:], ".text")
	put32(section+8, 32)
	put32(section+12, 4096)
	put32(section+16, 512)
	put32(section+20, 512)
	put32(section+36, 0x60000020)
	copy(x[512:], "STRUCTURAL TEST ONLY")
	return x
}

func fixtureWindowsRelease(t *testing.T) (string, string, string, []byte) {
	t.Helper()
	return fixtureWindowsPackage(t, "base", syntheticWindowsPE())
}

func syntheticWindowsPEWithCertificateTable() []byte {
	raw := syntheticWindowsPE()
	// A structural placeholder in the test image, with no real signature.
	const securityDirectory = 152 + 112 + 4*8
	certificate := []byte{
		28, 0, 0, 0, 0, 2, 2, 0,
		0x30, 18, 0x06, 9, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02,
		0xa0, 5, 0x30, 3, 0x02, 1, 1, 0, 0, 0, 0,
	}
	binary.LittleEndian.PutUint32(raw[securityDirectory:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(raw[securityDirectory+4:], uint32(len(certificate)))
	return append(raw, certificate...)
}

func fixtureWindowsPackage(t *testing.T, profile string, p []byte) (string, string, string, []byte) {
	t.Helper()
	root := t.TempDir()
	terms := "仅供合成测试。\nSynthetic terms fixture; not an actual release.\n"
	m := windowsReleaseManifest{Schema: 2, Version: "0.3.0", Profile: profile, TermsVersion: "demo.1", TermsSHA256: releaseSHA([]byte(terms)), SHA256: releaseSHA(p), Size: int64(len(p))}
	raw := gpuTestJSON(t, m)
	for name, contents := range map[string][]byte{"manifest.json": []byte(raw), "windows-terms.txt": []byte(terms), windowsDownloadFilename: p} {
		if err := os.WriteFile(filepath.Join(root, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root, releaseSHA([]byte(raw)), terms, p
}

func TestApprovedWindowsReleasePinsExactArtifactAndTerms(t *testing.T) {
	root, pin, terms, installer := fixtureWindowsRelease(t)
	for _, input := range []string{"", strings.Repeat("0", 64)} {
		if _, err := loadApprovedWindowsRelease(root, input); err == nil {
			t.Fatal("accepted missing or mismatched approval")
		}
	}
	v, err := loadApprovedWindowsRelease(root, pin)
	if err != nil || !bytes.Equal(v["windows"].content, installer) || string(v["windows"].terms) != terms {
		t.Fatalf("fixture release did not load: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "windows-terms.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadApprovedWindowsRelease(root, pin); err == nil {
		t.Fatal("accepted changed terms")
	}
}

func TestWindowsConsentRejectsMalformedOrUnaccepted(t *testing.T) {
	_, pin, terms, p := fixtureWindowsRelease(t)
	in := windowsConsentInput{true, "0.3.0", releaseSHA(p), "demo.1", releaseSHA([]byte(terms)), pin}
	valid := gpuTestJSON(t, in)
	bad := []string{strings.ReplaceAll(valid, "true", "false"), strings.ReplaceAll(valid, "true", "null"),
		strings.Replace(valid, `"accepted":true`, `"accepted":false,"accepted":true`, 1),
		valid[:len(valid)-1] + `,"unexpected":true}`, valid + `{}`, valid + strings.Repeat(" ", 512)}
	for _, text := range append(bad, valid) {
		r := httptest.NewRequest("POST", fixtureWindowsRoute+"/consent", strings.NewReader(text))
		r.Header.Set("Content-Type", "application/json")
		got, err := windowsConsentFromRequest(r)
		if (err == nil) != (text == valid) || (err == nil && got != in) {
			t.Fatalf("unexpected consent parse outcome: %v", err)
		}
	}
}

func TestPostgresWindowsReleaseConsentPersistsAndScopesDownload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	f := setupGPU(t, nil)
	path, entries := testPrivateAccounts(t)
	sameTenant := entries[0]
	sameTenant.Username, sameTenant.InitialPoints = "operator-c", 0
	writeTestAccounts(t, path, append(entries, sameTenant))
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f.api.PrivateAccounts = accounts
	root, pin, terms, p := fixtureWindowsRelease(t)
	f.api.NodeDownloads, err = loadApprovedWindowsRelease(root, pin)
	if err != nil {
		t.Fatal(err)
	}
	open := func() *PGStore {
		t.Helper()
		pg, err := OpenPGStoreMode(ctx, dsn, modePrivate)
		if err != nil {
			t.Fatal(err)
		}
		f.api.Engine.Store = pg
		f.h = f.api.Handler()
		return pg
	}
	pg := open()
	defer func() { pg.Close() }()
	login := func(user string) map[string]string {
		w := req(f.h, "POST", "/api/session", nil, `{"username":"`+user+`","password":"test-private-password"}`, map[string]string{"Origin": gpuTestOrigin})
		expect(t, w, 200)
		token := unpack[struct {
			Token string `json:"session_token"`
		}](t, w).Token
		return map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + token}
	}
	a, b, c := login("operator-a"), login("operator-b"), login("operator-c")
	consent := windowsConsentInput{true, "0.3.0", releaseSHA(p), "demo.1", releaseSHA([]byte(terms)), pin}
	post := func(actor map[string]string, v windowsConsentInput, status int) {
		expect(t, req(f.h, "POST", fixtureWindowsRoute+"/consent", nil, gpuTestJSON(t, v), actor), status)
	}
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", nil), 401)
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", a), 403)
	expect(t, req(f.h, "GET", fixtureWindowsRoute+"/terms", nil, "", a), 200)
	declined := consent
	declined.Accepted = false
	post(a, declined, 400)
	stale := consent
	stale.TermsVersion = "demo.0"
	post(a, stale, 409)
	foreign := map[string]string{"Origin": "https://example.invalid", "Authorization": a["Authorization"]}
	post(foreign, consent, 403)
	post(a, consent, 204)
	post(a, consent, 204)
	var count int
	if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM core_windows_download_consents`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("receipt persistence or idempotency failure: %d %v", count, err)
	}
	pg.Close()
	pg = open()
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", b), 403)
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", c), 403)
	w := req(f.h, "GET", fixtureWindowsRoute, nil, "", a)
	expect(t, w, 200)
	if !bytes.Equal(w.Body.Bytes(), p) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("Content-Disposition"), windowsDownloadFilename) {
		t.Fatal("wrong installer or headers")
	}
	rangeHeaders := map[string]string{"Authorization": a["Authorization"], "Range": "bytes=0-8"}
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", rangeHeaders), 400)
	changed := f.api.NodeDownloads["windows"]
	changed.View.ManifestSHA256 = strings.Repeat("a", 64)
	f.api.NodeDownloads["windows"] = changed
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", a), 403)
	expect(t, req(f.h, "GET", fixtureWindowsRoute+"?token=bad", nil, "", a), 404)
	expect(t, req(f.h, "DELETE", "/api/session", nil, "", a), 204)
	expect(t, req(f.h, "GET", fixtureWindowsRoute, nil, "", a), 401)
}

func TestApprovedWindowsReleaseRejectsAmbiguousPinnedManifest(t *testing.T) {
	root, _, _, _ := fixtureWindowsRelease(t)
	path := filepath.Join(root, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	valid := strings.TrimSpace(string(raw))
	for name, invalid := range map[string]string{
		"case alias":           strings.Replace(valid, `"schema"`, `"SCHEMA"`, 1),
		"escaped alias":        strings.Replace(valid, `"schema"`, `"sch\u0065ma"`, 1),
		"duplicate":            valid[:len(valid)-1] + `,"schema":2}`,
		"escaped duplicate":    valid[:len(valid)-1] + `,"sch\u0065ma":2}`,
		"mixed case duplicate": valid[:len(valid)-1] + `,"Version":"0.3.0"}`,
		"unknown":              valid[:len(valid)-1] + `,"artifact":"foo.exe"}`,
		"missing":              strings.Replace(valid, `"schema":2,`, "", 1),
		"null":                 strings.Replace(valid, `"schema":2`, `"schema":null`, 1),
		"decimal":              strings.Replace(valid, `"schema":2`, `"schema":2.0`, 1),
		"trailing object":      valid + `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			if invalid == valid {
				t.Fatal("mutation did not change valid fixture")
			}
			if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadApprovedWindowsRelease(root, releaseSHA([]byte(invalid))); err == nil {
				t.Fatal("accepted ambiguous manifest even though pin matched fixture")
			}
		})
	}
}

func TestWindowsReleaseRejectsHollowAndNonfinalInputs(t *testing.T) {
	good := syntheticWindowsPE()
	if !isWindowsAMD64Installer(good) {
		t.Fatal("rejected structurally backed fixture")
	}
	empty := bytes.Clone(good)
	clear(empty[512:])
	wrongSection := bytes.Clone(good)
	clear(wrongSection[428:432])
	for _, bad := range [][]byte{good[:392], good[:513], empty, wrongSection} {
		if isWindowsAMD64Installer(bad) {
			t.Fatal("accepted an installer with no valid file-backed executable entry")
		}
	}
	for _, terms := range []string{"not approved for publication", "FOR INTERNAL TESTING", "禁止公开分发", "Draft terms", " \t\n", "a\x00b", "\xff"} {
		if finalWindowsReleaseTerms([]byte(terms)) {
			t.Fatalf("accepted non-final or invalid terms: %q", terms)
		}
	}
	root, pin, _, _ := fixtureWindowsRelease(t)
	if err := os.WriteFile(filepath.Join(root, "legacy.zip"), []byte("extra"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadApprovedWindowsRelease(root, pin); err == nil {
		t.Fatal("accepted an extra release directory file")
	}
}
