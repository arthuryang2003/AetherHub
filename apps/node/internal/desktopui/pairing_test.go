package desktopui

import (
	"math"
	"testing"
	"time"
)

var testTime = time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)

func testPairing() Pairing {
	return Pairing{DeviceName: "北辰演示电脑", Code: "KMPQR-7X4WZ", ExpiresAt: testTime.Add(272 * time.Second)}
}

func TestPairingDeadlineAndActions(t *testing.T) {
	p := testPairing()
	v := p.view(testTime)
	if v.timer != "剩余 04:32" || math.Abs(v.fraction-272.0/300) > 0.0001 || v.urgent {
		t.Fatalf("initial view %+v", v)
	}
	threshold := p.ExpiresAt.Add(-time.Minute)
	if p.view(threshold.Add(-time.Nanosecond)).urgent || !p.view(threshold).urgent {
		t.Fatal("60-second threshold")
	}
	last := p.ExpiresAt.Add(-time.Nanosecond)
	if p.view(last).timer != "剩余 00:01" || p.action(last, true) != (Action{Kind: CopyAndOpen, Code: p.Code}) {
		t.Fatal("last fraction of a second must round up")
	}
	v = p.view(p.ExpiresAt)
	if !v.stale || v.fraction != 0 || p.action(p.ExpiresAt, true) != (Action{Kind: RequestNew}) ||
		p.action(p.ExpiresAt, false) != (Action{Kind: Back}) {
		t.Fatalf("expired view %+v", v)
	}

	p.IssuedAt = testTime.Add(-20 * time.Second)
	p.ExpiresAt = testTime.Add(100 * time.Second)
	p.LocalDeadline = testTime.Add(60 * time.Second)
	v = p.view(testTime)
	if v.timer != "剩余 01:00" || v.fraction != 0.5 || p.action(p.LocalDeadline, true).Kind != RequestNew {
		t.Fatalf("explicit issuance and local deadline %+v", v)
	}
	p.Code = "bad"
	if v := p.view(testTime); v.code != "—" || v.main == CopyAndOpen || v.timer != "暂无有效配对码" {
		t.Fatalf("invalid code %+v", v)
	}
}

func TestPendingAndNetworkActions(t *testing.T) {
	p := testPairing()
	for _, phase := range []Phase{Cancelling, Requesting, Retrying} {
		p.Phase = phase
		if p.action(testTime, true).Kind != NoAction || p.action(testTime, false).Kind != NoAction {
			t.Fatalf("phase %d permits duplicate actions", phase)
		}
	}
	p.Phase = NetworkError
	if p.action(testTime, true).Kind != NoAction || p.action(testTime, false).Kind != Cancel {
		t.Fatal("unconfirmed outcome must not be retried automatically")
	}
	p.CanRetry = true
	if action := p.action(testTime, true); action != (Action{Kind: Retry}) {
		t.Fatalf("retry action %+v", action)
	}
}

func TestDIPLayout(t *testing.T) {
	for _, dpi := range []int32{96, 120, 144, 192} {
		w, h := scale(baseWidth, dpi), scale(baseHeight, dpi)
		l := measure(w, h, dpi)
		if l.header.height() != scale(44, dpi) || l.primary.height()-2*scale(5, dpi) < scale(48, dpi)-1 ||
			l.maxScroll() != 0 || l.codeSize != 36 || l.warning.bottom > h || l.warning.top < l.secondary.bottom {
			t.Fatalf("DPI %d layout %+v", dpi, l)
		}
	}
	compact := measure(630, 696, 144)
	if compact.maxScroll() != 0 || compact.warning.top < compact.secondary.bottom {
		t.Fatalf("1366×768 / 150%% compact layout %+v", compact)
	}
	narrow := measure(435, 518, 144)
	if narrow.maxScroll() == 0 || narrow.codeSize >= 36 || narrow.secondary.bottom > 518 {
		t.Fatalf("short/narrow layout %+v", narrow)
	}
}
