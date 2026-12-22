//go:build windows && (!aetherhub_node_gui || (!aetherhub_node_internal_cuda && !aetherhub_node_cuda_release))

package main

import (
	"context"
	"io"
)

const (
	guiCUDAProfile       = false
	guiWindowCaption     = "AetherHub Node · Windows"
	guiPairVersion       = baseGUIVersion
	guiProfileDirectory  = "AetherHubNode"
	guiLifetimeDirectory = "AetherHubNode"
)

func guiCheckCUDA(context.Context) error          { return errMedia }
func guiRunCUDA(context.Context, io.Writer) error { return errMedia }
