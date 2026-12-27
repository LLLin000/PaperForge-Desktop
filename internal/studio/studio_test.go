package studio

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

func assertNoUntracked(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func assertNoClutterText(t *testing.T, tt *ui.Tester) {
	t.Helper()
	banned := []string{
		"元数据核验",
		"支持本地 PDF 归档",
		"Zotero 10 秒迁移",
		"四级查重与无损合并工作台",
		"无损合并将完整保留",
		"原文对照 (Source)",
		"中文同步译文",
		"智能视图",
		"全文与精读覆盖",
		"点击任意图表打开暗房高清灯箱",
		"纸面配色 · 归档策略",
		"只读快照无锁迁移",
		"含全文 PDF",
	}
	for _, txt := range tt.Texts() {
		for _, b := range banned {
			if strings.Contains(txt, b) {
				t.Fatalf("declutter regression: banned filler copy %q rendered in %q", b, txt)
			}
		}
	}
}

func saveShotIfRequested(t *testing.T, tt *ui.Tester, filename string) {
	t.Helper()
	dir := os.Getenv("PF_RENDER_SCREENSHOTS_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir screenshots dir: %v", err)
	}
	tt.SetScale(2)
	tt.Advance(100 * time.Millisecond)
	img := tt.Image()
	if img == nil {
		t.Fatalf("nil screenshot image for %s", filename)
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Fatalf("create screenshot %s: %v", filename, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode screenshot %s: %v", filename, err)
	}
	_ = f.Close()
}

func makeStudioFigureFixture(t *testing.T, dir, name string, accent color.RGBA) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 420, 260))
	for y := 0; y < 260; y++ {
		for x := 0; x < 420; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 250, G: 249, B: 246, A: 255})
		}
	}
	ink := color.RGBA{R: 38, G: 38, B: 44, A: 255}
	grid := color.RGBA{R: 224, G: 222, B: 216, A: 255}
	for y := 48; y < 216; y += 42 {
		for x := 48; x < 380; x++ {
			img.SetRGBA(x, y, grid)
		}
	}
	for x := 48; x < 380; x++ {
		img.SetRGBA(x, 216, ink)
		img.SetRGBA(x, 217, ink)
	}
	for y := 28; y < 218; y++ {
		img.SetRGBA(48, y, ink)
		img.SetRGBA(49, y, ink)
	}
	muted := color.RGBA{R: 118, G: 118, B: 128, A: 255}
	bars := [][3]int{{80, 130, 152}, {154, 204, 102}, {228, 278, 62}, {302, 352, 114}}
	for idx, b := range bars {
		c := muted
		if idx == 1 || idx == 2 {
			c = accent
		}
		for y := b[2]; y < 216; y++ {
			for x := b[0]; x < b[1]; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create figure fixture: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode figure fixture: %v", err)
	}
	_ = f.Close()
	return p
}

