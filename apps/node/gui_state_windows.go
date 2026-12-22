//go:build windows && aetherhub_node_gui

package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

const (
	guiIDPair uint16 = 1001 + iota
	guiIDBrowser
	guiIDCancel
	guiIDStart
	guiIDStop
	guiIDLogout
	guiIDMeasure
	guiIDSelftest
	guiIDTray
	guiIDForgetLocal
	guiIDConfirmForgetLocal
	guiIDCancelForgetLocal
	guiIDCheckCUDA
)

type guiOperation uint8

const (
	guiIdle guiOperation = iota
	guiPairing
	guiWorking
	guiLoggingOut
	guiMeasuring
	guiTesting
	guiForgettingLocal
	guiCheckingCUDA
)

type guiEvent struct {
	code, measurement                       string
	report                                  guiRunReport
	complete, success, preflight, uncertain bool
}

type guiWriter func([]byte) (int, error)

func (f guiWriter) Write(p []byte) (int, error) { return f(p) }

type guiState struct {
	api                               *guiWinAPI
	ctx                               context.Context
	window                            uintptr
	name, paired, code, note, metrics uintptr
	buttons                           map[uint16]uintptr
	events                            chan guiEvent
	done                              chan struct{}
	tray                              guiTrayState
	trayAPI                           *guiTrayAPI
	trayAttempted, trayMenu           bool
	trayProbeAt                       time.Time
	cudaStatus                        uintptr
	cudaVerified, cudaBlocked         bool
	checkCUDA                         func(context.Context) error
	runCUDA                           func(context.Context, io.Writer) error

	operation                                      guiOperation
	cancel                                         context.CancelFunc
	cancelled, closing, confirmLogout              bool
	confirmForgetLocal                             bool
	pairStatus, pairingCode, noteText, measureText string
	codeUntil                                      time.Time
	report                                         guiRunReport
}

func newGUIState(ctx context.Context, a *guiWinAPI) *guiState {
	return &guiState{
		api: a, ctx: ctx, buttons: make(map[uint16]uintptr), events: make(chan guiEvent, 8), done: make(chan struct{}),
		noteText:    "运行和配对都需您手动发起。关闭窗口不会自动重启节点。",
		measureText: "尚未测量。",
		checkCUDA:   guiCheckCUDA, runCUDA: guiRunCUDA,
	}
}

func (s *guiState) createControls() bool {
	ok := true
	add := func(id uint16, class, caption string, style uintptr, x, y, w, h int) uintptr {
		child := s.api.child(s.window, id, class, caption, style, x, y, w, h)
		ok = ok && child != 0
		return child
	}
	label := func(text string, x, y, w, h int) uintptr { return add(0, "STATIC", text, 0, x, y, w, h) }
	button := func(id uint16, text string, x, y, w int) {
		s.buttons[id] = add(id, "BUTTON", text, guiWSTabStop, x, y, w, 29)
	}

	if guiCUDAProfile {
		label("AetherHub Node  |  Windows x64 CUDA 内部测试版（非公开发布）", 21, 18, 650, 22)
	} else {
		label("AetherHub Node  |  Windows x64 基础版", 21, 18, 650, 22)
	}
	s.paired = label("", 21, 48, 650, 24)
	label("设备名称", 21, 82, 85, 22)
	s.name = add(0, "EDIT", "Windows Node", guiWSBorder|guiWSTabStop|0x80, 108, 78, 247, 25) // ES_AUTOHSCROLL
	if s.name != 0 {
		s.api.sendMessage.Call(s.name, 0x00C5, 80, 0) // EM_SETLIMITTEXT
	}
	button(guiIDPair, "开始配对", 370, 76, 125)
	button(guiIDCancel, "取消", 512, 76, 125)
	s.code = label("", 21, 119, 650, 23)
	label("请核对浏览器中的设备名称，只批准您自己发起的配对。", 21, 144, 650, 20)
	label(guiApprovalURL, 21, 173, 365, 22)
	button(guiIDBrowser, "打开官方批准页", 390, 166, 247)

	if guiCUDAProfile {
		s.cudaStatus = label("", 21, 213, 660, 23)
		button(guiIDCheckCUDA, "本机 CUDA 检查", 21, 243, 153)
		button(guiIDStart, "启动 GPU 工作者", 185, 243, 154)
		button(guiIDStop, "停止工作者", 350, 243, 125)
		button(guiIDLogout, "退出设备授权", 486, 243, 151)
	} else {
		label("运行支持固定 CPU 任务；LiveTalking / GPU 在此基础版不受支持。", 21, 213, 660, 23)
		button(guiIDStart, "开始运行", 21, 243, 125)
		button(guiIDStop, "停止运行", 161, 243, 125)
		button(guiIDLogout, "退出设备授权", 301, 243, 158)
		button(guiIDSelftest, "离线 CPU 自检", 475, 243, 162)
	}
	label("远程遥测不可用，不发送 CPU/RAM 遥测。下方测量仅在点击时运行，不保存历史。", 21, 290, 660, 24)
	label("CPU 为整机活动比例（0–100%）；内存为可用与总物理内存（MiB）。", 21, 315, 660, 24)
	button(guiIDMeasure, "本机测量 CPU / RAM", 21, 345, 220)
	s.metrics = label("", 254, 351, 410, 25)
	button(guiIDTray, "收至通知区域", 21, 389, 150)
	label("仅空闲时可收起，不执行后台任务。单击通知区图标返回，右键可退出。", 185, 394, 492, 40)
	button(guiIDForgetLocal, "仅清除本机配对凭据", 21, 439, 203)
	button(guiIDConfirmForgetLocal, "确认仅清除本机", 240, 439, 171)
	button(guiIDCancelForgetLocal, "取消本机清除", 427, 439, 152)
	s.note = label("", 21, 489, 659, 69)
	return ok
}

