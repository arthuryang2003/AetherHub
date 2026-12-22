//go:build (aetherhub_cuda_release_setup && !(windows && amd64 && aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup)) || (aetherhub_cuda_unsigned_test_setup && !aetherhub_cuda_release_setup)

package main

var _ = cudaReleaseRequiresWindowsAMD64AndSingleGUISetup
