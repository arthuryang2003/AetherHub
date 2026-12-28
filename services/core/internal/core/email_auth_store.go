package core

import (
	"context"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const emailDatabaseName = "aetherhub_v2"

type emailChallenge struct {
	id, email, source, tag string
	inviteKey              string
	created, expires       time.Time
	deliver                bool
}

type emailRateError struct{ delay time.Duration }

func (e emailRateError) Error() string { return "email rate limit reached" }

// Lock order is mailbox, then either the send-budget lock or the business
// namespace. The email tables are never loaded by a normal business operation.
func emailLock(ctx context.Context, tx pgx.Tx, email string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(81327, hashtext($1))`, email)
	return err
}

func (p *PGStore) reserveEmailChallenge(ctx context.Context, ch *emailChallenge, allowNew bool, hourly int, a *API) error {
	return pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := emailLock(ctx, tx, ch.email); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(81328, 0)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM auth_email_challenges WHERE created_at <= $1`, ch.created.Add(-24*time.Hour)); err != nil {
			return err
		}
		window := ch.created.Add(-publicRegistrationWindow)
		hour := ch.created.Add(-time.Hour)
		var cooldown, emailOldest, sourceOldest, globalOldest *time.Time
		var emailCount, sourceCount, globalCount int
		err := tx.QueryRow(ctx, `SELECT
			max(created_at) FILTER (WHERE email=$1 AND delivery <> 'failed'),
			min(created_at) FILTER (WHERE email=$1),
			count(*) FILTER (WHERE email=$1),
			min(created_at) FILTER (WHERE source_tag=$2 AND created_at>$3),
			count(*) FILTER (WHERE source_tag=$2 AND created_at>$3),
			min(created_at) FILTER (WHERE created_at>$3),
			count(*) FILTER (WHERE created_at>$3)
			FROM auth_email_challenges WHERE created_at>$4`,
			ch.email, ch.source, window, hour).Scan(&cooldown, &emailOldest, &emailCount, &sourceOldest, &sourceCount, &globalOldest, &globalCount)
		if err != nil {
			return err
		}
		var delay time.Duration
		for _, limit := range []struct {
			at      *time.Time
			window  time.Duration
			blocked bool
		}{
			{cooldown, emailResend, true},
			{emailOldest, time.Hour, emailCount >= hourly},
			{sourceOldest, publicRegistrationWindow, sourceCount >= publicRegistrationPerClient},
			{globalOldest, publicRegistrationWindow, globalCount >= publicRegistrationPerWindow},
		} {
			if limit.at != nil && limit.blocked {
				delay = max(delay, limit.at.Add(limit.window).Sub(ch.created))
			}
		}
		if delay > 0 {
			return emailRateError{delay}
		}

		delivery := "pending"
		if ch.inviteKey != "" {
			var invite walletCode
			var issuer registeredAccount
			err := tx.QueryRow(ctx, `SELECT w.details, COALESCE(r.details, '{}'::jsonb)
				FROM core_wallet_codes w LEFT JOIN core_registered_accounts r
				ON r.namespace=w.namespace AND r.username=w.details->>'IssuedBy'
				WHERE w.namespace=$1 AND w.code_hash=$2`, p.namespace, ch.inviteKey).Scan(&invite, &issuer)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !a.availableInvite(invite, issuer, ch.created)) {
				return invalidEmailInvite()
			}
			if err != nil {
				return err
			}
			// Limit a live invitation even when the caller changes mailboxes.
			if !a.emailInviteThrottle.admitWithin(ch.inviteKey, ch.created, 1, 120, 16) {
				return emailRateError{time.Minute}
			}
			defer a.emailInviteThrottle.release()
		}
		ch.deliver = allowNew
		if !allowNew {
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM auth_email_identities WHERE email=$1)`, ch.email).Scan(&ch.deliver)
			if err != nil {
				return err
			}
		}
		if !ch.deliver {
			delivery, ch.tag = "suppressed", ""
		}
		_, err = tx.Exec(ctx, `INSERT INTO auth_email_challenges(id,email,source_tag,code_tag,created_at,expires_at,delivery)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, ch.id, ch.email, ch.source, ch.tag, ch.created, ch.expires, delivery)
		return err
	})
}

