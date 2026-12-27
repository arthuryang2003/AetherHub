package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	modelCredentialNonceBytes = 12 // stdlib AES-GCM standard nonce size
	modelCredentialTagBytes   = 16 // stdlib AES-GCM standard tag size
	maxModelCredentialBytes   = 8192
)

var (
	errModelCredential = errors.New("model service credential unavailable")
	errModelServiceKey = errors.New("model service encryption key must be a readable regular file at an absolute path containing exactly 64 lowercase hex digits")
)

// ModelServiceScope must come from verified server-side identity, never request JSON.
// Kind separates platform-owned and personal registries even for the same account.
type ModelServiceScope struct {
	Kind     string `json:"kind"`
	OwnerID  string `json:"owner_id"`
	TenantID string `json:"tenant_id"`
}

func (s ModelServiceScope) Key() string {
	b, _ := json.Marshal([3]string{s.Kind, s.OwnerID, s.TenantID})
	return string(b)
}

func (s ModelServiceScope) valid() bool {
	return (s.Kind == "personal" || s.Kind == "platform") && validModelServiceIdentity(s.OwnerID) && validModelServiceIdentity(s.TenantID)
}

func validModelServiceIdentity(s string) bool {
	return len(s) > 0 && len(s) <= 256 && utf8.ValidString(s) && s == strings.TrimSpace(s) && !strings.ContainsRune(s, 0)
}

// ModelServiceRecord is an internal persistence record, not an HTTP response.
// Public projections must use only the safe metadata and Credential.Configured().
type ModelServiceRecord struct {
	ID           string                             `json:"id"`
	Scope        ModelServiceScope                  `json:"scope"`
	Name         string                             `json:"name"`
	ProviderKind string                             `json:"provider_kind"`
	BaseURL      string                             `json:"base_url"`
	Enabled      bool                               `json:"enabled"`
	Revision     uint64                             `json:"revision"`
	Models       map[string]ModelServiceModelRecord `json:"models"`
	Credential   ModelServiceCredential             `json:"credential_envelope"`
}

// ModelServiceCredentialTarget binds the key to its canonical stored provider
// and URL. Reading a modified destination from storage cannot forward the key.
type ModelServiceCredentialTarget struct {
	ProviderKind string
	BaseURL      string
}

func (r ModelServiceRecord) CredentialTarget() ModelServiceCredentialTarget {
	return ModelServiceCredentialTarget{ProviderKind: r.ProviderKind, BaseURL: r.BaseURL}
}

func (t ModelServiceCredentialTarget) valid() bool {
	return validModelServiceIdentity(t.ProviderKind) && len(t.BaseURL) > 0 && len(t.BaseURL) <= 2048 && utf8.ValidString(t.BaseURL) && !strings.ContainsRune(t.BaseURL, 0)
}

type ModelServiceModelRecord struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Revision uint64 `json:"revision"`
}

type ModelServiceDefaultRecord struct {
	Scope     ModelServiceScope `json:"scope"`
	ServiceID string            `json:"service_id"`
	ModelID   string            `json:"model_id"`
}

// ModelServiceCredential holds only an encrypted envelope. No plaintext is part
// of state, its before-images, or SQL arguments. Keep the envelope off HTTP DTOs.
type ModelServiceCredential struct {
	Revision uint64
	sealed   []byte
}

func (c ModelServiceCredential) Configured() bool {
	return c.Revision > 0 && c.Revision <= math.MaxInt64 && len(c.sealed) > modelCredentialNonceBytes+modelCredentialTagBytes && len(c.sealed) <= modelCredentialNonceBytes+modelCredentialTagBytes+maxModelCredentialBytes
}

func (c ModelServiceCredential) valid() bool {
	return c.Configured() || (c.Revision == 0 && len(c.sealed) == 0)
}

type modelServiceCredentialDocument struct {
	Revision uint64 `json:"revision"`
	Sealed   []byte `json:"sealed,omitempty"`
}

func (c ModelServiceCredential) MarshalJSON() ([]byte, error) {
	return json.Marshal(modelServiceCredentialDocument{Revision: c.Revision, Sealed: c.sealed})
}

