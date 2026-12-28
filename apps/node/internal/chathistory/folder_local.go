//go:build windows && (aetherhub_node_local_endpoint || aetherhub_node_ip_test)

package chathistory

import "aetherhub/node/internal/nodeendpoint"

var archiveFolder = "AetherHubChatHistory" + nodeendpoint.DataSuffix()
