package main

import "testing"

func TestGUIApprovalBoundaries(t *testing.T) {
	if !guiAllowedApprovalURL(verificationURI) || !guiAllowedCode("ABCD0-1234Z") {
		t.Fatal("reviewed approval contract drifted")
	}
	for _, bad := range []string{"http://43.142.18.248:18443/?node=pair", guiApprovalURL + "&code=ABCD0-1234Z", guiApprovalURL + "#x", "https://43.142.18.248@other.invalid:18443/?node=pair", " https://43.142.18.248:18443/?node=pair", guiApprovalURL + "\x00"} {
		if guiAllowedApprovalURL(bad) {
			t.Fatal("alternative approval URL accepted")
		}
	}
	for _, bad := range []string{"abcde-12345", "ABCDE-12345\n", "ndev_0123456789", "ＡBCDE-12345", "ABC\x00E-12345", "ABCDE-1234"} {
		if guiAllowedCode(bad) {
			t.Fatal("unexpected approval code accepted")
		}
	}
}

func TestGUIMeasurementBounds(t *testing.T) {
	for _, good := range []string{
		"CPU: 0%\nRAM available: 0 MiB\nRAM total: 1 MiB",
		"CPU: 100%\nRAM available: 1200 MiB\nRAM total: 16000 MiB\n",
		"CPU: unavailable\nRAM available: unavailable\nRAM total: unavailable",
	} {
		if got, ok := guiMeasurementText(good); !ok || got == "" {
			t.Fatal("valid local measurement rejected")
		}
	}
	for _, bad := range []string{
		"CPU: 101%\nRAM available: 0 MiB\nRAM total: 1 MiB",
		"CPU: 01%\nRAM available: 0 MiB\nRAM total: 1 MiB",
		"CPU: 25%\nRAM available: 100 MiB\nRAM total: 20 MiB",
		"CPU: 25%\nRAM available: 0 MiB\nRAM total: 0 MiB",
		"CPU: 25%\nRAM available: unavailable\nRAM total: 1024 MiB",
		"CPU: 25%\nRAM available: 0 MiB\nRAM total: 1099511627777 MiB",
		"CPU: 25%\nRAM available: 0 MiB\nRAM total: 1 MiB\nextra text",
	} {
		if got, ok := guiMeasurementText(bad); ok || got != "" {
			t.Fatal("unexpected local measurement accepted")
		}
	}
}

func TestGUIRunOutputAllowlist(t *testing.T) {
	for line, want := range map[string]guiRunReport{
		"Running: fixed CPU tasks only. No GPU or telemetry transmission.\n": guiRunningReport,
		"Paused by account; local worker stopped.\n":                         guiAccountPauseReport,
		"Stopped locally and server pause confirmed.\n":                      guiConfirmedPauseReport,
		"Stopped locally and server pause confirmed.\nadditional text":       guiNoRunReport,
		"Paused by account; local worker stopped.":                           guiNoRunReport,
		"unexpected": guiNoRunReport,
	} {
		if guiDecodeRunReport([]byte(line)) != want {
			t.Fatal("runtime report allowlist mismatch")
		}
	}
}
