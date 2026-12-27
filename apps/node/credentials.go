package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"aetherhub/node/internal/nodeendpoint"
)

const credName = "node-auth.v2"
const legacyCredName = "node-auth.v1"
const credentialMax = 8192

var errLegacyCredential = errors.New("older device authorization is preserved; pair again for this endpoint")

var errCredential = errors.New("node credential is unavailable or unsafe; pair again only after revoking the previous node")

type credential struct {
	NodeID    string    `json:"node_id"`
	Token     string    `json:"node_token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (c credential) valid(now time.Time) bool {
	return nodeID.MatchString(c.NodeID) && nodeToken.MatchString(c.Token) && c.ExpiresAt.After(now)
}

type storedCredential struct {
	credential
	Origin  string `json:"origin"`
	Profile string `json:"profile"`
}

func endpointDirectory(name string) string { return name + nodeendpoint.DataSuffix() }

func privateDir() (string, error) { return privateDirNamed(endpointDirectory("AetherHubNode")) }

func privateDirNamed(name string) (string, error) {
	base, e := platformBase()
	if e != nil || !filepath.IsAbs(base) {
		return "", errCredential
	}
	dir := filepath.Join(base, name)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", errCredential
	}
	info, e := os.Lstat(dir)
	if e != nil || !validPrivateInfo(info, true) {
		return "", errCredential
	}
	return dir, nil
}

func saveCredential(dir string, c credential) error {
	if !c.valid(time.Now()) {
		return errCredential
	}
	b, e := json.Marshal(storedCredential{credential: c, Origin: origin, Profile: filepath.Base(dir)})
	if e != nil {
		return errCredential
	}
	return writeProtected(filepath.Join(dir, credName), b)
}

func writeProtected(p string, b []byte) error {
	b, e := protect(b)
	if e != nil || len(b) > credentialMax {
		return errCredential
	}
	// Never overwrite an existing node identity. Direct exclusively created
	// local file with sync; on crash, reject the partial file instead of replaying.
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return errCredential
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(p)
		}
	}()
	if _, e = f.Write(b); e != nil {
		return errCredential
	}
	if e = f.Sync(); e != nil {
		return errCredential
	}
	if e = f.Close(); e != nil {
		return errCredential
	}
	ok = true
	return nil
}

func loadCredential(dir string, now time.Time) (credential, error) {
	var record storedCredential
	var c credential
	p := filepath.Join(dir, credName)
	b, e := readProtected(p)
	if os.IsNotExist(e) {
		if _, legacyErr := os.Lstat(filepath.Join(dir, legacyCredName)); legacyErr == nil {
			return c, errLegacyCredential
		}
	}
	if e != nil || json.Unmarshal(b, &record) != nil || record.Origin != origin || record.Profile != filepath.Base(dir) || !record.credential.valid(now) {
		return c, errCredential
	}
	return record.credential, nil
}

func readProtected(p string) ([]byte, error) {
	// OS-specific safe opener refuses links where supported. Same-file check
	// defends against swapping the entry between Lstat and the open.
	info, e := os.Lstat(p)
	if os.IsNotExist(e) {
		return nil, os.ErrNotExist
	}
	if e != nil || !validPrivateInfo(info, false) || info.Size() > credentialMax {
		return nil, errCredential
	}
	f, e := openPrivate(p)
	if e != nil {
		return nil, errCredential
	}
	defer f.Close()
	openInfo, e := f.Stat()
	if e != nil || !validPrivateInfo(openInfo, false) || !os.SameFile(info, openInfo) {
		return nil, errCredential
	}
	b, e := io.ReadAll(io.LimitReader(f, credentialMax+1))
	if e != nil || len(b) > credentialMax {
		return nil, errCredential
	}
	b, e = unprotect(b)
	if e != nil || len(b) > credentialMax {
		return nil, errCredential
	}
	return b, nil
}

func forgetCredential(dir string) error {
	p := filepath.Join(dir, credName)
	fi, e := os.Lstat(p)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil || !validPrivateInfo(fi, false) {
		return errCredential
	}
	if e = os.Remove(p); e != nil {
		return errCredential
	}
	return nil
}
