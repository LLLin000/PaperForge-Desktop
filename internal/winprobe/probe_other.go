//go:build !windows && !darwin && !linux

package winprobe

func probeForegroundOS() ActiveWindow {
	return ActiveWindow{PlatformNote: "unsupported-os"}
}
