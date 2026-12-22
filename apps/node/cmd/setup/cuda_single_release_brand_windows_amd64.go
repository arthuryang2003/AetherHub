//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_release_setup && !aetherhub_cuda_unsigned_test_setup

package main

import (
	"regexp"
	"strings"
)

const (
	cudaOuterProfile  = "cuda"
	cudaOuterApp      = "AetherHubNode-CUDA.exe"
	cudaBundleError   = "无法验证发行版 CUDA 安装内容；未执行安装。"
	cudaReviewHeading = "Windows CUDA · LiveTalking GPU 专用 · 不支持 CPU 工作或自动启动"
	cudaUITitle       = "AetherHub Node · Windows CUDA 安装"
	cudaErrorTitle    = cudaUITitle
	cudaUIClass       = "AetherHubCUDASingleSetupV2"
	cudaInstallDir    = "NodeCUDA"
	cudaLifecycleDir  = "AetherHubNodeCUDA"
)

var (
	cudaNonFinalVersion = regexp.MustCompile(`(^|[.-])(draft|internal|fixture|test)[0-9]*([.-]|$)`)
	cudaNonFinalTerms   = regexp.MustCompile(`(?mi)not approved for (public )?(release|distribution|publication)|not for (public )?(release|distribution|publication)|do not distribute|internal[ -]only|for internal (use|testing)|internal (test|terms)|working draft|draft terms|terms draft|\(draft\)|\[draft\]|^[ \t#*_]*(draft|internal)[ \t#*_.:—-]*\r?$|仅供内部|不得发布|禁止分发|草稿`)
)

func cudaProfileTermsPinOK(version, pin string) bool {
	return !cudaNonFinalVersion.MatchString(version) && version == cudaReleaseTermsVersion && pin == cudaReleaseTermsSHA
}

func cudaProfileTermsOK(body []byte) bool {
	text := strings.ToLower(string(body))
	return strings.TrimSpace(text) != "" && !cudaNonFinalTerms.Match(body) &&
		!strings.Contains(text, "unsigned opt-in test") && !strings.Contains(text, "terms provenance: test")
}
