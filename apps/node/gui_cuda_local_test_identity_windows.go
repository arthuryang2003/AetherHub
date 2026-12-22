//go:build windows && aetherhub_node_gui && aetherhub_node_internal_cuda && aetherhub_node_cuda_local_test

package main

const (
	guiWindowCaption     = "AetherHub Node · Windows CUDA — UNSIGNED LOCAL TEST · DO NOT DISTRIBUTE"
	guiProfileDirectory  = "AetherHubNodeCUDALocalTest"
	guiLifetimeDirectory = guiProfileDirectory
	guiCUDAExecutable    = "AetherHubNode-CUDA-UnsignedLocalTest.exe"
)
