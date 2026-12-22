# AetherHub Node Base Setup — Windows x64 (candidate)

The default `setup-base.exe` build is a first-party **console** utility for reviewing a local package. The tagged Win32 **graphical** setup is the user-facing installer, and the optional bundled build embeds a verified first-party GUI plus exact terms. See the [base release procedure](../../README.windows-base-release.md) for the single-EXE package. The installed app is `%LOCALAPPDATA%\AetherHub\NodeBaseApp\AetherHubNode.exe`. These are not the maintained media/GPU setup or a publisher/distribution authorization.

Build setup from `apps/node` using Go 1.23 or newer and `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=0`:

```powershell
go build -trimpath -buildvcs=false -o C:\review\setup-base.exe ./cmd/setup-base
# Optional GUI for independently pinned local input, with no automatic launch:
go build -trimpath -buildvcs=false -tags aetherhub_setup_gui -ldflags '-H windowsgui -s -w' -o C:\review\setup-base-gui.exe ./cmd/setup-base
```

The separate runtime GUI package must be an amd64 Windows GUI PE built from `aetherhub/node` with only `-tags aetherhub_node_gui` and `-ldflags '-H windowsgui -s -w'`. A reviewer identifies the exact approved artifact/version and supplies its byte count and SHA-256 through a trusted independent channel. Pinning bytes does not verify Authenticode or publisher identity; setup corroborates platform/build metadata but those fields are not security credentials. Do not derive the trust pin from the same unverified executable or assume that any base-tagged build is approved. Setup never attempts a network check, fetch, download, or fallback.

Run from a **non-elevated** PowerShell under the intended Windows account. Use the physical absolute path of the local package and replace the example placeholders with independently reviewed values. Keep the previous reviewed package and its pins at a separate path if you need an intentional rollback:

```powershell
.\setup-base.exe install  --package 'C:\review\base-current.exe' --size $currentBytes --sha256 $currentSha256
.\setup-base.exe update   --package 'C:\review\base-next.exe'    --size $nextBytes    --sha256 $nextSha256
.\setup-base.exe rollback --package 'C:\review\base-current.exe' --size $currentBytes --sha256 $currentSha256
.\setup-base.exe uninstall --keep-account-data
```

Install will not overwrite a file with the app's name. Update and rollback require a verified setup-owned app, verify the new pinned package entirely before activation, and use one same-volume replacement; a rejected or blocked replacement leaves the previous app active on disk. Explicit rollback uses the same verified path with the reviewed previous package and does not infer version order. Setup does not run the package or call any health-check hooks. Before update, rollback, or uninstall, exit the GUI completely; setup and GUI share the non-deleting file lease `%LOCALAPPDATA%\AetherHubNode\base-lifecycle.lock`. Setup does not stop or forcibly terminate Node processes. Launch the installed GUI manually only when you are ready.

The install drive needs Windows ACLs and named streams (for example, NTFS); no reparse points/aliases or network shares are accepted. The staging file and ownership receipt (a named stream) move together, so there is no separate receipt promotion. Windows Mark-of-the-Web, when present on the source, is retained. A missing or invalid receipt or changed app bytes cause a fail-closed refusal, not forced replacement or deletion. The lifetime lock coordinates this GUI and setup, including across Windows sessions; it is not a security boundary against out-of-band replacement by another process already able to modify the same user's profile. Treat a leftover `.node-base-stage-*` file from an interrupted process as **unactivated**, not an approved artifact; setup never sweeps unknown files.

**Uninstall removes only the verified executable**; it retains app directories, the lifetime lock, local pairing credentials and settings, and the remote account/node record. To remove or revoke credentials or detach a remote node, use the separate, explicit runtime/account action; this setup has no credential-removal switch and never opens credentials. Install/update/rollback do not enable startup. The GUI can separately and explicitly configure the exact current-user Run value for the installed idle GUI; this does not override Windows Startup Apps policy. Uninstall removes only this exact setup-owned value first, and refuses if a conflicting value exists. If unlink fails afterward, setup reports that startup is off but the binary remains. No shortcuts, services, scheduled tasks, compute or telemetry.

## Native qualification

Run `go test -count=1 -v ./cmd/setup-base` on Windows amd64 using a locally available Go toolchain and scratch-only `TMP`/`TEMP` and `GOCACHE`. The suite never calls the CLI against a real profile. The suite injects a memory-only startup backend and never opens the real Run key. It builds local inert PE fixtures, exercises real filesystem install/update/rollback/uninstall, rejects invalid pins and wrong build scope, simulates an occupied runtime lease and a native image rename denial, preserves Mark-of-the-Web and unrelated/credential files, and never launches a package. Optional `SETUP_BASE_TEST_REAL_GUI` points at a separately built candidate for native scratch install/uninstall copy verification; this does not launch the real GUI or replace independent pin review.
