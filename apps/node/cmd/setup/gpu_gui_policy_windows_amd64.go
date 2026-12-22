//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui

package main

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const gpuSetupTitle = "AetherHub Node · GPU 内部版安装"

const gpuSetupIntroduction = "仅供内部测试。在您确认后，安装程序只从下列官方地址下载已固定的文件，校验后安装到本程序同目录的 local-media，不覆盖已有安装。"

const gpuSetupReady = "未开始：关闭或取消不会下载或修改文件。请从您有权写入的本机文件夹运行，不要以管理员身份运行。"

const gpuSetupSuccess = "本地媒体安装完成。请自行打开同目录的 AetherHubNode-InternalCUDA.exe，按应用界面进行 GPU 自检和账号绑定。本安装程序未启动节点、GPU 或浏览器。"

func gpuSetupNotice() string {
	var text strings.Builder
	fmt.Fprintf(&text, "官方下载：共 %d 字节。\r\n\r\n", downloadBytes())
	for _, a := range pythonAssets {
		// All maintained filename pins embed their version as the second
		// hyphen-delimited field. The displayed values share the install pins.
		_, afterName, _ := strings.Cut(a.name, "-")
		version, _, _ := strings.Cut(afterName, "-")
		fmt.Fprintf(&text, "%s\r\n版本：%s · %d 字节\r\nSHA-256: %s\r\n%s\r\n\r\n", a.name, version, a.size, a.sha, a.url)
	}
	text.WriteString("应用前置条件：兼容的 NVIDIA 驱动和 sm_86 GPU、所需的 .NET 运行时，以及本机 Windows SAPI 中文语音（zh-CN）。媒体安装需要系统已具备 VC++ v14 x64/UCRT。安装程序不下载或安装这些前置条件，不代您接受任何第三方条款，也不授予再分发许可。")
	return text.String()
}

func gpuSetupRequireStandardToken() error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return fmt.Errorf("无法确认当前 Windows 权限；未开始安装：%w", err)
	}
	defer token.Close()
	var elevated, size uint32
	if err := syscall.GetTokenInformation(token, syscall.TokenElevation, (*byte)(unsafe.Pointer(&elevated)), uint32(unsafe.Sizeof(elevated)), &size); err != nil {
		return fmt.Errorf("无法确认当前 Windows 权限；未开始安装：%w", err)
	}
	if size != uint32(unsafe.Sizeof(elevated)) || elevated != 0 {
		return fmt.Errorf("请关闭安装程序，并以非管理员权限重新打开。未开始安装。")
	}
	return nil
}
