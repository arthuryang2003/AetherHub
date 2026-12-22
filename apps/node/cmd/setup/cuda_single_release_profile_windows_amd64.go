//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_release_setup

package main

import "strconv"

const cudaVersionPattern = `^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`

// Frozen by the independently reviewed candidate builder. Empty values leave
// the compile-only shell inert; installed data cannot populate these fields.
var (
	cudaApprovedNode, cudaApprovedSeed, cudaApprovedMedia             string
	cudaReleaseNodeBytes, cudaReleaseMediaCount                       string
	cudaReleaseTermsVersion, cudaReleaseTermsSHA                      string
	cudaReleaseThirdParty, cudaReleaseGoLicense, cudaReleaseGoPatents string
	cudaApprovedNodeBytes, _                                          = strconv.Atoi(cudaReleaseNodeBytes)
	cudaApprovedFileCount, _                                          = strconv.Atoi(cudaReleaseMediaCount)
	cudaNotices                                                       = map[string]string{
		"WINDOWS-THIRD-PARTY.md": cudaReleaseThirdParty,
		"GO-LICENSE.txt":         cudaReleaseGoLicense,
		"GO-PATENTS.txt":         cudaReleaseGoPatents,
	}
)

func cudaProfilePinsOK() bool {
	if !validDigest(cudaApprovedNode) || !validDigest(cudaApprovedSeed) || !validDigest(cudaApprovedMedia) || cudaApprovedNodeBytes < 1 || cudaApprovedNodeBytes > 8<<20 || cudaApprovedFileCount < 1 || cudaApprovedFileCount > 3500 {
		return false
	}
	for _, pin := range cudaNotices {
		if !validDigest(pin) {
			return false
		}
	}
	return true
}
