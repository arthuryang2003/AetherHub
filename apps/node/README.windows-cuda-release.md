# Windows CUDA candidate assembly (restricted signing handoff)

This path builds a **new unsigned single-EXE installer candidate**, not a public download and not a repack of the internal CUDA test installer. Preserve the existing Windows v2 release/signature gate. Nothing here signs, publishes, installs, runs a GUI, obtains a certificate, or grants third-party rights. Windows trust prompts and policy still apply. The existing [CPU base path](README.windows-base-release.md) remains independent: fixed CPU tasks only, no CUDA or media. This CUDA profile runs authorized LiveTalking GPU work only; missing media/CUDA/required voice blocks the worker without CPU fallback. Pairing and startup are separate and explicit; no auto-start or resource telemetry. Pairing uses `https://43.142.18.248:18443` with system TLS, no proxy/redirect override, and the existing Core protocol.

The installer reuses the reviewed standard-user native setup, separate local terms and official-download consents, source marks, exact verification and slot activation. It embeds the approved GUI, media **seed**, final terms, notices, and digests. It does **not** redistribute Python or wheels: it verifies the supplied official archives during build preflight, and the installed-time GUI explicitly discloses and fetches the same pinned five archives via normal HTTPS when the user consents. No install-time fetch occurs without both consents; downloads or mismatched activated bytes cannot replace an active slot. No NVIDIA drivers, system runtimes, SAPI language packs or certificates are installed. CUDA install state is isolated under `%LOCALAPPDATA%\AetherHub\NodeCUDA` and identity/operation locks under `%LOCALAPPDATA%\AetherHubNodeCUDA`. User-owned identity remains after uninstall. New versions need separately reviewed migration/rollback behavior; an installer can manage only exact slot content it identifies.

## Required approved inputs

A custodian must give the builder an immutable local directory and convey the exact `assembly-approval.json` SHA-256 **independently**. A locally computed matching hash does not approve inputs. The directory has exactly:

| Path | Required contents |
|---|---|
| `assembly-approval.json` | `schema=1`, `profile="cuda"`, numeric three-part `version`, final `terms_version`, lowercase SHA-256 strings `terms_sha256`, `evidence_index_sha256`, `gui_sha256`, `seed_sha256`, `active_sha256`; positive integer `gui_bytes` and `active_files`; `notices_sha256` mapping the three notice filenames to their reviewed SHA-256 values. |
| `gui/AetherHubNode-CUDA.exe` | Reviewed exact first-party GUI PE, not the compile-only shell, the base runtime, or an earlier CUDA test binary. Pin its bytes separately from the outer installer. |
| `media-kit/` | Maintained seed tree from a reviewed **public** source/build, in the exact layout `SEED` in [the packer](pack-windows-cuda-release.py), plus `seed.sha256`. Include cleared renderer, model/media and voice components, reviewed for this scope. Do not reuse the earlier internal archive or its frozen seed. |
| `active.sha256` | Independently approved exact inventory of the finished `local-media` tree built from that seed and the five pinned archives. Paths are relative, case-sensitive, slash-separated; lines sorted by byte order, each `sha256` + two spaces + path + LF. `seed.sha256` uses the same format. Internal approved-for-QA hashes are not public inputs. |
| `notices/` | Exact `WINDOWS-THIRD-PARTY.md`, `GO-LICENSE.txt`, `GO-PATENTS.txt` as approved for these inputs; placement alone grants no license. |
| `licensing/` | Exact final `windows-terms.txt`, `evidence-index.json`, five archives under `official-downloads`, and `evidence/` documents per [CUDA build-input preflight](qa/windows-prerelease/cuda_build_input_preflight.py). Evidence must cover source provenance, product distribution, SAPI voice/relay, renderer/model/media, and the license of each official dependency. The preflight binds those documentary bytes; it does not adjudicate rights. |

The release GUI must be rebuilt **after** a custodian supplies the reviewed activated inventory digest and count. Use the inspected Go toolchain in a clean local PowerShell session; replace the arguments below with approved values and put the output in a private staging directory for independent approval:

```powershell
Set-Location apps/node
$env:GOENV='off'; $env:GOWORK='off'; $env:GOFLAGS=''; $env:GOTOOLCHAIN='local'
$env:GOPROXY='off'; $env:GOSUMDB='off'; $env:GOOS='windows'; $env:GOARCH='amd64'; $env:GOAMD64='v1'; $env:CGO_ENABLED='0'
$contract = 'aetherhub-cuda-media-v1:<active_sha256>:<active_files>:end'
& 'C:\reviewed\go.exe' build -trimpath -buildvcs=false '-tags=aetherhub_node_gui,aetherhub_node_cuda_release' `
  "-ldflags=-H windowsgui -s -w -X main.cudaReleaseMediaContract=$contract" `
  -o 'C:\private-review\AetherHubNode-CUDA.exe' .
```

When all required inputs are approved, from the repository root:

```powershell
python .\apps\node\pack-windows-cuda-release.py `
  --go 'C:\reviewed\go.exe' --approved-inputs 'C:\private-review\approved-cuda' `
  --expected-approval-sha256 '<independently supplied approval-index SHA-256>'
```

The packer fails closed before producing a candidate when review inputs are absent, unapproved or inconsistent. Success creates a fresh ignored `.aether/node-cuda-release-candidate-*` directory with `AetherHubSetup-CUDA-UNSIGNED-CANDIDATE.exe`, the exact external terms, and `UNSIGNED-CANDIDATE-RECORD.json`; that record is not the public manifest. Hand off the exact bytes to the authorized publisher for independent native validation, production signing and signed-byte approval. Re-evaluate size and SHA-256 after signing and use the unchanged [v2 verifier](../../deploy/verify-windows-release-v2.py) and public approval process; do not deploy directly from this folder.
