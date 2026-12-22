package core

import (
	"fmt"
	"time"
)

const recoveryWindow = 30 * time.Second

func recoveryReserve(rate int64) int64 { return (rate + 1) / 2 }

func timedCharge(window time.Duration, rate int64) int64 {
	if window <= 0 || rate <= 0 {
		return 0
	}
	// The maximum run TTL is 30 minutes; tranches are bounded even on old data.
	window = min(window, 31*time.Minute)
	return int64(window/time.Minute)*rate + int64(window%time.Minute)*rate/int64(time.Minute)
}

func (r Run) shutdownReserve() int64 {
	if r.Mode == "live" {
		return recoveryReserve(r.Rate)
	}
	return 0
}

func (r Run) softLimit() int64 { return max(0, r.Budget-r.shutdownReserve()) }

func addSpend(s *State, r *Run, amount int64, at time.Time) error {
	if amount < 0 || amount > r.Budget-r.Spent-r.held() {
		return fmt.Errorf("invalid spend for persisted run budget")
	}
	r.Spent += amount
	s.ledger(*r, "charge", amount, at)
	return nil
}

// reserveUsage is called within the same transaction as dispatch authorization.
// The maximum charge is held until an authoritative receipt is recorded. A
// caller that wants to retry a transport failure must inspect persisted receipt
// state; it must not simply invoke the provider again.
func reserveUsage(r *Run, id string, cap int64) bool {
	if !r.active() || id == "" || cap <= 0 || r.Holds[id] != 0 || r.Settled[id] || r.Receipts[id].ProviderID != "" || cap > r.softLimit()-r.Spent-r.held() {
		return false
	}
	if r.Holds == nil {
		r.Holds = map[string]int64{}
	}
	r.Holds[id] = cap
	return true
}

// settleUsage is internal: callers must validate the receipt with the provider.
// Conflicting replays never replace the original immutable accounting fact.
func settleUsage(s *State, r *Run, id string, receipt UsageReceipt, at time.Time) error {
	if old, ok := r.Receipts[id]; ok {
		if old.Amount == receipt.Amount && old.ProviderID == receipt.ProviderID && old.OccurredAt.Equal(receipt.OccurredAt) {
			return nil
		}
		return fmt.Errorf("conflicting usage receipt")
	}
	held, ok := r.Holds[id]
	if !ok || receipt.OccurredAt.IsZero() || receipt.OccurredAt.After(at) || receipt.Amount < 0 || receipt.Amount > held || (receipt.Amount > 0 && receipt.ProviderID == "") {
		return fmt.Errorf("invalid or unreserved usage receipt")
	}
	delete(r.Holds, id)
	if r.Receipts == nil {
		r.Receipts = map[string]UsageReceipt{}
	}
	r.Receipts[id] = receipt
	charge := receipt.Amount
	if !r.StopAt.IsZero() && receipt.OccurredAt.After(r.StopAt.Add(recoveryWindow)) {
		charge = 0
	}
	return addSpend(s, r, charge, at)
}

func recordRelease(s *State, r *Run, at, releasedAt time.Time) {
	if r.ReleaseVerified {
		return
	}
	r.ReleaseVerified = true
	// Boolean-only legacy confirmations prove release, not billable recovery time.
	// Bill recovery only with an attested occurrence timestamp; no synthetic cost.
	if releasedAt.IsZero() || releasedAt.After(at) || (!r.StartedAt.IsZero() && releasedAt.Before(r.StartedAt)) {
		return
	}
	r.ReleaseAt = releasedAt
	if !r.StopAt.IsZero() && releasedAt.After(r.StopAt.Add(recoveryWindow)) {
		flagStopDeadline(s, r, at)
	}
	if r.Mode != "live" || r.StartedAt.IsZero() || r.StopAt.IsZero() {
		return
	}
	through := minTime(releasedAt, r.StopAt.Add(recoveryWindow))
	charge := min(timedCharge(through.Sub(r.StopAt), r.Rate), r.Budget-r.Spent-r.held())
	if charge > 0 {
		_ = addSpend(s, r, charge, at)
	}
}

func flagStopDeadline(s *State, r *Run, at time.Time) {
	if r.StopDeadlineMissed {
		return
	}
	r.StopDeadlineMissed = true
	r.Status = reconciling
	r.UpdatedAt = at
	r.Error = "Release or usage receipt pending"
	s.log(r.ID, "30-second release deadline exceeded; further recovery cost is not charged to the tenant.", at)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
