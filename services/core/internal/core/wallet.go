package core

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	walletCodeInvite = "invite"
	walletCodePoints = "points"
	walletCodeTTL    = 24 * time.Hour
	walletCodeMax    = 1_000
	walletLimit      = 50
	walletMaxLimit   = 100
)

type walletConfig struct{ owner string }

// Indexed only by a token digest. Issuance and consumption fields are internal
// audit data; credits reference an independent ledger ID, not the token digest.
type walletCode struct {
	Kind, IssuedBy, UsedBy, UsedTenant, UsedKey, UsedRef string
	Points                                               int64
	IssuedAt, ExpiresAt, UsedAt                          time.Time
}

func walletCodeDigest(raw string) string { return digest("wallet-code\x00" + raw) }

func walletCodePrefix(kind string) string {
	switch kind {
	case walletCodeInvite:
		return "inv_"
	case walletCodePoints:
		return "pts_"
	default:
		return ""
	}
}

func validWalletCode(raw, kind string) bool {
	prefix := walletCodePrefix(kind)
	if prefix == "" || len(raw) != len(prefix)+48 || !strings.HasPrefix(raw, prefix) {
		return false
	}
	for _, b := range raw[len(prefix):] {
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

func (a *API) walletOwner(c *gin.Context) bool {
	username := c.GetString(usernameKey)
	if username == "" || a.Wallet == nil || username != a.Wallet.owner || a.PrivateAccounts == nil {
		return false
	}
	entry, ok := a.PrivateAccounts.users[username]
	return ok && entry.Tenant == tenantOf(c)
}

// Keep wallet output point-denominated even though the legacy ledger view
// includes a cents alias. Do not return any tenant, actor or code information.
type walletItem struct {
	RunID        string    `json:"run_id"`
	Type         string    `json:"type"`
	AmountPoints int64     `json:"amount_points"`
	Unit         string    `json:"unit"`
	At           time.Time `json:"at"`
}

type walletView struct {
	BalancePoints   int64             `json:"balance_points"`
	AvailablePoints int64             `json:"available_points"`
	HeldPoints      int64             `json:"held_points"`
	Unit            string            `json:"unit"`
	Items           []walletItem      `json:"items"`
	CanIssueCodes   bool              `json:"can_issue_codes"`
	CanManageAdmins bool              `json:"can_manage_admins,omitempty"`
	Precision       walletPrecision   `json:"precision"`
	ItemsMinor      []walletItemMinor `json:"items_minor"`
}

type walletPrecision struct {
	Unit      string `json:"unit"`
	Scale     int64  `json:"scale"`
	Balance   int64  `json:"balance_minor"`
	Available int64  `json:"available_minor"`
	Held      int64  `json:"held_minor"`
}

type walletItemMinor struct {
	RunID  string    `json:"run_id"`
	Type   string    `json:"type"`
	Amount int64     `json:"amount_minor"`
	Unit   string    `json:"unit"`
	At     time.Time `json:"at"`
}

const minorUnit = "point_minor"

func walletBalance(s *State, tenant string) walletPrecision {
	total, available := s.balanceMinor(tenant)
	return walletPrecision{Unit: minorUnit, Scale: pointScale, Balance: total, Available: available, Held: total - available}
}

func walletSnapshot(s *State, tenant, kind string, limit int, owner bool) walletView {
	precision := walletBalance(s, tenant)
	total, available := wholePoints(precision.Balance), wholePoints(precision.Available)
	out := walletView{
		BalancePoints: total, AvailablePoints: available, HeldPoints: total - available,
		Unit: pointUnit, Items: []walletItem{}, CanIssueCodes: owner,
		Precision: precision, ItemsMinor: []walletItemMinor{},
	}
	for i := len(s.Ledger) - 1; i >= 0 && (len(out.Items) < limit || len(out.ItemsMinor) < limit); i-- {
		row := s.Ledger[i]
		if row.Tenant == tenant && (kind == "" || row.Type == kind) {
			exact := row.amountMinor()
			if len(out.ItemsMinor) < limit {
				out.ItemsMinor = append(out.ItemsMinor, walletItemMinor{row.RunID, row.Type, exact, minorUnit, row.At})
			}
			if exact%pointScale == 0 && len(out.Items) < limit {
				out.Items = append(out.Items, walletItem{row.RunID, row.Type, exact / pointScale, pointUnit, row.At})
			}
		}
	}
	return out
}

func (a *API) wallet(c *gin.Context) {
	kind := c.Query("type")
	switch kind {
	case "", "credit", "freeze", "charge", "release":
	default:
		respondError(c, problem(400, "invalid_wallet_filter", "Unknown wallet activity type"))
		return
	}
	limit := walletLimit
	if value, present := c.GetQuery("limit"); present {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > walletMaxLimit {
			respondError(c, problem(400, "invalid_wallet_filter", "Wallet activity limit must be between 1 and 100"))
			return
		}
		limit = n
	}
	var out walletView
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		out = walletSnapshot(s, tenantOf(c), kind, limit, a.administers(c, s))
		out.CanManageAdmins = a.emailMode() && a.walletOwner(c)
		return nil
	})
	jsonOutput(c, http.StatusOK, out, err)
}

