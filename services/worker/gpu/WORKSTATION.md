# AetherHub one-shot GPU workstation (staging only)

This is an operator tool, not a background queue worker, browser endpoint, general launcher, or supplier authorization. Do not execute a paid matrix job: the current one-time cloud allowance is exclusively for genuine LiveTalking, a separately unauthorised backend until the readiness requirements are verified. It cannot start a cloud reservation in its current production configuration. It preserves the verified local CUDA sample as independent hardware evidence and identifies cloud output only after supplier release, billing evidence and CUDA execution time are verified.

## Install/authorize Modal yourself only if this provider is still selected

Follow Modal’s official [Getting started](https://modal.com/docs/guide) and [CLI reference](https://modal.com/docs/reference/cli). On the authorized workstation, prepare a dedicated official SDK environment if needed. For example, in a new Windows PowerShell terminal using an installed supported Python:

```powershell
py -3 -m venv "$HOME\.venvs\aether-modal"
$modalScripts = "$HOME\.venvs\aether-modal\Scripts"
& "$modalScripts\python.exe" -m pip install modal==1.6.4
& "$modalScripts\modal.exe" setup
& "$modalScripts\modal.exe" profile current
```

The operator completes any authentication challenge directly in the browser/terminal. Do not send us a Modal token, session, full configuration, screenshot of hidden fields, or credential export. `profile current` confirms the selected **local** profile name only; it does not prove valid remote permissions or billing. Do not run token-printing commands just to share verification. Before allocating, privately confirm exact Modal workspace, authorized role, one existing supplier-compatible reviewed image, all-in cap and provider stop/usage semantics in [MODAL_PREFLIGHT.md](MODAL_PREFLIGHT.md).

From this directory, `python -B workstation_worker.py --check-profile` only runs the installed SDK's local CLI profile command (stdout and stderr discarded, no secret printed). `python -B workstation_worker.py --execute-once` deliberately exits before asking for a machine credential, claiming a job or launching Modal because the provider-account proof (CUDA execution ≤30 seconds, all-in supplier fees ≤¥20, separate startup/release records, independent stop and final-cost verification) is not independently configured. The 90-second protective resource lease is not a code-runtime entitlement or an all-in spending guarantee. Flags, caller-supplied timestamps, `exec(timeout=...)`, sandbox stdout or an unverified receipt string cannot turn this into a grant. Do not modify this guard just to try it.

## Boundaries after provider admission is implemented

* A separately authorized Core GPU worker bearer token is distinct from both the merchant's bearer/cookie and the supplier credential. It must be typed hidden into an interactive workstation terminal and never passed on a command line, through the browser, via a URL, or logged. Human reservation has no cloud side effect by itself.
* The transport sends credentials only to the fixed `https://43.142.18.248:18443` origin with verified TLS; no redirect following, cookie, 443 fallback, or application retries. Every machine write includes that exact Origin. `GPU-Lease` goes only to job-specific machine routes. The normal configured proxy remains in effect; do not bypass a network restriction.
* The machine claims a single reserved slot, records begin before external I/O, checks the 5-second dispatch deadline and independent startup, execution (≤30 s), and resource deadlines, then accepts only one independently verified provider attempt. The guarded SDK matrix method has no installed attestation authority and is tested with fixtures only; it is not the LiveTalking executor. A lost begin response or elapsed grant means no start. If a supplier attempt may have happened and billing/release remains unknown, Core receives `uncertain` or reconciles on timeout, never a fabricated receipt or a new attempt. IDs and hashes are fixed to the reviewed source; the matrix, GPU residency and cleanup are checked without publishing UUIDs.
* Use checked prebuilt artifacts and an existing owner-approved provider context. No automatic account/app/resource provisioning, provider hostname inputs, image builds in the paid lease, arbitrary code, customer material, volume, tunnel, secrets forwarding, CPU fallback, or retries. Supplier proof must attest both charge and effective billable stop (not just HTTP acknowledgment or local CUDA context cleanup).

The isolated fixture tests exercise no-attempt, claim/begin, stop, late/over-budget/unknown receipt and exact route/header checks: `python -B -m unittest -v`. Fixtures cannot enable dispatch or be presented as validated Modal work.
