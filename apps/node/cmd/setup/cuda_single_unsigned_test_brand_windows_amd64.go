//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_release_setup && aetherhub_cuda_unsigned_test_setup

package main

import "strings"

const (
	cudaOuterProfile  = "cuda-unsigned-test"
	cudaOuterApp      = "AetherHubNode-CUDA-UnsignedTest.exe"
	cudaBundleError   = "无法验证 CUDA 未签名测试安装内容；未执行安装。"
	cudaReviewHeading = "UNSIGNED OPT-IN TEST · 未签名自愿测试 · 非正式发行。不得绕过 Windows 安全策略。"
	cudaUITitle       = "AetherHub Node · CUDA UNSIGNED OPT-IN TEST"
	cudaErrorTitle    = cudaUITitle
	cudaUIClass       = "AetherHubCUDAUnsignedTestSetupV1"
	cudaInstallDir    = "NodeCUDAUnsignedTest"
	cudaLifecycleDir  = "AetherHubNodeCUDAUnsignedTest"
)

func cudaProfileTermsPinOK(version, pin string) bool {
	return strings.HasPrefix(version, "cuda-unsigned-test-") && version == cudaReleaseTermsVersion && pin == cudaReleaseTermsSHA
}

func cudaProfileTermsOK(body []byte) bool {
	value := strings.ReplaceAll(string(body), "\r\n", "\n")
	rest, ok := strings.CutPrefix(value, "AETHERHUB CUDA UNSIGNED OPT-IN TEST\n")
	line, remaining, separated := strings.Cut(rest, "\n")
	return ok && separated && (line == "Terms provenance: TEST DRAFT" || line == "Terms provenance: TEST FINAL") &&
		strings.Contains(strings.ToLower(remaining), "unsigned test") && strings.Contains(remaining, "未签名测试") &&
		strings.Contains(remaining, "SmartScreen")
}
