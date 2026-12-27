//go:build linux

package winprobe

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
)

var (
	xActiveWinRe = regexp.MustCompile(`0x[0-9a-fA-F]+`)
	xIntFieldRe  = regexp.MustCompile(`:\s*(-?\d+)`)
)

func probeForegroundOS() ActiveWindow {
	// Wayland compositors intentionally disallow arbitrary window absolute positioning.
	if os.Getenv("WAYLAND_DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") {
		return ActiveWindow{
			Supported:    false,
			PlatformNote: "wayland-compositor-managed",
		}
	}
	if os.Getenv("DISPLAY") == "" {
		return ActiveWindow{
			Supported:    false,
			PlatformNote: "linux-headless",
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	rootOut, err := exec.CommandContext(ctx, "xprop", "-root", "_NET_ACTIVE_WINDOW").Output()
	if err != nil {
		return ActiveWindow{PlatformNote: "linux-xprop-unavailable"}
	}
	winHex := xActiveWinRe.FindString(string(rootOut))
	if winHex == "" || winHex == "0x0" {
		return ActiveWindow{PlatformNote: "linux-no-active-window"}
	}

	res := ActiveWindow{}
	if h, err := strconv.ParseUint(strings.TrimPrefix(winHex, "0x"), 16, 64); err == nil {
		res.OSHandle = h
	}

	// Read WM_CLASS and _NET_WM_NAME.
	if propOut, err := exec.CommandContext(ctx, "xprop", "-id", winHex, "WM_CLASS", "_NET_WM_NAME").Output(); err == nil {
		for _, line := range strings.Split(string(propOut), "\n") {
			if strings.HasPrefix(line, "WM_CLASS") {
				if parts := strings.Split(line, `"`); len(parts) >= 4 {
					res.AppName = parts[3]
				}
			} else if strings.HasPrefix(line, "_NET_WM_NAME") {
				if parts := strings.Split(line, `"`); len(parts) >= 2 {
					res.WindowTitle = parts[1]
				}
			}
		}
	}

	// Read window geometry via xwininfo.
	if infoOut, err := exec.CommandContext(ctx, "xwininfo", "-id", winHex).Output(); err == nil {
		var x, y, w, h int
		for _, line := range strings.Split(string(infoOut), "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trimmed, "Absolute upper-left X:"):
				x = extractInt(trimmed)
			case strings.HasPrefix(trimmed, "Absolute upper-left Y:"):
				y = extractInt(trimmed)
			case strings.HasPrefix(trimmed, "Width:"):
				w = extractInt(trimmed)
			case strings.HasPrefix(trimmed, "Height:"):
				h = extractInt(trimmed)
			}
		}
		if w > 0 && h > 0 {
			res.Bounds = companion.Bounds{X: x, Y: y, W: w, H: h, DPIScale: 1.0}
			res.Supported = true
		}
	}
	return res
}

func extractInt(line string) int {
	m := xIntFieldRe.FindStringSubmatch(line)
	if len(m) < 2 {
		return 0
	}
	v, _ := strconv.Atoi(m[1])
	return v
}
