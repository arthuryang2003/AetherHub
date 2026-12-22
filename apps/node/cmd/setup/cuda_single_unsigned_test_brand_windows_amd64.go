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
	const prefix = "cuda-unsigned-test-"
	return strings.HasPrefix(version, prefix) && len(version) > len(prefix) && version == cudaReleaseTermsVersion && pin == cudaReleaseTermsSHA
}

func cudaProfileTermsOK(body []byte) bool {
	const heading = "AETHERHUB CUDA UNSIGNED OPT-IN TEST\nTerms provenance: TEST FINAL\n" +
		"Distribution policy: active-registered-opt-in-v1\n"
	value := strings.ReplaceAll(string(body), "\r\n", "\n")
	remaining, ok := strings.CutPrefix(value, heading)
	return ok &&
		strings.Contains(strings.ToLower(remaining), "unsigned test") && strings.Contains(remaining, "未签名测试") &&
		strings.Contains(remaining, "SmartScreen")
}
