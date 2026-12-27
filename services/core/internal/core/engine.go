package core

import (
	"context"
	"errors"
	"log"
	"sort"
	"sync"
	"time"
)

type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string                    { return e.message }
func problem(status int, code, message string) error { return &apiError{status, code, message} }
func missing() error                                 { return problem(404, "not_found", "Resource not found") }

// A timeout is not a release receipt.
type Runtime interface {
	Available(context.Context) bool
	Release(context.Context, string) error
}

type Engine struct {
	Store                  Store
	Runtime                Runtime
	Now                    func() time.Time
	Assistant              *FixedClient
	Hops                   HopsProvider
	HopsModel              string
	HopsDailyLimit         int
	K1KN                   HopsProvider
	K1KNModel              string
	K1KNDailyLimit         int
	publicModelMode        bool
	emailCookie            bool
	hopsAccess, k1knAccess modelAccess
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func requestStop(s *State, r *Run, at time.Time, target, message string) {
	if r.terminal() || r.Status == stopping || r.Status == reconciling {
		return
	}
	r.KeyHash = ""
	r.Status, r.StopTarget, r.StopAt, r.UpdatedAt = stopping, target, at, at
	delete(s.Jobs, "start:"+r.ID)
	s.Jobs["stop:"+r.ID] = Job{RunID: r.ID, Due: at, Kind: "stop"}
	s.log(r.ID, message, at)
}

func finish(s *State, r *Run, at time.Time) {
	if r.terminal() || r.held() > 0 {
		return
	}
	r.Status = r.StopTarget
	if r.Status == "" {
		r.Status = stopped
	}
	r.UpdatedAt = at
	if r.Status != failed {
		r.Error = ""
	}
	r.KeyHash = ""
	s.ledger(*r, "release", r.Budget-r.Spent, at)
	if r.Budget == 0 {
		s.log(r.ID, "Free run settled.", at)
	} else {
		s.log(r.ID, "Run settled; unused budget released.", at)
	}
}

func meter(s *State, r *Run, at time.Time) {
	if !r.active() {
		return
	}
	through := minTime(at, r.KeyExpires)
	if (r.Mode == "demo" || r.Mode == "live") && !r.StartedAt.IsZero() {
		delta := timedCharge(through.Sub(r.StartedAt), r.Rate) - r.TimedSpent
		charge := min(delta, r.softLimit()-r.Spent-r.held())
		if charge > 0 {
			_ = addSpend(s, r, charge, at)
			r.TimedSpent += charge
			r.UpdatedAt, r.MeteredAt = at, through
		}
	}
	if (r.Mode == "demo" || r.Mode == "live") && r.Spent+r.held() >= r.softLimit() {
		requestStop(s, r, at, stopped, "Budget soft limit reached; new authorization revoked.")
	} else if !r.KeyExpires.IsZero() && !at.Before(r.KeyExpires) {
		requestStop(s, r, at, stopped, "Maximum run duration reached; new authorization revoked.")
	}
}

// MarkMediaStarted records the first successful negotiation. A pending offer
// or failed launch never consumes a platform fee or time-based charges.
func (e *Engine) MarkMediaStarted(ctx context.Context, tenant, id string) error {
	return e.Store.Update(ctx, func(s *State) error {
		r, ok := s.Runs[id]
		if !ok || r.Tenant != tenant {
			return missing()
		}
		at := e.now()
		if !r.active() || r.Mode != "live" || !at.Before(r.KeyExpires) {
			return problem(409, "run_inactive", "An active live run is required")
		}
		if r.StartedAt.IsZero() {
			if err := addSpend(s, &r, r.Fee, at); err != nil {
				return err
			}
			r.StartedAt, r.MeteredAt, r.UpdatedAt = at, at, at
			s.Runs[id] = r
			s.log(id, "Live media negotiation confirmed; time metering started.", at)
		}
		return nil
	})
}

func requiresMeter(r Run, at time.Time) bool {
	if !r.active() {
		return false
	}
	if !r.KeyExpires.IsZero() && !r.KeyExpires.After(at) {
		return true
	}
	return (r.Mode == "live" || r.Mode == "demo") && !r.StartedAt.IsZero() && timedCharge(at.Sub(r.StartedAt), r.Rate) > r.TimedSpent
}

func releaseDeadlineDue(r Run, at time.Time) bool {
	return (r.Status == stopping || r.Status == reconciling) && !r.ReleaseVerified && !r.StopDeadlineMissed && !r.StopAt.IsZero() && !at.Before(r.StopAt.Add(recoveryWindow))
}

// CheckMedia checks the current persisted state, not a stale browser claim.
func (e *Engine) CheckMedia(ctx context.Context, tenant, id string) error {
	var denied error
	err := e.Store.Update(ctx, func(s *State) error {
		r, ok := s.Runs[id]
		if !ok || r.Tenant != tenant {
			return missing()
		}
		meter(s, &r, e.now())
		s.Runs[id] = r
		if !r.active() || r.Mode != "live" {
			denied = problem(409, "run_inactive", "An active live run is required")
			return nil
		}
		if !contains(r.Permissions, "media") {
			denied = problem(403, "permission_required", "Media permission is required")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return denied
}

func (e *Engine) RunWorker(ctx context.Context) {
	// One slow receipt times out independently; leases allow workers to share a store.
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); e.workLoop(ctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); e.deadlineLoop(ctx) }()
	wg.Wait()
}

// Deadline checks cannot be queued behind slow remote calls.
func (e *Engine) deadlineLoop(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			at := e.now()
			var due bool
			err := e.Store.Read(ctx, func(s *State) error {
				if s.GPUJob.deadlineDue(at) || s.LiveTrial.deadlineDue(at) || nodeTasksDeadlineDue(s, at) {
					due = true
					return nil
				}
				for _, r := range s.Runs {
					if requiresMeter(r, at) || releaseDeadlineDue(r, at) {
						due = true
						break
					}
				}
				return nil
			})
			if err == nil && due {
				err = e.Store.Update(ctx, func(s *State) error { checkDeadlines(s, at); return nil })
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("core worker: deadline state operation failed: %v", err)
			}
		}
	}
}

