//go:build windows && amd64 && aetherhub_setup_gui

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	uiIDPath uint16 = 101 + iota
	uiIDSize
	uiIDHash
	uiIDTrust
	uiIDTerms
	uiIDAccept
	uiIDKeep
	uiIDInstall
	uiIDUpdate
	uiIDRollback
	uiIDUninstall
	uiIDEnable
	uiIDDisable
	uiIDResult
)

type uiControl struct {
	id                  uint16
	class, title        string
	style               uintptr
	x, y, width, height int
}

type uiResult struct {
	action   uiAction
	err      error
	login    uiLoginState
	loginErr error
}

type uiSetup struct {
	win        *uiWin
	window     uintptr
	controls   [uiIDResult + 1]uintptr
	backend    uiBackend
	results    chan uiResult
	review     *setupBundleReview
	login      uiLoginState
	loginLabel uintptr
	busy       bool
	mutating   bool
	confirming bool
}

func uiDisplayTerms(s string) string {
	// Windows multiline Edit uses CRLF. Only display line separators change;
	// the review digest and accepted command refer to the exact source bytes.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

func (s *uiSetup) createControls() bool {
	const edit = uiWSBorder | uiWSTabStop | uiESAutoHScroll
	const check = uiWSTabStop | uiBSAutoCheck | uiBSMultiline
	const multi = uiWSBorder | uiWSTabStop | uiWSVScroll | uiESMultiLine | uiESReadOnly
	const button = uiWSTabStop
	list := []uiControl{
		{0, "STATIC", "Windows x64 · 当前用户 · CPU 基础版 · 离线安装，不启动节点", 0, 16, 12, 640, 24},
	}
	if s.review == nil {
		list = append(list,
			uiControl{0, "STATIC", "粘贴或输入选中的本地 .exe 文件绝对路径。校验值须来自独立可信的发布渠道。", 0, 16, 42, 642, 25},
			uiControl{0, "STATIC", "本地程序 (&P)", 0, 16, 76, 126, 22},
			uiControl{uiIDPath, "EDIT", "", edit, 149, 72, 500, 25},
			uiControl{0, "STATIC", "发布字节数 (&B)", 0, 16, 110, 126, 22},
			uiControl{uiIDSize, "EDIT", "", edit, 149, 106, 222, 25},
			uiControl{0, "STATIC", "发布 SHA-256 (&H)", 0, 16, 144, 128, 22},
			uiControl{uiIDHash, "EDIT", "", edit, 149, 140, 500, 25},
			uiControl{uiIDTrust, "BUTTON", "我已从独立可信的发布证据核对字节数和 SHA-256；不是从所选文件生成的。", check, 16, 173, 642, 27},
		)
	} else {
		list = append(list,
			uiControl{0, "STATIC", fmt.Sprintf("内嵌版本：%s · 条款版本：%s · 程序字节数：%d", s.review.Version, s.review.TermsVersion, s.review.PayloadSize), 0, 16, 37, 642, 22},
			uiControl{0, "STATIC", "程序 SHA-256：" + s.review.PayloadSHA256, 0, 16, 56, 642, 20},
			uiControl{0, "STATIC", "条款 SHA-256：" + s.review.TermsSHA256, 0, 16, 75, 642, 20},
			uiControl{0, "STATIC", "离线条款（可滚动）(&T)", 0, 16, 94, 642, 19},
			uiControl{uiIDTerms, "EDIT", uiDisplayTerms(s.review.Terms), multi, 16, 114, 635, 62},
			uiControl{uiIDAccept, "BUTTON", "我已阅读并同意上述离线条款（下载许可不等于本地同意）。", check, 16, 177, 642, 25},
		)
	}
	list = append(list,
		uiControl{uiIDInstall, "BUTTON", "安装 (&I)", button, 16, 207, 126, 32},
		uiControl{uiIDUpdate, "BUTTON", "更新 (&U)", button, 152, 207, 126, 32},
		uiControl{uiIDRollback, "BUTTON", "回滚 (&R)", button, 288, 207, 126, 32},
		uiControl{0, "STATIC", "回滚须打开目标旧版安装器。", 0, 428, 216, 214, 21},
		uiControl{0, "STATIC", "卸载只移除已验证程序及其登录启动项，不清除账户数据。", 0, 16, 250, 642, 21},
		uiControl{uiIDKeep, "BUTTON", "保留本机配对凭据、账户数据及远程节点记录。", check, 16, 273, 480, 29},
		uiControl{uiIDUninstall, "BUTTON", "卸载 (&X)", button, 513, 269, 135, 32},
		uiControl{0, "STATIC", "登录时打开：（单独可选，仅打开空闲窗口，不自动计算）", 0, 16, 314, 642, 21},
		uiControl{uiIDEnable, "BUTTON", "启用登录时打开", button, 16, 340, 145, 29},
		uiControl{uiIDDisable, "BUTTON", "关闭登录时打开", button, 172, 340, 145, 29},
		uiControl{0, "STATIC", "状态", 0, 16, 381, 642, 18},
		uiControl{uiIDResult, "EDIT", "", multi, 16, 400, 635, 66},
	)
	for _, c := range list {
		h := s.win.child(s.window, c.id, c.class, c.title, c.style, c.x, c.y, c.width, c.height)
		if h == 0 {
			return false
		}
		s.controls[c.id] = h
	}
	s.loginLabel = s.win.child(s.window, 0, "STATIC", "正在读取状态…", 0, 330, 345, 319, 29)
	if s.loginLabel == 0 {
		return false
	}
	if s.review != nil {
		return s.win.matchesText(s.controls[uiIDTerms], uiDisplayTerms(s.review.Terms))
	}
	for id, n := range map[uint16]uintptr{uiIDPath: uiPathLimit, uiIDSize: 32, uiIDHash: 128} {
		s.win.send.Call(s.controls[id], uiEMLimitText, n, 0)
	}
	return true
}

// This read-only probe exposes enable only for an existing verified install.
// An already configured exact entry can still be disabled after out-of-band
// removal; the mutation helper acquires the lifecycle lock to recheck state.
func uiProbeLogin(b uiBackend) (uiLoginState, error) {
	base, err := b.base()
	if err != nil {
		return uiLoginState{}, err
	}
	on, err := b.status(base)
	if err != nil {
		return uiLoginState{}, err
	}
	if on {
		return uiLoginState{known: true, enabled: true}, nil
	}
	if _, err := volume(base, true); err != nil {
		return uiLoginState{}, err
	}
	dir := filepath.Join(base, "AetherHub", "NodeBaseApp")
	release, err := holdDir(dir)
	if err != nil {
		return uiLoginState{}, errLoginUnverified
	}
	defer release()
	if _, err := owned(filepath.Join(dir, exeName)); err != nil {
		return uiLoginState{}, errLoginUnverified
	}
	return uiLoginState{known: true}, nil
}

func (s *uiSetup) enable(id uint16, value bool) {
	if h := s.controls[id]; h != 0 {
		var on uintptr
		if value {
			on = 1
		}
		s.win.enable.Call(h, on)
	}
}

func (s *uiSetup) renderControls() {
	for _, id := range []uint16{uiIDPath, uiIDSize, uiIDHash, uiIDTrust, uiIDAccept, uiIDKeep, uiIDInstall, uiIDUpdate, uiIDRollback, uiIDUninstall} {
		s.enable(id, !s.busy)
	}
	s.enable(uiIDEnable, !s.busy && s.login.known && !s.login.enabled)
	s.enable(uiIDDisable, !s.busy && s.login.known && s.login.enabled)
}

func (s *uiSetup) showStatus(text string) {
	s.win.showText(s.controls[uiIDResult], uiDisplayTerms(text))
}

func (s *uiSetup) checked(id uint16) bool {
	if h := s.controls[id]; h != 0 {
		r, _, _ := s.win.send.Call(h, uiBMGetCheck, 0, 0)
		return r == 1
	}
	return false
}

func (s *uiSetup) clearCheck(id uint16) {
	if h := s.controls[id]; h != 0 {
		s.win.send.Call(h, uiBMSetCheck, 0, 0)
	}
}

func (s *uiSetup) startProbe() {
	s.busy = true
	s.renderControls()
	s.showStatus("正在读取本用户的安装和登录启动状态。未进行更改。")
	b, out := s.backend, s.results
	go func() {
		login, err := uiProbeLogin(b)
		out <- uiResult{login: login, loginErr: err}
	}()
}

func uiActionForControl(id uint16) uiAction {
	switch id {
	case uiIDInstall:
		return uiInstall
	case uiIDUpdate:
		return uiUpdate
	case uiIDRollback:
		return uiRollback
	case uiIDUninstall:
		return uiUninstall
	case uiIDEnable:
		return uiEnableLogin
	case uiIDDisable:
		return uiDisableLogin
	}
	return 0
}

func (s *uiSetup) startAction(action uiAction) {
	if s.busy || s.confirming || action == 0 {
		return
	}
	var in uiInput
	switch action {
	case uiInstall, uiUpdate, uiRollback:
		if s.review == nil {
			in.path = s.win.text(s.controls[uiIDPath], uiPathLimit)
			in.size = s.win.text(s.controls[uiIDSize], 32)
			in.hash = s.win.text(s.controls[uiIDHash], 128)
			in.trusted = s.checked(uiIDTrust)
		} else {
			in.termsAccepted = s.checked(uiIDAccept)
		}
	case uiUninstall:
		in.keep = s.checked(uiIDKeep)
	}
	p, err := uiPrepare(action, in, s.login, s.review)
	if err != nil {
		s.showStatus(err.Error()) // fixed validation copy, never a backend path
		return
	}
	s.confirming = true
	yes := s.win.confirm(s.window, p)
	s.confirming = false
	s.clearCheck(uiIDTrust)
	s.clearCheck(uiIDAccept)
	s.clearCheck(uiIDKeep)
	if !yes {
		s.showStatus("已取消。未进行更改。")
		return
	}

	s.busy, s.mutating = true, true
	s.showStatus("正在执行已确认的操作。请勿强制结束安装程序。")
	s.renderControls()
	b, out := s.backend, s.results
	go func() {
		_, err := uiExecute(b, p, true)
		login, loginErr := uiProbeLogin(b)
		out <- uiResult{action: p.action, err: err, login: login, loginErr: loginErr}
	}()
}

func uiResultText(r uiResult) string {
	if r.err != nil {
		if errors.Is(r.err, errLoginForeign) {
			return "已有不匹配的登录启动项，安装程序不会覆盖或删除它。"
		}
		if errors.Is(r.err, errBinaryRetainedStartupOff) {
			return "登录启动项已关闭，但程序尚未移除。请关闭节点后再卸载；账户数据未清除。"
		}
		switch r.action {
		case uiEnableLogin, uiDisableLogin:
			return "未能确认登录启动设置已更改。请先关闭节点，检查 Windows 启动应用设置。"
		case uiUninstall:
			return "卸载未完成。程序可能仍存在；如有原启动项，可能已先移除。请关闭节点并检查当前状态后重试。账户数据未清除。"
		default:
			return "安装操作未完成。请以普通用户运行，关闭节点，确认本地文件与独立发布证据一致，并检查安装位置。"
		}
	}
	switch r.action {
	case uiInstall, uiUpdate, uiRollback:
		return "已验证并写入本用户基础版。安装程序未启动节点，也未更改登录启动设置。"
	case uiUninstall:
		return "已卸载程序及其登录启动项（如有）。本机配对凭据、账户数据与远程节点记录保留。"
	case uiEnableLogin:
		return "已配置登录时打开；仍受 Windows 启动设置约束。本次未启动节点。"
	case uiDisableLogin:
		return "已移除本安装程序配置的登录启动项。运行中的节点不受此设置影响。"
	default:
		return "请选择操作。安装程序不会自动启动节点或计算。"
	}
}

func (s *uiSetup) drainResult() {
	select {
	case r := <-s.results:
		s.busy, s.mutating, s.login = false, false, r.login
		label := "未配置登录时打开"
		switch {
		case errors.Is(r.loginErr, errLoginForeign):
			label = "有不匹配的启动项；不更改"
		case errors.Is(r.loginErr, errLoginUnverified):
			label = "未找到已验证的安装"
		case !r.login.known:
			label = "Windows 登录启动设置不可用"
		case r.login.enabled:
			label = "已配置登录时打开（受 Windows 启动设置约束）"
		}
		s.win.showText(s.loginLabel, label)
		s.showStatus(uiResultText(r))
		s.renderControls()
	default:
	}
}

func (s *uiSetup) windowProc(h uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case uiWMCommand:
		id, code := uint16(wParam), uint16(wParam>>16)
		if int(id) < len(s.controls) && lParam != 0 && lParam == s.controls[id] {
			if code == uiENChange && (id == uiIDPath || id == uiIDSize || id == uiIDHash) {
				s.clearCheck(uiIDTrust)
			} else if code == 0 { // BN_CLICKED
				s.startAction(uiActionForControl(id))
			}
		}
		return 0
	case uiWMTimer:
		if wParam == uiTimer {
			s.drainResult()
			return 0
		}
	case uiWMClose:
		if s.mutating || s.confirming {
			if s.mutating {
				s.showStatus("已确认的操作正在执行。窗口保持响应；操作完成后可关闭。")
			}
			return 0
		}
		s.win.destroy.Call(h)
		return 0
	case uiWMDestroy:
		s.win.killTimer.Call(h, uiTimer)
		s.window = 0
		s.win.postQuit.Call(0)
		return 0
	}
	r, _, _ := s.win.defWindow.Call(h, uintptr(msg), wParam, lParam)
	return r
}
