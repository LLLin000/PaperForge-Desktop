//go:build windows

package winprobe

import (
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetForegroundWindow        = user32.NewProc("GetForegroundWindow")
	procGetWindowRect              = user32.NewProc("GetWindowRect")
	procGetWindowTextW             = user32.NewProc("GetWindowTextW")
	procGetWindowThreadProcessID   = user32.NewProc("GetWindowThreadProcessId")
	procGetDpiForWindow            = user32.NewProc("GetDpiForWindow")
	procDwmGetWindowAttribute      = dwmapi.NewProc("DwmGetWindowAttribute")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
)

const (
	dwmwaExtendedFrameBounds       = 9
	processQueryLimitedInformation = 0x1000
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func probeForegroundOS() ActiveWindow {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return ActiveWindow{PlatformNote: "windows-no-foreground"}
	}

	var rect winRect
	hr, _, _ := procDwmGetWindowAttribute.Call(
		hwnd,
		dwmwaExtendedFrameBounds,
		uintptr(unsafe.Pointer(&rect)),
		unsafe.Sizeof(rect),
	)
	if hr != 0 {
		ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
		if ok == 0 {
			return ActiveWindow{OSHandle: uint64(hwnd), PlatformNote: "windows-rect-unavailable"}
		}
	}

	dpiScale := 1.0
	if procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi >= 96 {
			dpiScale = float64(dpi) / 96.0
		}
	}

	// Window title (UTF-16).
	titleBuf := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
	title := syscall.UTF16ToString(titleBuf[:n])

	// Process ID and executable basename.
	var pid uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	appName := queryProcessBaseName(pid)

	w := int(rect.Right - rect.Left)
	h := int(rect.Bottom - rect.Top)
	if w <= 0 || h <= 0 {
		return ActiveWindow{
			AppName:     appName,
			WindowTitle: title,
			PID:         int(pid),
			OSHandle:    uint64(hwnd),
		}
	}

	return ActiveWindow{
		AppName:     appName,
		WindowTitle: title,
		PID:         int(pid),
		OSHandle:    uint64(hwnd),
		Bounds: companion.Bounds{
			X:        int(float64(rect.Left) / dpiScale),
			Y:        int(float64(rect.Top) / dpiScale),
			W:        int(float64(w) / dpiScale),
			H:        int(float64(h) / dpiScale),
			DPIScale: dpiScale,
		},
		Supported: true,
	}
}

func queryProcessBaseName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer procCloseHandle.Call(handle)

	buf := make([]uint16, 512)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(
		handle,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if ok == 0 || size == 0 {
		return ""
	}
	full := syscall.UTF16ToString(buf[:size])
	return filepath.Base(full)
}
