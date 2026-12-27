package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func fixtureUnsignedCUDA(t *testing.T) map[string]nodeArtifact {
	t.Helper()
	dir := t.TempDir()
	raw := syntheticWindowsPE()
	terms := []byte(windowsTestTermsHeader + "Synthetic unsigned test. 未签名测试。尊重 Windows SmartScreen 的系统策略。\n")
	manifest := windowsTestManifest{
		windowsReleaseManifest: windowsReleaseManifest{
			Schema: 4, Version: "0.3.0", Profile: windowsTestProfile, TermsVersion: "cuda-unsigned-test-1",
			TermsSHA256: releaseSHA(terms), SHA256: releaseSHA(raw), Size: int64(len(raw)),
		},
		Unsigned: true, TermsSize: int64(len(terms)), DistributionPolicy: windowsTestPolicy,
	}
	data := []byte(gpuTestJSON(t, manifest))
	for name, body := range map[string][]byte{windowsTestDownloadFilename: raw, "windows-terms.txt": terms, "manifest.json": data} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pkg, err := loadApprovedWindowsTester(dir, releaseSHA(data), windowsTestPolicy)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

func TestEmailWindowsCertificateTableBoundary(t *testing.T) {
	if hasWindowsCertificateTable(syntheticWindowsPE()) || !hasWindowsCertificateTable(syntheticWindowsPEWithCertificateTable()) {
		t.Fatal("certificate-table presence was classified incorrectly")
	}
	const directory = 152 + 112 + 4*8
	for _, offset := range []uint32{512, 1025, 1 << 30} {
		raw := syntheticWindowsPEWithCertificateTable()
		binary.LittleEndian.PutUint32(raw[directory:], offset)
		if hasWindowsCertificateTable(raw) {
			t.Fatalf("accepted certificate table at invalid PE offset %d", offset)
		}
	}
	raw := syntheticWindowsPEWithCertificateTable()
	raw[1024+8] = 0
	if hasWindowsCertificateTable(raw) {
		t.Fatal("accepted malformed CMS data in the certificate table")
	}
}

func TestPostgresEmailWindowsInviteQualification(t *testing.T) {
	f := setupEmailAuth(t)
	f.api.EmailAuth.operatorUsername = "operator-a"
	f.api.NodeOperator = "operator-b"
	const adminEmail = "file-owner@example.test"
	if err := f.pg.provisionEmailOperator(context.Background(), adminEmail, f.api.PrivateAccounts.users["operator-a"], f.now); err != nil {
		t.Fatal(err)
	}
	owner, _ := f.login(t, adminEmail)
	member, _ := f.login(t, "download-invite@example.test")
	const oldEmail = "previously-eligible@example.test"
	old := account{Username: "grandfathered-user", Tenant: "grandfathered-tenant", Name: "Synthetic prior member"}
	if err := f.pg.Update(context.Background(), func(s *State) error {
		s.Registered[old.Username] = registeredAccount{account: old, SelfRegistered: true, CredentialVersion: 1, CreatedAt: f.now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.pool.Exec(context.Background(),
		"INSERT INTO auth_email_identities(email, username, tenant_id, created_at) VALUES ($1,$2,$3,$4)", oldEmail, old.Username, old.Tenant, f.now); err != nil {
		t.Fatal(err)
	}
	grandfathered, _ := f.login(t, oldEmail)

	signed := func(t *testing.T, profile string, installer []byte) map[string]nodeArtifact {
		t.Helper()
		root, pin, _, _ := fixtureWindowsPackage(t, profile, installer)
		pkg, err := loadApprovedWindowsRelease(root, pin)
		if err != nil {
			t.Fatal(err)
		}
		return pkg
	}
	listed := func(t *testing.T, path string, login *http.Cookie) []nodeDownloadView {
		t.Helper()
		w := req(f.h, "GET", path, login, "", nil)
		expect(t, w, 200)
		out := unpack[struct {
			Downloads        []nodeDownloadView `json:"downloads"`
			InternalTestOnly bool               `json:"internal_test_only"`
		}](t, w)
		if !out.InternalTestOnly || out.Downloads == nil {
			t.Fatal("email-cookie catalog did not advertise internal testing")
		}
		return out.Downloads
	}
	for _, profile := range []string{"base", "cuda", windowsTestProfile} {
		t.Run(profile, func(t *testing.T) {
			if profile == windowsTestProfile {
				f.api.NodeDownloads = fixtureUnsignedCUDA(t)
			} else {
				f.api.NodeDownloads = signed(t, profile, syntheticWindowsPEWithCertificateTable())
			}
			release := f.api.NodeDownloads["windows"]
			path := fixtureWindowsRoute
			if len(listed(t, "/api/node/downloads", nil)) != 0 || len(listed(t, "/api/node/downloads", member)) != 0 ||
				len(listed(t, "/api/nodes/capabilities", owner)) != 0 {
				t.Fatal("private package metadata leaked in discovery")
			}
			for _, cookie := range []*http.Cookie{member, grandfathered} {
				views := listed(t, "/api/nodes/capabilities", cookie)
				if len(views) != 1 || views[0].Channel != "internal-test" || views[0].Profile != profile ||
					views[0].Unsigned != (profile == windowsTestProfile) {
					t.Fatal("eligible account did not receive the internal release")
				}
			}
			for _, p := range []string{path, path + "/terms"} {
				expect(t, req(f.h, "GET", p, nil, "", nil), 401)
				expect(t, req(f.h, "GET", p, owner, "", nil), 404)
			}
			w := req(f.h, "GET", path+"/terms", member, "", nil)
			expect(t, w, 200)
			terms := unpack[struct{ Release nodeDownloadView }](t, w)
			if terms.Release.Channel != "internal-test" {
				t.Fatal("terms response omitted the internal channel")
			}
			requireEmailError(t, req(f.h, "GET", path, member, "", nil), 403, "windows_terms_required")
			view := release.View
			input := map[string]any{"accepted": true, "version": view.Version, "sha256": view.SHA256,
				"terms_version": view.TermsVersion, "terms_sha256": view.TermsSHA256, "manifest_sha256": view.ManifestSHA256}
			expect(t, req(f.h, "POST", path+"/consent", owner, gpuTestJSON(t, input), f.origin), 404)
			if view.Unsigned {
				requireEmailError(t, req(f.h, "POST", path+"/consent", member, gpuTestJSON(t, input), f.origin), 400, "windows_consent_invalid")
				input["unsigned_risk_accepted"] = true
			}
			expect(t, req(f.h, "POST", path+"/consent", member, gpuTestJSON(t, input), f.origin), 204)
			w = req(f.h, "GET", path, member, "", nil)
			expect(t, w, 200)
			if !bytes.Equal(w.Body.Bytes(), release.content) {
				t.Fatal("download differs from the approved installer bytes")
			}
			expect(t, req(f.h, "GET", path, owner, "", nil), 404)
			requireEmailError(t, req(f.h, "GET", path, grandfathered, "", nil), 403, "windows_terms_required")
		})
	}

	f.api.NodeDownloads = signed(t, "base", syntheticWindowsPE())
	if len(listed(t, "/api/nodes/capabilities", member)) != 0 {
		t.Fatal("unsigned base must not be listed as an internal release")
	}
	expect(t, req(f.h, "GET", fixtureWindowsRoute+"/terms", member, "", nil), 404)
	expect(t, req(f.h, "POST", fixtureWindowsRoute+"/consent", member, "{}", f.origin), 404)
	expect(t, req(f.h, "GET", fixtureWindowsRoute, member, "", nil), 404)
	f.api.NodeDownloads = signed(t, "base", syntheticWindowsPEWithCertificateTable())
	var username string
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT username FROM auth_email_identities WHERE email=$1", "download-invite@example.test").Scan(&username); err != nil {
		t.Fatal(err)
	}
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+username+"/revoke", owner, "{}", f.origin), 204)
	expect(t, req(f.h, "GET", fixtureWindowsRoute, member, "", nil), 401)
}
