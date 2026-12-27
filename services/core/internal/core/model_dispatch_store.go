package core

import (
	"context"
	"errors"
	"strconv"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/jackc/pgx/v5"
)

const (
	modelDispatchTimeout    = 95 * time.Second
	modelDispatchPending    = 105 * time.Second
	modelDispatchKeyAge     = 24 * time.Hour
	modelDispatchFutureSkew = 5 * time.Minute
	modelDispatchRetention  = 30 * 24 * time.Hour
	modelDispatchUsageLimit = 50
)

type modelDispatchUsage struct {
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	TotalTokens  int    `json:"total_tokens"`
	Source       string `json:"source"`
}

type modelDispatchHistoryItem struct {
	ModelID    string            `json:"model_id"`
	Purpose    modelInferenceUse `json:"purpose"`
	ReportedAt time.Time         `json:"reported_at"`
	modelDispatchUsage
	WalletPointsCharged int64 `json:"wallet_points_charged"`
}

type modelDispatchStatus struct {
	Status              string               `json:"status"`
	Usage               *modelDispatchUsage  `json:"usage,omitempty"`
	WalletPointsCharged *int64               `json:"wallet_points_charged,omitempty"`
	Billing             *modelBillingReceipt `json:"billing,omitempty"`
}

func modelDispatchKeyTime(key string) (time.Time, bool) {
	if !nodeOpaque(key, "mi_") {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(key[3:15], 16, 64)
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms).UTC(), true
}

func newModelDispatchUsage(in, out int) *modelDispatchUsage {
	return &modelDispatchUsage{InputTokens: in, OutputTokens: out, TotalTokens: in + out, Source: "provider_reported"}
}

func checkedModelDispatchUsage(u *providernet.Usage) *modelDispatchUsage {
	if u == nil || u.InputTokens < 0 || u.InputTokens > 1_000_000 || u.OutputTokens < 0 || u.OutputTokens > 36_864 || u.TotalTokens != u.InputTokens+u.OutputTokens {
		return nil
	}
	return newModelDispatchUsage(u.InputTokens, u.OutputTokens)
}

func modelDispatchDuplicate() error {
	return problem(409, "model_dispatch_used", "This inference attempt was already admitted; check its status without resending")
}

// modelDispatchTx serializes admissions with changes to all account, session
// and registry state using the same namespace lock as PGStore.Update. In
// READ COMMITTED the state load takes a fresh snapshot after lock acquisition.
// All callers must do local work only. Network/provider calls come after a
// successful commit and no eligible record is ever scanned for dispatch.
func (p *PGStore) modelDispatchTx(ctx context.Context, write bool, act func(pgx.Tx, *State) error) error {
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if write {
		options = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	}
	return pgx.BeginTxFunc(ctx, p.pool, options, func(tx pgx.Tx) error {
		if write {
			var ns string
			if err := tx.QueryRow(ctx, `SELECT namespace FROM core_namespaces WHERE namespace=$1 FOR UPDATE`, p.namespace).Scan(&ns); err != nil {
				return err
			}
		}
		s, err := p.loadState(ctx, tx, false)
		if err != nil {
			return err
		}
		return act(tx, s)
	})
}

