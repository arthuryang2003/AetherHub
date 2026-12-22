//go:build ((aetherhub_node_internal_cuda || aetherhub_node_cuda_release) && !(windows && amd64 && aetherhub_node_gui)) || (aetherhub_node_cuda_local_test && !aetherhub_node_internal_cuda) || (aetherhub_node_cuda_release && aetherhub_node_internal_cuda) || (aetherhub_node_cuda_unsigned_test && !aetherhub_node_cuda_release)

package main

// An incomplete internal CUDA profile must not quietly emit a legacy CLI.
var _ = internalCUDARequiresWindowsAMD64AndAetherhubNodeGUI