func (a *API) requireWalletOwner(c *gin.Context) bool {
	if !a.mayAdminister(c) {
		respondError(c, problem(403, "wallet_owner_required", "Administrator access required"))
		return false
	}
	return true
}

func (a *API) issueInviteCode(c *gin.Context) {
	if !a.requireWalletOwner(c) {
		return
	}
	if !a.registrationOpen() && !(a.emailMode() && a.publicRegistrationOpen()) {
		respondError(c, problem(503, "registration_unavailable", "Registration is not available"))
		return
	}
	var input *struct{}
	if !readJSON(c, &input, 128) {
		return
	}
	if input == nil {
		respondError(c, problem(400, "invalid_json", "Invalid JSON request"))
		return
	}
	a.issueWalletCode(c, walletCodeInvite, 0)
}

func (a *API) issuePointCode(c *gin.Context) {
	if !a.requireWalletOwner(c) {
		return
	}
	var input struct {
		Points int64 `json:"points"`
	}
	if !readJSON(c, &input, 256) {
		return
	}
	if input.Points < 1 || input.Points > walletCodeMax {
		respondError(c, problem(400, "invalid_wallet_points", "Points must be between 1 and 1000"))
		return
	}
	a.issueWalletCode(c, walletCodePoints, input.Points)
}

type issuedWalletCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (a *API) issueWalletCode(c *gin.Context, kind string, points int64) {
	raw, err := newID(walletCodePrefix(kind))
	if err != nil {
		respondError(c, err)
		return
	}
	key := walletCodeDigest(raw)
	var out issuedWalletCode
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		if !a.administers(c, s) {
			return problem(403, "wallet_owner_required", "Administrator access required")
		}
		at := a.Engine.now()
		if s.WalletCodes == nil {
			s.WalletCodes = make(map[string]walletCode)
		}
		if _, exists := s.WalletCodes[key]; exists {
			return errors.New("wallet code collision")
		}
		expiresAt := at.Add(walletCodeTTL)
		s.WalletCodes[key] = walletCode{Kind: kind, Points: points, IssuedBy: c.GetString(usernameKey), IssuedAt: at, ExpiresAt: expiresAt}
		out = issuedWalletCode{raw, expiresAt}
		return nil
	})
	jsonOutput(c, http.StatusCreated, out, err)
}

func invalidWalletCode() error {
	return problem(400, "invalid_wallet_code", "Code is invalid or no longer available")
}

func (a *API) redeemWalletCode(c *gin.Context) {
	actor, tenant := c.GetString(usernameKey), tenantOf(c)
	if a.PrivateAccounts == nil || actor == "" {
		respondError(c, problem(403, "wallet_account_required", "A verified account is required to redeem codes"))
		return
	}
	key, err := trialKey(c)
	if err != nil {
		respondError(c, err)
		return
	}
	var input struct {
		Code string `json:"code"`
	}
	if !readJSON(c, &input, 256) {
		return
	}
	if !validWalletCode(input.Code, walletCodePoints) {
		respondError(c, invalidWalletCode())
		return
	}
	codeKey := walletCodeDigest(input.Code)
	key = digest("wallet-redemption-key\x00" + key)
	ref, err := newID("redeem_")
	if err != nil {
		respondError(c, err)
		return
	}
	var out walletView
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		at := a.Engine.now()
		for recordedKey, record := range s.WalletCodes {
			if record.Kind != walletCodePoints || record.UsedAt.IsZero() || record.UsedTenant != tenant || record.UsedBy != actor || record.UsedKey != key {
				continue
			}
			if recordedKey != codeKey {
				return problem(409, "idempotency_conflict", "Idempotency-Key was already used for a different code")
			}
			// A successful retry deliberately returns the current snapshot. The
			// original credit is immutable and never applied twice.
			out = walletSnapshot(s, tenant, "", walletLimit, a.administers(c, s))
			out.CanManageAdmins = a.emailMode() && a.walletOwner(c)
			return nil
		}
		code, found := s.WalletCodes[codeKey]
		if !found || code.Kind != walletCodePoints || !code.UsedAt.IsZero() || !code.ExpiresAt.After(at) || code.Points < 1 || code.Points > walletCodeMax {
			return invalidWalletCode()
		}
		total, available := s.balanceMinor(tenant)
		if total > math.MaxInt64-code.Points*pointScale || available > math.MaxInt64-code.Points*pointScale {
			return problem(409, "wallet_balance_limit", "Wallet balance limit reached")
		}
		code.UsedAt, code.UsedBy, code.UsedTenant, code.UsedKey, code.UsedRef = at, actor, tenant, key, ref
		s.WalletCodes[codeKey] = code
		s.Ledger = append(s.Ledger, Ledger{Tenant: tenant, RunID: ref, Type: "credit", Amount: code.Points, At: at})
		out = walletSnapshot(s, tenant, "", walletLimit, a.administers(c, s))
		out.CanManageAdmins = a.emailMode() && a.walletOwner(c)
		return nil
	})
	jsonOutput(c, http.StatusOK, out, err)
}
