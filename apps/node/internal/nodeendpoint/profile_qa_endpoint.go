//go:build aetherhub_node_local_endpoint && !aetherhub_node_model_fixture

package nodeendpoint

const Origin = "https://127.0.0.2:56443"

// Set at link time using the .2 QA environment's public certificate.
var localRootPEMBase64 string

func compiledPublicRoot() string { return localRootPEMBase64 }
func DataSuffix() string         { return "V2LocalEndpoint" }