func seedStudioState(t *testing.T, actions Actions) (*State, []library.Paper, *engine.PaperCard, *DocumentBundle) {
	t.Helper()
	dir := t.TempDir()
	fig1Path := makeStudioFigureFixture(t, dir, "fig1.png", color.RGBA{R: 180, G: 83, B: 9, A: 255})
	fig2Path := makeStudioFigureFixture(t, dir, "fig2.png", color.RGBA{R: 59, G: 130, B: 246, A: 255})

	papers := []library.Paper{
		{
			ID:               "PF0001",
			CiteKey:          "smith2025gel",
			CiteKeyPinned:    true,
			ItemType:         library.ItemJournalArticle,
			Language:         "en",
			Title:            "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
			Creators:         []library.Creator{{Family: "Smith", Given: "Alice"}, {Family: "Chen", Given: "Wei"}, {Family: "Rossi", Given: "Marco"}},
			FirstAuthor:      "Alice Smith",
			Year:             2025,
			Journal:          "Nature Materials",
			Volume:           "24",
			Issue:            "3",
			Pages:            "412-424",
			DOI:              "10.1038/s41563-025-02104-x",
			PMID:             "39812041",
			Abstract:         "Matrix viscoelasticity regulates mesenchymal stem cell fate independently of initial elastic modulus. Here we engineer dual-network GelMA-alginate hydrogels with independently tunable stress-relaxation half-times.",
			ImpactFactor:     37.2,
			JournalPartition: "中科院一区 Top",
			HasPDF:           true,
			PDFPath:          "/library/papers/Smith_2025_Tunable_Viscoelastic_Hydrogels.pdf",
			OCRStatus:        "done",
			FolderIDs:        []string{"f_bone"},
			Attachments: []library.Attachment{
				{ID: "att1", PaperID: "PF0001", Role: "main_pdf", Label: "Smith_2025_Tunable_Viscoelastic_Hydrogels.pdf", Bytes: 4_820_000},
				{ID: "att2", PaperID: "PF0001", Role: "supplementary", Label: "Smith_2025_SI_Figures.pdf", Bytes: 1_940_000},
			},
		},
		{
			ID:               "PF0002",
			CiteKey:          "chen2024matrix",
			ItemType:         library.ItemJournalArticle,
			Language:         "en",
			Title:            "Dynamic Covalent Hydrazone Crosslinking in Injectable Biomedical Scaffolds",
			Creators:         []library.Creator{{Family: "Chen", Given: "Lin"}, {Family: "Zhang", Given: "Hao"}},
			FirstAuthor:      "Lin Chen",
			Year:             2024,
			Journal:          "Advanced Materials",
			Volume:           "36",
			Issue:            "18",
			Pages:            "2401189",
			DOI:              "10.1002/adma.202401189",
			Abstract:         "Injectable hydrazone-crosslinked scaffolds maintain physiological shear modulus and self-healing capability over 28 days.",
			ImpactFactor:     27.4,
			JournalPartition: "中科院一区 Top",
			HasPDF:           true,
			PDFPath:          "/library/papers/Chen_2024_Dynamic_Covalent_Hydrazone.pdf",
			OCRStatus:        "pending",
			FolderIDs:        []string{"f_bone"},
		},
		{
			ID:               "PF0003",
			CiteKey:          "zhang2025cstr",
			CiteKeyPinned:    true,
			ItemType:         library.ItemJournalArticle,
			Language:         "zh",
			Title:            "面向颅颌面缺损修复的仿生黏弹性水凝胶支架研究进展",
			Creators:         []library.Creator{{Family: "张", Given: "明"}, {Family: "李", Given: "华"}},
			FirstAuthor:      "张明",
			Year:             2025,
			Journal:          "科学通报",
			Volume:           "70",
			Issue:            "12",
			Pages:            "1420-1435",
			CSTR:             "32001.14.TB.2025.00412",
			Abstract:         "系统综述黏弹性力学微环境调控成骨分化与血管化的分子机制，重点讨论应力松弛速率与临床转化路径。",
			JournalPartition: "卓越期刊领军",
			HasPDF:           false,
		},
		{
			ID:          "PF0004",
			CiteKey:     "smith2024preprint",
			ItemType:    library.ItemPreprint,
			Language:    "en",
			Title:       "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
			Creators:    []library.Creator{{Family: "Smith", Given: "Alice"}, {Family: "Chen", Given: "Wei"}},
			FirstAuthor: "Alice Smith",
			Year:        2024,
			Journal:     "bioRxiv",
			ArXivID:     "2408.09123",
			HasPDF:      false,
		},
	}

	st := NewState(actions)
	st.WorkspaceLabel.Set("文献库")
	st.SetLibraryPapers(papers)
	st.Pulse.Set(CapabilityPulse{
		LibraryReady:  true,
		SemanticReady: true,
		ReaderReady:   true,
		PaperCount:    len(papers),
		PDFCount:      2,
		ParsedCount:   1,
	})
	st.OrgTree.Set(library.OrgTree{
		Folders: []library.Folder{
			{ID: "f_bone", Name: "水凝胶骨再生", Count: 2},
			{ID: "f_sub", ParentID: "f_bone", Name: "应力松弛机制", Count: 1},
			{ID: "f_review", Name: "2026 综述写作", Count: 0},
		},
		Memberships: map[string][]string{
			"PF0001": {"f_bone", "f_sub"},
			"PF0002": {"f_bone"},
		},
		Counts: library.OrgCounts{
			Total:         4,
			Uncategorized: 2,
			MissingPDF:    2,
			Duplicates:    2,
		},
	})
	st.Duplicates.Set([]library.DedupCandidate{
		{
			PrimaryID:         "PF0001",
			SecondaryID:       "PF0004",
			Level:             3,
			Score:             0.96,
			Reason:            "预印本已发表于 Nature Materials (2025)",
			IsPreprintUpgrade: true,
		},
		{
			PrimaryID:   "PF0002",
			SecondaryID: "PF0003",
			Level:       4,
			Score:       0.84,
			Reason:      "题名与作者高度相似",
		},
	})

	figs := []engine.PaperFigure{
		{
			ID:        "fig_1",
			Label:     "Figure 1",
			Caption:   "Viscoelastic stress-relaxation curves of GelMA/alginate dual networks at 37 °C across crosslinking ratios.",
			ThumbPath: fig1Path,
			FullPath:  fig1Path,
			Page:      4,
		},
		{
			ID:        "fig_2",
			Label:     "Figure 2",
			Caption:   "Micro-CT quantitative bone volume fraction (BV/TV) at 8 weeks post-implantation.",
			ThumbPath: fig2Path,
			FullPath:  fig2Path,
			Page:      7,
		},
	}

	card := &engine.PaperCard{
		CiteKey:          "smith2025gel",
		ZoteroKey:        "PF0001",
		Title:            papers[0].Title,
		Authors:          papers[0].AuthorsList(),
		Year:             2025,
		Venue:            "Nature Materials",
		DOI:              papers[0].DOI,
		ImpactFactor:     37.2,
		JournalPartition: "中科院一区 Top",
		Summary6D: map[string]string{
			"overview":        "通过调控 GelMA-海藻酸钠双网络离子交联比例，实现应力松弛半衰期 42 s 至 1800 s 独立可调，证实快速松弛显著促进 YAP/TAZ 核转位与成骨分化。",
			"idea_logic":      "解耦初始弹性模量与粘弹性松弛速率，排除刚度混杂因素对干细胞的干扰。",
			"methods_params":  "Shear modulus = 12.4 kPa; Stress relaxation t1/2 = 42 s; Culture temp = 37 °C; UV = 15 mW/cm²",
			"critique_limits": "大动物承重骨缺损长期降解速率仍待验证。",
		},
		MethodParams: []engine.MethodParam{
			{Name: "初始剪切模量", Value: "12.4", Unit: "kPa", Page: 3},
			{Name: "应力松弛 t1/2", Value: "42", Unit: "s", Page: 4},
			{Name: "培养温度", Value: "37", Unit: "°C", Page: 3},
		},
		Figures: figs,
	}

	bundle := &DocumentBundle{
		PaperKey:       "PF0001",
		HasTranslation: true,
		Figures:        figs,
		Sections: []DocumentSection{
			{
				ID:      "sec_1",
				Heading: "1. Introduction",
				Level:   1,
				Page:    1,
				Paragraphs: []string{
					"Natural extracellular matrices exhibit pronounced viscoelastic stress relaxation rather than purely elastic recoil.",
					"Understanding how relaxation kinetics instruct osteogenic lineage commitment enables next-generation regenerative scaffolds.",
				},
			},
			{
				ID:      "sec_2",
				Heading: "2. Results · Mechanical Relaxation Kinetics",
				Level:   1,
				Page:    4,
				Paragraphs: []string{
					"Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s) elevated alkaline phosphatase activity 2.8-fold relative to elastic controls matched at 12.4 kPa.",
				},
			},
		},
		Translation: []engine.BilingualUnit{
			{
				UnitID:     "u1",
				Context:    "1. Introduction",
				SourceText: "Natural extracellular matrices exhibit pronounced viscoelastic stress relaxation rather than purely elastic recoil.",
				TargetText: "天然细胞外基质表现出显著的粘弹性应力松弛行为，而非纯粹的线性弹性回弹。",
				PlacedLines: []struct {
					Page     int        `json:"page"`
					BBox     [4]float64 `json:"bbox"`
					Text     string     `json:"text"`
					FontSize float64    `json:"font_size"`
					Style    string     `json:"style"`
				}{{Page: 1}},
			},
			{
				UnitID:     "u2",
				Context:    "2. Results · Mechanical Relaxation",
				SourceText: "Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s) elevated alkaline phosphatase activity 2.8-fold relative to elastic controls matched at 12.4 kPa.",
				TargetText: "在初始剪切模量匹配为 12.4 kPa 的条件下，快速松弛型 GelMA-海藻酸钠水凝胶（t1/2 = 42 s）使成骨碱性磷酸酶活性较弹性对照组提升 2.8 倍。",
				PlacedLines: []struct {
					Page     int        `json:"page"`
					BBox     [4]float64 `json:"bbox"`
					Text     string     `json:"text"`
					FontSize float64    `json:"font_size"`
					Style    string     `json:"style"`
				}{{Page: 4}},
			},
		},
	}

	st.EvidenceResults.Set([]engine.EvidenceResult{
		{
			CiteSuggestion: engine.CiteSuggestion{
				CiteKey:      "smith2025gel",
				ZoteroKey:    "PF0001",
				Title:        papers[0].Title,
				AuthorsShort: "Smith et al.",
				Year:         2025,
				Journal:      "Nature Materials",
				Snippet:      "Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s) elevated alkaline phosphatase activity 2.8-fold.",
				Score:        0.94,
				HasPDF:       true,
				OCRReady:     true,
			},
			SnippetZH:      "快速松弛型 GelMA-海藻酸钠水凝胶（t1/2 = 42 s）使成骨碱性磷酸酶活性较弹性对照组提升 2.8 倍。",
			MatchedPage:    4,
			MatchedSection: "Results · Mechanical Relaxation",
		},
	})

	st.BibExports.Set([]library.BibExportTarget{
		{ID: "bib1", FolderID: "f_bone", OutputPath: "/workspace/manuscript/refs.bib", Enabled: true},
	})

	return st, papers, card, bundle
}

