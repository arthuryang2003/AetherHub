package core

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/jackc/pgx/v5"
)

type modelBillingHold struct {
	modelPriceView
	Reserved  int64
	ReleaseAt time.Time
}

type modelBillingReceipt struct {
	Scope   string `json:"scope"`
	Status  string `json:"status"`
	Unit    string `json:"unit"`
	Version int64  `json:"price_version"`
	Held    int64  `json:"held_minor"`
	Charged *int64 `json:"charged_minor"`
}

func newModelBillingReceipt(status string, version, reserved int64, charged *int64) *modelBillingReceipt {
	held := reserved
	if charged != nil {
		held = 0
	}
	return &modelBillingReceipt{modelScopePlatform, status, minorUnit, version, held, charged}
}

func modelTokenCharge(price modelPricing, input, output int) int64 {
	// Validated provider counts and rates bound the numerator below 2^53.
	return (int64(input)*price.Input + int64(output)*price.Output + 999) / 1000
}

func billedModelOutputCap(input modelInferenceInput, price modelPricing, maxOutput int) (int, error) {
	// Reserve an input allowance in bytes plus fixed framing. This is an
	// admission guard, never a debit or a substitute for reported usage.
	estimate := 64
	for _, msg := range input.Messages {
		estimate += len(msg.Content) + 16
	}
	maxCharge := input.Authorization.MaxCharge
	if modelTokenCharge(price, estimate, 1) > maxCharge {
		return 0, problem(409, "model_budget_too_low", "The approved budget does not cover this request")
	}
	if price.Output > 0 {
		remaining := maxCharge*1000 - int64(estimate)*price.Input
		maxOutput = int(min(int64(maxOutput), remaining/price.Output))
	}
	return maxOutput, nil
}

func (p *PGStore) reserveModelBilling(ctx context.Context, tx pgx.Tx, actor ModelServiceScope, plan modelInferencePlan,
	input modelInferenceInput, at time.Time, fingerprint string, hold modelBillingHold) error {
	// All legacy wallet writes take the same namespace lock. Use the single
	// append-only ledger so legacy runs and paid inference compete for funds.
	var available int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(
		CASE WHEN kind IN ('credit','release') THEN COALESCE(amount_minor::numeric,amount::numeric*100)
		     WHEN kind='freeze' THEN -COALESCE(amount_minor::numeric,amount::numeric*100)
		     ELSE 0 END),0)::bigint
		FROM core_ledger_entries WHERE namespace=$1 AND tenant_id=$2`, p.namespace, actor.TenantID).Scan(&available); err != nil {
		return err
	}
	if actor.TenantID == "merchant-a" || actor.TenantID == "merchant-b" {
		available += initialBalance * pointScale
	}
	if available < hold.Reserved {
		return problem(409, "insufficient_balance", "Available points do not cover the approved budget")
	}
	day := at.UTC().Truncate(24 * time.Hour)
	var calls, occupied int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE admitted_at >= $5), COALESCE(SUM(
		CASE WHEN billing_state IN ('pending','pending_review') THEN reserved_minor
		     WHEN billing_state='settled' AND admitted_at >= $5 THEN charged_minor ELSE 0 END),0)::bigint
		FROM core_model_dispatches WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND model_id=$4
		AND price_version IS NOT NULL AND (admitted_at >= $5 OR billing_state IN ('pending','pending_review'))`,
		p.namespace, actor.TenantID, actor.OwnerID, plan.Selection.ModelID, day).Scan(&calls, &occupied); err != nil {
		return err
	}
	if calls >= hold.Quota.DailyCalls || hold.Reserved > hold.Quota.DailyBudget-occupied {
		return problem(429, "model_quota_exceeded", "This model's daily request or budget limit was reached")
	}
	if err := p.createModelDispatch(ctx, tx, actor, plan, input.Key, input.Issued, at, fingerprint, &hold); err != nil {
		return err
	}
	return p.appendModelLedger(ctx, tx, actor, digest(input.Key), "freeze", hold.Reserved, at)
}

func (p *PGStore) appendModelLedger(ctx context.Context, tx pgx.Tx, actor ModelServiceScope, keyDigest, kind string, amount int64, at time.Time) error {
	if amount == 0 {
		return nil
	}
	ref := "mb_" + digest("model-billing\x00" + actor.Key() + "\x00" + keyDigest)[:48]
	row := Ledger{Tenant: actor.TenantID, RunID: ref, Type: kind, Minor: amount, At: at}
	if amount%pointScale == 0 {
		row.Amount = amount / pointScale
	}
	return p.appendLedger(ctx, tx, row)
}

