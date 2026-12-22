package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

const modelServiceTestSecret = "synthetic-test-marker-no-supplier-calls-920563"

func writeModelServiceTestKey(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server-key")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func modelServiceTestCipher(t *testing.T) (string, *ModelServiceCipher) {
	t.Helper()
	path := writeModelServiceTestKey(t, strings.Repeat("5e3a", 16)+"\n")
	cipher, err := LoadModelServiceCipher(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, cipher
}

func TestModelServiceCipherKeyFileStrict(t *testing.T) {
	key := strings.Repeat("01ab", 16)
	for _, ending := range []string{"", "\n", "\r\n"} {
		if _, err := LoadModelServiceCipher(writeModelServiceTestKey(t, key+ending)); err != nil {
			t.Fatal("valid key file rejected")
		}
	}
	for _, c := range []struct{ name, body string }{
		{"short", key[:63]}, {"long", key + "0"}, {"uppercase", strings.ToUpper(key)}, {"BOM", "\ufeff" + key},
		{"CR only", key + "\r"}, {"double newline", key + "\n\n"}, {"space", key + " "},
		{"invalid hex", "g" + key[1:]}, {"raw bytes", strings.Repeat("\x01", 32)}, {"malformed UTF-8", "\xff" + key[1:]},
	} {
		t.Run(c.name, func(t *testing.T) {
			if cipher, err := LoadModelServiceCipher(writeModelServiceTestKey(t, c.body)); cipher != nil || !errors.Is(err, errModelServiceKey) {
				t.Fatal("invalid key file accepted")
			}
		})
	}
	for _, path := range []string{"", "relative-key", t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		if cipher, err := LoadModelServiceCipher(path); cipher != nil || !errors.Is(err, errModelServiceKey) {
			t.Fatal("missing or nonregular file did not fail closed")
		}
	}
}

func TestModelServiceCipherRejectsSymlink(t *testing.T) {
	path, _ := modelServiceTestCipher(t)
	alias := filepath.Join(t.TempDir(), "server-key-alias")
	if err := os.Symlink(path, alias); err != nil {
		t.Skip("OS does not permit creating a symlink for this test")
	}
	if cipher, err := LoadModelServiceCipher(alias); cipher != nil || !errors.Is(err, errModelServiceKey) {
		t.Fatal("symlink key file accepted")
	}
}

func TestModelServiceCredentialBoundAndRedacted(t *testing.T) {
	path, cipher := modelServiceTestCipher(t)
	scope := ModelServiceScope{Kind: "personal", OwnerID: "account|name", TenantID: "tenant"}
	const id = "service_test"
	target := ModelServiceCredentialTarget{ProviderKind: "openai-compatible", BaseURL: "https://example.invalid/v1"}
	stored, err := cipher.Seal(scope, id, 7, target, modelServiceTestSecret)
	if err != nil || !stored.Configured() {
		t.Fatal("seal failed", err)
	}
	second, err := cipher.Seal(scope, id, 7, target, modelServiceTestSecret)
	if err != nil || bytes.Equal(stored.sealed[:modelCredentialNonceBytes], second.sealed[:modelCredentialNonceBytes]) {
		t.Fatal("seal did not produce independent nonces")
	}
	encoded, err := json.Marshal(stored)
	if err != nil || bytes.Contains(encoded, []byte(modelServiceTestSecret)) || bytes.Contains(stored.sealed, []byte(modelServiceTestSecret)) {
		t.Fatal("envelope contained plaintext or failed serialization")
	}
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("fixture", "credential", stored, "cipher", cipher)
	for _, projection := range []string{fmt.Sprintf("%v %+v %#v", stored, stored, stored), logs.String()} {
		if strings.Contains(projection, modelServiceTestSecret) || strings.Contains(projection, hex.EncodeToString(stored.sealed)) || !strings.Contains(projection, "redacted") {
			t.Fatal("credential or cipher did not redact from log format")
		}
	}
	var reloaded ModelServiceCredential
	if err := json.Unmarshal(encoded, &reloaded); err != nil {
		t.Fatal(err)
	}
	reopened, err := LoadModelServiceCipher(path)
	if err != nil {
		t.Fatal(err)
	}
	if plaintext, err := reopened.Open(scope, id, target, reloaded); err != nil || plaintext != modelServiceTestSecret {
		t.Fatal("credential failed to open using stable key file")
	}
	for _, wrongScope := range []ModelServiceScope{
		{Kind: "personal", OwnerID: "different-owner", TenantID: scope.TenantID},
		{Kind: "personal", OwnerID: scope.OwnerID, TenantID: "different-tenant"},
		{Kind: "platform", OwnerID: scope.OwnerID, TenantID: scope.TenantID},
		{Kind: "personal", OwnerID: "account", TenantID: "name|tenant"},
	} {
		if plaintext, err := cipher.Open(wrongScope, id, target, reloaded); plaintext != "" || !errors.Is(err, errModelCredential) {
			t.Fatal("credential accepted wrong scope")
		}
	}
	if plaintext, err := cipher.Open(scope, "other-service", target, reloaded); plaintext != "" || !errors.Is(err, errModelCredential) {
		t.Fatal("credential accepted wrong service")
	}
	for _, wrongTarget := range []ModelServiceCredentialTarget{
		{ProviderKind: target.ProviderKind, BaseURL: "https://other.invalid/v1"},
		{ProviderKind: "other-provider", BaseURL: target.BaseURL},
	} {
		if plaintext, err := cipher.Open(scope, id, wrongTarget, reloaded); plaintext != "" || !errors.Is(err, errModelCredential) {
			t.Fatal("credential accepted a changed provider destination")
		}
	}
	revisionChanged := reloaded
	revisionChanged.Revision++
	if plaintext, err := cipher.Open(scope, id, target, revisionChanged); plaintext != "" || !errors.Is(err, errModelCredential) {
		t.Fatal("credential accepted changed revision")
	}
	rotated, err := cipher.Seal(scope, id, reloaded.Revision+1, target, "synthetic-rotated-key")
	if err != nil {
		t.Fatal(err)
	}
	if plaintext, err := cipher.Open(scope, id, target, rotated); plaintext != "synthetic-rotated-key" || err != nil {
		t.Fatal("key rotation failed")
	}
	rotated.sealed = reloaded.sealed
	if plaintext, err := cipher.Open(scope, id, target, rotated); plaintext != "" || !errors.Is(err, errModelCredential) {
		t.Fatal("old envelope accepted against rotated revision")
	}
	for _, pos := range []int{0, modelCredentialNonceBytes, len(reloaded.sealed) - 1} {
		changed := ModelServiceCredential{Revision: reloaded.Revision, sealed: bytes.Clone(reloaded.sealed)}
		changed.sealed[pos] ^= 1
		if plaintext, err := cipher.Open(scope, id, target, changed); plaintext != "" || !errors.Is(err, errModelCredential) {
			t.Fatal("tampered envelope accepted")
		}
	}
	wrong, err := LoadModelServiceCipher(writeModelServiceTestKey(t, strings.Repeat("7b", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if plaintext, err := wrong.Open(scope, id, target, reloaded); plaintext != "" || !errors.Is(err, errModelCredential) {
		t.Fatal("wrong server key accepted")
	}
}

func modelServiceFixture(t *testing.T, c *ModelServiceCipher) (ModelServiceRecord, ModelServiceDefaultRecord) {
	t.Helper()
	scope := ModelServiceScope{Kind: "personal", OwnerID: "member", TenantID: "test-tenant"}
	const id = "test-service"
	target := ModelServiceCredentialTarget{ProviderKind: "openai-compatible", BaseURL: "https://example.invalid/v1"}
	credential, err := c.Seal(scope, id, 1, target, modelServiceTestSecret)
	if err != nil {
		t.Fatal(err)
	}
	service := ModelServiceRecord{ID: id, Scope: scope, Name: "Fixture", ProviderKind: target.ProviderKind, BaseURL: target.BaseURL, Enabled: true, Revision: 1, Credential: credential,
		Models: map[string]ModelServiceModelRecord{"model-1": {ID: "model-1", Name: "Fixture model", Model: "mock-model", Enabled: true, Revision: 1}}}
	return service, ModelServiceDefaultRecord{Scope: scope, ServiceID: id, ModelID: "model-1"}
}

func exerciseModelServiceStore(t *testing.T, store Store, ctx context.Context, service ModelServiceRecord, def ModelServiceDefaultRecord) {
	t.Helper()
	if err := store.Update(ctx, func(s *State) error {
		s.ModelServices[service.ID], s.ModelServiceDefaults[def.Scope.Key()] = service, def
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*State){
		func(s *State) {
			v := s.ModelServices[service.ID]
			v.Scope.OwnerID = "other"
			s.ModelServices[service.ID] = v
		},
		func(s *State) {
			v := s.ModelServices[service.ID]
			v.Scope.TenantID = "other"
			s.ModelServices[service.ID] = v
		},
		func(s *State) {
			v := s.ModelServices[service.ID]
			v.Scope.Kind = "platform"
			s.ModelServices[service.ID] = v
		},
		func(s *State) {
			v := s.ModelServices[service.ID]
			v.BaseURL = "https://other.invalid/v1"
			v.Revision++
			s.ModelServices[service.ID] = v
		},
		func(s *State) {
			v := s.ModelServices[service.ID]
			v.Credential = ModelServiceCredential{}
			s.ModelServices[service.ID] = v
		},
		func(s *State) {
			foreign := def
			foreign.Scope.OwnerID = "other"
			s.ModelServiceDefaults[foreign.Scope.Key()] = foreign
		},
	} {
		if err := store.Update(ctx, func(s *State) error { edit(s); return nil }); err == nil {
			t.Fatal("store accepted invalid model service mutation")
		}
	}
	rollback := errors.New("reject transaction")
	if err := store.Update(ctx, func(s *State) error {
		delete(s.ModelServiceDefaults, def.Scope.Key())
		delete(s.ModelServices, service.ID)
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal("store did not return rollback")
	}
	if err := store.Update(ctx, func(s *State) error {
		v := s.ModelServices[service.ID]
		v.Name = "Metadata updated"
		v.Revision++
		s.ModelServices[service.ID] = v
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertModelServiceReopened(t *testing.T, store Store, ctx context.Context, cipher *ModelServiceCipher, service ModelServiceRecord, def ModelServiceDefaultRecord) {
	t.Helper()
	if err := store.Read(ctx, func(s *State) error {
		got, has := s.ModelServices[service.ID]
		if !has || got.Scope != service.Scope || got.Name != "Metadata updated" || got.Revision != 2 || got.Credential.Revision != 1 || s.ModelServiceDefaults[def.Scope.Key()] != def || got.Models[def.ModelID].Model != "mock-model" {
			return errors.New("model service metadata or credential revision failed to survive restart")
		}
		if plaintext, err := cipher.Open(service.Scope, service.ID, got.CredentialTarget(), got.Credential); err != nil || plaintext != modelServiceTestSecret {
			return errors.New("could not authenticate durable model service credential")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestModelServiceFileStorePersistsOnlyCiphertext(t *testing.T) {
	ctx := context.Background()
	_, cipher := modelServiceTestCipher(t)
	service, def := modelServiceFixture(t, cipher)
	path := filepath.Join(t.TempDir(), "state.json")
	store, err := OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	exerciseModelServiceStore(t, store, ctx, service, def)
	store.Close()
	contents, err := os.ReadFile(path)
	if err != nil || bytes.Contains(contents, []byte(modelServiceTestSecret)) {
		t.Fatal("file store leaked plaintext or could not be inspected")
	}
	store, err = OpenFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertModelServiceReopened(t, store, ctx, cipher, service, def)
}

func TestPostgresModelServiceUpgradePreservesPrivateSignupAndCiphertext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	legacy, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, legacy, migrationFiles())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 7); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO core_namespaces(namespace) VALUES ('private')`,
		`INSERT INTO core_registered_accounts(namespace,username,details) VALUES ('private','member','{"tenant_id":"test-tenant","SelfRegistered":true}')`,
		`INSERT INTO core_wallet_codes(namespace,code_hash,details) VALUES ('private','used-code','{"UsedBy":"member","UsedAt":"2026-01-01T00:00:00Z"}')`,
		`INSERT INTO core_chat_conversations(namespace,id,details) VALUES ('private','chat-before','{"Owner":"member","Tenant":"test-tenant"}')`,
	} {
		if _, err := legacy.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	_, cipher := modelServiceTestCipher(t)
	service, def := modelServiceFixture(t, cipher)
	store, err := OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	exerciseModelServiceStore(t, store, ctx, service, def)
	store.Close()
	var envelope []byte
	var metadata string
	if err := legacy.QueryRowContext(ctx, `SELECT credential_envelope, details::text FROM core_model_services WHERE namespace='private' AND id=$1`, service.ID).Scan(&envelope, &metadata); err != nil || !bytes.Equal(envelope, service.Credential.sealed) || bytes.Contains(envelope, []byte(modelServiceTestSecret)) || strings.Contains(metadata, modelServiceTestSecret) || strings.Contains(metadata, "credential") {
		t.Fatal("database stored something besides a separate encrypted credential envelope and safe metadata")
	}
	// Older binaries can keep operating against the additive schema without
	// touching the new tables; simulate an old chat write before reopening.
	if _, err := legacy.ExecContext(ctx, `INSERT INTO core_chat_conversations (namespace,id,details) VALUES ('private','chat-while-rolled-back','{"Owner":"member","Tenant":"test-tenant"}')`); err != nil {
		t.Fatal(err)
	}
	store, err = OpenPGStoreMode(ctx, dsn, "private")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertModelServiceReopened(t, store, ctx, cipher, service, def)
	if err := store.Read(ctx, func(s *State) error {
		if s.Registered["member"].Tenant != "test-tenant" || !s.Registered["member"].SelfRegistered || s.WalletCodes["used-code"].UsedAt.IsZero() || s.Chats["chat-before"].Owner != "member" || s.Chats["chat-while-rolled-back"].Owner != "member" {
			return errors.New("additive migration or old schema write lost signup, wallet, or chat")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Simulated PostgreSQL metadata corruption must not make the genuine key
	// usable at a different HTTPS destination or affect loading legacy state.
	if _, err := legacy.ExecContext(ctx, `UPDATE core_model_services SET details=jsonb_set(details, '{base_url}', to_jsonb($2::text)) WHERE namespace='private' AND id=$1`, service.ID, "https://other.invalid/v1"); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(ctx, func(s *State) error {
		got := s.ModelServices[service.ID]
		if got.BaseURL == service.BaseURL {
			return errors.New("fixture did not modify stored destination")
		}
		if plaintext, err := cipher.Open(got.Scope, got.ID, got.CredentialTarget(), got.Credential); plaintext != "" || !errors.Is(err, errModelCredential) {
			return errors.New("changed stored destination could decrypt the credential")
		}
		if !s.Registered["member"].SelfRegistered {
			return errors.New("legacy signup state could not be loaded with unavailable credential")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	demo, err := OpenPGStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer demo.Close()
	if err := demo.Read(ctx, func(s *State) error {
		if len(s.ModelServices) != 0 || len(s.ModelServiceDefaults) != 0 || len(s.Registered) != 0 {
			return errors.New("private registry or signup data visible in demo namespace")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