func newStudioTester(st *State, dark bool) *ui.Tester {
	st.DarkMode.Set(dark)
	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		st.View()
	}, 1280, 820, ui.TesterOptions{Dark: dark})
	tt.Advance(220 * time.Millisecond)
	return tt
}

func TestStudioLibraryTableCardsAndScreeningFlow(t *testing.T) {
	theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)
	defer theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)

	var (
		selectedID  string
		pinnedKey   string
		copiedLabel string
		exportedIDs []string
		searched    bool
	)
	st, papers, _, _ := seedStudioState(t, Actions{
		OnSearch: func(_ string, _ string, _ SmartView) {
			searched = true
		},
		OnSelectPaper: func(id string) {
			selectedID = id
		},
		OnPinCiteKey: func(_, ck string, _ bool) {
			pinnedKey = ck
		},
		OnCopyText: func(_, label string) {
			copiedLabel = label
		},
		OnExportBibTeX: func(ids []string) {
			exportedIDs = ids
		},
	})

	tt := newStudioTester(st, false)
	defer tt.Close()
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	if !tt.HasText("文献库") || !tt.HasText("Nature Materials") || !tt.HasText("GB/T 7714-2025") {
		t.Fatalf("expected library table rows and toolbar controls")
	}

	// Select folder in Organizer Tree.
	if err := tt.Click("水凝胶骨再生"); err != nil {
		t.Fatalf("click folder: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.SelectedFolderID.Peek() != "f_bone" || !searched {
		t.Fatalf("expected folder selection f_bone and OnSearch trigger")
	}

	// Return to All papers.
	if err := tt.Click("全部"); err != nil {
		t.Fatalf("click 全部: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)

	// Switch to 2-column Card view.
	if err := tt.Click("卡片"); err != nil {
		t.Fatalf("click 卡片 view: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.ViewMode.Peek() != ViewCards {
		t.Fatalf("expected ViewCards, got %v", st.ViewMode.Peek())
	}

	// Switch back to Table view and click paper to open Screening SidePeek.
	if err := tt.Click("表格"); err != nil {
		t.Fatalf("click 表格 view: %v", err)
	}
	tt.Advance(150 * time.Millisecond)

	if err := tt.Click(papers[0].Title); err != nil {
		t.Fatalf("click paper row: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	if !st.ScreeningOpen.Peek() || selectedID != "PF0001" {
		t.Fatalf("expected Screening SidePeek open for PF0001, open=%v id=%q", st.ScreeningOpen.Peek(), selectedID)
	}
	if !tt.HasText("文献详情") || !tt.HasText("引文") || !tt.HasText("Smith_2025_Tunable_Viscoelastic_Hydrogels.pdf") {
		t.Fatalf("expected Screening SidePeek citation preview and attachment list")
	}
	// Verify zero duplicate "已固定" badge in Screening SidePeek.
	if tt.HasText("已固定") {
		t.Fatalf("expected no duplicate 已固定 badge in decluttered Screening SidePeek")
	}

	// Screenshot 1: Light Library + Screening SidePeek.
	saveShotIfRequested(t, tt, "studio_library_screening_light.png")

	// Pin/unpin citekey lock icon button click.
	if err := tt.Click("取消固定 CiteKey"); err != nil {
		t.Fatalf("click citekey pin toggle: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	assertNoUntracked(t, tt)
	if pinnedKey != "smith2025gel" {
		t.Fatalf("expected OnPinCiteKey called with smith2025gel, got %q", pinnedKey)
	}

	// Escape LIFO closes Screening SidePeek.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.ScreeningOpen.Peek() {
		t.Fatalf("expected Esc to close Screening SidePeek")
	}

	// Check paper -> Bottom Floating Selection Dock appears.
	st.ToggleChecked("PF0001")
	st.ToggleChecked("PF0002")
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)

	if !tt.HasText("已选 2 篇") || !tt.HasText("BibTeX") {
		t.Fatalf("expected Bottom Floating Selection Dock with 2 checked papers")
	}
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	if copiedLabel == "" {
		t.Fatalf("expected OnCopyText to be invoked from Selection Dock")
	}
	if err := tt.Click("BibTeX"); err != nil {
		t.Fatalf("click BibTeX: %v", err)
	}
	if len(exportedIDs) != 2 {
		t.Fatalf("expected 2 exported IDs, got %v", exportedIDs)
	}
	if err := tt.Click("清空勾选"); err != nil {
		t.Fatalf("click 清空勾选: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if len(st.CheckedPaperIDs()) != 0 {
		t.Fatalf("expected checked IDs cleared")
	}
}

func TestStudioDarkLibraryAndDuplicatesWorkbench(t *testing.T) {
	theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)
	defer theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)

	var mergedPrimary, mergedSecondary, ignoredPrimary string
	st, _, _, _ := seedStudioState(t, Actions{
		OnMergeDuplicate: func(p, s string) {
			mergedPrimary = p
			mergedSecondary = s
		},
		OnIgnoreDuplicate: func(p, _ string) {
			ignoredPrimary = p
		},
	})
	st.ToggleChecked("PF0001")

	// Dark theme library table + floating dock.
	ttDark := newStudioTester(st, true)
	assertNoUntracked(t, ttDark)
	assertNoClutterText(t, ttDark)
	if !ttDark.HasText("已选 1 篇") || !ttDark.HasText("Nature Materials") {
		t.Fatalf("dark library missing expected rows or selection dock")
	}
	saveShotIfRequested(t, ttDark, "studio_library_dark.png")
	ttDark.Close()

	// Duplicates Workbench (Light theme).
	st.ClearChecked()
	tt := newStudioTester(st, false)
	defer tt.Close()

	if err := tt.Click("重复"); err != nil {
		t.Fatalf("click 重复: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	if !tt.HasText("重复文献") || !tt.HasText("L3 预印本") || !tt.HasText("L4 标题相似") || !tt.HasText("保留") || !tt.HasText("并入") {
		t.Fatalf("expected decluttered duplicates workbench with hairline split panes")
	}
	saveShotIfRequested(t, tt, "studio_duplicates_light.png")

	if err := tt.Click("合并"); err != nil {
		t.Fatalf("click 合并: %v", err)
	}
	if mergedPrimary != "PF0001" || mergedSecondary != "PF0004" {
		t.Fatalf("expected merge PF0001+PF0004, got %s+%s", mergedPrimary, mergedSecondary)
	}
	if err := tt.Click("忽略"); err != nil {
		t.Fatalf("click 忽略: %v", err)
	}
	if ignoredPrimary != "PF0001" {
		t.Fatalf("expected ignore PF0001, got %s", ignoredPrimary)
	}
	assertNoUntracked(t, tt)
}

func TestStudioReaderAllModesLightboxAndStepRail(t *testing.T) {
	theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)
	defer theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)

	var ocrTriggeredID, insertedCite string
	st, papers, card, bundle := seedStudioState(t, Actions{
		OnRunOCR: func(id string) {
			ocrTriggeredID = id
		},
		OnInsertCite: func(ck string) {
			insertedCite = ck
		},
	})

	// 1. Open Reader with full DocumentBundle (Structured -> Dual Bilingual -> Gallery -> Lightbox).
	st.OpenPaperForReading(papers[0], card, bundle)
	tt := newStudioTester(st, false)
	defer tt.Close()
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	if !tt.HasText("1. Introduction") || !tt.HasText("2. Results · Mechanical Relaxation Kinetics") {
		t.Fatalf("expected structured sections in Z1 reader")
	}

	// Switch to Bilingual Dual-Column mode (Z1 frameless paper).
	if err := tt.Click("双栏"); err != nil {
		t.Fatalf("click 双栏: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !tt.HasText("天然细胞外基质表现出显著的粘弹性应力松弛行为") {
		t.Fatalf("expected bilingual Chinese translation text")
	}
	saveShotIfRequested(t, tt, "studio_reader_bilingual_light.png")

	// Open Memory SidePeek from single Reader bar.
	if err := tt.Click("记忆"); err != nil {
		t.Fatalf("click 记忆: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !st.MemoryOpen.Peek() || !tt.HasText("核心结论") || !tt.HasText("初始剪切模量") {
		t.Fatalf("expected Memory SidePeek with facets and method params")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	if st.MemoryOpen.Peek() {
		t.Fatalf("expected Esc to close Memory SidePeek")
	}

	// Switch to Figure Gallery and open Darkroom Lightbox.
	if err := tt.Click("图表"); err != nil {
		t.Fatalf("click 图表: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !tt.HasText("2 项") || !tt.HasText("Figure 1 · p.4") {
		t.Fatalf("expected native figure gallery")
	}

	st.Lightbox.ShowAt(card.CiteKey, card.Figures, 0)
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !st.Lightbox.Open.Peek() {
		t.Fatalf("expected Darkroom Lightbox open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	if st.Lightbox.Open.Peek() {
		t.Fatalf("expected Esc to close Darkroom Lightbox")
	}

	// Click Cite copy button.
	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if insertedCite != "smith2025gel" {
		t.Fatalf("expected OnInsertCite smith2025gel, got %q", insertedCite)
	}

	// 2. Open an unparsed paper to verify honest StepRail + OnRunOCR trigger.
	st.OpenPaperForReading(papers[1], papers[1].ToPaperCard(), nil)
	st.ReadingMode.Set(ModeStructured)
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("尚未解析全文") || !tt.HasText("开始解析") {
		t.Fatalf("expected honest StepRail parse strip for unparsed paper")
	}
	if err := tt.Click("开始解析"); err != nil {
		t.Fatalf("click 开始解析: %v", err)
	}
	if ocrTriggeredID != "PF0002" {
		t.Fatalf("expected OnRunOCR PF0002, got %q", ocrTriggeredID)
	}

	// Honest empty state in Dual-Column mode when translation hasn't run.
	st.ReadingMode.Set(ModeDualPDF)
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("暂无双栏内容") {
		t.Fatalf("expected honest empty state for unparsed dual-column view")
	}
}

func TestStudioEvidenceImportCenterSettingsAndLIFOEscape(t *testing.T) {
	theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)
	defer theme.ApplyLook(string(tokens.PresetPaper), false, 1.0)

	var (
		evidenceQueried string
		zoteroScanned   string
		zoteroMigrated  string
		presetApplied   string
		folderCreated   string
	)
	st, papers, _, _ := seedStudioState(t, Actions{
		OnEvidenceSearch: func(q string) {
			evidenceQueried = q
		},
		OnPreviewZotero: func(dir string) {
			zoteroScanned = dir
		},
		OnMigrateZotero: func(dir string, _ library.ArchiveMode) {
			zoteroMigrated = dir
		},
		OnApplyPreset: func(p string) {
			presetApplied = p
		},
		OnCreateFolder: func(name, _ string) {
			folderCreated = name
		},
	})

	tt := newStudioTester(st, false)
	defer tt.Close()

	// 1. Switch to Evidence & Cross-Paper Synthesis workspace.
	if err := tt.Click("证据"); err != nil {
		t.Fatalf("click 证据 rail button: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !tt.HasText("证据") || !tt.HasText("对比矩阵") {
		t.Fatalf("expected Evidence & Synthesis workspace")
	}
	st.EvidenceQuery.Set("viscoelastic osteogenic")
	if err := tt.Click("检索"); err != nil {
		t.Fatalf("click 检索: %v", err)
	}
	if evidenceQueried != "viscoelastic osteogenic" {
		t.Fatalf("expected OnEvidenceSearch invoked, got %q", evidenceQueried)
	}

	// Switch back to Library and open Import Modal.
	st.ActiveTab.Set(TabLibrary)
	st.ImportOpen.Set(true)
	st.ImportZoteroDir.Set("~/Zotero")
	st.ZoteroPreview.Set(&ZoteroPreviewInfo{
		DataDir:          "~/Zotero",
		TotalItems:       428,
		TotalCollections: 19,
		TotalAttachments: 392,
		HasBBT:           true,
		EstimatedSeconds: 6.4,
	})
	st.ZoteroReport.Set(&ZoteroMigrateSummary{
		Imported:          412,
		SkippedExisting:   16,
		FoldersCreated:    19,
		AttachmentsLinked: 392,
		CiteKeysPinned:    412,
		DurationMs:        4820,
	})
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	// Switch Import tabs: 本地 PDF -> 批量文本 -> Zotero 迁移.
	if err := tt.Click("批量文本"); err != nil {
		t.Fatalf("click 批量文本: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)

	if err := tt.Click("Zotero 迁移"); err != nil {
		t.Fatalf("click Zotero 迁移: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !tt.HasText("428") || !tt.HasText("只读快照，不修改原库") || !tt.HasText("已导入 412 · 跳过 16 · 课题 19 · 附件 392") {
		t.Fatalf("expected Zotero hairline preview strip, quiet safety note, and compact report")
	}
	saveShotIfRequested(t, tt, "studio_import_zotero_light.png")

	if err := tt.Click("预览"); err != nil {
		t.Fatalf("click 预览: %v", err)
	}
	if err := tt.Click("开始迁移"); err != nil {
		t.Fatalf("click 开始迁移: %v", err)
	}
	if zoteroScanned != "~/Zotero" || zoteroMigrated != "~/Zotero" {
		t.Fatalf("expected zotero preview & migrate callbacks, got %q / %q", zoteroScanned, zoteroMigrated)
	}

	// Close Import Modal, then verify realistic 2-layer LIFO Escape:
	// Screening SidePeek opens first, then Import Modal opens on top.
	st.ImportOpen.Set(false)
	tt.Advance(120 * time.Millisecond)
	st.SelectPaper(papers[0])
	tt.Advance(150 * time.Millisecond)
	st.ImportOpen.Set(true)
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)

	if st.Layers.TopID() != "studio-import-modal" {
		t.Fatalf("expected top layer studio-import-modal, got %q", st.Layers.TopID())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.ImportOpen.Peek() {
		t.Fatalf("expected 1st Esc to close Import Modal")
	}
	if !st.ScreeningOpen.Peek() {
		t.Fatalf("expected 1st Esc NOT to close Screening SidePeek underneath")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(150 * time.Millisecond)
	if st.ScreeningOpen.Peek() {
		t.Fatalf("expected 2nd Esc to close Screening SidePeek")
	}

	// Settings SidePeek: preset picker + refs.bib + AsterLab progressive disclosure for 高级状态.
	st.SettingsOpen.Set(true)
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)
	assertNoClutterText(t, tt)
	if !tt.HasText("设置") || !tt.HasText("暖纸") || !tt.HasText("高级状态") {
		t.Fatalf("expected Settings SidePeek content")
	}
	// Technical status rows must stay collapsed by default until 高级状态 is expanded.
	if tt.HasText("语义检索") || tt.HasText("精读解析") {
		t.Fatalf("expected technical status rows hidden behind collapsed 高级状态 disclosure")
	}
	saveShotIfRequested(t, tt, "studio_settings_light.png")

	if err := tt.Click("高级状态"); err != nil {
		t.Fatalf("click 高级状态 disclosure: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !st.SettingsAdvancedOpen.Peek() || !tt.HasText("语义检索") || !tt.HasText("精读解析") {
		t.Fatalf("expected expanded 高级状态 status rows")
	}

	if err := tt.Click("暖纸"); err != nil {
		t.Fatalf("click 暖纸 preset: %v", err)
	}
	if presetApplied != string(tokens.PresetWarm) {
		t.Fatalf("expected preset warm applied, got %q", presetApplied)
	}
	// Verify zero banned engine jargon strings rendered anywhere in Settings!
	for _, txt := range tt.Texts() {
		lower := strings.ToLower(txt)
		for _, banned := range []string{"引擎", "守护进程", "daemon", "embed", "fetch", "cli", "内核", "组件管理"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("banned engine jargon %q found in rendered UI text: %q", banned, txt)
			}
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(120 * time.Millisecond)

	// New Folder Modal flow.
	st.NewFolderOpen.Set(true)
	st.NewFolderName.Set("量子光学材料")
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 folder: %v", err)
	}
	if folderCreated != "量子光学材料" {
		t.Fatalf("expected folderCreated=量子光学材料, got %q", folderCreated)
	}
	assertNoUntracked(t, tt)
}
