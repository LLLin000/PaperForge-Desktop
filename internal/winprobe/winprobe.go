// Package winprobe provides zero-CGo, cross-platform foreground window probing
// so PaperForge Desktop's Floating Companion Notebook can magnetically snap to
// third-party apps without plugins (Word, WPS, Overleaf in Chrome, VS Code,
// Typora, PowerPoint) and infer the optimal citation insertion format.
package winprobe

import (
	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
)

// ActiveWindow describes the OS foreground window captured when the user hits
// the global hotkey (Alt+Shift+P).
type ActiveWindow struct {
	AppName      string           `json:"app_name,omitempty"`
	WindowTitle  string           `json:"window_title,omitempty"`
	PID          int              `json:"pid,omitempty"`
	OSHandle     uint64           `json:"os_handle,omitempty"`
	Bounds       companion.Bounds `json:"bounds"`
	Supported    bool             `json:"supported"`
	PlatformNote string           `json:"platform_note,omitempty"`
}

// ProbeForeground inspects the current OS foreground window. On platforms or
// sessions where foreground geometry is restricted (e.g. Linux Wayland or
// macOS without Accessibility permission), Supported is false and the caller
// degrades gracefully to screen-edge positioning without reporting an error.
func ProbeForeground() ActiveWindow {
	return probeForegroundOS()
}

// InferFormat maps the probed active application & title to the optimal
// insertion format (markdown / latex / plain).
func (w ActiveWindow) InferFormat() companion.InsertFormat {
	return companion.HostFormatForApp(w.AppName, w.WindowTitle)
}

// HostLabel returns a concise Chinese action label for the Floating Notebook
// primary insert button (e.g. "插入 AsterLab", "复制 LaTeX", "复制 Word 引文").
func (w ActiveWindow) HostLabel(nativeConnected bool, nativeApp string) string {
	if nativeConnected && nativeApp != "" {
		return "插入 " + displayHostName(nativeApp)
	}
	switch w.InferFormat() {
	case companion.FormatLaTeX:
		return "复制 LaTeX"
	case companion.FormatPlain, companion.FormatRTF:
		if w.AppName != "" {
			return "复制引文 (" + displayHostName(w.AppName) + ")"
		}
		return "复制引文"
	default:
		if w.AppName != "" {
			return "复制 (" + displayHostName(w.AppName) + ")"
		}
		return "插入宿主"
	}
}

func displayHostName(raw string) string {
	switch raw {
	case "asterlab", "AsterLab", "asterlab.exe":
		return "AsterLab"
	case "obsidian", "Obsidian", "Obsidian.exe":
		return "Obsidian"
	case "WINWORD.EXE", "Microsoft Word", "winword":
		return "Word"
	case "wps.exe", "wps", "WPS Office":
		return "WPS"
	case "Code.exe", "Code", "vscode":
		return "VS Code"
	default:
		return raw
	}
}
