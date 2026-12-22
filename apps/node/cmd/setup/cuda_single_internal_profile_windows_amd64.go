//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && !aetherhub_cuda_release_setup

package main

import "bytes"

const (
	cudaOuterProfile      = "internal-cuda-single"
	cudaOuterApp          = "AetherHubNode-InternalCUDA.exe"
	cudaApprovedNode      = "1d562d67b8d18b94e9ca670296dbdfbd39ca1161b5c9a9c0e0efa60079a36273"
	cudaApprovedNodeBytes = 7841792
	cudaApprovedSeed      = "76001cb6879b58af876f7b227a3cf9d868ffa90940f11b065c50e023cf81742f"
	cudaApprovedMedia     = "04af77c43fddffafedeba0fa40cd275430b7ad8fc93fbe7695afe74b83879fbf"
	cudaApprovedFileCount = 1098
	cudaVersionPattern    = `^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`
	cudaBundleError       = "未能验证 CUDA 内部安装内容；未执行安装。"
	cudaReviewHeading     = "仅供内部测试 · NOT APPROVED FOR PUBLICATION"
	cudaUITitle           = "AetherHub Node · CUDA 内部测试版安装"
	cudaErrorTitle        = gpuSetupTitle
	cudaUIClass           = "AetherHubInternalCUDASingleSetupV1"
	cudaInstallDir        = "CUDA"
	cudaLifecycleDir      = "AetherHubNode"
)

var cudaNotices = map[string]string{
	"WINDOWS-THIRD-PARTY.md": "9d292628e6ceddffd801d43dbbbb7aa9588d567c184f9be66cca6e3c132f9695",
	"GO-LICENSE.txt":         "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad",
	"GO-PATENTS.txt":         "96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc",
}

func cudaProfilePinsOK() bool                   { return true }
func cudaProfileTermsPinOK(string, string) bool { return true }
func cudaProfileTermsOK(body []byte) bool {
	return bytes.Contains(body, []byte("NOT APPROVED FOR PUBLICATION")) && bytes.Contains(body, []byte("deepaifund@gmail.com"))
}
