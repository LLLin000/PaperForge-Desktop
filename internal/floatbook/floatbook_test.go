package floatbook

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

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

func assertNoUntracked(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func makeChartFixture(t *testing.T, dir, name string, accent color.RGBA) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 360, 220))
	for y := 0; y < 220; y++ {
		for x := 0; x < 360; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 249, G: 248, B: 245, A: 255})
		}
	}
	ink := color.RGBA{R: 42, G: 42, B: 48, A: 255}
	grid := color.RGBA{R: 226, G: 224, B: 218, A: 255}
	for y := 44; y < 180; y += 34 {
		for x := 42; x < 328; x++ {
			img.SetRGBA(x, y, grid)
		}
	}
	for x := 42; x < 328; x++ {
		img.SetRGBA(x, 180, ink)
		img.SetRGBA(x, 181, ink)
	}
	for y := 24; y < 182; y++ {
		img.SetRGBA(42, y, ink)
		img.SetRGBA(43, y, ink)
	}
	// Smooth curve + bars for scientific realism.
	muted := color.RGBA{R: 113, G: 113, B: 122, A: 255}
	bars := [][3]int{{70, 112, 130}, {136, 178, 86}, {202, 244, 54}, {268, 310, 98}}
	for idx, b := range bars {
		c := muted
		if idx == 1 || idx == 2 {
			c = accent
		}
		for y := b[2]; y < 180; y++ {
			for x := b[0]; x < b[1]; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode fixture: %v", err)
	}
	_ = f.Close()
	return p
}

func seedRichState(t *testing.T, actions Actions) *State {
	t.Helper()
	dir := t.TempDir()
	fig1 := makeChartFixture(t, dir, "fig1.png", color.RGBA{R: 180, G: 83, B: 9, A: 255})
	fig2 := makeChartFixture(t, dir, "fig2.png", color.RGBA{R: 59, G: 130, B: 246, A: 255})

	st := NewState(actions)
	st.HostConnected.Set(true)
	st.HostName.Set("AsterLab")
	st.HostLabel.Set("插入 AsterLab")
	st.EngineStatus.Set("核心库在线 · 语义检索就绪 · 248 篇")
	st.BasketProj.Set("水凝胶骨再生综述")

	f1 := engine.PaperFigure{
		ID:        "figure_001",
		Label:     "Fig. 1",
		Caption:   "Viscoelastic stress-relaxation curves of GelMA/alginate interpenetrating networks at 37 °C.",
		ThumbPath: fig1,
		FullPath:  fig1,
		Page:      4,
	}
	f2 := engine.PaperFigure{
		ID:        "figure_002",
		Label:     "Fig. 2",
		Caption:   "In vivo micro-CT bone volume fraction (BV/TV) after 8 weeks implantation.",
		ThumbPath: fig2,
		FullPath:  fig2,
		Page:      7,
	}

	st.Results.Set([]engine.EvidenceResult{
		{
			CiteSuggestion: engine.CiteSuggestion{
				CiteKey:      "smith2025gel",
				ZoteroKey:    "ZOT001",
				Title:        "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
				AuthorsShort: "Smith et al.",
				Year:         2025,
				Journal:      "Nature Materials",
				DOI:          "10.1038/s41563-025-02104-x",
				Snippet:      "Fast-relaxing GelMA-alginate networks (t1/2 = 42 s) increased alkaline phosphatase activity 2.8-fold compared to elastic controls.",
				HasPDF:       true,
				OCRReady:     true,
			},
			SnippetZH:      "快速应力松弛型 GelMA-海藻酸钠网络（t1/2 = 42 s）使成骨碱性磷酸酶活性较纯弹性对照组提升 2.8 倍。",
			MatchedPage:    4,
			MatchedSection: "Results · 3.2 Mechanical Relaxation",
			MatchedFigures: []engine.PaperFigure{f1, f2},
		},
		{
			CiteSuggestion: engine.CiteSuggestion{
				CiteKey:      "chen2024matrix",
				ZoteroKey:    "ZOT002",
				Title:        "Dynamic Covalent Hydrazone Crosslinking in Injectable Biomedical Scaffolds",
				AuthorsShort: "Chen et al.",
				Year:         2024,
				Journal:      "Advanced Materials",
				DOI:          "10.1002/adma.202401189",
				Snippet:      "Dual-network crosslinking maintains shear modulus at 14.5 kPa under physiological pH 7.4 for 28 days.",
				HasPDF:       true,
				OCRReady:     true,
			},
			SnippetZH:      "双网络动态交联在生理 pH 7.4 条件下稳定维持 14.5 kPa 剪切模量达 28 天。",
			MatchedPage:    6,
			MatchedSection: "Methods · Rheology",
		},
	})

	card1 := &engine.PaperCard{
		CiteKey:          "smith2025gel",
		ZoteroKey:        "ZOT001",
		Title:            "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
		Authors:          []string{"Alice Smith", "Wei Chen", "Marco Rossi"},
		Year:             2025,
		Venue:            "Nature Materials",
		DOI:              "10.1038/s41563-025-02104-x",
		ImpactFactor:     37.2,
		JournalPartition: "中科院一区 Top",
		PaperURI:         "paper://doc/smith2025gel",
		Summary6D: map[string]string{
			"overview":       "构建应力松弛速率可调的 GelMA-海藻酸钠双网络水凝胶，揭示基质粘弹性通过整合素聚集与 YAP/TAZ 核转位驱动间充质干细胞成骨分化。",
			"key_findings":   "应力松弛半衰期 42 s 的实验组在 8 周颅骨缺损模型中新生骨体积分数提升至 61.4%，显著高于弹性对照组（24.8%）。",
			"methods_params": "Shear modulus = 12.4 kPa; Relaxation t1/2 = 42 s; Culture temperature = 37 °C; Crosslinking UV = 15 mW/cm²",
			"limitations":    "体内降解动力学在大型动物承重骨缺损模型中尚未验证。",
		},
		MethodParams: []engine.MethodParam{
			{Name: "Shear modulus", Value: "12.4", Unit: "kPa"},
			{Name: "Relaxation t1/2", Value: "42", Unit: "s"},
			{Name: "Culture temp", Value: "37", Unit: "°C"},
		},
		Figures: []engine.PaperFigure{f1, f2},
	}
	card2 := &engine.PaperCard{
		CiteKey: "chen2024matrix",
		Title:   "Dynamic Covalent Hydrazone Crosslinking in Injectable Biomedical Scaffolds",
		Authors: []string{"Lin Chen", "Hao Zhang"},
		Year:    2024,
		Venue:   "Advanced Materials",
		DOI:     "10.1002/adma.202401189",
	}

	st.ActiveCard.Set(card1)
	st.Related.Set([]engine.PaperSummary{
		{
			CitationKey: "chen2024matrix",
			Title:       "Dynamic Covalent Hydrazone Crosslinking in Injectable Biomedical Scaffolds",
			Year:        2024,
			Journal:     "Advanced Materials",
		},
	})
	st.BasketItems.Set([]engine.PaperCard{*card1, *card2})
	return st
}

