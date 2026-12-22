//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// Review is the verified local terms and complete official asset disclosure.
// The callbacks own all verification, filesystem changes, and process launch.
type cudaSingleUI struct {
	Review    string
	Install   func() error
	Rollback  func() error
	Uninstall func() error
	Launch    func() error
}

const (
	cudaUITitle = "AetherHub Node · CUDA 内部测试版安装"
	cudaUIIntro = "请完整阅读下方本地条款与官方下载清单。安装或升级需要两项独立确认；回滚不下载。请勿以管理员身份运行。"
	cudaUIReady = "未开始。关闭窗口不会下载安装、回滚、卸载或启动节点。"
	cudaUIWait  = "正在执行您选择的操作。请保持此窗口打开，等待操作完成或失败。"
	cudaUIWarn  = "卸载将删除本安装器验证的 CUDA 程序和本地媒体，保留账号绑定及凭据。不接受条款也可卸载。确定要卸载吗？"
)

const (
	cudaUILocalID = 201 + iota
	cudaUIDownloadID
	cudaUIRollbackTermsID
	cudaUIInstallID
	cudaUIRollbackID
	cudaUIUninstallID
	cudaUILaunchID
	cudaUICloseID
)

// The standard multiline EDIT control accepts a UTF-16 limit. Check the full
// readback rather than assuming that Windows accepted a long disclosure.
const cudaUIReviewLimit = 256 * 1024

const (
	cudaUIInstallOK    = "安装或升级完成。未自动启动节点；如需打开已验证的节点，请单独点击“启动节点”。"
	cudaUIRollbackOK   = "回滚完成，未下载。未自动启动节点；如需打开已验证的节点，请单独点击“启动节点”。"
	cudaUIUninstallOK  = "卸载完成。保留账号绑定及凭据。"
	cudaUILaunchOK     = "已向 Windows 请求打开已验证的节点。安装器不会代您绑定账号或启动工作。"
	cudaUIInstallErr   = "安装或升级未报告成功。请核对安装要求后重试；本窗口不会启动节点。"
	cudaUIRollbackErr  = "回滚未报告成功。请使用与目标版本匹配的已审核安装器；本窗口不会启动节点。"
	cudaUIUninstallErr = "卸载未报告成功。本窗口不会启动节点。"
	cudaUILaunchErr    = "未能打开已验证的节点。请检查 Windows 提示；本窗口不会再次自动尝试。"
)

type cudaSingleWindow struct {
	win              *gpuWin
	cfg              cudaSingleUI
	notice           string
	confirmUninstall func() bool

	window, review, localTerms, download, rollbackTerms, status uintptr
	install, rollback, uninstall, launch, closeButton           uintptr
	quitOnDestroy, confirming, launchReady                      bool
	active                                                      uintptr
	result                                                      chan error
	worker                                                      sync.WaitGroup
}

func newCUDASingleWindow(a *gpuWin, cfg cudaSingleUI) *cudaSingleWindow {
	// Windows EDIT uses CRLF. Only convert line endings; do not trim, truncate,
	// summarize, or interpolate any of the reviewed material into the controls.
	notice := strings.ReplaceAll(cfg.Review, "\r\n", "\n")
	notice = strings.ReplaceAll(notice, "\r", "\n")
	notice = strings.ReplaceAll(notice, "\n", "\r\n")
	s := &cudaSingleWindow{win: a, cfg: cfg, notice: notice, result: make(chan error, 1)}
	s.confirmUninstall = s.askUninstall
	return s
}

func (s *cudaSingleWindow) createControls() bool {
	a, h := s.win, s.window
	intro := a.child(h, 0, "STATIC", cudaUIIntro, 0, 16, 12, 648, 42)
	s.review = a.child(h, 0, "EDIT", "", gpuReadOnlyMultiline|gpuTabStop, 16, 56, 648, 248)
	s.localTerms = a.child(h, cudaUILocalID, "BUTTON", "我已阅读并接受本地条款，同意本次安装或升级。", gpuAutoCheck|gpuTabStop, 16, 310, 648, 24)
	s.download = a.child(h, cudaUIDownloadID, "BUTTON", "我允许本次从清单中的官方地址下载所列的五个固定文件。", gpuAutoCheck|gpuTabStop, 16, 337, 648, 24)
	s.rollbackTerms = a.child(h, cudaUIRollbackTermsID, "BUTTON", "我已阅读并接受本安装器所示的本地条款，同意本次回滚（不下载）。", gpuAutoCheck|gpuTabStop, 16, 364, 648, 24)
	s.status = a.child(h, 0, "EDIT", cudaUIReady, gpuReadOnlyMultiline|gpuTabStop, 16, 397, 648, 55)
	s.install = a.child(h, cudaUIInstallID, "BUTTON", "安装 / 升级", gpuTabStop, 16, 466, 120, 31)
	s.rollback = a.child(h, cudaUIRollbackID, "BUTTON", "回滚", gpuTabStop, 148, 466, 120, 31)
	s.uninstall = a.child(h, cudaUIUninstallID, "BUTTON", "卸载…", gpuTabStop, 280, 466, 120, 31)
	s.launch = a.child(h, cudaUILaunchID, "BUTTON", "启动节点", gpuTabStop, 412, 466, 120, 31)
	s.closeButton = a.child(h, cudaUICloseID, "BUTTON", "关闭", gpuTabStop, 544, 466, 120, 31)
	for _, control := range []uintptr{intro, s.review, s.localTerms, s.download, s.rollbackTerms, s.status, s.install, s.rollback, s.uninstall, s.launch, s.closeButton} {
		if control == 0 {
			return false
		}
	}
	a.send.Call(s.review, 0x00C5 /* EM_SETLIMITTEXT */, cudaUIReviewLimit, 0)
	a.showText(s.review, s.notice)
	s.clearConsent()
	s.updateControls()
	return a.matchesText(s.review, s.notice) && a.matchesText(s.status, cudaUIReady)
}