func (c *ModelServiceCredential) UnmarshalJSON(b []byte) error {
	var doc modelServiceCredentialDocument
	if err := json.Unmarshal(b, &doc); err != nil {
		return errModelCredential
	}
	*c = ModelServiceCredential{Revision: doc.Revision, sealed: doc.Sealed}
	return nil
}

func (ModelServiceCredential) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "[redacted model service credential]")
}
func (ModelServiceCredential) LogValue() slog.Value {
	return slog.StringValue("[redacted model service credential]")
}

type ModelServiceCipher struct {
	aead        cipher.AEAD
	dispatchKey [32]byte
}

func (*ModelServiceCipher) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "[redacted model service cipher]")
}
func (*ModelServiceCipher) LogValue() slog.Value {
	return slog.StringValue("[redacted model service cipher]")
}

// LoadModelServiceCipher never creates a key or substitutes an in-memory key.
// The key file is operator-configured: 64 lowercase hex digits, optionally LF
// or CRLF, with no BOM or other whitespace. The absolute path must identify a
// regular file, not a symlink. Mount and back up the key separately.
func LoadModelServiceCipher(path string) (*ModelServiceCipher, error) {
	if !filepath.IsAbs(path) {
		return nil, errModelServiceKey
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errModelServiceKey
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errModelServiceKey
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errModelServiceKey
	}
	raw, err := io.ReadAll(io.LimitReader(f, 67))
	defer clear(raw)
	if err != nil {
		return nil, errModelServiceKey
	}
	if (len(raw) == 66 && raw[64] == '\r' && raw[65] == '\n') || (len(raw) == 65 && raw[64] == '\n') {
		raw = raw[:64]
	}
	if len(raw) != 64 {
		return nil, errModelServiceKey
	}
	for _, b := range raw {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return nil, errModelServiceKey
		}
	}
	var key [32]byte
	defer clear(key[:])
	if _, err := hex.Decode(key[:], raw); err != nil {
		return nil, errModelServiceKey
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, errModelServiceKey
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errModelServiceKey
	}
	derive := hmac.New(sha256.New, key[:])
	_, _ = derive.Write([]byte("aetherhub:model-dispatch-fingerprint:v1"))
	return &ModelServiceCipher{aead: aead, dispatchKey: [32]byte(derive.Sum(nil))}, nil
}

