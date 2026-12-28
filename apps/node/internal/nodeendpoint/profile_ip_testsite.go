//go:build aetherhub_node_ip_test

package nodeendpoint

// This build uses the same OS trust checks as the domain client.
const Origin = "https://43.142.18.248"

func DataSuffix() string { return "ShanghaiIPTest" }
