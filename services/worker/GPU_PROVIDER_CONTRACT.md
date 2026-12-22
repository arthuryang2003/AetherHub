# Bounded GPU verification contract (design only)

## Current availability

The preview host has no verified compute GPU. No external supplier or hardware is authorized, so `gpu_trial_available` remains false and there is no GPU dispatch route. This contract does not authorize provisioning, spending, or public ingress. It describes the minimum evidence a later, separately selected provider must supply.

## Provider-neutral seam

| Operation | Required inputs and output | Fail-closed behavior |
|---|---|---|
| Check capabilities | Operator-configured provider, fixed approved endpoint, authenticated compute agent, supported GPU/driver runtime, verified sandbox and release method | Missing or stale device evidence disables launch; never advertise readiness merely because a URL or token exists |
| Acquire | Stable allocation ID; tenant/run binding kept by control plane; named bounded hardware profile, authorized per-run/overall ceilings, lease TTL and immutable job version | Persist intent and maximum hold before network dispatch. A lost reply transitions to reconciliation by allocation ID instead of allocating again |
| Observe | Resource ID, lease and expiry, ready/running state, heartbeat, provider time; job start has bounded preparation deadline | `READY` requires trusted runtime observation of the intended device, not merely an allocation response |
| Execute | One approved workload and validated input, no arbitrary commands/images/user-chosen endpoint, a run-scoped short-lived permit | No CPU substitution, automatic second job or output from a different run; job cannot start after revocation or lease expiry |
| Stop/release | Stable stop intent, exact resource ID, release scoped to local slot or remote billable lease, authoritative provider status/timestamp and receipt ID | Revoke first, stop work and stream, request release idempotently, poll exact resource after restart. Timeout/missing receipt is `RECONCILING`, not zero cost or released |

Only the control plane writes the tenant ledger. Record immutable lease ID, grant cap and work/stop timing; keep credentials and raw vendor responses out of customer logs. Offer CPU-only local workflows separately. Prefer a provider-enforced expiry plus out-of-band leak detection, rather than depending solely on the worker surviving. Do not equate a media connection closing, a process exiting, and a supplier terminating its billable allocation.

## First acceptance workload

Use an operator-approved device and a pre-reviewed small matrix-multiplication job with synthetic data: `[[1,2],[3,4]] × [[5,6],[7,8]] = [[19,22],[43,50]]`. The supervisor must observe GPU backend/device identity, residency of both input tensors and the output, execution synchronization without CPU fallback, and a result trace bound to the same run and lease. Do not pass through a cloud host's identifiers or other tenants' data to the public UI. Require provider readiness/lease and billing-release evidence from separate trusted control-plane sources; a fixture may test formatting but cannot satisfy the hardware gate.

Acceptance checks:

1. Approval names device, workload, allowed total dispatches, duration, budget and cleanup owner. The worker refuses without these configured controls.
2. A valid tenant receives one result matching the expected matrix; an unrelated tenant cannot observe, stop, or retrieve any run-owned resource or evidence.
3. Replaying the same dispatch key does not acquire a second resource. Simulate a lost acquisition response and prove lookup/reconciliation without retransmitting a potentially billable allocation.
4. After stop or TTL, further work is denied. A local slot requires scheduler and device/process cleanup evidence (not a cloud cost receipt). A remote lease requires authenticated billable termination timestamp and receipt; release after 30 seconds never increases the tenant charge beyond the earlier cap.
5. Worker restart between stop and release resumes investigation of the same resource ID. Duplicate release receipts do not double-charge; stale heartbeats, CPU fallback, wrong-device signals or unverifiable receipts fail closed. User charge never exceeds their accepted budget and one final refund releases unused frozen points.

A real-device test is pending. Without a supplier, verify only local state and contract invariants; do not run a synthetic replacement and label it GPU.
