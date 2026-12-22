//go:build aetherhub_maintained_windows && !aetherhub_cuda_unsigned_test_setup

package main

const cudaEmbeddedEntryCount = 23
const cudaNestedVoiceExecutable = ""
const cudaVoicePrerequisites = "应用前置条件：兼容的 NVIDIA 驱动和 sm_86 GPU、所需的 .NET 运行时，以及本机 Windows SAPI 中文语音（zh-CN）。媒体安装需要系统已具备 VC++ v14 x64/UCRT。安装程序不下载或安装这些前置条件，不代您接受任何第三方条款，也不授予再分发许可。"

var maintainedExtraSeed []string

func cudaExactVoiceSeedOK(map[string][]byte) bool { return true }
