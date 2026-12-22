# Windows RTX operator handoff (public site remains sealed)

This is the launch command for the approved **one** real local workstation trial. It is not an instruction to open an arm window by itself. The owner session and machine credential are distinct. Follow the [owner-only rollout/runbook](../../../../deploy/README.live-media-candidate.md) for separate authorization, account, ACL-protected machine credential (local file → verified SSH stdin), backups, expiry, resealing and incident procedure. Do not send a credential to chat or type its value on a console command line. Nothing here allocates Modal resources.

On the verified Windows workstation (RTX 3070 Ti Laptop GPU, CUDA CC 8.6), in PowerShell:

```powershell
$s = Join-Path $env:APPDATA 'AGY Lab\gemini\agy-lab\brain\0a21db21-a4a7-4ebb-9eb2-1a56c9103897\scratch'
$python = Join-Path $s 'live-venv\Scripts\python.exe'
$kit = Join-Path $s 'workstation-media'
$runner = 'D:\Agent平台搭建\AetherHub\services\worker\gpu\livetalking\runner.py'
# Set $TokenFile separately to the ABSOLUTE path (not the value) of the approved,
# ACL-protected one-time machine token file. Never paste a token into this command.
```

1. Confirm the trusted public site is the expected release, the existing human owner signed in using their own credential, and operations explicitly approved this one short arm window. Owner opens the **real** trial, consents, queues the run, and **connects the first-party stream**. Do not use browser private Studio, a QA session or credentials, or the free rehearsal as real media validation.
2. Only after the run and browser stream are ready, use the same PowerShell session to execute once:

```powershell
& $python -B $runner workstation-once `
  --renderer (Join-Path $kit 'avatar.exe') `
  --voice (Join-Path $kit 'voice\espeak-ng.exe') `
  --voice-data (Join-Path $kit 'voice') `
  --token-file $TokenFile
```

3. After `RUNNING`, enter short operator-approved non-sensitive text. Explicitly observe advancing media, interruption, replay and `Stop`. Do not start another process if the call fails, transfers an ambiguous response, or the lease is consumed. Visible progress depends on browser/output permissions and is not solely inferred from an HTTP acknowledgment. Local release evidence is worker status + `local GPU release: ... job_active=0`; missing/ambiguous receipt remains `RECONCILING`. This is local process teardown, not cloud billing evidence.
4. Ops reseals baseline in-window even if the attempt fails; revoke and remove the dedicated key per the owner runbook without logging it. Preserve the single-slot DB history. The free original avatar remains offered separately.

The kit contains only locally built/verified renderer + eSpeak 1.52 voice package; no key, recordings or user utterances. `workstation-once` uses the compiled fixed origin `https://43.142.18.248:18443` and normal platform certificate validation. Do not add custom origin, ignore TLS errors or reuse the loopback-only QA trust mechanism. Local diagnostic may verify only the fixed synthetic phrases when no official window is open; it makes no network calls, and its stdout contains synthetic media, so do not capture live user material.
