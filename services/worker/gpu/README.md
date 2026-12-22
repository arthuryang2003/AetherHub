# Operator-only CUDA smoke job

`matrix_verify.cu` contains one fixed CUDA kernel. The program takes no arguments or input, reads no user files, invokes no subprocesses, and does not call a provider. It requires exactly one isolated, visible NVIDIA device. Inputs and output use device allocations verified through CUDA pointer attributes; the result comes from the device only after the kernel event synchronizes and a device-to-host transfer completes. The job frees allocations and resets its own process context before producing its one JSON success record.

## Allocation approval and cost (outside this program)

Do not submit a rental order on the strength of this validated program. An authorized operator must first name the supplier, select a compatible NVIDIA device/image, check the pricing/rounding, deposits, taxes, transfer/storage/volume and exchange terms, and verify that the total for the single lease is capped at **¥20** inclusive. GPU code execution must be provider-limited to **30 seconds**; measure cold start and release separately. Configure a short protective provider lease (currently staged at 90 seconds) and verify the cost bound inclusive of teardown. Do not use trial values or an advertised minimum as evidence of the all-in limit. If no credible bound, termination action/receipt, or operator access exists, do not launch.

The program never requests an allocation, starts a funded tool, or expires a cloud lease by itself. The authorized cloud allocation is now reserved for a genuine LiveTalking trial, not this matrix sample; keep the matrix path local or fixture-only until separately authorized. Frontend users must not choose commands, code, images or device/host paths.

## Run on approved hardware

Before renting, prepare a reviewed source or image for the selected device architecture and a CUDA toolkit/driver version accepted by the supplier. Use an official toolchain; don't suppress compatibility errors by default. Verify the source/image checksum externally and use a restricted runtime. Do not store the provider key or tenant credentials in the build, task input, raw stdout or run metadata. The exact GPU/cost/launch steps stay out of generic smoke tooling until a provider is chosen.

Example commands on an already authorized Linux CUDA worker, with `CUDA_VISIBLE_DEVICES` or the provider's container policy restricting visibility to the allocated GPU and `CUDA_ARCH` set to a reviewed matching `sm_XX` (for example `sm_86` on NVIDIA RTX 3070 Ti):

```sh
umask 077
nvcc -O2 -std=c++14 -arch="${CUDA_ARCH:?set compatible CUDA architecture}" matrix_verify.cu -o matrix_verify
sha256sum matrix_verify.cu matrix_verify
nvidia-smi --query-gpu=name,uuid,driver_version --format=csv,noheader > device-observation.txt
timeout -s TERM -k 2s 20s ./matrix_verify > cuda-result.json 2> cuda-stderr.txt
python3 -B verify_result.py cuda-result.json
```

Stop on any unsuccessful command; never retry acquisition just because readiness or execution timed out. With CUDA configured correctly the result is `[[19,22],[43,50]]`. The validator ensures shape, fixed input/output, device metadata and context cleanup flags. It does **not** authenticate stdout, prove external release, or prove a rental was billed correctly. Compare the UUID and run timing privately against independent trusted device observation and the operator's receipt; redact the raw UUID before publishing summaries.

## Record and release

Record the approved rate and ceiling, immutable run/lease IDs, image/source digest, ready/start/stop times, device observation, command status and exact matrix. Ensure no further launch is possible, request immediate provider termination and reconcile provider state by **the same lease ID**. Save authoritative billable-stop timestamp and any final bill/usage; verify there are no active instances or chargeable residual resources for that lease (without deleting unrelated volumes). If the provider times out or has no definitive receipt, report unresolved resource/billing; context cleanup is only local GPU evidence. See [GPU_PROVIDER_CONTRACT.md](../GPU_PROVIDER_CONTRACT.md).

`python -B -m unittest -v` tests the verifier with fixture records only. It neither runs CUDA nor attests a provider lease.