func (p *PGStore) finishEmailChallenge(ctx context.Context, ch emailChallenge, delivery string, at time.Time) error {
	return pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := emailLock(ctx, tx, ch.email); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE auth_email_challenges SET delivery=$2,
			code_tag=CASE WHEN $2 IN ('failed','failed_hidden') THEN '' ELSE code_tag END
			WHERE id=$1 AND delivery='pending' AND used_at IS NULL AND invalidated_at IS NULL`, ch.id, delivery)
		if err != nil || result.RowsAffected() == 0 || delivery != "accepted" {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE auth_email_challenges SET invalidated_at=$4, code_tag=''
			WHERE email=$1 AND id<>$2 AND created_at <= $3 AND used_at IS NULL AND invalidated_at IS NULL`,
			ch.email, ch.id, ch.created, at)
		return err
	})
}

func (p *PGStore) verifyEmailChallenge(ctx context.Context, ch emailChallenge, now func() time.Time, hideDelivery bool,
	onVerified func(pgx.Tx, time.Time) error) error {
	var denial error
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := emailLock(ctx, tx, ch.email); err != nil {
			return err
		}
		at := now()
		var codeTag, delivery string
		var expires time.Time
		var invalidated, used *time.Time
		var attempts int
		err := tx.QueryRow(ctx, `SELECT code_tag, delivery, expires_at, invalidated_at, used_at, attempts
			FROM auth_email_challenges WHERE id=$1 AND email=$2 FOR UPDATE`,
			ch.id, ch.email).Scan(&codeTag, &delivery, &expires, &invalidated, &used, &attempts)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			denial = invalidEmailCode()
			return nil
		case err != nil:
			return err
		case used != nil:
			denial = problem(409, "challenge_used", "This code has already been used")
			return nil
		case !at.Before(expires) || (invalidated != nil && !hideDelivery) || attempts >= emailMaxWrong:
			denial = problem(400, "code_expired", "Request a new code")
			return nil
		case delivery == "failed":
			denial = invalidEmailCode()
			return nil
		case invalidated != nil || delivery == "suppressed" || delivery == "failed_hidden" || subtle.ConstantTimeCompare([]byte(codeTag), []byte(ch.tag)) != 1:
			denial = invalidEmailCode()
			_, err := tx.Exec(ctx, `UPDATE auth_email_challenges SET attempts=attempts+1,
				code_tag=CASE WHEN attempts+1=$2 THEN '' ELSE code_tag END
				WHERE id=$1`, ch.id, emailMaxWrong)
			return err
		}

		if err := onVerified(tx, expires); err != nil {
			// Roll back invitation admission and account writes together. A
			// rejected invite leaves this verified challenge available.
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE auth_email_challenges SET
			used_at=CASE WHEN id=$2 THEN $3 ELSE used_at END,
			invalidated_at=CASE WHEN id<>$2 THEN $3 ELSE invalidated_at END, code_tag=''
			WHERE email=$1 AND used_at IS NULL AND invalidated_at IS NULL`, ch.email, ch.id, at)
		return err
	})
	if err != nil {
		return err
	}
	return denial
}

func (p *PGStore) provisionEmailOperator(ctx context.Context, email string, entry account, at time.Time) error {
	return pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := emailLock(ctx, tx, email); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO auth_email_identities(email,username,tenant_id,created_at)
			VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, email, entry.Username, entry.Tenant, at)
		if err != nil {
			return err
		}
		var matches bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM auth_email_identities WHERE email=$1 AND username=$2 AND tenant_id=$3)`,
			email, entry.Username, entry.Tenant).Scan(&matches)
		if err != nil || !matches {
			return errors.New("operator email binding conflicts with an existing identity")
		}
		return nil
	})
}
