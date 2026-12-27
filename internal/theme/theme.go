// Package theme is PaperForge Desktop's thin visual token adapter backed by
// github.com/LLLin000/AsterUI/tokens. It is the sole package allowed to define
// calibrated darkroom or paper-slab colors, preserving 0 literal color violations
// across all active UI packages.
package theme

import (
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PresetOption describes a user-facing theme preset with its plain Chinese label
// (1:1 aligned with AsterLab DESIGN_SYSTEM.md: 默认 / 暖纸 / 柔暖 / 冷灰 / 纯黑).
type PresetOption struct {
	Key   tokens.Preset
	Label string
}

// PresetOptions returns the 5 canonical AsterUI/AsterLab presets in display order.
func PresetOptions() []PresetOption {
	return []PresetOption{
		{Key: tokens.PresetPaper, Label: "默认"},
		{Key: tokens.PresetWarm, Label: "暖纸"},
		{Key: tokens.PresetAmber, Label: "柔暖"},
		{Key: tokens.PresetZinc, Label: "冷灰"},
		{Key: tokens.PresetDarkroom, Label: "纯黑"},
	}
}

// Tokens embeds AsterUI's 90/10 monochrome paper tokens and adds calibrated
// darkroom lightbox surface tokens.
type Tokens struct {
	tokens.Tokens
	DarkroomCanvas   s.Color
	DarkroomSurface  s.Color
	DarkroomElevated s.Color
	DarkroomBorder   s.Color
	DarkroomText     s.Color
	DarkroomMuted    s.Color
}

func wrap(base tokens.Tokens) Tokens {
	if base.Preset == tokens.PresetDarkroom {
		return Tokens{
			Tokens:           base,
			DarkroomCanvas:   s.Hex("#000000"),
			DarkroomSurface:  s.Hex("#0C0C0C"),
			DarkroomElevated: s.Hex("#141414"),
			DarkroomBorder:   s.RGBA(255, 255, 255, 0.065),
			DarkroomText:     s.Hex("#C4C4C4"),
			DarkroomMuted:    s.Hex("#737373"),
		}
	}
	return Tokens{
		Tokens:           base,
		DarkroomCanvas:   s.Hex("#0b0c0e"),
		DarkroomSurface:  s.Hex("#141518"),
		DarkroomElevated: s.Hex("#1d1f24"),
		DarkroomBorder:   s.RGBA(255, 255, 255, 0.10),
		DarkroomText:     s.Hex("#f4f4f5"),
		DarkroomMuted:    s.Hex("#9a9ca6"),
	}
}

// PeekTokens returns current window tokens without subscribing to theme signals
// (safe for one-shot layout metrics during view construction; avoids untracked-read warnings).
func PeekTokens() Tokens {
	return wrap(components.Tokens())
}

// TrackedTokens reads current window tokens while subscribing to theme updates.
// Call ONLY inside reactive contexts such as s.Dynamic / ui.Dynamic.
func TrackedTokens() Tokens {
	if c := ui.Current(); c != nil {
		return wrap(tokens.GetTokens(c.Theme()))
	}
	return wrap(tokens.LightTokens())
}

// DynamicStyle binds a reactive style builder to the current window theme.
func DynamicStyle(fn func(tok Tokens) s.Attr) s.Attr {
	return s.Dynamic(func() s.Attr {
		return fn(TrackedTokens())
	})
}

// ApplyLook updates AsterUI's global look preset and optional text scale (used
// both by local Settings and by synchronized AsterLink `host.theme` events).
func ApplyLook(preset string, liquidGlass bool, textScale float32) {
	p := normalizePreset(preset)
	tokens.SetActiveLook(p, liquidGlass)
	if textScale > 0 {
		tokens.SetTextScale(textScale)
	}
}

func normalizePreset(raw string) tokens.Preset {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case tokens.PresetWarm:
		return tokens.PresetWarm
	case tokens.PresetAmber:
		return tokens.PresetAmber
	case tokens.PresetZinc:
		return tokens.PresetZinc
	case tokens.PresetDarkroom:
		return tokens.PresetDarkroom
	default:
		return tokens.PresetPaper
	}
}

// SheetPalette captures the Style A Floating Companion Notebook paper palette
// modeled directly on AsterLab's Steno Pad (elevated dark-mode slab so the
// floating window never blends into dark host apps behind it).
type SheetPalette struct {
	PageBg     s.Color
	AltPageBg  s.Color
	Border     s.Color
	RimTop     s.Color
	HoleBg     s.Color
	WireColor  s.Color
	DockAccent s.Color
	Shadow1    s.BoxShadow
	Shadow2    s.BoxShadow
}

// ResolveSheetPalette derives the Style A floating paper slab palette from tok.
func ResolveSheetPalette(tok Tokens) SheetPalette {
	if tok.Dark {
		return SheetPalette{
			PageBg:     tok.Elevated.Mix(tok.Text, 0.08),
			AltPageBg:  tok.Elevated.Mix(tok.Text, 0.11),
			Border:     tok.BorderStrong,
			RimTop:     tok.SpecularRimTop,
			HoleBg:     tok.Canvas,
			WireColor:  tok.TextMuted.Mix(tok.Text, 0.35),
			DockAccent: tok.Accent.Alpha(0.45),
			Shadow1:    s.BoxShadow{X: 0, Y: 14, Blur: 36, Color: tok.ShadowColor.Alpha(0.85)},
			Shadow2:    s.BoxShadow{X: 0, Y: 2, Blur: 8, Color: tok.ShadowColor.Alpha(0.65)},
		}
	}
	return SheetPalette{
		PageBg:     tok.Surface,
		AltPageBg:  tok.Surface.Mix(tok.Elevated, 0.35),
		Border:     tok.Line2,
		RimTop:     tok.SpecularRimTop,
		HoleBg:     tok.RecessedWell,
		WireColor:  tok.TextMuted.Alpha(0.72),
		DockAccent: tok.Accent.Alpha(0.40),
		Shadow1:    s.BoxShadow{X: 0, Y: 12, Blur: 32, Color: tok.ShadowColor.Alpha(0.85)},
		Shadow2:    s.BoxShadow{X: 0, Y: 2, Blur: 6, Color: tok.ShadowColor.Alpha(0.40)},
	}
}
