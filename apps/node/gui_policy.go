package main

import (
	"strconv"
	"strings"

	"aetherhub/node/internal/nodeendpoint"
)

const guiApprovalURL = nodeendpoint.VerificationURI
const guiCUDAOnlineLine = "Running: LiveTalking CUDA worker online; awaiting authorized work."

// Only this reviewed URL may reach the Windows shell; never accept a URL or
// arguments from the pairing response, the environment, or the command line.
func guiAllowedApprovalURL(value string) bool { return value == guiApprovalURL }

func guiAllowedCode(value string) bool { return len(value) == 11 && humanCode.MatchString(value) }

type guiRunReport uint8

const (
	guiNoRunReport guiRunReport = iota
	guiRunningReport
	guiCUDARunningReport
	guiAccountPauseReport
	guiConfirmedPauseReport
)

// A writer handed to the runtime must not forward raw output. A changed or
// split line is ignored, and no arbitrary text is retained or shown.
func guiDecodeRunReport(line []byte) guiRunReport {
	switch string(line) {
	case "Running: fixed CPU tasks only. No GPU or telemetry transmission.\n":
		return guiRunningReport
	case guiCUDAOnlineLine + "\n":
		return guiCUDARunningReport
	case "Paused by account; local worker stopped.\n":
		return guiAccountPauseReport
	case "Stopped locally and server pause confirmed.\n":
		return guiConfirmedPauseReport
	default:
		return guiNoRunReport
	}
}

func guiDecimal(s string, cap uint64) (uint64, bool) {
	if len(s) == 0 || len(s) > 13 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil && n <= cap
}

// Render only the three explicitly contracted, range-checked fields; malformed
// callback data cannot become native window text.
func guiMeasurementText(value string) (string, bool) {
	if len(value) > 128 {
		return "", false
	}
	lines := strings.Split(strings.TrimSuffix(value, "\n"), "\n")
	if len(lines) != 3 {
		return "", false
	}
	cpu := "不可用"
	if lines[0] != "CPU: unavailable" {
		s, ok := strings.CutPrefix(lines[0], "CPU: ")
		s, unit := strings.CutSuffix(s, "%")
		n, valid := guiDecimal(s, 100)
		if !ok || !unit || !valid {
			return "", false
		}
		cpu = strconv.FormatUint(n, 10) + "%"
	}
	if lines[1] == "RAM available: unavailable" && lines[2] == "RAM total: unavailable" {
		return "CPU：" + cpu + "；物理内存：不可用。", true
	}
	readRAM := func(line, prefix string) (uint64, bool) {
		s, ok := strings.CutPrefix(line, prefix)
		s, unit := strings.CutSuffix(s, " MiB")
		n, valid := guiDecimal(s, 1<<40)
		return n, ok && unit && valid
	}
	available, validAvailable := readRAM(lines[1], "RAM available: ")
	total, validTotal := readRAM(lines[2], "RAM total: ")
	if !validAvailable || !validTotal || total == 0 || available > total {
		return "", false
	}
	return "CPU：" + cpu + "；物理内存可用/总计：" + strconv.FormatUint(available, 10) + "/" + strconv.FormatUint(total, 10) + " MiB。", true
}