func (s *cudaSingleWindow) checked(control uintptr) bool {
	checked, _, _ := s.win.send.Call(control, gpuBMGetCheck, 0, 0)
	return checked == 1 // BST_CHECKED (not merely nonzero)
}

func (s *cudaSingleWindow) clearConsent() {
	for _, control := range []uintptr{s.localTerms, s.download, s.rollbackTerms} {
		s.win.send.Call(control, gpuBMSetCheck, 0, 0)
	}
}

func (s *cudaSingleWindow) idle() bool {
	return s.window != 0 && !s.confirming && s.active == 0
}

func (s *cudaSingleWindow) permitted(action uintptr) bool {
	if !s.idle() {
		return false
	}
	switch action {
	case cudaUIInstallID:
		return s.cfg.Install != nil && s.checked(s.localTerms) && s.checked(s.download) && s.win.matchesText(s.review, s.notice)
	case cudaUIRollbackID:
		return s.cfg.Rollback != nil && s.checked(s.rollbackTerms) && s.win.matchesText(s.review, s.notice)
	case cudaUIUninstallID:
		return s.cfg.Uninstall != nil
	case cudaUILaunchID:
		return s.cfg.Launch != nil && s.launchReady
	}
	return false
}

func (s *cudaSingleWindow) updateControls() {
	enable := func(h uintptr, enabled bool) {
		if enabled {
			s.win.enable.Call(h, 1)
		} else {
			s.win.enable.Call(h, 0)
		}
	}
	for _, control := range []uintptr{s.localTerms, s.download, s.rollbackTerms, s.closeButton} {
		enable(control, s.idle())
	}
	enable(s.install, s.permitted(cudaUIInstallID))
	enable(s.rollback, s.permitted(cudaUIRollbackID))
	enable(s.uninstall, s.permitted(cudaUIUninstallID))
	enable(s.launch, s.permitted(cudaUILaunchID))
}

func (s *cudaSingleWindow) askUninstall() bool {
	text, title := gpuWide(cudaUIWarn), gpuWide(cudaUITitle)
	// MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2; default and dismissal are No.
	r, _, _ := s.win.messageBox.Call(s.window, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x134)
	return r == 6 // IDYES
}

func (s *cudaSingleWindow) begin(action uintptr) {
	if !s.permitted(action) {
		return
	}
	// Consume all previous selections, including on a declined uninstall.
	s.clearConsent()
	var callback func() error
	switch action {
	case cudaUIInstallID:
		callback = s.cfg.Install
	case cudaUIRollbackID:
		callback = s.cfg.Rollback
	case cudaUIUninstallID:
		s.confirming = true
		s.updateControls()
		confirmed := s.confirmUninstall()
		s.confirming = false
		if !confirmed || !s.permitted(action) {
			s.updateControls()
			return
		}
		callback = s.cfg.Uninstall
	case cudaUILaunchID:
		callback = s.cfg.Launch
	}
	s.active = action
	if action != cudaUILaunchID {
		s.launchReady = false // a mutating attempt invalidates a previous result
	}
	s.updateControls()
	s.win.showText(s.status, cudaUIWait)
	s.worker.Add(1)
	go func() {
		defer s.worker.Done()
		s.result <- callback()
	}()
}

func (s *cudaSingleWindow) refresh() {
	if s.active == 0 {
		return
	}
	select {
	case err := <-s.result:
		var okText, errText string
		switch s.active {
		case cudaUIInstallID:
			okText, errText = cudaUIInstallOK, cudaUIInstallErr
			s.launchReady = err == nil
		case cudaUIRollbackID:
			okText, errText = cudaUIRollbackOK, cudaUIRollbackErr
			s.launchReady = err == nil
		case cudaUIUninstallID:
			okText, errText = cudaUIUninstallOK, cudaUIUninstallErr
		case cudaUILaunchID:
			okText, errText = cudaUILaunchOK, cudaUILaunchErr
			if err != nil {
				s.launchReady = false
			}
		}
		s.active = 0
		s.clearConsent()
		if err == nil {
			s.win.showText(s.status, okText)
		} else {
			// Never render arbitrary callback errors or interpolate paths or secrets.
			s.win.showText(s.status, errText)
		}
		s.updateControls()
	default:
	}
}

