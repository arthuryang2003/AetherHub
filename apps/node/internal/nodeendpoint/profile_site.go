//go:build !aetherhub_node_local_endpoint && !aetherhub_node_ip_test

package nodeendpoint

const Origin = "https://deepaichain.net"

func DataSuffix() string { return "" }
