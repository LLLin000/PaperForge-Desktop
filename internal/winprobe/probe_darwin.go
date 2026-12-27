//go:build darwin

package winprobe

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
)

// probeForegroundOS queries the frontmost macOS application name and (when
// Accessibility permission is granted) its front window bounds via System Events,
// degrading gracefully when Accessibility is not enabled.
func probeForegroundOS() ActiveWindow {
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	// Fast query: frontmost app name + optional front window title & bounds.
	const script = `tell application "System Events"
	set fp to first application process whose frontmost is true
	set appName to name of fp
	set winTitle to ""
	set px to 0
	set py to 0
	set pw to 0
	set ph to 0
	try
		set w to front window of fp
		set winTitle to name of w
		set {px, py} to position of w
		set {pw, ph} to size of w
	end try
	return appName & linefeed & winTitle & linefeed & px & "," & py & "," & pw & "," & ph
end tell`

	out, err := exec.CommandContext(ctx, "osascript", "-e", script).Output()
	if err != nil {
		return ActiveWindow{PlatformNote: "darwin-probe-unavailable"}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 {
		return ActiveWindow{PlatformNote: "darwin-empty"}
	}
	res := ActiveWindow{
		AppName: strings.TrimSpace(lines[0]),
	}
	if len(lines) >= 2 {
		res.WindowTitle = strings.TrimSpace(lines[1])
	}
	if len(lines) >= 3 {
		parts := strings.Split(strings.TrimSpace(lines[2]), ",")
		if len(parts) == 4 {
			x, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			y, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			w, err3 := strconv.Atoi(strings.TrimSpace(parts[2]))
			h, err4 := strconv.Atoi(strings.TrimSpace(parts[3]))
			if err1 == nil && err2 == nil && err3 == nil && err4 == nil && w > 0 && h > 0 {
				res.Bounds = companion.Bounds{X: x, Y: y, W: w, H: h, DPIScale: 1.0}
				res.Supported = true
			} else {
				res.PlatformNote = "darwin-ax-bounds-unavailable"
			}
		}
	}
	return res
}