func saveShotIfRequested(t *testing.T, tt *ui.Tester, filename string) {
	t.Helper()
	dir := os.Getenv("PF_EXPORT_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir shots dir: %v", err)
	}
	img := tt.Image()
	if img == nil {
		t.Fatalf("nil image for %s", filename)
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Fatalf("create shot %s: %v", filename, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode shot %s: %v", filename, err)
	}
	_ = f.Close()
}

func TestFloatBookAllTabsLightDarkAndDarkroom(t *testing.T) {
	cases := []struct {
		name   string
		preset tokens.Preset
		dark   bool
		tab    companion.TabID
		shot   string
	}{
		{"search_light", tokens.PresetPaper, false, companion.TabSearch, "floatbook_search_light.png"},
		{"search_dark", tokens.PresetPaper, true, companion.TabSearch, "floatbook_search_dark.png"},
		{"paper_darkroom", tokens.PresetDarkroom, true, companion.TabPaper, "floatbook_paper_darkroom.png"},
		{"basket_light", tokens.PresetWarm, false, companion.TabBasket, "floatbook_basket_light.png"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			theme.ApplyLook(string(tc.preset), false, 1.0)
			defer theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)

			var insertedKey string
			st := seedRichState(t, Actions{
				OnInsertCite: func(k string) { insertedKey = k },
			})
			st.ActiveTab.Set(tc.tab)

			tt := ui.NewTesterWith(func() {
				tokens.ApplyThemes(ui.Current())
				st.View()
			}, 420, 720, ui.TesterOptions{Dark: tc.dark})
			tt.Advance(250 * time.Millisecond)

			assertNoUntracked(t, tt)
			saveShotIfRequested(t, tt, tc.shot)

			switch tc.tab {
			case companion.TabSearch:
				if !tt.HasText("Smith et al. · Nature Materials · p.4") || !tt.HasText("2025") || !tt.HasText("AsterLab") {
					t.Fatalf("%s: missing expected search card or host badge", tc.name)
				}
				if err := tt.Click("插入 AsterLab"); err != nil {
					t.Fatalf("%s: click insert: %v", tc.name, err)
				}
				if insertedKey != "smith2025gel" {
					t.Fatalf("%s: insertedKey = %q, want smith2025gel", tc.name, insertedKey)
				}
			case companion.TabPaper:
				if !tt.HasText("中科院一区 Top") || !tt.HasText("Shear modulus") {
					t.Fatalf("%s: missing paper card metadata or method param", tc.name)
				}
			case companion.TabBasket:
				if !tt.HasText("水凝胶骨再生综述") || !tt.HasText("2 篇") {
					t.Fatalf("%s: missing basket header or count", tc.name)
				}
			}
			assertNoUntracked(t, tt)
		})
	}
}

func TestFloatBookLightboxAndEscapeFlow(t *testing.T) {
	theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)
	var hidden bool
	st := seedRichState(t, Actions{
		OnHide: func() { hidden = true },
	})
	st.ActiveTab.Set(companion.TabPaper)

	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		st.View()
	}, 420, 720, ui.TesterOptions{Dark: true})
	tt.Advance(200 * time.Millisecond)

	card := st.ActiveCard.Peek()
	st.Lightbox.ShowAt(card.CiteKey, card.Figures, 0)
	tt.Advance(200 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("Fig. 1 · 第 4 页") {
		t.Fatalf("expected lightbox overlay to show Fig. 1")
	}
	saveShotIfRequested(t, tt, "floatbook_lightbox_dark.png")

	// LIFO Escape: first Esc closes Lightbox (NOT the floating window).
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	if st.Lightbox.Open.Peek() {
		t.Fatalf("expected first Esc to close lightbox")
	}
	if hidden {
		t.Fatalf("expected first Esc NOT to hide floatbook while lightbox was open")
	}
	// Second Esc hides Floating Notebook.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(100 * time.Millisecond)
	if !hidden {
		t.Fatalf("expected second Esc to hide floatbook")
	}
	assertNoUntracked(t, tt)
}