func (s *guiState) isIdle() bool {
	return s.operation == guiIdle && !s.closing && !s.confirmLogout && !s.confirmForgetLocal && !s.tray.hidden
}

func (s *guiState) readyToPairOrRun() bool {
	return !guiCUDAProfile || (s.cudaVerified && !s.cudaBlocked)
}

func (s *guiState) localForgetAvailable() bool {
	// An empty status is intentional: the local credential could not be read
	// or validated. Never enable this action when the profile is unpaired.
	return s.operation == guiIdle && !s.closing && !s.confirmLogout && !s.tray.hidden &&
		s.ctx.Err() == nil && s.pairingCode == "" && s.pairStatus != "unpaired"
}

func (s *guiState) canBeginLocalForget() bool {
	return s.localForgetAvailable() && !s.confirmForgetLocal
}

func (s *guiState) canConfirmLocalForget() bool {
	return s.localForgetAvailable() && s.confirmForgetLocal
}

func (s *guiState) canEnterTray() bool {
	return s.isIdle() && s.pairingCode == ""
}

func (s *guiState) render() {
	label := "配对状态：本机授权不可用。请在网页“我的节点”检查；不会自动替换授权。"
	switch s.pairStatus {
	case "unpaired":
		label = "配对状态：此 Windows 用户尚未配对。"
	case "paired":
		label = "配对状态：本机已有授权。是否仍有效以服务端为准。"
	}
	s.api.setText(s.paired, label)
	if s.pairingCode == "" {
		s.api.setText(s.code, "设备码：—")
	} else {
		s.api.setText(s.code, "临时设备码："+s.pairingCode+"  ·  即将过期，请勿分享")
	}
	s.api.setText(s.note, "状态："+s.noteText)
	s.api.setText(s.metrics, s.measureText)
	idle := s.isIdle()
	enabled := func(control uintptr, yes bool) {
		var value uintptr
		if yes {
			value = 1
		}
		s.api.enableWindow.Call(control, value)
	}
	ready := s.readyToPairOrRun()
	if guiCUDAProfile {
		message := "本机 CUDA 未验证。检查会短暂使用本机 GPU 和 Windows 语音；不联网。"
		switch {
		case s.cudaBlocked:
			message = "未能确认进程释放；本窗口已禁用进一步的 CUDA 操作。"
		case s.operation == guiCheckingCUDA:
			message = "正在检查固定依赖、CUDA 和本机语音；不联网。"
		case s.cudaVerified:
			message = "本机检查已通过；不代表已联网。工作器仅接受已授权的 LiveTalking 会话。"
		}
		s.api.setText(s.cudaStatus, message)
		enabled(s.buttons[guiIDCheckCUDA], idle && !s.cudaBlocked)
	}
	enabled(s.name, idle && ready && s.pairStatus == "unpaired")
	enabled(s.buttons[guiIDPair], idle && ready && s.pairStatus == "unpaired")
	enabled(s.buttons[guiIDBrowser], s.operation == guiPairing && !s.cancelled && !s.closing && s.pairingCode != "")
	enabled(s.buttons[guiIDCancel], s.confirmLogout || (!s.cancelled && !s.closing && (s.operation == guiPairing || s.operation == guiMeasuring || s.operation == guiCheckingCUDA)))
	enabled(s.buttons[guiIDStart], idle && ready && s.pairStatus == "paired")
	enabled(s.buttons[guiIDStop], s.operation == guiWorking && !s.cancelled && !s.closing)
	enabled(s.buttons[guiIDLogout], s.pairStatus == "paired" && (idle || s.confirmLogout))
	if !guiCUDAProfile {
		enabled(s.buttons[guiIDSelftest], idle)
	}
	enabled(s.buttons[guiIDMeasure], idle)
	enabled(s.buttons[guiIDTray], s.canEnterTray())
	enabled(s.buttons[guiIDForgetLocal], s.canBeginLocalForget())
	enabled(s.buttons[guiIDConfirmForgetLocal], s.canConfirmLocalForget())
	enabled(s.buttons[guiIDCancelForgetLocal], s.confirmForgetLocal)
	var showForgetActions uintptr
	if s.confirmForgetLocal {
		showForgetActions = 4 // SW_SHOWNOACTIVATE
	}
	s.api.showWindow.Call(s.buttons[guiIDConfirmForgetLocal], showForgetActions)
	s.api.showWindow.Call(s.buttons[guiIDCancelForgetLocal], showForgetActions)
	if s.confirmLogout {
		s.api.setText(s.buttons[guiIDLogout], "确认退出设备授权")
	} else {
		s.api.setText(s.buttons[guiIDLogout], "退出设备授权")
	}
}

