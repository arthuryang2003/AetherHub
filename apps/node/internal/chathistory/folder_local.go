//go:build windows && aetherhub_node_local_endpoint

package chathistory

import "aetherhub/node/internal/nodeendpoint"

var archiveFolder = "AetherHubChatHistory" + nodeendpoint.DataSuffix()
