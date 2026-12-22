# Original live avatar workstation worker

A one-shot NVIDIA workstation integration. This is **actual pinned LiveTalking orchestration**, with an **original procedural CUDA avatar** and native **offline eSpeak NG Mandarin**. The browser receives live JPEG and PCM via first-party TLS/NDJSON, **not WebRTC**. This is not a photorealistic neural model, voice clone, Wav2Lip, prerecorded loop, or fallback for browser-only rehearsal.

## Third-party code and assets

From [LiveTalking commit `6bdf4ddb889e2667508541f2515a756537fc901b`](https://github.com/lipku/LiveTalking/tree/6bdf4ddb889e2667508541f2515a756537fc901b), Apache-2.0 (see [upstream LICENSE](upstream/LICENSE)):

| Vendored module | Upstream SHA-256 before local patch |
|---|---|
| `avatars/base_avatar.py` | `f1e6538fe3c9f16f402cd69f83e3774ea3dfa74d95050d08fb2884acbea435dc` |
| `registry.py` | `2f5450833e245b9a90478a2aea2a51af7301210bfaeacc74f41a41af061517c2` |
| `tts/base_tts.py` | `ceedfed5f503fff315a38fa27222a6cf7c5e3368f25788975bb3efa7da001b11` |
| `utils/image.py` | `c4c6a21154cce743728e5af116f2c30b35107bc430731a62fc5dec163b83d239` |

Local changes: `BaseAvatar` imports unused demo dependencies lazily; its `inference` and `process_frames` implementations and `BaseTTS.process_tts` are unchanged. The demo's file logger is replaced with a null logger. The local adapter uses the upstream registry, utterance queue, inference/audio pairing queue, and frame/audio sink orchestration. It supplies its own bounded no-recording transport and offline audio frontend. No upstream model weights/avatar media, public demo server or source checkout execution. [Asset provenance and setup](assets/) are separate; eSpeak NG is a separately provisioned executable, not copied into the release/package.

## Build and exercise

Use Windows x64, NVIDIA GPU with supported driver/ToolKit, Python 3.9–3.12 and an isolated venv (`python -m venv <absolute-venv>`, then its Python `-m pip install -r requirements.txt`). Build using compatible MSVC in an x64 developer command prompt; tune SM only for the authorized workstation:

```text
nvcc -O2 -std=c++14 -arch=sm_86 avatar.cu -o <absolute-build-dir>\avatar.exe
```

Provision eSpeak NG separately with [source and license checks](assets/). Use records from synthetic phrases only for diagnostics:

```text
<venv-Python> -B runner.py diagnostic --renderer <absolute-avatar.exe> --voice <absolute-espeak-ng.exe> --voice-data <absolute-parent-of-espeak-ng-data>
```

The diagnostic generates two fixed synthetic Mandarin utterances locally through the real pipeline and emits paired NDJSON to stdout. Do not redirect or record production output; `qa-once` and `workstation-once` do not log or write text/audio/frames. eSpeak is synthetic and not advertised as an actual person's voice. The C++ renderer performs actual CUDA kernels for audio RMS/sign transitions and all RGB pixels; CPU only synthesizes audio, resamples, and encodes JPEG. Lossless coordination pairs each 100ms PCM slice with its rendered frame, not subframe phoneme alignment. A hardware/voice failure aborts instead of replacing live output. Audio processor accepts at most 120 Unicode chars/12 seconds at the engine boundary, one active generation, and bounded queues. Text that produces no speech, exceeds first-party limits, or fails synthesis stops the task rather than silently inserting stock media.

## Lease modes

* `qa-once` takes the same executable options and **requires** `--origin https://127.0.0.1:<fixture-port> --ca <fixture-public-PEM> --token-file <synthetic-worker-token-file>`. TLS verification is mandatory; only literal loopback is accepted. No production input/credentials in this mode.
* `workstation-once` takes executable options plus `--token-file <dedicated-worker-token-file>` only. TLS uses normal platform trust, pins literal configured gateway origin `https://43.142.18.248:18443`, and has no origin/CA override. Run only for explicitly approved operator trial; never put the token value in CLI/env/logs. Browser/session tokens are rejected. No polling daemon or automatic new attempt; one claim or no eligible work.

Both modes use the canonical scoped trial worker routes, exact write Origin, machine Bearer and `Live-Lease` only after claim. No redirects, reconnect after ambiguity, cookies, captures, or input retention. Media is limited to 320x180 JPEG ≤20 KiB plus exactly 3200 bytes PCM s16le mono at 16000 Hz per 100ms record. The server barriers prevent late prior-turn media after a command advances; the adapter kills synthesis when generation changes and discards stale queued work. Final slice and `end` are generation-specific and do not assert teardown. Claim has a bounded startup deadline, and the local monotonic wall clock watchdog covers no more than 30s since READY request; up to 2.6s of that window is reserved for stopping. Worker only reports `released` after measuring zero active processes in a kill-on-close Windows Job Object that starts the Python engine suspended and includes descendants (CUDA and eSpeak). Graceful CUDA reset or verified local OS termination is logged distinctly. Unconfirmed cleanup/receipt stays uncertain and is not retried automatically. This is **local** process evidence, not provider billing, resource-release or supplier attestation. No Modal runtime or paid allocation is wired here.
