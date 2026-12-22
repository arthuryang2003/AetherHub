# Windows CUDA GUI — unsigned local test only

**Do not distribute, publish, install as a release, or bypass Windows trust warnings.** This is a standalone first-party GUI build for manual review. It is not a v2 release, installer, or replacement for any earlier CUDA package. The output SHA-256 identifies local bytes; it is not an Authenticode signature or release approval.

From the repository root, using a reviewed local Windows Go toolchain:

```powershell
& .\apps\node\build-windows-cuda-local-test.ps1 -Go 'C:\path\to\go.exe'
```

The script creates a fresh, ignored `.aether/node-cuda-local-test-*` directory containing only `AetherHubNode-CUDA-UnsignedLocalTest.exe` and `UNSIGNED-LOCAL-TEST.json`. It does not start or sign the executable, contact the service, generate an installer/archive/release manifest, or download/copy any CUDA runtimes, drivers, Python components, models, voice assets, or media. It compiles for Windows AMD64 with `aetherhub_node_gui,aetherhub_node_internal_cuda,aetherhub_node_cuda_local_test`.

The binary reuses the reviewed native renderer and `0.2.0` pairing and worker protocol. Requests are restricted to `https://43.142.18.248:18443` with standard Windows trust and automatic redirects and proxy overrides disabled. The approval browser link is `https://43.142.18.248:18443/?node=pair`; if HTTPS verification fails, stop. The caption marks the executable unsigned and not for distribution. Its credentials and lifecycle lock are isolated from the base and earlier CUDA profiles under `%LOCALAPPDATA%\AetherHubNodeCUDALocalTest`.

This build does not enable a live worker by itself. Only a separately approved exact `local-media` inventory adjacent to the executable can pass the existing offline verification and CUDA/voice preflight. Missing or unapproved media must block worker startup; do not copy unreviewed components into the output. Build verification does not attest to live pairing, hardware, rendering, voice, or distribution rights.
