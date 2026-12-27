// Package plugin provides the public, embeddable AsterLab native PaperForge
// literature workbench sub-module backed by AsterUI, MyGo, and the Rust
// `paperforge-core` Protocol 0.1.0 stdio NDJSON backend.
package plugin

import (
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PaperSurface groups calibrated background, ink, muted text, and rule colors
// for physical paper simulation in the Darkline popup PDF reader.
type PaperSurface struct {
	Bg    s.Color
	Fg    s.Color
	Muted s.Color
	Rule  s.Color
}

// Tokens embeds AsterUI's 90/10 monochrome paper tokens and adds calibrated
// Darkline physical paper surfaces, 4 highlight ink tints, and mineral dot
// colors. `plugin/theme.go` is the sole file in `plugin/` allowed to define
// calibrated literal colors.
type Tokens struct {
	tokens.Tokens

	// Darkline physical paper surfaces
	PaperLightBg    s.Color
	PaperLightFg    s.Color
	PaperLightMuted s.Color
	PaperLightRule  s.Color

	PaperSepiaBg    s.Color
	PaperSepiaFg    s.Color
	PaperSepiaMuted s.Color
	PaperSepiaRule  s.Color

	PaperDarkBg    s.Color
	PaperDarkFg    s.Color
	PaperDarkMuted s.Color
	PaperDarkRule  s.Color

	// Calibrated reader desk backdrop behind the paper sheet
	ReaderDeskLight s.Color
	ReaderDeskSepia s.Color
	ReaderDeskDark  s.Color

	// 4 highlight ink tints (solid ink + translucent highlight wash)
	InkAmber     s.Color
	InkAmberFill s.Color
	InkSage      s.Color
	InkSageFill  s.Color
	InkSky       s.Color
	InkSkyFill   s.Color
	InkRose      s.Color
	InkRoseFill  s.Color

	// Additional collection dot mineral accents
	DotViolet s.Color
	DotTeal   s.Color
	DotSlate  s.Color
	DotIndigo s.Color
}

func wrapTokens(base tokens.Tokens) Tokens {
	t := Tokens{
		Tokens: base,

		// Light physical paper (warm archival white)
		PaperLightBg:    s.Hex("#FCFCFA"),
		PaperLightFg:    s.Hex("#1A1B1E"),
		PaperLightMuted: s.Hex("#5E626B"),
		PaperLightRule:  s.RGBA(26, 27, 30, 0.12),

		// Sepia physical paper (archival parchment)
		PaperSepiaBg:    s.Hex("#F4ECD8"),
		PaperSepiaFg:    s.Hex("#2E2418"),
		PaperSepiaMuted: s.Hex("#6B5B45"),
		PaperSepiaRule:  s.RGBA(46, 36, 24, 0.14),

		// Dark physical paper (Darkline obsidian ink-on-slate)
		PaperDarkBg:    s.Hex("#1B1D21"),
		PaperDarkFg:    s.Hex("#DCDFE4"),
		PaperDarkMuted: s.Hex("#8E95A2"),
		PaperDarkRule:  s.RGBA(220, 223, 228, 0.12),

		// Calibrated desk surfaces surrounding the paper sheet
		ReaderDeskLight: s.Hex("#EAECEF"),
		ReaderDeskSepia: s.Hex("#E3D8BE"),
		ReaderDeskDark:  s.Hex("#111317"),

		// Highlight inks (calibrated for crisp legibility on all 3 paper themes)
		InkAmber:     s.Hex("#D97706"),
		InkAmberFill: s.RGBA(217, 119, 6, 0.22),
		InkSage:      s.Hex("#2F855A"),
		InkSageFill:  s.RGBA(47, 133, 90, 0.22),
		InkSky:       s.Hex("#2563EB"),
		InkSkyFill:   s.RGBA(37, 99, 235, 0.20),
		InkRose:      s.Hex("#C53030"),
		InkRoseFill:  s.RGBA(197, 48, 48, 0.20),

		// Mineral collection dot colors
		DotViolet: s.Hex("#7C3AED"),
		DotTeal:   s.Hex("#0D9488"),
		DotSlate:  s.Hex("#64748B"),
		DotIndigo: s.Hex("#4F46E5"),
	}
	if base.Dark {
		t.InkAmber = s.Hex("#F59E0B")
		t.InkAmberFill = s.RGBA(245, 158, 11, 0.26)
		t.InkSage = s.Hex("#48BB78")
		t.InkSageFill = s.RGBA(72, 187, 120, 0.24)
		t.InkSky = s.Hex("#60A5FA")
		t.InkSkyFill = s.RGBA(96, 165, 250, 0.24)
		t.InkRose = s.Hex("#F87171")
		t.InkRoseFill = s.RGBA(248, 113, 113, 0.24)
	}
	return t
}

// PeekTokens returns the current window's wrapped tokens without subscribing
// to reactive theme signals (safe for one-shot spacing metrics during view setup).
func PeekTokens() Tokens {
	return wrapTokens(components.Tokens())
}

// TrackedTokens reads the current window's wrapped tokens while subscribing to
// theme updates. Call ONLY inside reactive scopes (ui.Dynamic / s.Dynamic).
func TrackedTokens() Tokens {
	if c := ui.Current(); c != nil {
		return wrapTokens(tokens.GetTokens(c.Theme()))
	}
	return wrapTokens(tokens.LightTokens())
}

// DynamicStyle binds a reactive style builder to the current window theme.
func DynamicStyle(fn func(tok Tokens) s.Attr) s.Attr {
	return s.Dynamic(func() s.Attr {
		return fn(TrackedTokens())
	})
}

// PaperPalette resolves the calibrated physical paper surface for `"light"`,
// `"sepia"`, or `"dark"` (defaulting to `"dark"`).
func (t Tokens) PaperPalette(themeName string) PaperSurface {
	switch strings.ToLower(strings.TrimSpace(themeName)) {
	case "light":
		return PaperSurface{
			Bg:    t.PaperLightBg,
			Fg:    t.PaperLightFg,
			Muted: t.PaperLightMuted,
			Rule:  t.PaperLightRule,
		}
	case "sepia":
		return PaperSurface{
			Bg:    t.PaperSepiaBg,
			Fg:    t.PaperSepiaFg,
			Muted: t.PaperSepiaMuted,
			Rule:  t.PaperSepiaRule,
		}
	default:
		return PaperSurface{
			Bg:    t.PaperDarkBg,
			Fg:    t.PaperDarkFg,
			Muted: t.PaperDarkMuted,
			Rule:  t.PaperDarkRule,
		}
	}
}

// ReaderDeskColor returns the calibrated desk backdrop behind the paper sheet.
func (t Tokens) ReaderDeskColor(themeName string) s.Color {
	switch strings.ToLower(strings.TrimSpace(themeName)) {
	case "light":
		return t.ReaderDeskLight
	case "sepia":
		return t.ReaderDeskSepia
	default:
		return t.ReaderDeskDark
	}
}

// InkColors returns the solid ink accent and translucent wash fill for one of
// the 4 highlight colors (`"amber"`, `"sage"`, `"sky"`, `"rose"`).
func (t Tokens) InkColors(name string) (solid s.Color, fill s.Color) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "sage", "green":
		return t.InkSage, t.InkSageFill
	case "sky", "blue":
		return t.InkSky, t.InkSkyFill
	case "rose", "red", "pink":
		return t.InkRose, t.InkRoseFill
	default:
		return t.InkAmber, t.InkAmberFill
	}
}

