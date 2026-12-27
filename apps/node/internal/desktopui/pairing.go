// Package desktopui presents the Windows device authorization step.
package desktopui

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const DeviceCodeLifetime = 5 * time.Minute // contracts/nodes.md

type Phase uint8

const (
	Waiting Phase = iota
	Cancelling
	Requesting
	NetworkError
	Retrying
)

type ActionKind uint8

const (
	NoAction ActionKind = iota
	CopyAndOpen
	Cancel
	RequestNew
	Retry
	Back
)

type Action struct {
	Kind ActionKind
	Code string // Only set for CopyAndOpen.
}

// Pairing contains display data from the already validated device/start flow.
// A zero IssuedAt uses ExpiresAt minus the lifetime in the current contract.
// LocalDeadline can shorten action eligibility to match the polling deadline.
type Pairing struct {
	DeviceName    string
	Code          string
	IssuedAt      time.Time
	ExpiresAt     time.Time
	LocalDeadline time.Time
	Phase         Phase
	CanRetry      bool // Host confirmed that retrying the failed operation is safe.
}

type presentation struct {
	title, instruction, device, code, timer, announcement string
	primary, secondary                                    string
	main, other                                           ActionKind
	fraction                                              float64
	urgent, stale                                         bool
}

var codePattern = regexp.MustCompile(`^[A-Z0-9]{5}-[A-Z0-9]{5}$`)

func (p Pairing) view(now time.Time) presentation {
	start := p.IssuedAt
	if start.IsZero() {
		start = p.ExpiresAt.Add(-DeviceCodeLifetime)
	}
	deadline := p.ExpiresAt
	if !p.LocalDeadline.IsZero() && p.LocalDeadline.Before(deadline) {
		deadline = p.LocalDeadline
	}
	valid := !p.ExpiresAt.IsZero() && p.ExpiresAt.After(start) && deadline.After(start) && codePattern.MatchString(p.Code)
	left := min(deadline.Sub(now), deadline.Sub(start))
	v := presentation{
		title: "在网页中确认这台设备", instruction: "在网页输入配对码，核对设备名称。",
		device: cleanName(p.DeviceName), code: p.Code, primary: "复制配对码并打开网页", secondary: "取消配对",
		main: CopyAndOpen, other: Cancel, announcement: "等待网页授权",
	}
	if !valid {
		v.code = "—"
	}
	if valid && left > 0 {
		v.fraction = float64(left) / float64(p.ExpiresAt.Sub(start))
		seconds := int64((left-1)/time.Second) + 1
		v.timer = fmt.Sprintf("剩余 %02d:%02d", seconds/60, seconds%60)
		v.urgent = left <= time.Minute
		if v.urgent {
			v.announcement = "配对码有效期不足一分钟"
		}
	} else {
		v.stale, v.timer = true, "已失效"
	}

	switch p.Phase {
	case Waiting:
		if v.stale {
			v.title, v.instruction = "配对码已过期", "请重新获取配对码，再到网页授权。"
			v.primary, v.secondary = "获取新配对码", "返回"
			v.main, v.other, v.announcement = RequestNew, Back, "配对码已过期"
			if !valid {
				v.title, v.timer = "配对码不可用", "暂无有效配对码"
				v.announcement = v.title
			}
		}
	case Cancelling:
		v.title, v.instruction = "正在取消配对", "正在确认取消结果，请稍候。"
		v.primary, v.secondary = "正在取消…", "取消配对"
		v.main, v.other, v.announcement = NoAction, NoAction, v.title
	case Requesting:
		v.title, v.instruction = "正在获取配对码", "获取成功后会显示新的配对码。"
		v.code, v.timer, v.fraction, v.urgent, v.stale = "—", "正在申请", 0, false, true
		v.primary, v.secondary = "正在获取…", "取消配对"
		v.main, v.other, v.announcement = NoAction, NoAction, v.title
	case Retrying:
		v.title, v.instruction = "正在重试", "正在重新确认配对状态，请稍候。"
		v.primary, v.main, v.other, v.announcement = "正在重试…", NoAction, NoAction, v.title
	case NetworkError:
		v.title, v.instruction = "无法确认配对状态", "请检查网络连接，然后重试。"
		v.primary, v.secondary, v.main = "重试", "取消配对", Retry
		if !p.CanRetry {
			v.instruction = "请先到设备中心核对设备是否已授权。"
			v.primary, v.main = "等待确认", NoAction
		}
		v.announcement = v.title
	default:
		v.title, v.instruction, v.announcement = "暂时无法配对", "请返回后再试。", "暂时无法配对"
		v.primary, v.main = "暂不可用", NoAction
	}
	return v
}

func cleanName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name))
	if name == "" {
		return "设备名称未提供"
	}
	return "设备 · " + name
}

func (p Pairing) action(now time.Time, primary bool) Action {
	v := p.view(now)
	if !primary {
		return Action{Kind: v.other}
	}
	if v.main == CopyAndOpen {
		return Action{Kind: CopyAndOpen, Code: v.code}
	}
	return Action{Kind: v.main}
}