func (c *ModelServiceCipher) dispatchFingerprint(payload []byte) string {
	mac := hmac.New(sha256.New, c.dispatchKey[:])
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func modelServiceCredentialAAD(scope ModelServiceScope, serviceID string, revision uint64, target ModelServiceCredentialTarget) []byte {
	// Domain and unambiguous framing allow delimiters in verified IDs without
	// changing which owner/tenant/service tuple the credential is bound to.
	aad := []byte("aetherhub:model-service-credential:v1\x00")
	for _, field := range []string{scope.Kind, scope.OwnerID, scope.TenantID, serviceID, target.ProviderKind, target.BaseURL} {
		aad = binary.BigEndian.AppendUint16(aad, uint16(len(field)))
		aad = append(aad, field...)
	}
	return binary.BigEndian.AppendUint64(aad, revision)
}

func (c *ModelServiceCipher) Seal(scope ModelServiceScope, serviceID string, revision uint64, target ModelServiceCredentialTarget, plaintext string) (ModelServiceCredential, error) {
	if c == nil || c.aead == nil || !scope.valid() || !validModelServiceIdentity(serviceID) || !target.valid() || revision == 0 || revision > math.MaxInt64 || len(plaintext) == 0 || len(plaintext) > maxModelCredentialBytes {
		return ModelServiceCredential{}, errModelCredential
	}
	nonce := make([]byte, c.aead.NonceSize(), c.aead.NonceSize()+c.aead.Overhead()+len(plaintext))
	if _, err := rand.Read(nonce); err != nil {
		return ModelServiceCredential{}, errModelCredential
	}
	key := []byte(plaintext)
	defer clear(key)
	sealed := c.aead.Seal(nonce, nonce, key, modelServiceCredentialAAD(scope, serviceID, revision, target))
	return ModelServiceCredential{Revision: revision, sealed: sealed}, nil
}

func (c *ModelServiceCipher) Open(scope ModelServiceScope, serviceID string, target ModelServiceCredentialTarget, credential ModelServiceCredential) (string, error) {
	if c == nil || c.aead == nil || !scope.valid() || !validModelServiceIdentity(serviceID) || !target.valid() || !credential.Configured() {
		return "", errModelCredential
	}
	n := c.aead.NonceSize()
	plain, err := c.aead.Open(nil, credential.sealed[:n], credential.sealed[n:], modelServiceCredentialAAD(scope, serviceID, credential.Revision, target))
	if err != nil {
		return "", errModelCredential
	}
	defer clear(plain)
	return string(plain), nil
}

// validateModelServicesState is also used by FileStore before committing a
// write. It keeps provider destinations from silently inheriting old keys.
func validateModelServicesState(before, after *State) error {
	if before == nil || after == nil {
		return errors.New("model service state unavailable")
	}
	for id, v := range after.ModelServices {
		if old, ok := before.ModelServices[id]; ok {
			if old.ID != v.ID || old.Scope != v.Scope {
				return errors.New("model service identity is immutable")
			}
			if v.Revision < old.Revision {
				return errors.New("model service revision cannot regress")
			}
			if old.Credential.Configured() && old.CredentialTarget() != v.CredentialTarget() && v.Credential.Revision <= old.Credential.Revision {
				return errors.New("model service destination change requires a new credential")
			}
			if v.Credential.Revision < old.Credential.Revision || (v.Credential.Revision == old.Credential.Revision && !sameModelServiceCredential(v.Credential, old.Credential)) {
				return errors.New("model service credential changes require a new revision")
			}
			for key, model := range v.Models {
				if oldModel, ok := old.Models[key]; ok && model.Revision < oldModel.Revision {
					return errors.New("model revision cannot regress")
				}
			}
		}
		if id != v.ID || !validModelServiceIdentity(id) || !v.Scope.valid() || !v.CredentialTarget().valid() || v.Revision == 0 || v.Revision > math.MaxInt64 || !v.Credential.valid() || (v.Enabled && !v.Credential.Configured()) {
			return errors.New("invalid model service record")
		}
		for key, model := range v.Models {
			if key != model.ID || !validModelServiceIdentity(key) || model.Revision == 0 || model.Revision > math.MaxInt64 {
				return errors.New("invalid model record")
			}
		}
	}
	for key, v := range after.ModelServiceDefaults {
		svc, ok := after.ModelServices[v.ServiceID]
		if !ok || !v.Scope.valid() || key != v.Scope.Key() || svc.Scope != v.Scope {
			return errors.New("invalid model service default scope")
		}
		if model, ok := svc.Models[v.ModelID]; !ok || !model.Enabled || !svc.Enabled || !svc.Credential.Configured() {
			return errors.New("model service default does not reference an enabled model")
		}
	}
	return nil
}

func sameModelServiceCredential(a, b ModelServiceCredential) bool {
	return bytes.Equal(a.sealed, b.sealed)
}

func loadModelServices(ctx context.Context, tx pgx.Tx, namespace string, state *State) error {
	rows, err := tx.Query(ctx, `SELECT id, scope_kind, owner_id, tenant_id, revision, credential_revision, credential_envelope, details
		FROM core_model_services WHERE namespace=$1`, namespace)
	if err != nil {
		return err
	}
	if state.ModelServices == nil {
		state.ModelServices = make(map[string]ModelServiceRecord)
	}
	for rows.Next() {
		var v ModelServiceRecord
		var revision, credentialRevision int64
		var doc []byte
		if err := rows.Scan(&v.ID, &v.Scope.Kind, &v.Scope.OwnerID, &v.Scope.TenantID, &revision, &credentialRevision, &v.Credential.sealed, &doc); err != nil {
			rows.Close()
			return err
		}
		var details modelServiceDetails
		if err := json.Unmarshal(doc, &details); err != nil {
			rows.Close()
			return errors.New("invalid model service metadata")
		}
		v.Revision, v.Credential.Revision = uint64(revision), uint64(credentialRevision)
		v.Name, v.ProviderKind, v.BaseURL, v.Enabled, v.Models = details.Name, details.ProviderKind, details.BaseURL, details.Enabled, details.Models
		state.ModelServices[v.ID] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT scope_kind, owner_id, tenant_id, service_id, model_id FROM core_model_service_defaults WHERE namespace=$1`, namespace)
	if err != nil {
		return err
	}
	defer rows.Close()
	if state.ModelServiceDefaults == nil {
		state.ModelServiceDefaults = make(map[string]ModelServiceDefaultRecord)
	}
	for rows.Next() {
		var v ModelServiceDefaultRecord
		if err := rows.Scan(&v.Scope.Kind, &v.Scope.OwnerID, &v.Scope.TenantID, &v.ServiceID, &v.ModelID); err != nil {
			return err
		}
		state.ModelServiceDefaults[v.Scope.Key()] = v
	}
	return rows.Err()
}

// SQL metadata deliberately cannot serialize credentials, even accidentally.
type modelServiceDetails struct {
	Name         string                             `json:"name"`
	ProviderKind string                             `json:"provider_kind"`
	BaseURL      string                             `json:"base_url"`
	Enabled      bool                               `json:"enabled"`
	Models       map[string]ModelServiceModelRecord `json:"models"`
}

func persistModelServices(ctx context.Context, tx pgx.Tx, namespace string, before, after *State) error {
	if err := validateModelServicesState(before, after); err != nil {
		return err
	}
	if err := persistMap(before.ModelServices, after.ModelServices, func(id string) error {
		_, err := tx.Exec(ctx, `DELETE FROM core_model_services WHERE namespace=$1 AND id=$2`, namespace, id)
		return err
	}, func(id string, v ModelServiceRecord) error {
		details, err := json.Marshal(modelServiceDetails{v.Name, v.ProviderKind, v.BaseURL, v.Enabled, v.Models})
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO core_model_services (namespace,id,scope_kind,owner_id,tenant_id,revision,credential_revision,credential_envelope,details)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)
			ON CONFLICT (namespace,id) DO UPDATE SET revision=EXCLUDED.revision,credential_revision=EXCLUDED.credential_revision,
			credential_envelope=EXCLUDED.credential_envelope,details=EXCLUDED.details
			WHERE core_model_services.scope_kind=EXCLUDED.scope_kind AND core_model_services.owner_id=EXCLUDED.owner_id AND core_model_services.tenant_id=EXCLUDED.tenant_id`,
			namespace, id, v.Scope.Kind, v.Scope.OwnerID, v.Scope.TenantID, int64(v.Revision), int64(v.Credential.Revision), v.Credential.sealed, details)
		if err == nil && tag.RowsAffected() != 1 {
			return errors.New("model service identity is immutable")
		}
		return err
	}); err != nil {
		return err
	}
	return persistMap(before.ModelServiceDefaults, after.ModelServiceDefaults, func(key string) error {
		scope := before.ModelServiceDefaults[key].Scope
		_, err := tx.Exec(ctx, `DELETE FROM core_model_service_defaults WHERE namespace=$1 AND scope_kind=$2 AND owner_id=$3 AND tenant_id=$4`, namespace, scope.Kind, scope.OwnerID, scope.TenantID)
		return err
	}, func(_ string, v ModelServiceDefaultRecord) error {
		_, err := tx.Exec(ctx, `INSERT INTO core_model_service_defaults (namespace,scope_kind,owner_id,tenant_id,service_id,model_id) VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (namespace,scope_kind,owner_id,tenant_id) DO UPDATE SET service_id=EXCLUDED.service_id,model_id=EXCLUDED.model_id`,
			namespace, v.Scope.Kind, v.Scope.OwnerID, v.Scope.TenantID, v.ServiceID, v.ModelID)
		return err
	})
}
