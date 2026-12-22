//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && !aetherhub_cuda_single_setup && !aetherhub_cuda_single_bundle

package main

func setupEntry() { legacyGPUSetupEntry() }
