//go:build windows && aetherhub_node_gui && aetherhub_node_internal_cuda && !aetherhub_node_cuda_local_test

package main

const (
	guiWindowCaption     = "AetherHub Node · Windows CUDA 内部测试版"
	guiProfileDirectory  = "AetherHubNodeInternalCUDA"
	guiLifetimeDirectory = "AetherHubNode"
	guiCUDAExecutable    = "AetherHubNode-InternalCUDA.exe"
)
