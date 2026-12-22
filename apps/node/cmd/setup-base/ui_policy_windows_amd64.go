//go:build windows && amd64 && aetherhub_setup_gui

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

const uiPathLimit = 1024 // UTF-16 code units in the Win32 edit control.

type uiAction uint8

const (
	uiInstall uiAction = iota + 1
	uiUpdate
	uiRollback
	uiUninstall
	uiEnableLogin
	uiDisableLogin
)

type uiInput struct {
	path, size, hash             string
	trusted, keep, termsAccepted bool
}

type uiPlan struct {
	action           uiAction
	cmd              command
	bundledOperation string
	title, question  string
}

type uiBackend struct {
	base   func() (string, error)
	apply  func(string, command) (string, error)
	status func(string) (bool, error)
	login  func(string, bool) error
	bundle func(string, bool) (command, error)
}

type uiLoginState struct {
	known, enabled bool
}

func uiPrepare(action uiAction, in uiInput, login uiLoginState, review *setupBundleReview) (uiPlan, error) {
	p := uiPlan{action: action}
	switch action {
	case uiInstall, uiUpdate, uiRollback:
		op := "install"
		p.title = "安装基础版"
		if action == uiUpdate {
			op, p.title = "update", "更新基础版"
		} else if action == uiRollback {
			op, p.title = "rollback", "回滚基础版"
		}
		if review != nil {
			if !in.termsAccepted {
				return uiPlan{}, errors.New("请在本窗口阅读准确的离线条款，并勾选本地同意。下载时的同意不会用于安装。")
			}
			p.bundledOperation = op
			p.question = fmt.Sprintf("确认%s？\n\n内嵌 Windows x64 CPU 基础版：%s\n程序字节数：%d\n程序 SHA-256：%s\n条款 SHA-256：%s\n\n请先关闭节点窗口。安装程序不会启动节点。", p.title, review.Version, review.PayloadSize, review.PayloadSHA256, review.TermsSHA256)
			if action == uiRollback {
				p.question += "\n回滚使用此安装程序内嵌的版本；请确认它是你的目标旧版本。"
			}
			return p, nil
		}
		if !in.trusted {
			return uiPlan{}, errors.New("请从独立可信的发布渠道核对字节数和 SHA-256，然后勾选确认。不要从选中的文件生成校验值。")
		}
		path := in.path
		// Support Explorer's “Copy as path” without resolving or opening anything.
		if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
			path = path[1 : len(path)-1]
		}
		if _, _, err := localPath(path); err != nil || !strings.EqualFold(filepath.Ext(path), ".exe") ||
			strings.ContainsAny(path, `<>"|?*`) || strings.IndexFunc(path, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return uiPlan{}, errors.New("请输入本地驱动器中的绝对 .exe 路径，例如 C:\\Downloads\\AetherHubNode.exe。")
		}
		size := strings.TrimSpace(in.size)
		if size == "" || strings.IndexFunc(size, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return uiPlan{}, errors.New("请输入发布证据所列的字节数（十进制数字）。")
		}
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || !validSize(n) {
			return uiPlan{}, errors.New("文件字节数超出基础版安装范围。")
		}
		hash := strings.TrimSpace(in.hash)
		p.cmd, err = parse([]string{op, "--package=" + path, "--size=" + size, "--sha256=" + hash})
		if err != nil {
			return uiPlan{}, errors.New("请输入发布证据所列的 SHA-256（64 个十六进制字符）。")
		}
		p.question = fmt.Sprintf("确认%s？\n\n本地安装包：%s\n发布字节数：%d\n发布 SHA-256：%x\n\n请先关闭节点窗口。安装程序不会启动节点。", p.title, path, n, p.cmd.pin.hash)
		if action == uiRollback {
			p.question += "\n仅能使用已独立核对的旧版安装包；请确认它是你的目标版本。"
		}
	case uiUninstall:
		if !in.keep {
			return uiPlan{}, errors.New("卸载前请确认：保留本机配对凭据、账户数据及远程节点记录。")
		}
		var err error
		p.cmd, err = parse([]string{"uninstall", "--keep-account-data"})
		if err != nil {
			return uiPlan{}, err
		}
		p.title = "卸载基础版"
		p.question = "确认卸载基础版？\n\n移除本用户已验证的节点程序及其登录启动项（如已配置）。保留本机配对凭据、账户数据及远程节点记录。\n请先关闭节点窗口。"
	case uiEnableLogin, uiDisableLogin:
		if !login.known || login.enabled == (action == uiEnableLogin) {
			return uiPlan{}, errors.New("没有可变更的已验证安装登录启动状态。请完成安装或重新打开安装程序。")
		}
		if action == uiEnableLogin {
			p.title = "启用登录时打开"
			p.question = "确认启用？\n\n以后登录当前 Windows 用户时，将由 Windows 打开 AetherHub Node 窗口（空闲）。这不会立即打开节点，也不会自动启动计算。"
		} else {
			p.title = "关闭登录时打开"
			p.question = "确认关闭？\n\n以后登录当前 Windows 用户时，不再通过此设置打开 AetherHub Node 窗口。不会关闭当前运行的节点。"
		}
	default:
		return uiPlan{}, errors.New("不支持的操作。")
	}
	return p, nil
}

// Only a confirmed, validated plan reaches a mutating backend. The GUI calls
// this on a worker; declining a plan does not even resolve the target folder.
func uiExecute(b uiBackend, p uiPlan, confirmed bool) (string, error) {
	if !confirmed || p.title == "" || p.question == "" {
		return "", nil
	}
	base, err := b.base()
	if err != nil {
		return "", err
	}
	switch p.action {
	case uiInstall, uiUpdate, uiRollback, uiUninstall:
		if p.bundledOperation != "" {
			c, err := b.bundle(p.bundledOperation, true)
			if err != nil {
				return "", err
			}
			return b.apply(base, c)
		}
		return b.apply(base, p.cmd)
	case uiEnableLogin, uiDisableLogin:
		on := p.action == uiEnableLogin
		current, err := b.status(base)
		if err != nil {
			return "", err
		}
		if current == on {
			return "", errors.New("登录启动设置已改变；请查看当前状态后重新确认。")
		}
		return "", b.login(base, on)
	default:
		return "", errors.New("不支持的操作。")
	}
}
