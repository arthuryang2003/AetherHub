//go:build windows && amd64 && aetherhub_node_gui && aetherhub_node_cuda_release && aetherhub_node_cuda_unsigned_test

package main

const (
	guiWindowCaption     = "AetherHub Node · Windows CUDA · UNSIGNED OPT-IN TEST"
	guiProfileDirectory  = "AetherHubNodeCUDAUnsignedTest"
	guiLifetimeDirectory = guiProfileDirectory
	guiCUDAExecutable    = "AetherHubNode-CUDA-UnsignedTest.exe"
)