func (p *PGStore) modelDispatchAvailable(ctx context.Context, tx pgx.Tx, scope ModelServiceScope, key string, issued, now time.Time, fingerprint string) error {
	if issued.Before(now.Add(-modelDispatchKeyAge)) || issued.After(now.Add(modelDispatchFutureSkew)) {
		return problem(400, "invalid_model_dispatch_key", "Inference attempt identifier is expired or invalid")
	}
	var prior *string
	err := tx.QueryRow(ctx, `SELECT request_digest FROM core_model_dispatches WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND key_digest=$4`, p.namespace, scope.TenantID, scope.OwnerID, digest(key)).Scan(&prior)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if prior != nil && fingerprint != "" && *prior != fingerprint {
			return problem(409, "idempotency_conflict", "This inference identifier was used with a different request")
		}
		return modelDispatchDuplicate()
	}
	var accountRecent, nsRecent, accountActive, nsActive, accountDaily, nsDaily int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tenant_id=$2 AND owner_id=$3 AND admitted_at > $4),count(*) FILTER (WHERE admitted_at > $4),
		count(*) FILTER (WHERE tenant_id=$2 AND owner_id=$3 AND admitted_at > $5 AND state='admitted'),
		count(*) FILTER (WHERE admitted_at > $5 AND state='admitted'),
		count(*) FILTER (WHERE tenant_id=$2 AND owner_id=$3),count(*)
		FROM core_model_dispatches WHERE namespace=$1 AND admitted_at > $6`, p.namespace, scope.TenantID, scope.OwnerID, now.Add(-time.Minute), now.Add(-modelDispatchPending), now.Add(-24*time.Hour)).Scan(&accountRecent, &nsRecent, &accountActive, &nsActive, &accountDaily, &nsDaily); err != nil {
		return err
	}
	if accountRecent >= 6 || nsRecent >= 30 || accountActive >= 1 || nsActive >= 6 || accountDaily >= 72 || nsDaily >= 1200 {
		return problem(429, "model_dispatch_limited", "Inference attempt limit reached; do not resend automatically")
	}
	// Bounded work; no replay window is reopened by cleanup. A stale row's
	// key is already permanently too old for admission under the 24h rule.
	if _, err := tx.Exec(ctx, `DELETE FROM core_model_dispatches WHERE ctid IN (
		SELECT ctid FROM core_model_dispatches WHERE namespace=$1 AND price_version IS NULL AND admitted_at < $2 AND issued_at < $3 LIMIT 128)`, p.namespace, now.Add(-modelDispatchRetention), now.Add(-modelDispatchKeyAge)); err != nil {
		return err
	}
	return nil
}

func (p *PGStore) insertModelDispatch(ctx context.Context, tx pgx.Tx, plan modelInferencePlan, key string, issued, now time.Time) error {
	scope := plan.Selection.Scope
	if err := p.modelDispatchAvailable(ctx, tx, scope, key, issued, now, ""); err != nil {
		return err
	}
	return p.createModelDispatch(ctx, tx, scope, plan, key, issued, now, "", nil)
}

func (p *PGStore) createModelDispatch(ctx context.Context, tx pgx.Tx, scope ModelServiceScope, plan modelInferencePlan, key string, issued, now time.Time, fingerprint string, hold *modelBillingHold) error {
	var version, reserved *int64
	var releaseAt *time.Time
	var billingState *string
	if hold != nil {
		version, reserved, releaseAt = &hold.Pricing.Version, &hold.Reserved, &hold.ReleaseAt
		billingState = new(string)
		*billingState = "pending"
	}
	tag, err := tx.Exec(ctx, `INSERT INTO core_model_dispatches
		(namespace,tenant_id,owner_id,key_digest,issued_at,admitted_at,service_id,model_id,service_revision,credential_revision,purpose,
		request_digest,price_version,reserved_minor,release_at,billing_state)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,''),$13,$14,$15,$16) ON CONFLICT DO NOTHING`,
		p.namespace, scope.TenantID, scope.OwnerID, digest(key), issued, now, plan.Selection.ServiceID, plan.Selection.ModelID,
		int64(plan.Selection.ReviewedRevision), int64(plan.CredentialRevision), plan.Use, fingerprint, version, reserved, releaseAt, billingState)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return modelDispatchDuplicate()
	}
	return nil
}

func (p *PGStore) finishModelDispatch(ctx context.Context, tx pgx.Tx, scope ModelServiceScope, key string, now time.Time, confirmed bool, usage *modelDispatchUsage) (bool, error) {
	state := "unknown"
	if confirmed {
		state = "confirmed"
	}
	var in, out *int
	if confirmed && usage != nil {
		in, out = &usage.InputTokens, &usage.OutputTokens
	}
	tag, err := tx.Exec(ctx, `UPDATE core_model_dispatches SET state=$5,finished_at=$6,input_tokens=$7,output_tokens=$8
		WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND key_digest=$4 AND price_version IS NULL AND state='admitted' AND admitted_at BETWEEN $9 AND $6`, p.namespace, scope.TenantID, scope.OwnerID, digest(key), state, now, in, out, now.Add(-modelDispatchPending))
	return err == nil && tag.RowsAffected() == 1, err
}

func (p *PGStore) getModelDispatchStatus(ctx context.Context, tx pgx.Tx, scope ModelServiceScope, key string, now time.Time) (modelDispatchStatus, error) {
	var res modelDispatchStatus
	var admitted time.Time
	var in, out *int
	var billing *string
	var version, reserved, charged *int64
	err := tx.QueryRow(ctx, `SELECT state,admitted_at,input_tokens,output_tokens,billing_state,price_version,reserved_minor,charged_minor FROM core_model_dispatches
		WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND key_digest=$4 AND (price_version IS NOT NULL OR admitted_at >= $5)`,
		p.namespace, scope.TenantID, scope.OwnerID, digest(key), now.Add(-modelDispatchRetention)).
		Scan(&res.Status, &admitted, &in, &out, &billing, &version, &reserved, &charged)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, missing()
	}
	if err != nil {
		return res, err
	}
	if res.Status == "admitted" {
		if now.Before(admitted.Add(modelDispatchPending)) {
			res.Status = "pending"
		} else {
			res.Status = "unknown"
		}
	}
	if res.Status == "confirmed" && in != nil && out != nil {
		res.Usage = newModelDispatchUsage(*in, *out)
	}
	if billing == nil {
		res.WalletPointsCharged = new(int64)
	} else {
		status := *billing
		if res.Status == "unknown" && status == "pending" {
			status = "pending_review"
		}
		res.Billing = newModelBillingReceipt(status, *version, *reserved, charged)
	}
	return res, nil
}

func (p *PGStore) getModelDispatchUsage(ctx context.Context, tx pgx.Tx, scope ModelServiceScope, serviceID string, now time.Time) ([]modelDispatchHistoryItem, error) {
	rows, err := tx.Query(ctx, `SELECT model_id,purpose,finished_at,input_tokens,output_tokens FROM core_model_dispatches
		WHERE namespace=$1 AND tenant_id=$2 AND owner_id=$3 AND service_id=$4 AND price_version IS NULL AND state='confirmed' AND input_tokens IS NOT NULL AND finished_at >= $5
		ORDER BY finished_at DESC,key_digest DESC LIMIT $6`, p.namespace, scope.TenantID, scope.OwnerID, serviceID, now.Add(-modelDispatchRetention), modelDispatchUsageLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []modelDispatchHistoryItem{}
	for rows.Next() {
		var item modelDispatchHistoryItem
		var in, out int
		if err := rows.Scan(&item.ModelID, &item.Purpose, &item.ReportedAt, &in, &out); err != nil {
			return nil, err
		}
		item.ReportedAt = item.ReportedAt.UTC()
		item.modelDispatchUsage = *newModelDispatchUsage(in, out)
		items = append(items, item)
	}
	return items, rows.Err()
}
