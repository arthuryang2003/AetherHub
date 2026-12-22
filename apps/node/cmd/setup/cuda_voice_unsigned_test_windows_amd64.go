//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_release_setup && aetherhub_cuda_unsigned_test_setup

package main

import (
	"bytes"
	"debug/pe"
	"fmt"
	"strings"
)

const cudaEmbeddedEntryCount = 36 // original 23 plus 9 voice runtime files and 4 notices
const cudaVoiceRuntime = "voice/espeak-runtime/"
const cudaNestedVoiceExecutable = "local-media/" + cudaVoiceRuntime + "espeak-ng.exe"
const cudaVoicePrerequisites = "应用前置条件：兼容的 NVIDIA 驱动和 sm_86 GPU，以及系统已有的 VC++ v14 x64/UCRT。本测试包含独立离线 eSpeak NG 普通话语音进程及附带许可，不调用 Windows SAPI，不安装系统语音、驱动或系统运行库。第三方条款另行适用。"

// Keep this list aligned with the independent tester assembler allowlist.
var cudaVoiceRuntimePaths = []string{
	"espeak-ng-data/cmn_dict", "espeak-ng-data/en_dict", "espeak-ng-data/intonations",
	"espeak-ng-data/lang/gmw/en", "espeak-ng-data/lang/sit/cmn",
	"espeak-ng-data/phondata", "espeak-ng-data/phonindex", "espeak-ng-data/phontab", "espeak-ng.exe",
}

var maintainedExtraSeed = func() []string {
	items := []string{"notes/ESPEAK-COPYING.APACHE.txt", "notes/ESPEAK-COPYING.BSD2.txt", "notes/ESPEAK-COPYING.UCD.txt", "notes/ESPEAK-COPYING.txt"}
	for _, name := range cudaVoiceRuntimePaths {
		items = append(items, cudaVoiceRuntime+name)
	}
	return items
}()

func cudaConsolePE(body []byte) bool {
	f, err := pe.NewFile(bytes.NewReader(body))
	if err != nil {
		return false
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	return ok && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64 && f.Characteristics&0x2002 == 2 && h.AddressOfEntryPoint != 0 && h.Subsystem == 3
}

func cudaExactVoiceSeedOK(files map[string][]byte) bool {
	adapter := files["media-kit/"+seedVoicePath]
	engine := files["media-kit/"+cudaVoiceRuntime+"espeak-ng.exe"]
	if !cudaConsolePE(adapter) || !cudaConsolePE(engine) || !bytes.Contains(adapter, []byte("espeak-ng-cmn")) {
		return false
	}
	var manifest strings.Builder
	for _, path := range cudaVoiceRuntimePaths {
		body := files["media-kit/"+cudaVoiceRuntime+path]
		if len(body) == 0 {
			return false
		}
		fmt.Fprintf(&manifest, "%s  %s\n", cudaSum(body), path)
	}
	// The independent adapter embeds this exact runtime inventory. An old
	// SAPI adapter plus stray eSpeak files does not satisfy this witness.
	return bytes.Contains(adapter, []byte(manifest.String()))
}
