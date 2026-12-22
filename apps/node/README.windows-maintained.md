# AetherHub Node 0.2.0 for Windows x64 — internal qualification only

This is an unsigned, private maintenance candidate. **Do not distribute this archive or mount it as a public download.** Acknowledge/distribute license terms only through a separately approved owner process. `-accept` below authorizes only the disclosed third-party downloads; it is not agreement to distribution terms. No Linux package is provided here.

Requirements: Windows x64, an NVIDIA driver supporting the `sm_86` GPU build, Windows UCRT/Microsoft Visual C++ v14 x64 runtime, .NET Framework 4.8.1 (qualified test baseline), and the enabled local Windows **Microsoft Huihui Desktop, Mandarin zh-CN** System.Speech voice. Under the same Windows user that runs Node, see **Settings → Time & language → Speech → Manage voices / Add voices → Chinese (Simplified, China)**. Availability depends on Windows version, edition and policy; an online or Narrator-only voice with a similar label is not a substitute. Setup never installs drivers, runtimes, Windows features or voice packs, and does not require administrator privileges. When the required desktop voice is absent, `doctor` fails closed; there is no other language, voice, playback, cloud service or model fallback.

Extract into an empty, user-owned folder on a fixed local ACL-supporting drive (short physical path, at most 140 UTF-16 code units including the drive prefix; no junctions, links or network shares). Compare the archive SHA-256 against the independently supplied private qualification record first.

```powershell
# Preview only; this does not use the network.
.\aetherhub-setup.exe -download
# Explicitly accept 71,909,745 bytes from www.python.org/files.pythonhosted.org.
.\aetherhub-setup.exe -download -accept
# Alternative: offline input directory containing the exact five named assets.
.\aetherhub-setup.exe -offline 'C:\short\verified-assets'
.\aetherhub-node.exe version
.\aetherhub-node.exe selftest
```

`aetherhub-setup.exe -help` lists exact names, byte counts, SHA-256 and URLs. Offline inputs use the same pins. There is no eSpeak MSI, separately copied voice, Pillow, downloaded script, package manager, global install, or automatic runtime download. The installer does not activate an existing `local-media/` twice, run GPU or speak. `selftest` is CPU-only. `doctor` runs real local CUDA/voice verification; only use it in a separately authorized hardware window. No test client or operator should pair to a production server while qualifying this package.

After a separately approved install and successful `doctor`, `pair` prints the one supported HTTPS approval page and short-lived pairing code. Open that page in the browser yourself, sign in and independently approve your own device. `run` stays in the foreground and offers LiveTalking only after local verification; each session has a 10-minute safety ceiling. It exposes no incoming listener, has no cloud/GPU/CPU-media fallback, and downloads nothing while probing, running, or handling a job. Ctrl+C requests bounded pause. A failed probe means the application should remain unavailable on this device.

See `notices/WINDOWS-THIRD-PARTY.md` and the package seed notices. This package includes the original AetherHub CUDA renderer and pinned Apache-2.0 LiveTalking pipeline; it does not include Windows voices, language packs, neural weights or customer media.
