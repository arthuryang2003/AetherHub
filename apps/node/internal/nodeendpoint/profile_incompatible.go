//go:build aetherhub_node_local_endpoint && (aetherhub_node_cuda_release || aetherhub_node_cuda_unsigned_test || aetherhub_maintained_windows || aetherhub_setup_bundle || aetherhub_cuda_single_bundle || aetherhub_cuda_release_setup)

package nodeendpoint

var _ = localEndpointCannotBeCombinedWithReleaseOrBundleBuild