func checkDeadlines(s *State, at time.Time) {
	s.GPUJob.expire(at)
	s.LiveTrial.expire(at)
	sweepNodeTasks(s, at)
	for id, r := range s.Runs {
		if requiresMeter(r, at) {
			meter(s, &r, at)
			s.Runs[id] = r
		}
		if releaseDeadlineDue(r, at) {
			flagStopDeadline(s, &r, at)
			s.Runs[id] = r
		}
	}
}

func (e *Engine) workLoop(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := e.Step(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("core worker: state operation failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Step meters runs and leases one outbox entry; external calls are outside database transactions.
func (e *Engine) Step(ctx context.Context) error {
	at := e.now()
	var key string
	var job Job
	var claimed Run
	var due bool
	if err := e.Store.Read(ctx, func(s *State) error {
		if s.GPUJob.deadlineDue(at) || s.LiveTrial.deadlineDue(at) || nodeTasksDeadlineDue(s, at) {
			due = true
			return nil
		}
		for _, j := range s.Jobs {
			if !j.Due.After(at) && !j.LeaseUntil.After(at) {
				due = true
				return nil
			}
		}
		for _, r := range s.Runs {
			if requiresMeter(r, at) || releaseDeadlineDue(r, at) {
				due = true
				return nil
			}
		}
		return nil
	}); err != nil || !due {
		return err
	}
	token, err := newID("lease_")
	if err != nil {
		return err
	}
	err = e.Store.Update(ctx, func(s *State) error {
		checkDeadlines(s, at)
		keys := make([]string, 0, len(s.Jobs))
		for k := range s.Jobs {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := s.Jobs[keys[i]], s.Jobs[keys[j]]
			if a.Due.Equal(b.Due) {
				return keys[i] < keys[j]
			}
			return a.Due.Before(b.Due)
		})
		for _, k := range keys {
			j := s.Jobs[k]
			if j.Due.After(at) || j.LeaseUntil.After(at) {
				continue
			}
			r, ok := s.Runs[j.RunID]
			if !ok || r.terminal() {
				delete(s.Jobs, k)
				continue
			}
			key, job, claimed = k, j, r
			j.Lease, j.LeaseUntil = token, at.Add(35*time.Second)
			s.Jobs[k] = j
			if j.Kind == "start" && r.Status == pending {
				r.Status, r.UpdatedAt = preparing, at
				s.Runs[r.ID] = r
			}
			break
		}
		return nil
	})
	if err != nil || key == "" {
		return err
	}
	if job.Kind == "start" && isExternalModelMode(claimed.Mode) {
		return e.startModelRun(ctx, claimed.ID, key, token)
	}
	var receiptErr error
	var releasedAt time.Time
	var result *RunResult
	if job.Kind == "start" && claimed.Mode == "copy" {
		if e.Assistant != nil {
			result, receiptErr = e.Assistant.runOffline(ctx, claimed)
		} else if e.emailCookie {
			receiptErr = errors.New("offline workflow service is not configured")
		}
	}
	if job.Kind == "stop" && claimed.Mode == "live" && !claimed.ReleaseVerified {
		if e.Runtime == nil {
			receiptErr = errors.New("live release adapter not configured")
		} else {
			callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			if runtime, ok := e.Runtime.(interface {
				ReleaseReceipt(context.Context, string) (time.Time, error)
			}); ok {
				releasedAt, receiptErr = runtime.ReleaseReceipt(callCtx, job.RunID)
			} else {
				receiptErr = e.Runtime.Release(callCtx, job.RunID)
			}
			cancel()
		}
	}
	return e.Store.Update(ctx, func(s *State) error {
		current, ok := s.Jobs[key]
		if !ok || current.Lease != token {
			return nil
		}
		r, ok := s.Runs[job.RunID]
		if !ok {
			delete(s.Jobs, key)
			return nil
		}
		at := e.now()
		switch job.Kind {
		case "start":
			if r.Status == preparing {
				freeCPU := r.Mode == "copy" && freeCPUApp(r.AppID)
				if receiptErr != nil {
					r.StopTarget, r.Error = failed, "Offline workflow could not process the supplied input"
					finish(s, &r, at)
					s.log(r.ID, "Offline workflow failed before billing; no points charged.", at)
				} else if result != nil {
					// An older queued copy run may already have a hold. Settle
					// it without a new charge and release its unused budget.
					if !freeCPU {
						if err := addSpend(s, &r, r.Fee+1, at); err != nil {
							return err
						}
					}
					r.Result, r.StopTarget = result, succeeded
					finish(s, &r, at)
					s.log(r.ID, "Offline result saved.", at)
				} else {
					r.Status, r.UpdatedAt = running, at
					r.KeyExpires = at.Add(30 * time.Minute)
					if r.Mode == "demo" || r.Mode == "copy" {
						r.StartedAt, r.MeteredAt = at, at
						if !freeCPU {
							if err := addSpend(s, &r, r.Fee, at); err != nil {
								return err
							}
						}
					}
					s.log(r.ID, "Run started ("+r.Mode+").", at)
				}
			}
			delete(s.Jobs, key)
		case "stop":
			if receiptErr == nil {
				recordRelease(s, &r, at, releasedAt)
			}
			if receiptErr != nil || r.held() > 0 {
				if releaseDeadlineDue(r, at) {
					flagStopDeadline(s, &r, at)
				}
				if r.Status != reconciling {
					s.log(r.ID, "Awaiting release or usage receipt; settlement remains open.", at)
				}
				r.Status, r.Error, r.UpdatedAt = reconciling, "Release or usage receipt pending", at
				current.Lease, current.LeaseUntil = "", time.Time{}
				current.Attempts++
				current.Due = at.Add(time.Duration(1<<min(current.Attempts, 6)) * time.Second)
				s.Jobs[key] = current
			} else {
				finish(s, &r, at)
				delete(s.Jobs, key)
			}
		default:
			delete(s.Jobs, key)
		}
		s.Runs[r.ID] = r
		return nil
	})
}
