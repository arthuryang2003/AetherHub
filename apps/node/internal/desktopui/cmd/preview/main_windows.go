package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"aetherhub/node/internal/desktopui"
)

func sample(now time.Time, code string, remaining time.Duration) desktopui.Pairing {
	return desktopui.Pairing{
		DeviceName: "北辰演示电脑", Code: code, ExpiresAt: now.Add(remaining),
	}
}

func main() {
	state := flag.String("state", "waiting", "waiting, urgent, expired, error, unconfirmed, cancelling")
	exitAfter := flag.Duration("exit-after", 0, "close the sample after this duration (optional)")
	flag.Parse()
	now := time.Now()
	initial := sample(now, "KMPQR-7X4WZ", 4*time.Minute+32*time.Second)
	switch *state {
	case "waiting":
	case "urgent":
		initial.ExpiresAt = now.Add(52 * time.Second)
	case "expired":
		initial.ExpiresAt = now.Add(-time.Second)
	case "error":
		initial.Phase, initial.CanRetry = desktopui.NetworkError, true
	case "unconfirmed":
		initial.Phase = desktopui.NetworkError
	case "cancelling":
		initial.Phase = desktopui.Cancelling
	default:
		fmt.Fprintln(os.Stderr, "未知演示状态", *state)
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if *exitAfter > 0 {
		timer := time.AfterFunc(*exitAfter, cancel)
		defer timer.Stop()
	}
	updates := make(chan desktopui.Pairing, 1)
	err := desktopui.Run(ctx, desktopui.Options{
		Initial: initial, Updates: updates,
		OnAction: func(action desktopui.Action) {
			switch action.Kind {
			case desktopui.CopyAndOpen:
				fmt.Println("演示：已收到复制并打开操作")
			case desktopui.Cancel:
				fmt.Println("演示：已收到取消操作")
				time.AfterFunc(650*time.Millisecond, cancel)
			case desktopui.Back:
				cancel()
			case desktopui.RequestNew, desktopui.Retry:
				fmt.Println("演示：已收到重新申请或重试操作")
				time.AfterFunc(650*time.Millisecond, func() {
					select {
					case updates <- sample(time.Now(), "VMN47-TX5PK", desktopui.DeviceCodeLifetime):
					case <-ctx.Done():
					}
				})
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
