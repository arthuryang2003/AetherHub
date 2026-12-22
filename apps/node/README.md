# AetherHub Node 0.2.0

Portable Windows x64 / Linux x86-64 foreground client for an explicitly paired local machine. It has no public listener, service installation, autostart, privilege elevation, or remote command/file/URL execution. Its only LiveTalking path is the user's locally verified NVIDIA GPU. There is no cloud, provider, trial, secondary GPU, CPU media or prerecorded fallback.

## Availability and trusted local setup

**Public downloads are disabled while the complete platform install paths are under review.** The private QA archives contain only the unsigned client and this README, not the required local media kit; their hashes are integrity checks, not signatures or publication approval. Do not rename or mount a QA archive as a public download. Do not bypass OS security policy to run an unverified copy. WSL smoke does not establish native Linux NVIDIA support.

A reviewed kit provides the fixed `local-media/` folder beside the client, with matching launcher, engine, isolated Python/dependencies, CUDA renderer and offline Mandarin eSpeak NG, as described in [NODE_SIDECAR.md](../../services/worker/gpu/livetalking/NODE_SIDECAR.md). Do not populate the kit with an unverified interpreter or developer virtual environment. Media dependencies are never fetched by the Node, `doctor`, or a job.

### Windows installer candidate (private QA only)

The candidate is for Windows x64 with an already working NVIDIA `sm_86` driver and Windows UCRT/Microsoft Visual C++ v14 x64 runtime (including `MSVCP140`, `VCRUNTIME140`, and `VCRUNTIME140_1`); setup does not install system dependencies. The fictional avatar uses pinned Apache-2.0 LiveTalking orchestration with our CUDA renderer, not upstream model weights or recorded media. Python, wheels, eSpeak MSI and its voice binaries are not bundled; acquire the exact official eSpeak NG 1.52.0 x64 MSI independently. The candidate's packaged helper reads it and extracts only local data; it never runs the MSI installer.

After verifying an authorized **private candidate** ZIP against its independently supplied hash, extract it to an empty user-private folder on a local fixed disk. Use a short physical path (at most 140 UTF-16 code units, including the drive prefix); do not use network-mapped drives, junctions or symlinks. Do not run as administrator. Choose either:

```powershell
# Show the exact fixed Python/wheel download size without starting a download.
.\aetherhub-setup.exe -download -msi 'C:\path\to\official-espeak-x64.msi'
# Only after reviewing the prerequisites and accepting the download:
.\aetherhub-setup.exe -download -msi 'C:\path\to\official-espeak-x64.msi' -accept
# Or install from your flat directory containing the same exact six upstream files:
.\aetherhub-setup.exe -offline 'C:\path\to\verified-downloads'
```

The downloaded Python/wheel inputs total **72,470,255 bytes**, plus the separate **12,765,862-byte** eSpeak MSI. The disk must accommodate expanded staging and the activated local kit. Setup verifies fixed contents and refuses to replace an existing `local-media/`; no settings, system services, or credentials are changed. After a successful setup, `doctor` must still pass before advertising LiveTalking. Linux installer and native GPU compatibility are not established.

Once an appropriate reviewed kit and trusted client are available, Windows PowerShell:

```powershell
.\aetherhub-node.exe version
.\aetherhub-node.exe selftest
.\aetherhub-node.exe doctor
.\aetherhub-node.exe pair --name 'Office desktop'
.\aetherhub-node.exe run
```

Native Linux uses the same commands with `./aetherhub-node` in place of the Windows executable. `selftest` exercises a fixed CPU summary and original PNG with no network. `doctor` runs a bounded offline CUDA/Mandarin/cleanup probe without pairing or advertising. A failure means LiveTalking is not ready; a passing probe is not a claim of published support on the platform. Only run probes or sessions on a machine you are entitled to use.

`pair` prints the exact site `https://43.142.18.248:18443/?node=pair` and a short-lived approval code. Open the URL yourself and sign in normally; inspect the displayed node name and OS and approve only your own pairing. There is no endpoint override, TLS exemption, browser launch or command-line credential argument. If pairing is unconfirmed, check My Nodes and revoke unexpected registrations before starting again.

- `run` explicitly resumes the paired node. It advertises LiveTalking CUDA only after a new local probe succeeds; otherwise only separate CPU chores are offered. The browser can start a LiveTalking session only with an eligible node owned by the current user and tenant. A node cannot run two media sessions concurrently. Text/audio/video are not recorded by the Node. You can stop in the browser, stop the foreground process, or pause/revoke the Node in My Nodes.
- Each GPU session is fenced by scoped leases; failed renewal, lost authorization, or ending the session stops local work. The client confirms that the owned process tree is empty before acknowledging release. Its console distinguishes a clean sidecar CUDA reset report from OS-only containment; the latter does not imply graceful reset. If local release is uncertain, the worker exits and reports it; stop and inspect the machine before using this node again.
- Ctrl+C attempts a bounded pause; if unreachable, online status expires. `pause` requests pause explicitly; `status` only reports local pairing, not online state. `logout` requests remote revocation then erases the local credential; `forget` erases it locally only. Revoke in My Nodes separately if needed. The Node token is separate from the browser session, expires after 30 days, and is not refreshed automatically.
- Linux stores the credential under `$XDG_CONFIG_HOME/AetherHubNode/node-auth.v1` (default `~/.config`) with `0700` directory and `0600` file. Windows uses current-user DPAPI under `%LOCALAPPDATA%\AetherHubNode\node-auth.v1`. Keep that location private and do not copy it. A credential that cannot be saved or read is not silently overwritten.

## Independent CPU chores

| Capability | Bounded local output |
|---|---|
| `cpu-summary-v1` | Up to three verbatim excerpts from explicitly assigned UTF-8, in original order; no generated claims or lookup. |
| `cpu-render-v1` | An original fixed 160×90 procedural landscape PNG. |
| `cpu-sha256-v1` | A single standard digest for fixed-size correctness-test input; no search or password work. |

These jobs are never used to substitute for unavailable LiveTalking. There is no Ollama discovery, connection, installation or inference.

## Build private QA archives

With the Go version specified by [go.mod](go.mod), from this module:

```text
go test ./...
go run ./cmd/release -out <existing-empty-absolute-QA-directory>
```

The deterministic builder disables module/toolchain downloads and uses `CGO_ENABLED=0`, `GOAMD64=v1`, `-trimpath`, and `-buildvcs=false`. It creates `aether-node-windows-amd64-qa-cli-only.zip`, `aether-node-linux-amd64-qa-cli-only.tar.gz`, `qa-manifest.json` and `QA-SHA256SUMS`. It never generates Core's public manifest. Archive creation, extraction, `version` and `selftest` do not pair or activate a production node. For an authorized private Windows installer candidate, additionally pass `-windows-seed <absolute-reviewed-native-seed-root>`; the builder requires exact review-pinned launcher and renderer hashes, embeds the curated seed manifest digest in setup, and creates a bounded ZIP plus `private-candidate.json`, not a public manifest. The seed root's Python and voice contents are never read or archived. Media kit rights, provenance, clean machine acceptance and public distribution are separate gates. The native renderer statically links NVIDIA CUDA 11.7 runtime; before public distribution, review the [CUDA Toolkit 11.7 terms](https://docs.nvidia.com/cuda/archive/11.7.0/eula/index.html) and applicable redistribution notices/terms, in addition to preserving the included upstream Apache-2.0 attribution. The standalone eSpeak MSI and voice data are deliberately excluded.