// DotColor maps a hex color (`#RRGGBB`) or semantic mineral name to a calibrated
// collection accent dot color.
func DotColor(hexOrName string) s.Color {
	return PeekTokens().DotColor(hexOrName)
}

// DotColor resolves a collection dot color against this token set.
func (t Tokens) DotColor(hexOrName string) s.Color {
	raw := strings.TrimSpace(hexOrName)
	if raw == "" {
		return t.InkAmber
	}
	if strings.HasPrefix(raw, "#") {
		if parsed, ok := tokens.ParseHexColor(raw); ok {
			return parsed
		}
	}
	switch strings.ToLower(raw) {
	case "amber", "gold", "orange":
		return t.InkAmber
	case "sage", "green", "emerald":
		return t.InkSage
	case "sky", "blue", "cyan":
		return t.InkSky
	case "rose", "red", "crimson":
		return t.InkRose
	case "violet", "purple":
		return t.DotViolet
	case "teal":
		return t.DotTeal
	case "indigo":
		return t.DotIndigo
	case "slate", "gray", "grey":
		return t.DotSlate
	default:
		return t.Accent
	}
}

// SheetPalette captures the Style-A Floating Companion Notebook palette for
// `HostModeFloating` (punched-hole binding spine).
type SheetPalette struct {
	PageBg    s.Color
	Border    s.Color
	RimTop    s.Color
	HoleBg    s.Color
	WireColor s.Color
	Shadow1   s.BoxShadow
	Shadow2   s.BoxShadow
}

// ResolveSheetPalette derives the Style-A floating paper slab palette from tok.
func ResolveSheetPalette(tok Tokens) SheetPalette {
	if tok.Dark {
		return SheetPalette{
			PageBg:    tok.Elevated.Mix(tok.Text, 0.06),
			Border:    tok.BorderStrong,
			RimTop:    tok.SpecularRimTop,
			HoleBg:    tok.Canvas,
			WireColor: tok.TextMuted.Mix(tok.Text, 0.35),
			Shadow1:   s.BoxShadow{X: 0, Y: 14, Blur: 36, Color: tok.ShadowColor.Alpha(0.85)},
			Shadow2:   s.BoxShadow{X: 0, Y: 2, Blur: 8, Color: tok.ShadowColor.Alpha(0.65)},
		}
	}
	return SheetPalette{
		PageBg:    tok.Surface,
		Border:    tok.Line2,
		RimTop:    tok.SpecularRimTop,
		HoleBg:    tok.RecessedWell,
		WireColor: tok.TextMuted.Alpha(0.72),
		Shadow1:   s.BoxShadow{X: 0, Y: 12, Blur: 32, Color: tok.ShadowColor.Alpha(0.85)},
		Shadow2:   s.BoxShadow{X: 0, Y: 2, Blur: 6, Color: tok.ShadowColor.Alpha(0.40)},
	}
}
