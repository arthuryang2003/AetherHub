package core

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	modeDemo = "demo"
	modePrivate = "private"
	accountFileLimit = 1 << 20
	maxInitialPoints = 1_000_000_000
)

var accountID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
var accountHash = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)

type account struct {
	Username string `json:"username"`
	Tenant string `json:"tenant_id"`
	Name string `json:"display_name"`
	PasswordHash string `json:"password_hash"`
	InitialPoints int64 `json:"initial_points,omitempty"`
}

type accountSet struct {
	users map[string]account
	tenants map[string]account
	fallbackHash string
}

type demoAccount struct{ Tenant, Name, Password string }

var demoAccounts = map[string]demoAccount{
	"merchant-a": {"merchant-a", "演示商户 A", "merchant-a-demo"},
	"merchant-b": {"merchant-b", "演示商户 B", "merchant-b-demo"},
}

func readAccounts(path string) (*accountSet, error) {
	if path == "" {
		return nil, errors.New("CORE_ACCOUNTS_FILE is required in private API mode")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > accountFileLimit {
		return nil, errors.New("CORE_ACCOUNTS_FILE must be a readable regular file no larger than 1 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("CORE_ACCOUNTS_FILE could not be opened")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, accountFileLimit+1))
	if err != nil || len(data) > accountFileLimit || !utf8.Valid(data) {
		return nil, errors.New("CORE_ACCOUNTS_FILE could not be read as bounded UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var entries []account
	if err := dec.Decode(&entries); err != nil || len(entries) == 0 {
		return nil, errors.New("CORE_ACCOUNTS_FILE must contain a nonempty JSON account array")
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("CORE_ACCOUNTS_FILE has trailing content")
	}
	out := &accountSet{users: make(map[string]account, len(entries)), tenants: make(map[string]account, len(entries))}
	for i, entry := range entries {
		invalid := func() (*accountSet, error) { return nil, fmt.Errorf("invalid CORE_ACCOUNTS_FILE entry %d", i+1) }
		if !accountID.MatchString(entry.Username) || !accountID.MatchString(entry.Tenant) || strings.TrimSpace(entry.Name) == "" || !validText(entry.Name, 200) || entry.InitialPoints < 0 || entry.InitialPoints > maxInitialPoints {
			return invalid()
		}
		if _, reserved := demoAccounts[entry.Tenant]; reserved {
			return invalid()
		}
		if _, reserved := demoAccounts[entry.Username]; reserved {
			return invalid()
		}
		if !accountHash.MatchString(entry.PasswordHash) {
			return invalid()
		}
		cost, err := bcrypt.Cost([]byte(entry.PasswordHash))
		if err != nil || cost < bcrypt.DefaultCost || cost > 14 {
			return invalid()
		}
		if _, exists := out.users[entry.Username]; exists {
			return invalid()
		}
		if previous, exists := out.tenants[entry.Tenant]; exists {
			if previous.Name != entry.Name || (previous.InitialPoints != 0 && entry.InitialPoints != 0 && previous.InitialPoints != entry.InitialPoints) {
				return invalid()
			}
			if entry.InitialPoints > previous.InitialPoints {
				out.tenants[entry.Tenant] = entry
			}
		} else {
			out.tenants[entry.Tenant] = entry
		}
		out.users[entry.Username] = entry
		if out.fallbackHash == "" {
			out.fallbackHash = entry.PasswordHash
		}
	}
	return out, nil
}

func (a *API) authenticate(username, password string) (string, bool) {
	if a.PrivateAccounts == nil {
		entry, ok := demoAccounts[username]
		return entry.Tenant, ok && subtle.ConstantTimeCompare([]byte(password), []byte(entry.Password)) == 1
	}
	if password == "" || len(password) > 72 {
		return "", false
	}
	entry, ok := a.PrivateAccounts.users[username]
	hash := entry.PasswordHash
	if !ok {
		hash = a.PrivateAccounts.fallbackHash
	}
	valid := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	return entry.Tenant, ok && valid
}

func (a *API) tenantName(tenant string) (string, bool) {
	if a.PrivateAccounts == nil {
		entry, ok := demoAccounts[tenant]
		return entry.Name, ok
	}
	entry, ok := a.PrivateAccounts.tenants[tenant]
	return entry.Name, ok
}

// The initial grant is an immutable noncash credit. The append and existence
// check share the same transaction, including when two API instances start.
func (a *accountSet) grantInitialPoints(ctx context.Context, store Store, at time.Time) error {
	if a == nil {
		return nil
	}
	grants := map[string]int64{}
	for tenant, entry := range a.tenants {
		if entry.InitialPoints > 0 {
			grants[tenant] = entry.InitialPoints
		}
	}
	if len(grants) == 0 {
		return nil
	}
	return store.Update(ctx, func(s *State) error {
		for _, row := range s.Ledger {
			if row.Type == "credit" && row.RunID == "" {
				delete(grants, row.Tenant)
			}
		}
		for tenant, amount := range grants {
			s.Ledger = append(s.Ledger, Ledger{Tenant: tenant, Type: "credit", Amount: amount, At: at})
		}
		return nil
	})
}
