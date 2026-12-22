//go:build aetherhub_node_internal_cuda && !(windows && amd64 && aetherhub_node_gui)

package main

// An incomplete internal CUDA profile must not quietly emit a legacy CLI.
var _ = internalCUDARequiresWindowsAMD64AndAetherhubNodeGUI
