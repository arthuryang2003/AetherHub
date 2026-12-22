//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_release_setup

package main

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	cudaOuterProfile   = "cuda"
	cudaOuterApp       = "AetherHubNode-CUDA.exe"
	cudaVersionPattern = `^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`
	cudaBundleError    = "无法验证发行版 CUDA 安装内容；未执行安装。"
	cudaReviewHeading  = "Windows CUDA · LiveTalking GPU 专用 · 不支持 CPU 工作或自动启动"
	cudaUITitle        = "AetherHub Node · Windows CUDA 安装"
	cudaErrorTitle     = cudaUITitle
	cudaUIClass        = "AetherHubCUDASingleSetupV2"
	cudaInstallDir     = "NodeCUDA"
	cudaLifecycleDir   = "AetherHubNodeCUDA"
)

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
	cudaNonFinalVersion = regexp.MustCompile(`(^|[.-])(draft|internal|fixture|test)[0-9]*([.-]|$)`)
	cudaNonFinalTerms   = regexp.MustCompile(`(?mi)not approved for (public )?(release|distribution|publication)|not for (public )?(release|distribution|publication)|do not distribute|internal[ -]only|for internal (use|testing)|internal (test|terms)|working draft|draft terms|terms draft|\(draft\)|\[draft\]|^[ \t#*_]*(draft|internal)[ \t#*_.:—-]*\r?$|仅供内部|不得发布|禁止分发|草稿`)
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

func cudaProfileTermsPinOK(version, pin string) bool {
	return !cudaNonFinalVersion.MatchString(version) && version == cudaReleaseTermsVersion && pin == cudaReleaseTermsSHA
}

func cudaProfileTermsOK(body []byte) bool {
	return strings.TrimSpace(string(body)) != "" && !cudaNonFinalTerms.Match(body)
}