func (s *guiState) refreshPaired() {
	value, err := guiLocalStatus()
	s.pairStatus = ""
	if err == nil && (value == "paired" || value == "unpaired") {
		s.pairStatus = value
	}
}

func (s *guiState) clearCode() {
	s.pairingCode = ""
	s.codeUntil = time.Time{}
}

func (s *guiState) emit(event guiEvent) {
	select {
	case s.events <- event:
	case <-s.done:
	}
}

func (s *guiState) start(op guiOperation, message string, work func(context.Context) guiEvent) {
	if !s.isIdle() {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.operation, s.cancel, s.cancelled, s.report = op, cancel, false, guiNoRunReport
	s.noteText = message
	s.render()
	go func() {
		event := work(ctx)
		event.complete = true
		// Deliver completion even if this operation was cancelled by the user;
		// the mailbox lifetime does not depend on the operation context.
		s.emit(event)
	}()
}

func (s *guiState) requestCancel() {
	if s.cancel == nil || s.cancelled {
		return
	}
	s.cancelled = true
	s.clearCode()
	s.cancel()
	switch s.operation {
	case guiWorking:
		s.noteText = "正在停止本机工作并等待服务端暂停回执。尚未确认远端已停止。"
	case guiPairing:
		s.noteText = "正在取消本机等待。若已在网页批准，请检查“我的节点”。"
	case guiLoggingOut:
		s.noteText = "正在取消等待。服务端撤销状态尚未确认。"
	case guiForgettingLocal:
		s.noteText = "等待本机凭据清除操作结束后关闭；未请求服务端撤销。"
	case guiMeasuring:
		s.noteText = "正在取消本机测量。"
	case guiTesting:
		s.noteText = "等待离线 CPU 自检结束后关闭。"
	case guiCheckingCUDA:
		s.noteText = "正在取消本机 CUDA 检查并等待进程退出。"
	}
	s.render()
}

func (s *guiState) command(id uint16) {
	if s.closing || s.tray.hidden || s.ctx.Err() != nil {
		return
	}
	// A distinct command is required to confirm; repeating the first button
	// (e.g. a double-click) cannot delete local credentials.
	switch id {
	case guiIDForgetLocal:
		if s.canBeginLocalForget() {
			s.confirmForgetLocal = true
			s.noteText = "只清除本机配对凭据，不撤销旧设备的服务端授权。请先在网页“我的节点”撤销旧设备，再确认；也可取消。"
			s.render()
			s.api.setFocus.Call(s.buttons[guiIDCancelForgetLocal])
		}
		return
	case guiIDConfirmForgetLocal:
		if s.canConfirmLocalForget() {
			s.confirmForgetLocal = false
			s.start(guiForgettingLocal, "正在清除本机配对凭据；未请求服务端撤销。", func(ctx context.Context) guiEvent {
				return guiEvent{success: guiForgetLocal(ctx) == nil}
			})
		}
		return
	case guiIDCancelForgetLocal:
		if s.confirmForgetLocal {
			s.confirmForgetLocal = false
			s.noteText = "已取消；没有清除本机凭据，也没有请求服务端撤销。"
			s.render()
			s.api.setFocus.Call(s.buttons[guiIDForgetLocal])
		}
		return
	}
	if s.confirmForgetLocal {
		return
	}
	switch id {
	case guiIDBrowser:
		if s.operation == guiPairing && !s.cancelled && s.pairingCode != "" && time.Now().Before(s.codeUntil) {
			if s.api.openApproval(s.window) {
				s.noteText = "已请求打开官方批准页。请核对设备名称并输入临时码；此处仍在等待确认。"
			} else {
				s.noteText = "未能打开浏览器。可手动输入上方的准确 HTTPS 地址；不要绕过浏览器警告。"
			}
			s.render()
		}
		return
	case guiIDStop:
		if s.operation == guiWorking {
			s.requestCancel()
		}
		return
	case guiIDCancel:
		if s.confirmLogout {
			s.confirmLogout = false
			s.noteText = "未发出退出请求。"
			s.render()
		} else if s.operation == guiPairing || s.operation == guiMeasuring || s.operation == guiCheckingCUDA {
			s.requestCancel()
		}
		return
	}
	if s.operation != guiIdle || (s.confirmLogout && id != guiIDLogout) {
		return
	}
	switch id {
	case guiIDPair:
		if !s.readyToPairOrRun() || s.pairStatus != "unpaired" || !guiAllowedApprovalURL(verificationURI) {
			return
		}
		name := strings.TrimSpace(s.api.text(s.name))
		if len(name) > 80 || !namePattern.MatchString(name) {
			s.noteText = "设备名称须以字母或数字开头，最多 40 个字符（80 字节），只允许字母、数字、空格、下划线、连字符和句点。"
			s.render()
			s.api.setFocus.Call(s.name)
			return
		}
		s.start(guiPairing, "正在向服务端申请临时设备码；可取消。", func(ctx context.Context) guiEvent {
			err := guiPair(ctx, name, func(code string) {
				if guiAllowedCode(code) && ctx.Err() == nil {
					s.emit(guiEvent{code: code})
				}
			})
			return guiEvent{success: err == nil}
		})
	case guiIDCheckCUDA:
		if !guiCUDAProfile || s.cudaBlocked {
			return
		}
		s.cudaVerified = false
		s.start(guiCheckingCUDA, "正在验证本机 CUDA / 语音；不配对、不启动联网工作器。", func(ctx context.Context) guiEvent {
			check, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			err := s.checkCUDA(check)
			return guiEvent{success: err == nil && check.Err() == nil, uncertain: errors.Is(err, errMediaUncertain)}
		})
	case guiIDStart:
		if !s.readyToPairOrRun() || s.pairStatus != "paired" {
			return
		}
		s.measureText = "尚未测量。"
		message := "正在启动固定 CPU 任务工作器；尚未收到运行确认。"
		if guiCUDAProfile {
			message = "正在重新验证本机 CUDA；尚未确认上线。检查失败不会改用 CPU。"
		}
		s.start(guiWorking, message, func(ctx context.Context) guiEvent {
			out := guiWriter(func(p []byte) (int, error) {
				if report := guiDecodeRunReport(p); report != guiNoRunReport {
					s.emit(guiEvent{report: report})
				}
				return len(p), nil
			})
			if guiCUDAProfile {
				err := s.runCUDA(ctx, out)
				return guiEvent{success: err == nil, uncertain: errors.Is(err, errMediaUncertain), preflight: errors.Is(err, errCUDAPreflight)}
			}
			return guiEvent{success: guiRun(ctx, false, out) == nil}
		})
	case guiIDLogout:
		if s.pairStatus != "paired" {
			return
		}
		if !s.confirmLogout {
			s.confirmLogout = true
			s.noteText = "再次点击确认将请求撤销设备授权。您也可以取消。未收到回执不等于已退出。"
			s.render()
			return
		}
		s.confirmLogout = false
		s.start(guiLoggingOut, "正在请求服务端撤销设备授权。", func(ctx context.Context) guiEvent {
			return guiEvent{success: guiLogout(ctx) == nil}
		})
	case guiIDMeasure:
		s.measureText = "正在测量……"
		s.start(guiMeasuring, "仅在本机进行一次 CPU / RAM 测量。", func(ctx context.Context) guiEvent {
			value, err := guiLocalMeasurements(ctx)
			text, valid := guiMeasurementText(value)
			return guiEvent{measurement: text, success: err == nil && valid}
		})
	case guiIDTray:
		s.enterTray()
	case guiIDSelftest:
		if guiCUDAProfile {
			return
		}
		s.start(guiTesting, "正在执行离线 CPU 自检；不访问网络，不使用 GPU。", func(context.Context) guiEvent {
			return guiEvent{success: selftest(io.Discard) == nil}
		})
	}
}

func (s *guiState) handle(event guiEvent) {
	if event.code != "" && s.operation == guiPairing && !s.cancelled && !s.closing && s.pairingCode == "" {
		s.pairingCode, s.codeUntil = event.code, time.Now().Add(5*time.Minute)
		s.noteText = "等待浏览器批准。您可以打开官方页面，核对名称后手动输入临时码；可取消。"
	}
	if event.report != guiNoRunReport && s.operation == guiWorking {
		s.report = event.report
		if event.report == guiCUDARunningReport && guiCUDAProfile && !s.cancelled {
			s.noteText = "GPU 工作者已确认上线；LiveTalking 会话状态请在网页查看。"
		}
		if event.report == guiRunningReport && !guiCUDAProfile && !s.cancelled {
			s.noteText = "正在运行：仅固定 CPU 任务；不使用 GPU、不发送 CPU/RAM 遥测。"
		}
	}
	if !event.complete {
		s.render()
		return
	}
	s.clearCode()
	closeUnconfirmed := false
	switch s.operation {
	case guiPairing:
		s.refreshPaired()
		if event.success && s.pairStatus == "paired" {
			s.noteText = "配对完成；尚未开始运行。"
		} else {
			s.noteText = "配对未确认（可能已取消或过期）。请检查网页“我的节点”，撤销任何非预期授权后再重试。"
		}
	case guiCheckingCUDA:
		s.cudaVerified = event.success && !s.cancelled && !event.uncertain
		s.cudaBlocked = event.uncertain
		switch {
		case s.cudaBlocked:
			closeUnconfirmed = true
			s.noteText = "未确认本机 CUDA 进程释放。请核对本机状态；未联系服务端。"
		case s.cudaVerified:
			s.noteText = "本机 CUDA 检查完成；未联系服务端。请按需单独配对及启动 GPU 工作者。"
		default:
			s.noteText = "本机 CUDA 检查未通过或已取消。请核对图形安装、驱动及兼容的本机中文语音；未联系服务端。"
		}
	case guiWorking:
		switch {
		case guiCUDAProfile && event.uncertain:
			s.cudaBlocked, s.cudaVerified, closeUnconfirmed = true, false, true
			s.noteText = "未确认本机 CUDA 进程释放；不能重启。请核对本机与网页“我的节点”。"
		case guiCUDAProfile && event.preflight:
			s.cudaVerified = false
			s.noteText = "启动前检查未通过或已取消；这次未向服务端启动工作器，也未改用 CPU。"
		case event.success && s.report == guiConfirmedPauseReport:
			s.noteText = "本机已停止，服务端已确认暂停。"
		case event.success && s.report == guiAccountPauseReport:
			s.noteText = "服务端通知账号已暂停；本机工作已停止。"
		default:
			closeUnconfirmed = true
			if guiCUDAProfile {
				s.cudaVerified = false
			}
			s.noteText = "本机工作已结束；未确认服务端暂停。请在网页“我的节点”检查状态。"
		}
	case guiLoggingOut:
		s.refreshPaired()
		if event.success && s.pairStatus == "unpaired" {
			s.noteText = "设备授权已退出，本机不再配对。"
		} else {
			closeUnconfirmed = true
			s.noteText = "设备退出未确认。请检查网页“我的节点”，不要假定授权已撤销。"
		}
	case guiForgettingLocal:
		s.refreshPaired()
		if event.success && s.pairStatus == "unpaired" {
			s.noteText = "已清除本机配对凭据；未撤销服务端旧设备，也未发起配对。如需重新绑定，请手动点击“开始配对”。"
		} else {
			s.noteText = "未确认本机配对凭据已清除；未请求服务端撤销。请检查网页“我的节点”和本机配对状态。"
		}
	case guiMeasuring:
		if event.success && !s.cancelled {
			s.measureText, s.noteText = event.measurement, "本机测量完成。结果未发送、未存储。"
		} else {
			s.measureText, s.noteText = "测量不可用或已取消。", "没有发送或存储任何测量值。"
		}
	case guiTesting:
		if event.success {
			s.noteText = "离线 CPU 自检通过：文本摘要与 PNG 检查正常。这不代表 GPU 可用。"
		} else {
			s.noteText = "离线 CPU 自检未通过。没有访问网络或使用 GPU。"
		}
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.operation, s.cancel, s.cancelled = guiIdle, nil, false
	if s.closing && closeUnconfirmed && s.ctx.Err() == nil {
		s.closing = false
		s.noteText += " 如需退出，请再次关闭窗口。"
	}
	if s.closing {
		s.destroy()
	} else {
		s.render()
	}
}

func (s *guiState) closeWindow() {
	if s.closing {
		return
	}
	if s.operation == guiIdle {
		s.destroy()
		return
	}
	s.closing = true
	s.requestCancel()
}

func (s *guiState) destroy() {
	s.tray.remove(s.notifyTray)
	if ok, _, _ := s.api.destroyWindow.Call(s.window); ok == 0 {
		// Return to Go cleanup rather than leaving an invisible message loop.
		s.api.postQuitMessage.Call(1)
	}
}

func (s *guiState) windowProc(hwnd, message, wp, lp uintptr) uintptr {
	if s.trayAPI != nil && message == s.trayAPI.taskbarCreated {
		s.restoreTray(true)
		return 0
	}
	switch message {
	case guiTrayMessage:
		s.trayClick(lp)
		return 0
	case guiWMCommand:
		id := uint16(wp)
		if wp>>16 == 0 && lp != 0 && s.buttons[id] == lp {
			s.command(id)
			return 0
		}
	case guiWMTimer:
		if wp == guiTimer {
			if s.pairingCode != "" && !time.Now().Before(s.codeUntil) {
				s.requestCancel()
			}
			for i := 0; i < 8; i++ {
				select {
				case event := <-s.events:
					s.handle(event)
				default:
					i = 8
				}
				if s.window == 0 {
					return 0
				}
			}
			if s.ctx.Err() != nil {
				s.closeWindow()
			} else {
				s.checkTray(time.Now())
			}
			return 0
		}
	case guiWMClose:
		s.closeWindow()
		return 0
	case guiWMDestroy:
		s.tray.remove(s.notifyTray)
		s.api.killTimer.Call(hwnd, guiTimer)
		s.window = 0
		s.api.postQuitMessage.Call(0)
		return 0
	}
	r, _, _ := s.api.defWindowProc.Call(hwnd, message, wp, lp)
	return r
}