func (s *cudaSingleWindow) close() {
	if s.idle() {
		s.win.destroy.Call(s.window)
	}
}

func (s *cudaSingleWindow) windowProc(h, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case gpuWMCommand:
		if s.window != h || lParam == 0 || wParam > 0xffff { // BN_CLICKED only
			break
		}
		switch {
		case wParam == cudaUILocalID && lParam == s.localTerms,
			wParam == cudaUIDownloadID && lParam == s.download,
			wParam == cudaUIRollbackTermsID && lParam == s.rollbackTerms:
			s.updateControls()
		case wParam == cudaUIInstallID && lParam == s.install,
			wParam == cudaUIRollbackID && lParam == s.rollback,
			wParam == cudaUIUninstallID && lParam == s.uninstall,
			wParam == cudaUILaunchID && lParam == s.launch:
			s.begin(wParam)
		case wParam == cudaUICloseID && lParam == s.closeButton:
			s.close()
		}
		return 0
	case gpuWMClose:
		s.close()
		return 0
	case gpuWMDestroy:
		s.window = 0
		if s.quitOnDestroy {
			s.win.postQuit.Call(0)
		}
		return 0
	case gpuWMTimer:
		if h == s.window && wParam == gpuTimer {
			s.refresh()
			return 0
		}
	}
	r, _, _ := s.win.defWindow.Call(h, msg, wParam, lParam)
	return r
}

// Open hidden so verification and control setup finish before showing the UI.
// Call on the window's locked OS thread (including in hidden-window tests).
func (s *cudaSingleWindow) open() (func(), error) {
	if strings.TrimSpace(s.notice) == "" || !utf8.ValidString(s.notice) || strings.ContainsRune(s.notice, 0) ||
		len(s.notice) > 3*cudaUIReviewLimit || len(utf16.Encode([]rune(s.notice))) > cudaUIReviewLimit {
		return nil, errGPUWindow
	}
	a := s.win
	name, title := gpuWide("AetherHubInternalCUDASingleSetupV1"), gpuWide(cudaUITitle)
	cursor, _, _ := a.cursor.Call(0, 32512) // IDC_ARROW
	if cursor == 0 {
		return nil, errGPUWindow
	}
	class := gpuWindowClass{proc: syscall.NewCallback(s.windowProc), instance: a.module, cursor: cursor, background: 16, name: name}
	atom, _, _ := a.register.Call(uintptr(unsafe.Pointer(&class)))
	runtime.KeepAlive(name)
	if atom == 0 {
		return nil, errGPUWindow
	}
	cleanup := func() {
		s.worker.Wait() // even if the Win32 message pump failed
		s.quitOnDestroy = false
		if s.window != 0 {
			a.destroy.Call(s.window)
		}
		a.unregister.Call(uintptr(unsafe.Pointer(name)), a.module)
	}
	const controlParent = 0x10000 // WS_EX_CONTROLPARENT
	area := gpuRect{right: 680, bottom: 514}
	ok, _, _ := a.adjustRect.Call(uintptr(unsafe.Pointer(&area)), gpuWindowStyle, 0, controlParent)
	if ok == 0 {
		cleanup()
		return nil, errGPUWindow
	}
	s.window, _, _ = a.create.Call(controlParent, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)), gpuWindowStyle,
		0x80000000, 0x80000000, uintptr(area.right-area.left), uintptr(area.bottom-area.top), 0, 0, a.module, 0)
	if s.window == 0 || !s.createControls() {
		cleanup()
		return nil, errGPUWindow
	}
	return cleanup, nil
}

func runCUDASingleUI(a *gpuWin, cfg cudaSingleUI) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	s := newCUDASingleWindow(a, cfg)
	cleanup, err := s.open()
	if err != nil {
		return err
	}
	defer cleanup()
	if timer, _, _ := a.setTimer.Call(s.window, gpuTimer, 100, 0); timer == 0 {
		return errGPUWindow
	}
	s.quitOnDestroy = true
	a.show.Call(s.window, 1) // SW_SHOWNORMAL
	a.setFocus.Call(s.review)
	for {
		var m gpuMessage
		r, _, _ := a.getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1:
			return errGPUWindow
		case 0:
			return nil
		}
		if s.window != 0 {
			if handled, _, _ := a.isDialog.Call(s.window, uintptr(unsafe.Pointer(&m))); handled == 0 {
				a.translate.Call(uintptr(unsafe.Pointer(&m)))
				a.dispatch.Call(uintptr(unsafe.Pointer(&m)))
			}
		}
	}
}