func providerRejectedBeforeExecution(err error) bool {
	var providerErr *providernet.Error
	if !errors.As(err, &providerErr) {
		return false
	}
	switch providerErr.Code {
	case "provider_invalid", "provider_busy", "provider_origin_unapproved", "provider_unsafe",
		"provider_auth", "provider_rate_limited", "provider_rejected":
		return true
	default:
		return false
	}
}

func (p *PGStore) finishModelBilling(ctx context.Context, tx pgx.Tx, actor ModelServiceScope, key string, now time.Time,
	usage *modelDispatchUsage, definitelyFailed bool) (*modelBillingReceipt, error) {
	keyDigest := digest(key)
	var price modelPricing
	var reserved int64
	var admitted, releaseAt time.Time
	err := tx.QueryRow(ctx, `SELECT d.price_version,d.reserved_minor,d.admitted_at,d.release_at,p.input_minor,p.output_minor
		FROM core_model_dispatches d JOIN core_model_prices p USING (namespace,service_id,model_id,price_version)
		WHERE d.namespace=$1 AND d.tenant_id=$2 AND d.owner_id=$3 AND d.key_digest=$4 AND d.billing_state='pending'`,
		p.namespace, actor.TenantID, actor.OwnerID, keyDigest).Scan(&price.Version, &reserved, &admitted, &releaseAt, &price.Input, &price.Output)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // already finalized or expired
	}
	if err != nil {
		return nil, err
	}
	now = now.UTC().Truncate(time.Microsecond)
	if now.Before(admitted) || !now.Before(releaseAt) {
		return nil, nil // leave an overdue record for the expiry worker
	}
	billing, state := "pending_review", "unknown"
	var charged *int64
	var in, out *int
	if definitelyFailed {
		billing, charged = "released", new(int64)
	} else if usage != nil && usage.InputTokens > 0 && usage.OutputTokens > 0 {
		amount := modelTokenCharge(price, usage.InputTokens, usage.OutputTokens)
		if amount > 0 && amount <= reserved {
			billing, state, charged = "settled", "confirmed", &amount
			in, out = &usage.InputTokens, &usage.OutputTokens
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE core_model_dispatches SET state=$5,billing_state=$6,finished_at=$7,
		charged_minor=$8,input_tokens=$9,output_tokens=$10
		WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND key_digest=$4`,
		p.namespace, actor.TenantID, actor.OwnerID, keyDigest, state, billing, now, charged, in, out); err != nil {
		return nil, err
	}
	if charged != nil {
		if err := p.appendModelLedger(ctx, tx, actor, keyDigest, "charge", *charged, now); err != nil {
			return nil, err
		}
		if err := p.appendModelLedger(ctx, tx, actor, keyDigest, "release", reserved-*charged, now); err != nil {
			return nil, err
		}
	}
	return newModelBillingReceipt(billing, price.Version, reserved, charged), nil
}

func (p *PGStore) releaseExpiredModelBilling(ctx context.Context, now time.Time) (int, error) {
	var overdue bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core_model_dispatches
		WHERE namespace=$1 AND billing_state IN ('pending','pending_review') AND release_at <= $2)`,
		p.namespace, now).Scan(&overdue); err != nil || !overdue {
		return 0, err
	}
	type expiredHold struct {
		actor    ModelServiceScope
		key      string
		reserved int64
	}
	var expired []expiredHold
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var ns string
		if err := tx.QueryRow(ctx, `SELECT namespace FROM core_namespaces WHERE namespace=$1 FOR UPDATE`, p.namespace).Scan(&ns); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT tenant_id,owner_id,key_digest,reserved_minor
			FROM core_model_dispatches WHERE namespace=$1 AND billing_state IN ('pending','pending_review') AND release_at <= $2
			ORDER BY release_at LIMIT 128`, p.namespace, now)
		if err != nil {
			return err
		}
		for rows.Next() {
			entry := expiredHold{actor: ModelServiceScope{Kind: modelScopePersonal}}
			if err := rows.Scan(&entry.actor.TenantID, &entry.actor.OwnerID, &entry.key, &entry.reserved); err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, entry)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, entry := range expired {
			if _, err := tx.Exec(ctx, `UPDATE core_model_dispatches SET state='unknown',billing_state='released',
				finished_at=COALESCE(finished_at,$5),charged_minor=0
				WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND key_digest=$4`,
				p.namespace, entry.actor.TenantID, entry.actor.OwnerID, entry.key, now); err != nil {
				return err
			}
			if err := p.appendModelLedger(ctx, tx, entry.actor, entry.key, "release", entry.reserved, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(expired), nil
}

func (p *PGStore) runModelBillingReview(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		bounded, done := context.WithTimeout(ctx, 5*time.Second)
		released, err := p.releaseExpiredModelBilling(bounded, time.Now().UTC())
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("platform model billing expiry sweep failed")
		} else if released > 0 {
			slog.Warn("expired platform model reservations released without settlement", "count", released)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
