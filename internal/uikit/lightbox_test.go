package uikit

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
)

func writeSyntheticChartPNG(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 250, G: 249, B: 246, A: 255})
		}
	}
	// Draw clean academic plot axes & bars.
	axis := color.RGBA{R: 38, G: 38, B: 42, A: 255}
	for x := 36; x < 292; x++ {
		img.SetRGBA(x, 168, axis)
		img.SetRGBA(x, 169, axis)
	}
	for y := 24; y < 170; y++ {
		img.SetRGBA(36, y, axis)
		img.SetRGBA(37, y, axis)
	}
	bar1 := color.RGBA{R: 180, G: 83, B: 9, A: 255}
	bar2 := color.RGBA{R: 82, G: 82, B: 91, A: 255}
	bars := []struct {
		x0, x1, y0 int
		c          color.RGBA
	}{
		{64, 104, 110, bar2},
		{124, 164, 72, bar1},
		{184, 224, 52, bar1},
		{244, 284, 90, bar2},
	}
	for _, b := range bars {
		for y := b.y0; y < 168; y++ {
			for x := b.x0; x < b.x1; x++ {
				img.SetRGBA(x, y, b.c)
			}
		}
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create synthetic chart png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode synthetic chart png: %v", err)
	}
	_ = f.Close()
	return p
}

func TestImageCacheBoundedLRUAndClear(t *testing.T) {
	dir := t.TempDir()
	p1 := writeSyntheticChartPNG(t, dir, "fig1.png")
	p2 := writeSyntheticChartPNG(t, dir, "fig2.png")
	p3 := writeSyntheticChartPNG(t, dir, "fig3.png")

	cache := NewImageCache(2)
	if cache.Load(p1) == nil {
		t.Fatalf("expected fig1 to decode")
	}
	if cache.Load(p2) == nil {
		t.Fatalf("expected fig2 to decode")
	}
	if cache.Len() != 2 {
		t.Fatalf("cache Len = %d, want 2", cache.Len())
	}
	// Evict oldest when adding 3rd image.
	if cache.Load(p3) == nil {
		t.Fatalf("expected fig3 to decode")
	}
	if cache.Len() != 2 {
		t.Fatalf("cache Len after eviction = %d, want 2", cache.Len())
	}
	cache.Clear()
	if cache.Len() != 0 {
		t.Fatalf("cache Len after Clear = %d, want 0", cache.Len())
	}
}

func TestLightboxNavigationZoomAndZeroUntracked(t *testing.T) {
	dir := t.TempDir()
	p1 := writeSyntheticChartPNG(t, dir, "fig1.png")
	p2 := writeSyntheticChartPNG(t, dir, "fig2.png")

	lb := NewLightboxState(NewImageCache(8))
	figs := []engine.PaperFigure{
		{ID: "figure_001", Label: "Fig. 1", Caption: "Shear modulus across crosslinking densities", FullPath: p1, Page: 3},
		{ID: "figure_002", Label: "Fig. 2", Caption: "Cryo-SEM pore diameter distribution", FullPath: p2, Page: 5},
	}

	var inserted, copied string
	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		ui.Box().Children(func() {
			lb.Render(LightboxActions{
				OnInsertFigure: func(ck string, f engine.PaperFigure) { inserted = ck + ":" + f.ID },
				OnCopyFigure:   func(ck string, f engine.PaperFigure) { copied = ck + ":" + f.ID },
			})
		})
	}, 640, 520, ui.TesterOptions{Dark: true})

	lb.ShowAt("smith2025gel", figs, 0)
	tt.Advance(200 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("lightbox untracked reads: %v", u)
	}
	if !tt.HasText("Fig. 1 · 第 3 页") || !tt.HasText("1 / 2") || !tt.HasText("100%") {
		t.Fatalf("missing expected lightbox HUD text")
	}

	lb.ZoomIn()
	lb.Next()
	tt.Advance(150 * time.Millisecond)
	if !tt.HasText("Fig. 2 · 第 5 页") || !tt.HasText("2 / 2") {
		t.Fatalf("expected navigation to Fig. 2")
	}

	if err := tt.Click("插入图卡至宿主"); err != nil {
		t.Fatalf("click insert figure: %v", err)
	}
	if err := tt.Click("复制图注溯源"); err != nil {
		t.Fatalf("click copy figure: %v", err)
	}
	if inserted != "smith2025gel:figure_002" || copied != "smith2025gel:figure_002" {
		t.Fatalf("unexpected callbacks: inserted=%q copied=%q", inserted, copied)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("lightbox post-interaction untracked reads: %v", u)
	}
	if tt.Image() == nil {
		t.Fatalf("expected non-nil rendered lightbox image")
	}
}
