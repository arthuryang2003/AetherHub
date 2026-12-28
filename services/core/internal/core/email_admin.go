package core

import (
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const emailAdminKey = "email-admin"

func (a *API) emailAdmin(member registeredAccount) bool {
	return a.emailMode() && a.Wallet != nil && member.EmailAdminSince != nil &&
		!member.EmailAdminSince.IsZero() && member.EmailInviteAccepted &&
		member.Tenant != "" && member.CredentialVersion > 0 && member.RevokedAt.IsZero()
}

// The middleware flag is only an early rejection. Every privileged write also
// checks the active session and the current grant inside the state transaction.
func (a *API) mayAdminister(c *gin.Context) bool {
	return a.walletOwner(c) || (a.emailMode() && c.GetBool(emailAdminKey))
}

func (a *API) administers(c *gin.Context, s *State) bool {
	member := s.Registered[c.GetString(usernameKey)]
	return a.walletOwner(c) || (a.emailAdmin(member) && member.Tenant == tenantOf(c))
}

func (a *API) adminStore(c *gin.Context) *PGStore {
	c.Header("Cache-Control", "no-store")
	if !a.emailMode() || !a.walletOwner(c) {
		respondError(c, problem(403, "owner_required", "Only the configured owner may manage administrators"))
		return nil
	}
	pg, ok := a.Engine.Store.(*PGStore)
	if !ok || pg.namespace != authModeEmailCookie {
		respondError(c, emailUnavailable())
		return nil
	}
	return pg
}

func (a *API) listEmailAdmins(c *gin.Context) {
	pg := a.adminStore(c)
	if pg == nil {
		return
	}
	ctx := c.Request.Context()
	rows, err := pg.pool.Query(ctx, `SELECT i.email, r.details FROM auth_email_identities i
		JOIN core_registered_accounts r ON i.username=r.username AND i.tenant_id=r.details->>'tenant_id'
		WHERE r.namespace=$1 AND r.details ? 'email_admin_since' ORDER BY i.email`, pg.namespace)
	if err != nil {
		respondEmailError(c, err)
		return
	}
	defer rows.Close()
	admins := []string{}
	for rows.Next() {
		var address string
		var member registeredAccount
		if err := rows.Scan(&address, &member); err != nil {
			respondEmailError(c, err)
			return
		}
		if a.emailAdmin(member) {
			admins = append(admins, address)
		}
	}
	if err := rows.Err(); err != nil {
		respondEmailError(c, err)
		return
	}
	c.JSON(200, gin.H{"admins": admins})
}

func (a *API) changeEmailAdmin(c *gin.Context) {
	pg := a.adminStore(c)
	if pg == nil {
		return
	}
	var in struct {
		Email  string `json:"email"`
		Action string `json:"action"`
	}
	if !readJSON(c, &in, 1024) {
		return
	}
	email := normalizeMailbox(in.Email)
	if email == "" || (in.Action != "grant" && in.Action != "remove") {
		respondError(c, problem(400, "invalid_admin_request", "Supply a valid mailbox and action"))
		return
	}
	ctx := c.Request.Context()
	unavailable := problem(409, "admin_target_unavailable", "An active registered email account is required")
	err := pgx.BeginTxFunc(ctx, pg.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := emailLock(ctx, tx, email); err != nil {
			return err
		}
		var username, tenant string
		err := tx.QueryRow(ctx, "SELECT username, tenant_id FROM auth_email_identities WHERE email=$1", email).Scan(&username, &tenant)
		if errors.Is(err, pgx.ErrNoRows) {
			return unavailable
		}
		if err != nil {
			return err
		}
		return pg.updateTx(ctx, tx, func(s *State) error {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
			member, ok := s.Registered[username]
			if !ok || member.Tenant != tenant || username == a.Wallet.owner || !member.EmailInviteAccepted ||
				!member.RevokedAt.IsZero() || member.CredentialVersion < 1 {
				return unavailable
			}
			if in.Action == "grant" {
				if member.EmailAdminSince == nil {
					at := a.Engine.now()
					member.EmailAdminSince = &at
				}
			} else {
				member.EmailAdminSince = nil
			}
			s.Registered[username] = member
			return nil
		})
	})
	if err != nil {
		respondEmailError(c, err)
		return
	}
	c.JSON(200, gin.H{"admin": in.Action == "grant"})
}
