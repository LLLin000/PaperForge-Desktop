package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Store owns all reactive MyGo signals for the PaperForge AsterLab plugin
// (Sidebar, Settings, Ctrl+O SearchProvider, and Darkline Popup PDF Reader).
type Store struct {
	Runtime *Runtime
	Host    HostCallbacks

	// Optional hook invoked when an honest Cloud OCR gate requests jumping to Settings.
	OnOpenSettings func()

	// Core installation & config state
	Installed *ui.Signal[bool]
	Config    *ui.Signal[PluginConfig]

	// Sidebar navigation & organizer state
	SourceMode           *ui.Signal[string] // "all" | "local" | "zotero"
	SmartFilter          *ui.Signal[string] // "" | "unread" | "starred" | "unparsed"
	LocalCursor          *ui.Signal[string]
	ZoteroCursor         *ui.Signal[string]
	AddingFolder         *ui.Signal[bool]
	NewFolderName        *ui.Signal[string]
	ManagingFolder       *ui.Signal[bool]
	EditFolderName       *ui.Signal[string]
	EditFolderColor      *ui.Signal[string]
	ConfirmDeleteFolder  *ui.Signal[bool]
	ConfirmDeletePaperID *ui.Signal[string]
	AssigningPaperID     *ui.Signal[string]
	LocalFilterOpen      *ui.Signal[bool]
	LocalFilterQuery     *ui.Signal[string]
	CaptureOpen          *ui.Signal[bool]
	CaptureText          *ui.Signal[string]
	TreeJumpOpen         *ui.Signal[bool]

	// Push-slide Detail Workbench state
	ActivePaperID *ui.Signal[string]
	DetailTab     *ui.Signal[int]    // 0=原文 | 1=图表 | 2=笔记 | 3=题录
	DetailLang    *ui.Signal[string] // "bi" | "en" | "zh"
	NotePreview   *ui.Signal[bool]
	NoteContent   *ui.Signal[string]
	NotePath      *ui.Signal[string]

	// Citation Basket state
	BasketOpen *ui.Signal[bool]
	BasketIDs  *ui.Signal[[]string]
	CiteStyle  *ui.Signal[string] // "gbt7714" | "nature" | "apa7" | "bibtex"

	// Library data state
	Papers            *ui.Signal[[]Paper]
	Folders           *ui.Signal[[]Folder]
	Memberships       *ui.Signal[map[string][]string]
	Duplicates        *ui.Signal[[]DedupCandidate]
	DuplicatesChecked *ui.Signal[bool]
	PDFDoctorReport   *ui.Signal[PDFDoctorReport]
	PDFDoctorChecked  *ui.Signal[bool]
	ToastMsg          *ui.Signal[string]

	// Settings form reactive fields
	SettingsAdvancedOpen   *ui.Signal[bool]
	SettingsOCRBackend     *ui.Signal[string]
	SettingsPaddleURL      *ui.Signal[string]
	SettingsPaddleToken    *ui.Signal[string]
	SettingsMineruToken    *ui.Signal[string]
	SettingsOCRTrigger     *ui.Signal[string]
	SettingsZoteroDir      *ui.Signal[string]
	SettingsZoteroPDFMode  *ui.Signal[string]
	SettingsPaperTheme     *ui.Signal[string]
	SettingsAnnotWriteback *ui.Signal[string]
	SettingsEasyScholarKey *ui.Signal[string]
	SettingsUnpaywallEmail *ui.Signal[string]
	SettingsBibExportPath  *ui.Signal[string]

	// Ctrl+O Quick Switcher preview & online candidate search state
	CtrlOTab            *ui.Signal[string] // "all" | "files" | "reagents" | "vivarium" | "papers"
	CtrlOQuery          *ui.Signal[string]
	OnlineSearchQuery   *ui.Signal[string]
	OnlineSearchLoading *ui.Signal[bool]
	OnlineSearchResults *ui.Signal[[]OnlineCandidate]

	// Darkline Popup PDF Reader state
	ReaderTabs              *ui.Signal[[]string]
	ReaderActiveID          *ui.Signal[string]
	ReaderViewMode          *ui.Signal[string] // "pdf" | "bilingual" | "reflow"
	ReaderPaperTheme        *ui.Signal[string] // "dark" | "sepia" | "light"
	ReaderTool              *ui.Signal[string] // "select" | "highlight" | "area"
	ReaderInk               *ui.Signal[string] // "amber" | "sage" | "sky" | "rose"
	ReaderZoom              *ui.Signal[int]
	ReaderLeftOpen          *ui.Signal[bool]
	ReaderLeftTab           *ui.Signal[string] // "outline" | "thumbs" | "markups"
	ReaderMarkupFilter      *ui.Signal[string] // "all" | "highlight" | "translation" | "area" | "note"
	ReaderFocusedAnnotID    *ui.Signal[string]
	ReaderNoteOpen          *ui.Signal[bool]
	ReaderFindOpen          *ui.Signal[bool]
	ReaderFindQuery         *ui.Signal[string]
	ReaderSelectedBlock     *ui.Signal[string]
	ReaderInlineTransOpen   *ui.Signal[bool]
	ReaderInlineTransText   *ui.Signal[string]
	ReaderInlineCommentOpen *ui.Signal[bool]
	ReaderInlineCommentText *ui.Signal[string]
	ReaderAnnotations       *ui.Signal[[]Annotation]
	ReaderRenderedPNG       *ui.Signal[[]byte]
	ReaderPage              *ui.Signal[int]
	ReaderPageCount         *ui.Signal[int]
	ReaderOCRRunning        *ui.Signal[bool]
	ReaderOCRStatus         *ui.Signal[string]

	// Per-paper in-memory caches (structured content, notes, annotations)
	cacheMu          sync.RWMutex
	structuredBlocks map[string][]StructuredBlock
	notesByPaper     map[string]PaperNote
	annotsByPaper    map[string][]Annotation
	hydratedAnnots   map[string]bool
	hydratedNotes    map[string]bool
	demoMode         bool
	nextSeq          int
}

func initStoreSignals(cfg PluginConfig) *Store {
	norm := cfg.Normalize()
	return &Store{
		Installed: ui.NewSignal(norm.Installed),
		Config:    ui.NewSignalFunc(norm, nil),

		SourceMode:           ui.NewSignal("all"),
		SmartFilter:          ui.NewSignal(""),
		LocalCursor:          ui.NewSignal(""),
		ZoteroCursor:         ui.NewSignal(""),
		AddingFolder:         ui.NewSignal(false),
		NewFolderName:        ui.NewSignal(""),
		ManagingFolder:       ui.NewSignal(false),
		EditFolderName:       ui.NewSignal(""),
		EditFolderColor:      ui.NewSignal("amber"),
		ConfirmDeleteFolder:  ui.NewSignal(false),
		ConfirmDeletePaperID: ui.NewSignal(""),
		AssigningPaperID:     ui.NewSignal(""),
		LocalFilterOpen:      ui.NewSignal(false),
		LocalFilterQuery:     ui.NewSignal(""),
		CaptureOpen:          ui.NewSignal(false),
		CaptureText:          ui.NewSignal(""),
		TreeJumpOpen:         ui.NewSignal(false),

		ActivePaperID: ui.NewSignal(""),
		DetailTab:     ui.NewSignal(0),
		DetailLang:    ui.NewSignal("bi"),
		NotePreview:   ui.NewSignal(true),
		NoteContent:   ui.NewSignal(""),
		NotePath:      ui.NewSignal(""),

		BasketOpen: ui.NewSignal(false),
		BasketIDs:  ui.NewSignalFunc([]string{}, nil),
		CiteStyle:  ui.NewSignal("gbt7714"),

		Papers:            ui.NewSignalFunc([]Paper{}, nil),
		Folders:           ui.NewSignalFunc([]Folder{}, nil),
		Memberships:       ui.NewSignalFunc(map[string][]string{}, nil),
		Duplicates:        ui.NewSignalFunc([]DedupCandidate{}, nil),
		DuplicatesChecked: ui.NewSignal(false),
		PDFDoctorReport:   ui.NewSignalFunc(PDFDoctorReport{}, nil),
		PDFDoctorChecked:  ui.NewSignal(false),
		ToastMsg:          ui.NewSignal(""),

		SettingsAdvancedOpen:   ui.NewSignal(false),
		SettingsOCRBackend:     ui.NewSignal(norm.OCRBackend),
		SettingsPaddleURL:      ui.NewSignal(norm.PaddleURL),
		SettingsPaddleToken:    ui.NewSignal(norm.PaddleToken),
		SettingsMineruToken:    ui.NewSignal(norm.MineruToken),
		SettingsOCRTrigger:     ui.NewSignal(norm.OCRTrigger),
		SettingsZoteroDir:      ui.NewSignal(norm.ZoteroDir),
		SettingsZoteroPDFMode:  ui.NewSignal(norm.ZoteroPDFMode),
		SettingsPaperTheme:     ui.NewSignal(norm.DefaultPaperTheme),
		SettingsAnnotWriteback: ui.NewSignal(norm.AnnotWriteback),
		SettingsEasyScholarKey: ui.NewSignal(norm.EasyScholarKey),
		SettingsUnpaywallEmail: ui.NewSignal(norm.UnpaywallEmail),
		SettingsBibExportPath:  ui.NewSignal(norm.BibExportPath),

		CtrlOTab:            ui.NewSignal("all"),
		CtrlOQuery:          ui.NewSignal(""),
		OnlineSearchQuery:   ui.NewSignal(""),
		OnlineSearchLoading: ui.NewSignal(false),
		OnlineSearchResults: ui.NewSignalFunc([]OnlineCandidate{}, nil),

		ReaderTabs:              ui.NewSignalFunc([]string{}, nil),
		ReaderActiveID:          ui.NewSignal(""),
		ReaderViewMode:          ui.NewSignal("pdf"),
		ReaderPaperTheme:        ui.NewSignal(norm.DefaultPaperTheme),
		ReaderTool:              ui.NewSignal("select"),
		ReaderInk:               ui.NewSignal("amber"),
		ReaderZoom:              ui.NewSignal(100),
		ReaderLeftOpen:          ui.NewSignal(true),
		ReaderLeftTab:           ui.NewSignal("outline"),
		ReaderMarkupFilter:      ui.NewSignal("all"),
		ReaderFocusedAnnotID:    ui.NewSignal(""),
		ReaderNoteOpen:          ui.NewSignal(false),
		ReaderFindOpen:          ui.NewSignal(false),
		ReaderFindQuery:         ui.NewSignal(""),
		ReaderSelectedBlock:     ui.NewSignal(""),
		ReaderInlineTransOpen:   ui.NewSignal(false),
		ReaderInlineTransText:   ui.NewSignal(""),
		ReaderInlineCommentOpen: ui.NewSignal(false),
		ReaderInlineCommentText: ui.NewSignal(""),
		ReaderAnnotations:       ui.NewSignalFunc([]Annotation{}, nil),
		ReaderRenderedPNG:       ui.NewSignalFunc([]byte(nil), nil),
		ReaderPage:              ui.NewSignal(1),
		ReaderPageCount:         ui.NewSignal(8),
		ReaderOCRRunning:        ui.NewSignal(false),
		ReaderOCRStatus:         ui.NewSignal(""),

		structuredBlocks: make(map[string][]StructuredBlock),
		notesByPaper:     make(map[string]PaperNote),
		annotsByPaper:    make(map[string][]Annotation),
		hydratedAnnots:   make(map[string]bool),
		hydratedNotes:    make(map[string]bool),
	}
}

// dispatchUI executes fn on the MyGo main thread in real desktop binaries, and
// runs directly in headless `go test` binaries (where no OS event loop is running)
// so background completions never block or panic.
func dispatchUI(fn func()) {
	if fn == nil {
		return
	}
	if testing.Testing() {
		fn()
		return
	}
	ran := false
	func() {
		defer func() { _ = recover() }()
		mygo.RunOnMain(func() {
			ran = true
			fn()
		})
	}()
	if !ran {
		fn()
	}
}

// NewStore creates a live Store backed by persistent PluginConfig and the lazy
// CoreClient. Zero goroutines and zero child processes are created until used
// with `Installed == true`.
func NewStore(vaultDir string, host HostCallbacks) *Store {
	rt := NewRuntime(vaultDir, host)
	st := initStoreSignals(rt.Config())
	st.Runtime = rt
	st.Host = host
	st.ApplyWorkspaceBookmark()
	return st
}

// NewDemoStore creates a deterministic offline Store seeded with realistic
// scholarly papers (`Smith 2025`, `Chen 2024` unparsed, `张明 2025`, `Wang 2025`),
// multi-level local `合集` folders, read-only `Zotero` folders, structured
// bilingual text, figures, annotations, and Markdown notes.
func NewDemoStore() *Store {
	cfg := DefaultConfig()
	cfg.Installed = true
	cfg.ZoteroDir = "~/Zotero"
	cfg.DefaultPaperTheme = "dark"
	cfg.WorkspaceBookmarks = map[string]ViewBookmark{
		"demo-workspace": {SourceMode: "local", FolderID: "col_bone"},
	}

	st := initStoreSignals(cfg)
	st.demoMode = true
	st.Host = HostCallbacks{
		WorkspaceKey: func() string { return "demo-workspace" },
		ResolveModelRole: func(role string) string {
			if role == "translate" {
				return "deepseek-chat (OMP translate)"
			}
			return ""
		},
		TranslateText: func(_ context.Context, text string) (string, error) {
			if strings.Contains(text, "GelMA-alginate") || strings.Contains(text, "42 s") {
				return "在初始剪切模量 12.4 kPa 条件下，快速松弛型 GelMA-海藻酸钠水凝胶（t1/2 = 42 s）使成骨碱性磷酸酶活性提升 2.8 倍，并在 6 小时内驱动 YAP/TAZ 核转位。", nil
			}
			if strings.Contains(text, "stress relaxation") || strings.Contains(text, "YAP/TAZ") {
				return "天然细胞外基质表现出显著的粘弹性应力松弛行为，而非纯粹的线性弹性回弹；快速松弛可显著促进间充质干细胞中 YAP/TAZ 核转位与成骨分化。", nil
			}
			return "【译文】" + text, nil
		},
	}

	papers := []Paper{
		{
			ID:               "PF0001",
			CiteKey:          "smith2025gel",
			CiteKeyPinned:    true,
			Title:            "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
			Authors:          []string{"Alice Smith", "Wei Chen", "Marco Rossi"},
			FirstAuthor:      "Alice Smith",
			Year:             2025,
			Journal:          "Nature Materials",
			Volume:           "24",
			Issue:            "3",
			Pages:            "412-424",
			DOI:              "10.1038/s41563-025-02104-x",
			Abstract:         "Matrix viscoelasticity regulates mesenchymal stem cell fate independently of initial elastic modulus. Dual-network GelMA-alginate hydrogels with stress-relaxation half-times from 42 s to 1800 s drive nuclear YAP/TAZ accumulation.",
			ImpactFactor:     37.2,
			JournalPartition: "中科院一区 Top",
			HasPDF:           true,
			PDFPath:          "~/.paperforge/papers/Smith_2025_Viscoelastic_Hydrogels.pdf",
			OCRStatus:        "done",
			SourceKind:       "zotero",
			SourceExternalID: "ZOT_SMITH_25",
			Unread:           false,
			Starred:          true,
			AnnotationCount:  2,
			Tags:             []string{"hydrogel", "YAP/TAZ", "osteogenesis"},
			Collections:      []string{"Viscoelastic Scaffolds"},
			FolderIDs:        []string{"col_bone", "col_relax", "zot_lab", "zot_hydrogel"},
		},
		{
			ID:               "PF0002",
			CiteKey:          "chen2024matrix",
			CiteKeyPinned:    false,
			Title:            "Dynamic Covalent Hydrazone Crosslinking in Injectable Biomedical Scaffolds",
			Authors:          []string{"Lin Chen", "Hao Zhang"},
			FirstAuthor:      "Lin Chen",
			Year:             2024,
			Journal:          "Advanced Materials",
			Volume:           "36",
			Issue:            "18",
			Pages:            "2401189",
			DOI:              "10.1002/adma.202401189",
			Abstract:         "Injectable hydrazone-crosslinked scaffolds maintain physiological shear modulus and self-healing capability over 28 days in load-bearing defects.",
			ImpactFactor:     27.4,
			JournalPartition: "中科院一区 Top",
			HasPDF:           true,
			PDFPath:          "~/.paperforge/papers/Chen_2024_Hydrazone_Scaffolds.pdf",
			OCRStatus:        "pending",
			SourceKind:       "local",
			Unread:           true,
			Starred:          false,
			AnnotationCount:  0,
			Tags:             []string{"hydrazone", "injectable"},
			FolderIDs:        []string{"col_bone"},
		},
		{
			ID:               "PF0003",
			CiteKey:          "zhang2025cstr",
			CiteKeyPinned:    true,
			Title:            "面向颅颌面缺损修复的仿生黏弹性水凝胶支架研究进展",
			Authors:          []string{"张明", "李华", "周晨"},
			FirstAuthor:      "张明",
			Year:             2025,
			Journal:          "科学通报",
			Volume:           "70",
			Issue:            "12",
			Pages:            "1420-1435",
			CSTR:             "32001.14.TB.2025.00412",
			Abstract:         "系统综述黏弹性力学微环境调控成骨分化与血管化的分子机制，重点讨论应力松弛速率与临床转化路径。",
			JournalPartition: "卓越期刊领军",
			HasPDF:           true,
			PDFPath:          "~/.paperforge/papers/Zhang_2025_Hydrogel_Review.pdf",
			OCRStatus:        "done",
			SourceKind:       "zotero",
			SourceExternalID: "ZOT_ZHANG_25",
			Unread:           false,
			Starred:          true,
			AnnotationCount:  1,
			Tags:             []string{"综述", "颅颌面修复"},
			Collections:      []string{"中文力学参考"},
			FolderIDs:        []string{"col_review", "zot_cn"},
		},
		{
			ID:               "PF0004",
			CiteKey:          "wang2025yap",
			CiteKeyPinned:    false,
			Title:            "Mechanotransduction Coupling Between Integrin Clustering and YAP Nuclear Shuttling in 3D Matrices",
			Authors:          []string{"Yue Wang", "Daniel Park", "Elena Kovacs"},
			FirstAuthor:      "Yue Wang",
			Year:             2025,
			Journal:          "Science Advances",
			Volume:           "11",
			Issue:            "9",
			Pages:            "eadr4021",
			DOI:              "10.1126/sciadv.adr4021",
			Abstract:         "Single-molecule force microscopy reveals integrin nano-cluster remodeling precedes YAP nuclear entry within 15 minutes inside fast-relaxing hydrogels.",
			ImpactFactor:     13.6,
			JournalPartition: "中科院一区",
			HasPDF:           true,
			PDFPath:          "~/.paperforge/papers/Wang_2025_Integrin_YAP.pdf",
			OCRStatus:        "done",
			SourceKind:       "zotero",
			SourceExternalID: "ZOT_WANG_25",
			Unread:           true,
			Starred:          false,
			AnnotationCount:  0,
			Tags:             []string{"integrin", "mechanotransduction"},
			Collections:      []string{"Viscoelastic Scaffolds"},
			FolderIDs:        []string{"zot_lab", "zot_hydrogel"},
		},
	}

	folders := []Folder{
		{ID: "col_bone", Name: "水凝胶骨再生", Color: "amber", Source: "local"},
		{ID: "col_relax", ParentID: "col_bone", Name: "应力松弛机制", Color: "sage", Source: "local"},
		{ID: "col_invivo", ParentID: "col_bone", Name: "体内成骨验证", Color: "sky", Source: "local"},
		{ID: "col_review", Name: "2026 综述写作", Color: "rose", Source: "local"},
		{ID: "zot_lab", Name: "Biomaterials Lab", Source: "zotero", ExternalKey: "ZCOLL_LAB"},
		{ID: "zot_hydrogel", ParentID: "zot_lab", Name: "Viscoelastic Scaffolds", Source: "zotero", ExternalKey: "ZCOLL_HYD"},
		{ID: "zot_cn", Name: "中文力学参考", Source: "zotero", ExternalKey: "ZCOLL_CN"},
	}

	memberships := map[string][]string{
		"PF0001": {"col_bone", "col_relax", "zot_lab", "zot_hydrogel"},
		"PF0002": {"col_bone"},
		"PF0003": {"col_review", "zot_cn"},
		"PF0004": {"zot_lab", "zot_hydrogel"},
	}

	st.Papers.Set(papers)
	st.Folders.Set(folders)
	st.Memberships.Set(memberships)
	st.BasketIDs.Set([]string{"PF0001", "PF0003"})

	st.structuredBlocks["PF0001"] = []StructuredBlock{
		{
			ID:      "blk_smith_1",
			Page:    1,
			Heading: "1. Introduction · Matrix Viscoelasticity",
			Source:  "Natural extracellular matrices exhibit pronounced viscoelastic stress relaxation rather than purely elastic recoil, instructing mesenchymal stem cell fate independently of initial modulus.",
			Target:  "天然细胞外基质表现出显著的粘弹性应力松弛行为，而非纯粹的线性弹性回弹；这一特征可独立于初始模量直接调控间充质干细胞命运。",
		},
		{
			ID:            "blk_smith_2",
			Page:          4,
			Heading:       "2. Results · Stress-Relaxation Kinetics",
			Source:        "Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s, shear modulus 12.4 kPa) elevated alkaline phosphatase activity 2.8-fold and drove YAP/TAZ nuclear translocation within 6 hours.",
			Target:        "在初始剪切模量匹配为 12.4 kPa 的条件下，快速松弛型 GelMA-海藻酸钠水凝胶（t1/2 = 42 s）使成骨碱性磷酸酶活性提升 2.8 倍，并在 6 小时内驱动 YAP/TAZ 核转位。",
			FigureLabel:   "Figure 1 · p.4",
			FigureCaption: "Viscoelastic stress-relaxation curves of GelMA/alginate dual networks at 37 °C across ionic crosslinking ratios.",
		},
		{
			ID:            "blk_smith_3",
			Page:          7,
			Heading:       "3. In Vivo Calvarial Defect Regeneration",
			Source:        "Micro-CT reconstruction at 8 weeks demonstrated 64.2% bone volume fraction (BV/TV) in fast-relaxing scaffolds compared with 28.5% in elastic controls.",
			Target:        "术后 8 周 Micro-CT 三维重建显示，快速松弛支架组的骨体积分数（BV/TV）达到 64.2%，显著高于弹性对照组的 28.5%。",
			FigureLabel:   "Figure 2 · p.7",
			FigureCaption: "Quantitative Micro-CT bone volume fraction (BV/TV) and H&E histomorphometry at 8 weeks post-implantation.",
		},
	}

	st.structuredBlocks["PF0003"] = []StructuredBlock{
		{
			ID:      "blk_zhang_1",
			Page:    2,
			Heading: "1. 颅颌面骨缺损的力学微环境需求",
			Source:  "仿生黏弹性水凝胶通过动态离子键或可逆共价键实现可控应力松弛，兼顾术中注射塑形与细胞三维迁徙空间。",
			Target:  "Biomimetic viscoelastic hydrogels achieve tunable stress relaxation via dynamic ionic or reversible covalent crosslinks.",
		},
	}

	st.structuredBlocks["PF0004"] = []StructuredBlock{
		{
			ID:      "blk_wang_1",
			Page:    3,
			Heading: "2. Integrin Nano-Cluster Remodeling",
			Source:  "Single-molecule tension probes reveal β1-integrin clustering peaks within 15 min inside fast-relaxing hydrogels, preceding YAP nuclear entry.",
			Target:  "单分子力探针揭示 β1-整合素纳米簇在快速松弛水凝胶中 15 分钟内即达峰值，先于 YAP 核转位发生。",
		},
	}

	st.annotsByPaper["PF0001"] = []Annotation{
		{
			ID:        "an_1",
			PaperID:   "PF0001",
			Page:      4,
			Kind:      "highlight",
			Color:     "amber",
			Quote:     "Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s) elevated alkaline phosphatase activity 2.8-fold.",
			Comment:   "与我们实验组 45 s 配方参数高度接近，讨论段可直接对照引用。",
			CreatedAt: "2026-12-26T10:20:00Z",
		},
		{
			ID:          "an_2",
			PaperID:     "PF0001",
			Page:        7,
			Kind:        "translation",
			Color:       "sky",
			Quote:       "Micro-CT reconstruction at 8 weeks demonstrated 64.2% bone volume fraction (BV/TV).",
			Translation: "术后 8 周 Micro-CT 重建显示骨体积分数（BV/TV）达 64.2%。",
			CreatedAt:   "2026-12-26T10:35:00Z",
		},
	}

	st.annotsByPaper["PF0003"] = []Annotation{
		{
			ID:        "an_3",
			PaperID:   "PF0003",
			Page:      2,
			Kind:      "highlight",
			Color:     "sage",
			Quote:     "仿生黏弹性水凝胶通过动态离子键或可逆共价键实现可控应力松弛。",
			CreatedAt: "2026-12-25T15:10:00Z",
		},
	}

	st.notesByPaper["PF0001"] = PaperNote{
		PaperID: "PF0001",
		CiteKey: "smith2025gel",
		Path:    "~/.paperforge/notes/smith2025gel.md",
		Exists:  true,
		Content: strings.Join([]string{
			"# smith2025gel · 精读笔记",
			"",
			"- 核心参数：初始剪切模量 `12.4 kPa`，应力松弛半衰期 `t1/2 = 42 s`。",
			"> \"Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s) elevated alkaline phosphatase activity 2.8-fold.\" — [p.4](paper://doc/smith2025gel/page/4)",
			"",
			"- 体内成骨结果：`BV/TV = 64.2%` vs 弹性对照 `28.5%` — [p.7](paper://doc/smith2025gel/page/7)",
		}, "\n"),
	}

	st.notesByPaper["PF0003"] = PaperNote{
		PaperID: "PF0003",
		CiteKey: "zhang2025cstr",
		Path:    "~/.paperforge/notes/zhang2025cstr.md",
		Exists:  true,
		Content: "# zhang2025cstr · 综述摘录\n\n- 颅颌面缺损修复对可注射性与应力松弛的双重要求 — [p.2](paper://doc/zhang2025cstr/page/2)\n",
	}

	// Pre-populate reader state with Smith 2025 so standalone Reader previews work immediately.
	st.ReaderTabs.Set([]string{"PF0001", "PF0002"})
	st.ReaderActiveID.Set("PF0001")
	st.ReaderPage.Set(4)
	st.ReaderPageCount.Set(12)
	st.ReaderAnnotations.Set(append([]Annotation(nil), st.annotsByPaper["PF0001"]...))
	st.NoteContent.Set(st.notesByPaper["PF0001"].Content)
	st.NotePath.Set(st.notesByPaper["PF0001"].Path)

	return st
}

// Notify surfaces a calm user toast via Host.OnToast and internal ToastMsg signal.
func (st *Store) Notify(msg string) {
	if st == nil {
		return
	}
	trimmed := strings.TrimSpace(msg)
	st.ToastMsg.Set(trimmed)
	if st.Host.OnToast != nil && trimmed != "" {
		st.Host.OnToast(trimmed)
	}
}

// HasZoteroData reports whether any Zotero-sourced folders or papers exist.
// Safe to call inside reactive scopes (uses tracked .Get()).
func (st *Store) HasZoteroData() bool {
	for _, f := range st.Folders.Get() {
		if f.EffectiveSource() == "zotero" {
			return true
		}
	}
	for _, p := range st.Papers.Get() {
		if p.IsZotero() {
			return true
		}
	}
	return false
}

// FindPaper returns a pointer to the paper matching id (or CiteKey) using Peek.
func (st *Store) FindPaper(idOrKey string) *Paper {
	target := strings.TrimSpace(idOrKey)
	if target == "" {
		return nil
	}
	for _, p := range st.Papers.Peek() {
		if p.ID == target || strings.EqualFold(p.CiteKey, target) {
			cp := p
			return &cp
		}
	}
	return nil
}

// FindPaperTracked returns a pointer to the paper matching id inside a reactive scope.
func (st *Store) FindPaperTracked(idOrKey string) *Paper {
	target := strings.TrimSpace(idOrKey)
	if target == "" {
		return nil
	}
	for _, p := range st.Papers.Get() {
		if p.ID == target || strings.EqualFold(p.CiteKey, target) {
			cp := p
			return &cp
		}
	}
	return nil
}

// BlocksForPaper returns structured text/figure blocks cached for paperID.
func (st *Store) BlocksForPaper(paperID string) []StructuredBlock {
	st.cacheMu.RLock()
	defer st.cacheMu.RUnlock()
	src := st.structuredBlocks[paperID]
	out := make([]StructuredBlock, len(src))
	copy(out, src)
	return out
}

// AnnotationsForPaper returns annotations cached for paperID.
func (st *Store) AnnotationsForPaper(paperID string) []Annotation {
	st.cacheMu.RLock()
	defer st.cacheMu.RUnlock()
	src := st.annotsByPaper[paperID]
	out := make([]Annotation, len(src))
	copy(out, src)
	return out
}

// OpenPaperDetail push-slides the Sidebar into the Detail Workbench for paperID.
func (st *Store) OpenPaperDetail(paperID string) {
	p := st.FindPaper(paperID)
	if p == nil {
		return
	}
	st.ActivePaperID.Set(p.ID)
	st.DetailTab.Set(0)
	st.AssigningPaperID.Set("")
	st.ConfirmDeletePaperID.Set("")
	st.loadNoteIntoSignals(*p)
	st.loadAnnotationsIntoSignals(p.ID)
	st.loadStructuredBlocksFromDisk(*p)
}

func (st *Store) loadNoteIntoSignals(p Paper) {
	st.cacheMu.RLock()
	cached, ok := st.notesByPaper[p.ID]
	hydrated := st.hydratedNotes[p.ID]
	st.cacheMu.RUnlock()
	if ok && (cached.Exists || hydrated || st.Runtime == nil || st.demoMode) {
		st.NoteContent.Set(cached.Content)
		st.NotePath.Set(cached.Path)
		return
	}
	if st.Runtime != nil {
		note := st.Runtime.ReadLocalNote(p)
		if !note.Exists && !st.demoMode {
			if cl := st.Runtime.Client(); cl != nil && cl.Available() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				fetched, err := cl.NoteGet(ctx, p.ID)
				cancel()
				if err == nil && (fetched.Exists || strings.TrimSpace(fetched.Path) != "") {
					note = fetched
				}
			}
		}
		st.cacheMu.Lock()
		st.notesByPaper[p.ID] = note
		st.hydratedNotes[p.ID] = true
		st.cacheMu.Unlock()
		st.NoteContent.Set(note.Content)
		st.NotePath.Set(note.Path)
		return
	}
	fallbackPath := filepath.Join("~/.paperforge/notes", p.NoteFilename())
	st.NoteContent.Set("")
	st.NotePath.Set(fallbackPath)
}

// loadAnnotationsIntoSignals hydrates persisted annotations from Rust SQLite
// (`library.annotations_list`) on first open (or after RefreshFromCore), safely
// supporting both live GUI and headless `go test` runs.
func (st *Store) loadAnnotationsIntoSignals(paperID string) {
	if strings.TrimSpace(paperID) == "" {
		return
	}
	st.cacheMu.RLock()
	hydrated := st.hydratedAnnots[paperID]
	cached := append([]Annotation(nil), st.annotsByPaper[paperID]...)
	st.cacheMu.RUnlock()

	if !hydrated && st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			list, err := cl.AnnotationsList(ctx, paperID)
			cancel()
			if err == nil {
				if list == nil {
					list = []Annotation{}
				}
				st.cacheMu.Lock()
				st.annotsByPaper[paperID] = list
				st.hydratedAnnots[paperID] = true
				st.cacheMu.Unlock()
				cached = append([]Annotation(nil), list...)

				// Keep paper badge count synchronized with persisted DB rows.
				papers := append([]Paper(nil), st.Papers.Peek()...)
				updated := false
				for i := range papers {
					if papers[i].ID == paperID && papers[i].AnnotationCount != len(list) {
						papers[i].AnnotationCount = len(list)
						updated = true
						break
					}
				}
				if updated {
					st.Papers.Set(papers)
				}
			}
		}
	}

	if st.ReaderActiveID.Peek() == paperID {
		st.ReaderAnnotations.Set(cached)
	}
}

func (st *Store) loadStructuredBlocksFromDisk(p Paper) {
	if st.Runtime == nil || st.demoMode {
		return
	}
	st.cacheMu.RLock()
	hasBlocks := len(st.structuredBlocks[p.ID]) > 0
	st.cacheMu.RUnlock()
	if hasBlocks {
		return
	}
	mdPath := filepath.Join(ocrBundleDirFor(st.Runtime.VaultDir, p), "exports", "fulltext.md")
	raw, err := os.ReadFile(mdPath)
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return
	}
	blocks := parseOCRMarkdownBlocks(p.ID, string(raw))
	if len(blocks) == 0 {
		return
	}
	st.cacheMu.Lock()
	st.structuredBlocks[p.ID] = blocks
	st.cacheMu.Unlock()
}

// SaveActiveNote persists NoteContent for paperID (both in-memory and to disk/core when live).
func (st *Store) SaveActiveNote(paperID string) {
	p := st.FindPaper(paperID)
	if p == nil {
		return
	}
	content := st.NoteContent.Peek()
	path := st.NotePath.Peek()
	if path == "" {
		if st.Runtime != nil {
			path = st.Runtime.NotePathFor(*p)
		} else {
			path = filepath.Join("~/.paperforge/notes", p.NoteFilename())
		}
	}
	note := PaperNote{
		PaperID: p.ID,
		CiteKey: p.EffectiveCiteKey(),
		Path:    path,
		Content: content,
		Exists:  true,
	}
	st.cacheMu.Lock()
	st.notesByPaper[p.ID] = note
	st.hydratedNotes[p.ID] = true
	st.cacheMu.Unlock()
	st.NotePath.Set(note.Path)

	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, _ = cl.NoteSave(ctx, p.ID, content)
			}()
		} else {
			_, _ = st.Runtime.WriteLocalNote(*p, content)
		}
	}
	st.Notify("已保存笔记 " + p.NoteFilename())
}

// InstallAndEnable activates PaperForge, persists config, and optionally refreshes data.
func (st *Store) InstallAndEnable(onSave func(PluginConfig)) {
	cfg := st.Config.Peek().Normalize()
	cfg.Installed = true
	st.Installed.Set(true)
	st.Config.Set(cfg)
	st.syncSignalsFromConfig(cfg)
	if st.Runtime != nil && !st.demoMode {
		_ = st.Runtime.SaveConfig(cfg)
	}
	if onSave != nil {
		onSave(cfg)
	}
	st.Notify("PaperForge 文献工作台已启用")
}

// DisablePlugin disables PaperForge, stops any child core process, and persists config.
func (st *Store) DisablePlugin(onSave func(PluginConfig)) {
	cfg := st.Config.Peek().Normalize()
	cfg.Installed = false
	st.Installed.Set(false)
	st.Config.Set(cfg)
	if st.Runtime != nil && !st.demoMode {
		_ = st.Runtime.SaveConfig(cfg)
	}
	if onSave != nil {
		onSave(cfg)
	}
	st.Notify("PaperForge 已停用")
}

// CollectSettingsConfig constructs a PluginConfig from current settings form signals.
func (st *Store) CollectSettingsConfig() PluginConfig {
	cfg := st.Config.Peek().Normalize()
	cfg.Installed = st.Installed.Peek()
	cfg.OCRBackend = st.SettingsOCRBackend.Peek()
	cfg.PaddleURL = strings.TrimSpace(st.SettingsPaddleURL.Peek())
	cfg.PaddleToken = strings.TrimSpace(st.SettingsPaddleToken.Peek())
	cfg.MineruToken = strings.TrimSpace(st.SettingsMineruToken.Peek())
	cfg.OCRTrigger = st.SettingsOCRTrigger.Peek()
	cfg.ZoteroDir = strings.TrimSpace(st.SettingsZoteroDir.Peek())
	cfg.ZoteroPDFMode = st.SettingsZoteroPDFMode.Peek()
	cfg.DefaultPaperTheme = st.SettingsPaperTheme.Peek()
	cfg.AnnotWriteback = st.SettingsAnnotWriteback.Peek()
	cfg.EasyScholarKey = strings.TrimSpace(st.SettingsEasyScholarKey.Peek())
	cfg.UnpaywallEmail = strings.TrimSpace(st.SettingsUnpaywallEmail.Peek())
	cfg.BibExportPath = strings.TrimSpace(st.SettingsBibExportPath.Peek())
	return cfg.Normalize()
}

// SaveSettings persists all form signals to `~/.paperforge/config/plugin.json`,
// restarts `paperforge-core` if credentials changed, and natively registers
// `library.register_bib_export` when `BibExportPath` is configured.
func (st *Store) SaveSettings(onSave func(PluginConfig)) {
	cfg := st.CollectSettingsConfig()
	st.Config.Set(cfg)
	st.ReaderPaperTheme.Set(cfg.DefaultPaperTheme)
	bibWarning := ""
	if st.Runtime != nil && !st.demoMode {
		if err := st.Runtime.SaveConfig(cfg); err != nil {
			st.Notify("保存设置失败: " + err.Error())
			return
		}
		if cfg.Installed && strings.TrimSpace(cfg.BibExportPath) != "" {
			if cl := st.Runtime.Client(); cl != nil && cl.Available() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_, err := cl.RegisterBibExport(ctx, "", cfg.BibExportPath)
				cancel()
				if err != nil {
					bibWarning = "（自动导出 refs.bib 注册失败: " + err.Error() + "）"
				}
			}
		}
	}
	if onSave != nil {
		onSave(cfg)
	}
	st.Notify("设置已保存至 ~/.paperforge/config/plugin.json" + bibWarning)
}

func (st *Store) syncSignalsFromConfig(cfg PluginConfig) {
	norm := cfg.Normalize()
	st.SettingsOCRBackend.Set(norm.OCRBackend)
	st.SettingsPaddleURL.Set(norm.PaddleURL)
	st.SettingsPaddleToken.Set(norm.PaddleToken)
	st.SettingsMineruToken.Set(norm.MineruToken)
	st.SettingsOCRTrigger.Set(norm.OCRTrigger)
	st.SettingsZoteroDir.Set(norm.ZoteroDir)
	st.SettingsZoteroPDFMode.Set(norm.ZoteroPDFMode)
	st.SettingsPaperTheme.Set(norm.DefaultPaperTheme)
	st.SettingsAnnotWriteback.Set(norm.AnnotWriteback)
	st.SettingsEasyScholarKey.Set(norm.EasyScholarKey)
	st.SettingsUnpaywallEmail.Set(norm.UnpaywallEmail)
	st.SettingsBibExportPath.Set(norm.BibExportPath)
	st.ReaderPaperTheme.Set(norm.DefaultPaperTheme)
}

// RefreshFromCore pulls Papers and OrgTree from live `paperforge-core` when available.
func (st *Store) RefreshFromCore(ctx context.Context) error {
	if st.Runtime == nil || !st.Installed.Peek() {
		return nil
	}
	cl := st.Runtime.Client()
	if cl == nil || !cl.Available() {
		return nil
	}
	papers, err := cl.ListPapers(ctx, ListPapersOptions{Limit: 500})
	if err != nil {
		return err
	}
	tree, err := cl.OrgTree(ctx)
	if err != nil {
		return err
	}
	st.cacheMu.Lock()
	clear(st.hydratedAnnots)
	clear(st.hydratedNotes)
	st.cacheMu.Unlock()

	dispatchUI(func() {
		st.Papers.Set(papers)
		st.Folders.Set(tree.Folders)
		st.Memberships.Set(tree.Memberships)
		if activeReader := st.ReaderActiveID.Peek(); activeReader != "" {
			st.loadAnnotationsIntoSignals(activeReader)
		}
	})
	return nil
}

// CreateLocalFolder adds a local `合集` subfolder under parentID.
func (st *Store) CreateLocalFolder(name, parentID, color string) Folder {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return Folder{}
	}
	if strings.TrimSpace(color) == "" {
		palette := []string{"amber", "sage", "sky", "rose", "violet", "teal"}
		st.nextSeq++
		color = palette[st.nextSeq%len(palette)]
	}
	var f Folder
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			created, err := cl.CreateFolder(ctx, trimmed, strings.TrimSpace(parentID), color)
			cancel()
			if err == nil && strings.TrimSpace(created.ID) != "" {
				f = created
			}
		}
	}
	if f.ID == "" {
		st.nextSeq++
		f = Folder{
			ID:       fmt.Sprintf("col_%d", st.nextSeq),
			ParentID: strings.TrimSpace(parentID),
			Name:     trimmed,
			Color:    color,
			Source:   "local",
		}
	}
	existing := append([]Folder(nil), st.Folders.Peek()...)
	existing = append(existing, f)
	st.Folders.Set(existing)
	st.Notify("已新建合集 " + f.Name)
	return f
}

// RenameFolder renames a local collection folder and updates its accent color.
func (st *Store) RenameFolder(folderID, name, color string) bool {
	fid := strings.TrimSpace(folderID)
	trimmedName := strings.TrimSpace(name)
	trimmedColor := strings.TrimSpace(color)
	if fid == "" || trimmedName == "" {
		return false
	}
	folders := append([]Folder(nil), st.Folders.Peek()...)
	idx := -1
	for i := range folders {
		if folders[i].ID == fid {
			if folders[i].EffectiveSource() == "zotero" {
				st.Notify("Zotero 只读档案不可重命名")
				return false
			}
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			updated, err := cl.RenameFolder(ctx, fid, trimmedName, trimmedColor)
			cancel()
			if err != nil {
				st.Notify("重命名合集失败: " + err.Error())
				return false
			}
			if updated.ID != "" {
				folders[idx] = updated
			} else {
				folders[idx].Name = trimmedName
				if trimmedColor != "" {
					folders[idx].Color = trimmedColor
				}
			}
		} else {
			folders[idx].Name = trimmedName
			if trimmedColor != "" {
				folders[idx].Color = trimmedColor
			}
		}
	} else {
		folders[idx].Name = trimmedName
		if trimmedColor != "" {
			folders[idx].Color = trimmedColor
		}
	}
	st.Folders.Set(folders)
	st.ManagingFolder.Set(false)
	st.ConfirmDeleteFolder.Set(false)
	st.Notify("已更新合集 " + trimmedName)
	return true
}

// DeleteFolder removes a local collection folder WITHOUT deleting any papers in the library.
// Child folders are re-parented to the deleted folder's parent, matching Rust `library.delete_folder`.
func (st *Store) DeleteFolder(folderID string) bool {
	fid := strings.TrimSpace(folderID)
	if fid == "" {
		return false
	}
	folders := st.Folders.Peek()
	var target *Folder
	for _, f := range folders {
		if f.ID == fid {
			cp := f
			target = &cp
			break
		}
	}
	if target == nil {
		return false
	}
	if target.EffectiveSource() == "zotero" {
		st.Notify("Zotero 只读档案不可删除")
		return false
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := cl.DeleteFolder(ctx, fid)
			cancel()
			if err != nil {
				st.Notify("删除合集失败: " + err.Error())
				return false
			}
		}
	}

	nextFolders := make([]Folder, 0, len(folders))
	for _, f := range folders {
		if f.ID == fid {
			continue
		}
		if f.ParentID == fid {
			f.ParentID = target.ParentID
		}
		nextFolders = append(nextFolders, f)
	}
	st.Folders.Set(nextFolders)

	mem := cloneMemberships(st.Memberships.Peek())
	for pid, fids := range mem {
		filtered := make([]string, 0, len(fids))
		for _, id := range fids {
			if id != fid {
				filtered = append(filtered, id)
			}
		}
		mem[pid] = filtered
	}
	st.Memberships.Set(mem)

	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		filtered := make([]string, 0, len(papers[i].FolderIDs))
		for _, id := range papers[i].FolderIDs {
			if id != fid {
				filtered = append(filtered, id)
			}
		}
		papers[i].FolderIDs = filtered
	}
	st.Papers.Set(papers)

	if st.LocalCursor.Peek() == fid {
		st.LocalCursor.Set(target.ParentID)
	}
	st.ManagingFolder.Set(false)
	st.ConfirmDeleteFolder.Set(false)
	st.Notify("已删除合集 " + target.Name + "（文献仍保留在总库）")
	return true
}

// DeletePaper removes a paper from PaperForge's local library (`library.delete`).
// Zotero-synced items are removed ONLY from PaperForge's index (never modifying Zotero).
func (st *Store) DeletePaper(paperID string) bool {
	p := st.FindPaper(paperID)
	if p == nil {
		return false
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := cl.DeletePaper(ctx, p.ID)
			cancel()
			if err != nil {
				st.Notify("删除文献失败: " + err.Error())
				return false
			}
		}
	}

	papers := st.Papers.Peek()
	nextPapers := make([]Paper, 0, len(papers))
	for _, item := range papers {
		if item.ID != p.ID {
			nextPapers = append(nextPapers, item)
		}
	}
	st.Papers.Set(nextPapers)

	mem := cloneMemberships(st.Memberships.Peek())
	delete(mem, p.ID)
	st.Memberships.Set(mem)

	basket := st.BasketIDs.Peek()
	if idx := slices.Index(basket, p.ID); idx >= 0 {
		nextBasket := append([]string(nil), basket[:idx]...)
		nextBasket = append(nextBasket, basket[idx+1:]...)
		st.BasketIDs.Set(nextBasket)
	}

	st.cacheMu.Lock()
	delete(st.structuredBlocks, p.ID)
	delete(st.notesByPaper, p.ID)
	delete(st.annotsByPaper, p.ID)
	delete(st.hydratedAnnots, p.ID)
	delete(st.hydratedNotes, p.ID)
	st.cacheMu.Unlock()

	if st.ActivePaperID.Peek() == p.ID {
		st.ActivePaperID.Set("")
	}
	st.ConfirmDeletePaperID.Set("")
	st.CloseReaderTab(p.ID)
	if p.IsZotero() {
		st.Notify("已从 PaperForge 移除 @" + p.EffectiveCiteKey() + "（未改动 Zotero 原库）")
	} else {
		st.Notify("已从文献库删除 @" + p.EffectiveCiteKey())
	}
	return true
}

// AttachLocalPDF attaches a local PDF file to paperID via `library.add_attachment`.
func (st *Store) AttachLocalPDF(paperID, pdfPath string) bool {
	p := st.FindPaper(paperID)
	trimmed := strings.TrimSpace(pdfPath)
	if p == nil || trimmed == "" {
		return false
	}
	mode := st.Config.Peek().ZoteroPDFMode
	if strings.TrimSpace(mode) == "" {
		mode = "link"
	}
	resolvedPath := trimmed
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			att, err := cl.AddAttachment(ctx, p.ID, trimmed, "main_pdf", mode)
			cancel()
			if err != nil {
				st.Notify("关联本地 PDF 失败: " + err.Error())
				return false
			}
			if strings.TrimSpace(att.AbsPath) != "" {
				resolvedPath = att.AbsPath
			}
		}
	}
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == p.ID {
			papers[i].HasPDF = true
			papers[i].PDFPath = resolvedPath
			break
		}
	}
	st.Papers.Set(papers)
	st.Notify("已为 @" + p.EffectiveCiteKey() + " 关联本地 PDF")
	return true
}

// ScanDuplicates queries `library.find_duplicates` (or runs deterministic in-memory DOI/title check in demo mode).
func (st *Store) ScanDuplicates() []DedupCandidate {
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			list, err := cl.FindDuplicates(ctx)
			cancel()
			if err != nil {
				st.Notify("重复文献扫描失败: " + err.Error())
				return nil
			}
			if list == nil {
				list = []DedupCandidate{}
			}
			st.Duplicates.Set(list)
			st.DuplicatesChecked.Set(true)
			if len(list) == 0 {
				st.Notify("扫描完成：当前文献库无重复条目")
			} else {
				st.Notify(fmt.Sprintf("发现 %d 组疑似重复文献", len(list)))
			}
			return list
		}
	}
	// Deterministic offline / demo duplicate detection by normalized DOI or identical lowercase title.
	papers := st.Papers.Peek()
	var cands []DedupCandidate
	for i := 0; i < len(papers); i++ {
		for j := i + 1; j < len(papers); j++ {
			a, b := papers[i], papers[j]
			if a.DOI != "" && strings.EqualFold(a.DOI, b.DOI) {
				cands = append(cands, DedupCandidate{
					PrimaryID: a.ID, SecondaryID: b.ID, Level: 2, Score: 1.0, Reason: "DOI 完全一致",
				})
			} else if strings.TrimSpace(a.Title) != "" && strings.EqualFold(strings.TrimSpace(a.Title), strings.TrimSpace(b.Title)) {
				cands = append(cands, DedupCandidate{
					PrimaryID: a.ID, SecondaryID: b.ID, Level: 4, Score: 0.98, Reason: "标题完全一致",
				})
			}
		}
	}
	if cands == nil {
		cands = []DedupCandidate{}
	}
	st.Duplicates.Set(cands)
	st.DuplicatesChecked.Set(true)
	if len(cands) == 0 {
		st.Notify("扫描完成：当前文献库无重复条目")
	} else {
		st.Notify(fmt.Sprintf("发现 %d 组疑似重复文献", len(cands)))
	}
	return cands
}

// IgnoreDuplicate marks a duplicate pair as intentionally distinct (`library.ignore_duplicate`).
func (st *Store) IgnoreDuplicate(primaryID, secondaryID, reason string) bool {
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := cl.IgnoreDuplicate(ctx, primaryID, secondaryID, reason)
			cancel()
			if err != nil {
				st.Notify("忽略重复项失败: " + err.Error())
				return false
			}
		}
	}
	cur := st.Duplicates.Peek()
	next := make([]DedupCandidate, 0, len(cur))
	for _, c := range cur {
		if (c.PrimaryID == primaryID && c.SecondaryID == secondaryID) ||
			(c.PrimaryID == secondaryID && c.SecondaryID == primaryID) {
			continue
		}
		next = append(next, c)
	}
	st.Duplicates.Set(next)
	st.Notify("已忽略该组重复提示")
	return true
}

// MergeDuplicate losslessly merges secondaryID into primaryID (`library.merge`).
func (st *Store) MergeDuplicate(primaryID, secondaryID string) bool {
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := cl.MergePapers(ctx, primaryID, secondaryID)
			if err == nil {
				_ = st.RefreshFromCore(ctx)
			}
			cancel()
			if err != nil {
				st.Notify("合并文献失败: " + err.Error())
				return false
			}
			st.ScanDuplicates()
			st.Notify("已完成无损合并，引用键与归档附件均已保留")
			return true
		}
	}
	// Demo/offline lossless merge fallback.
	st.DeletePaper(secondaryID)
	cur := st.Duplicates.Peek()
	next := make([]DedupCandidate, 0, len(cur))
	for _, c := range cur {
		if c.PrimaryID == secondaryID || c.SecondaryID == secondaryID {
			continue
		}
		next = append(next, c)
	}
	st.Duplicates.Set(next)
	st.Notify("已完成无损合并")
	return true
}

// AutoDetectZoteroDir runs `zotero.discover` (with standard home-path fallback when offline)
// and fills `SettingsZoteroDir` with the recommended Zotero data directory.
func (st *Store) AutoDetectZoteroDir() string {
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			rec, profiles, err := cl.ZoteroDiscover(ctx)
			cancel()
			if err == nil {
				found := strings.TrimSpace(rec)
				if found == "" && len(profiles) > 0 {
					found = strings.TrimSpace(profiles[0].DataDir)
				}
				if found != "" {
					st.SettingsZoteroDir.Set(found)
					st.Notify("已检测到 Zotero 目录：" + found)
					return found
				}
				st.Notify("未自动检测到本地 Zotero 数据目录，请点击「选择目录」手动指定")
				return ""
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		cand := filepath.Join(home, "Zotero")
		if info, statErr := os.Stat(filepath.Join(cand, "zotero.sqlite")); statErr == nil && !info.IsDir() {
			st.SettingsZoteroDir.Set(cand)
			st.Notify("已检测到 Zotero 目录：" + cand)
			return cand
		}
	}
	if st.demoMode {
		st.SettingsZoteroDir.Set("~/Zotero")
		st.Notify("已检测到 Zotero 目录：~/Zotero")
		return "~/Zotero"
	}
	st.Notify("未自动检测到本地 Zotero 数据目录，请点击「选择目录」手动指定")
	return ""
}

// RefreshPDFDoctor runs `pdf.doctor` honestly and stores the live availability report.
func (st *Store) RefreshPDFDoctor() PDFDoctorReport {
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			rep, err := cl.PDFDoctor(ctx)
			cancel()
			if err != nil && rep.Error == "" {
				rep.Error = err.Error()
			}
			st.PDFDoctorReport.Set(rep)
			st.PDFDoctorChecked.Set(true)
			return rep
		}
	}
	rep := PDFDoctorReport{
		Available: false,
		Message:   "未检测到 libpdfium（当前使用结构化/双语阅读模式）",
	}
	if st.demoMode {
		rep.SearchedPaths = []string{"~/.paperforge/lib/libpdfium.so"}
	}
	st.PDFDoctorReport.Set(rep)
	st.PDFDoctorChecked.Set(true)
	return rep
}

// AssignPaperToFolder links paperID into local folderID without duplicating membership.
func (st *Store) AssignPaperToFolder(paperID, folderID string) {
	if strings.TrimSpace(paperID) == "" || strings.TrimSpace(folderID) == "" {
		return
	}
	mem := cloneMemberships(st.Memberships.Peek())
	cur := mem[paperID]
	if !slices.Contains(cur, folderID) {
		mem[paperID] = append(cur, folderID)
		st.Memberships.Set(mem)
	}
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == paperID && !slices.Contains(papers[i].FolderIDs, folderID) {
			papers[i].FolderIDs = append(append([]string(nil), papers[i].FolderIDs...), folderID)
		}
	}
	st.Papers.Set(papers)

	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = cl.AssignPapers(ctx, folderID, []string{paperID})
			}()
		}
	}
	st.Notify("已加入合集")
}

// UnassignPaperFromFolder safely removes paperID from folderID ONLY — never deletes the paper from the library.
func (st *Store) UnassignPaperFromFolder(paperID, folderID string) {
	if strings.TrimSpace(paperID) == "" || strings.TrimSpace(folderID) == "" {
		return
	}
	mem := cloneMemberships(st.Memberships.Peek())
	if cur, ok := mem[paperID]; ok {
		filtered := make([]string, 0, len(cur))
		for _, id := range cur {
			if id != folderID {
				filtered = append(filtered, id)
			}
		}
		mem[paperID] = filtered
		st.Memberships.Set(mem)
	}
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == paperID {
			filtered := make([]string, 0, len(papers[i].FolderIDs))
			for _, id := range papers[i].FolderIDs {
				if id != folderID {
					filtered = append(filtered, id)
				}
			}
			papers[i].FolderIDs = filtered
		}
	}
	st.Papers.Set(papers)

	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = cl.UnassignPapers(ctx, folderID, []string{paperID})
			}()
		}
	}
	st.Notify("已从当前合集移出（文献仍保留在总库）")
}

// ToggleStar toggles a paper's starred flag.
func (st *Store) ToggleStar(paperID string) {
	papers := append([]Paper(nil), st.Papers.Peek()...)
	var next bool
	found := false
	for i := range papers {
		if papers[i].ID == paperID {
			papers[i].Starred = !papers[i].Starred
			next = papers[i].Starred
			found = true
			break
		}
	}
	if !found {
		return
	}
	st.Papers.Set(papers)
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = cl.SetFlags(ctx, paperID, nil, &next)
			}()
		}
	}
}

// ToggleCiteKeyPin toggles whether a paper's CiteKey is locked against regeneration.
func (st *Store) ToggleCiteKeyPin(paperID string) {
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == paperID {
			papers[i].CiteKeyPinned = !papers[i].CiteKeyPinned
			st.Papers.Set(papers)
			if papers[i].CiteKeyPinned {
				st.Notify("已锁定 CiteKey @" + papers[i].EffectiveCiteKey())
			} else {
				st.Notify("已解锁 CiteKey @" + papers[i].EffectiveCiteKey())
			}
			return
		}
	}
}

// ToggleBasket adds or removes paperID from the Citation Basket.
func (st *Store) ToggleBasket(paperID string) {
	cur := append([]string(nil), st.BasketIDs.Peek()...)
	if idx := slices.Index(cur, paperID); idx >= 0 {
		cur = append(cur[:idx], cur[idx+1:]...)
		st.BasketIDs.Set(cur)
		return
	}
	cur = append(cur, paperID)
	st.BasketIDs.Set(cur)
}

// ClearBasket empties the Citation Basket.
func (st *Store) ClearBasket() {
	st.BasketIDs.Set([]string{})
}

// FormatBasketBibliography renders all papers in BasketIDs using CiteStyle.
func (st *Store) FormatBasketBibliography(styleID string) string {
	ids := st.BasketIDs.Peek()
	var lines []string
	for idx, id := range ids {
		p := st.FindPaper(id)
		if p == nil {
			continue
		}
		entry := p.FormatBibliography(styleID)
		if strings.ToLower(styleID) == "bibtex" {
			lines = append(lines, entry)
		} else {
			lines = append(lines, fmt.Sprintf("[%d] %s", idx+1, entry))
		}
	}
	return strings.Join(lines, "\n")
}

// CurrentWorkspaceKey returns the active AsterLab workspace identifier (empty if unbound).
func (st *Store) CurrentWorkspaceKey() string {
	if st.Host.WorkspaceKey != nil {
		return strings.TrimSpace(st.Host.WorkspaceKey())
	}
	return ""
}

// RememberCurrentViewAsBookmark stores the current SourceMode + LocalCursor as
// an optional default view memory inside `~/.paperforge/config/plugin.json`.
func (st *Store) RememberCurrentViewAsBookmark() {
	key := st.CurrentWorkspaceKey()
	if key == "" {
		key = "default"
	}
	cfg := st.Config.Peek().Normalize()
	mode := st.SourceMode.Peek()
	folderID := ""
	if mode == "local" {
		folderID = st.LocalCursor.Peek()
	} else if mode == "zotero" {
		folderID = st.ZoteroCursor.Peek()
	}
	cfg.WorkspaceBookmarks[key] = ViewBookmark{
		SourceMode: mode,
		FolderID:   folderID,
	}
	st.Config.Set(cfg)
	if st.Runtime != nil && !st.demoMode {
		_ = st.Runtime.SaveConfig(cfg)
	}
	st.Notify("已记住为当前工作区默认视图")
}

// ApplyWorkspaceBookmark restores the optional bookmark for CurrentWorkspaceKey if set.
func (st *Store) ApplyWorkspaceBookmark() {
	key := st.CurrentWorkspaceKey()
	if key == "" {
		return
	}
	cfg := st.Config.Peek().Normalize()
	bm, ok := cfg.WorkspaceBookmarks[key]
	if !ok {
		return
	}
	if bm.SourceMode != "" {
		st.SourceMode.Set(bm.SourceMode)
	}
	if bm.SourceMode == "local" {
		st.LocalCursor.Set(bm.FolderID)
	} else if bm.SourceMode == "zotero" {
		st.ZoteroCursor.Set(bm.FolderID)
	}
}

// IngestCapturedText parses pasted DOI / PMID / arXiv / BibTeX into the library.
func (st *Store) IngestCapturedText(raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		st.Notify("请先粘贴 DOI / PMID / arXiv 或 BibTeX")
		return
	}
	folderID := ""
	if st.SourceMode.Peek() == "local" {
		folderID = st.LocalCursor.Peek()
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				_, _ = cl.IngestText(ctx, trimmed, folderID)
				_ = st.RefreshFromCore(ctx)
			}()
			st.CaptureText.Set("")
			st.CaptureOpen.Set(false)
			st.Notify("已提交文献导入任务")
			return
		}
	}
	// Deterministic local fallback / demo capture.
	st.nextSeq++
	doi := DetectDOI(trimmed)
	title := trimmed
	if len([]rune(title)) > 72 {
		title = string([]rune(title)[:72]) + "…"
	}
	if doi != "" {
		title = "Captured Article (" + doi + ")"
	}
	newPaper := Paper{
		ID:          fmt.Sprintf("PF_CAP_%d", st.nextSeq),
		CiteKey:     fmt.Sprintf("captured2026_%d", st.nextSeq),
		Title:       title,
		Authors:     []string{"Imported Reference"},
		FirstAuthor: "Imported Reference",
		Year:        2026,
		DOI:         doi,
		OCRStatus:   "pending",
		SourceKind:  "local",
		Unread:      true,
	}
	if folderID != "" {
		newPaper.FolderIDs = []string{folderID}
	}
	papers := append([]Paper{newPaper}, st.Papers.Peek()...)
	st.Papers.Set(papers)
	if folderID != "" {
		st.AssignPaperToFolder(newPaper.ID, folderID)
	}
	st.CaptureText.Set("")
	st.CaptureOpen.Set(false)
	st.Notify("已入库 @" + newPaper.CiteKey)
}

// IngestLocalFiles imports selected `.pdf` / `.bib` / `.ris` / `.nbib` paths.
func (st *Store) IngestLocalFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	folderID := ""
	if st.SourceMode.Peek() == "local" {
		folderID = st.LocalCursor.Peek()
	}
	cfg := st.Config.Peek()
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				for _, p := range paths {
					_, _ = cl.IngestFile(ctx, p, folderID, cfg.ZoteroPDFMode)
				}
				_ = st.RefreshFromCore(ctx)
			}()
			st.CaptureOpen.Set(false)
			st.Notify(fmt.Sprintf("已导入 %d 个本地文件", len(paths)))
			return
		}
	}
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for _, p := range paths {
		st.nextSeq++
		base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		newPaper := Paper{
			ID:          fmt.Sprintf("PF_FILE_%d", st.nextSeq),
			CiteKey:     fmt.Sprintf("file2026_%d", st.nextSeq),
			Title:       base,
			FirstAuthor: "Local PDF",
			Year:        2026,
			HasPDF:      strings.EqualFold(filepath.Ext(p), ".pdf"),
			PDFPath:     p,
			OCRStatus:   "pending",
			SourceKind:  "local",
			Unread:      true,
		}
		papers = append([]Paper{newPaper}, papers...)
	}
	st.Papers.Set(papers)
	st.CaptureOpen.Set(false)
	st.Notify(fmt.Sprintf("已导入 %d 个文件", len(paths)))
}

// AddAnnotation saves an annotation (highlight, translation, area, or note),
// updates the Markups signal, AND immediately appends a back-anchored Markdown
// quote (`paper://doc/<citekey>/page/<n>`) into NoteContent.
func (st *Store) AddAnnotation(annot Annotation) Annotation {
	p := st.FindPaper(annot.PaperID)
	if p == nil {
		return annot
	}
	st.nextSeq++
	if strings.TrimSpace(annot.ID) == "" {
		annot.ID = fmt.Sprintf("an_%d", st.nextSeq)
	}
	if annot.Page < 1 {
		annot.Page = max(1, st.ReaderPage.Peek())
	}
	if strings.TrimSpace(annot.Color) == "" {
		annot.Color = st.ReaderInk.Peek()
	}
	if strings.TrimSpace(annot.CreatedAt) == "" {
		annot.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	st.cacheMu.Lock()
	list := append([]Annotation(nil), st.annotsByPaper[p.ID]...)
	list = append(list, annot)
	st.annotsByPaper[p.ID] = list
	st.cacheMu.Unlock()

	if st.ReaderActiveID.Peek() == p.ID {
		st.ReaderAnnotations.Set(list)
	}

	// Update paper annotation count reactively.
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == p.ID {
			papers[i].AnnotationCount = len(list)
			break
		}
	}
	st.Papers.Set(papers)

	// Append back-anchored Markdown quote into pure-Markdown note immediately.
	anchor := fmt.Sprintf("[p.%d](paper://doc/%s/page/%d)", annot.Page, p.EffectiveCiteKey(), annot.Page)
	var mdLines []string
	if q := strings.TrimSpace(annot.Quote); q != "" {
		mdLines = append(mdLines, fmt.Sprintf("> \"%s\" — %s", q, anchor))
	} else {
		mdLines = append(mdLines, fmt.Sprintf("- 批注 %s", anchor))
	}
	if tr := strings.TrimSpace(annot.Translation); tr != "" {
		mdLines = append(mdLines, "  - 译文："+tr)
	}
	if cm := strings.TrimSpace(annot.Comment); cm != "" {
		mdLines = append(mdLines, "  - 想法："+cm)
	}

	curNote := st.NoteContent.Peek()
	if strings.TrimSpace(curNote) == "" {
		curNote = fmt.Sprintf("# %s · 精读笔记\n", p.EffectiveCiteKey())
	}
	if !strings.HasSuffix(curNote, "\n") {
		curNote += "\n"
	}
	nextNote := curNote + "\n" + strings.Join(mdLines, "\n") + "\n"
	st.NoteContent.Set(nextNote)
	st.SaveActiveNote(p.ID)

	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				// Note was already updated & persisted via SaveActiveNote above, so pass sync_to_note=false
				// to avoid writing a duplicate Markdown block concurrently.
				_, _ = cl.AnnotationUpsertWithSync(ctx, annot, false)
			}()
		}
	}
	return annot
}

// DeleteAnnotation removes annotID from the active paper's annotations.
func (st *Store) DeleteAnnotation(paperID, annotID string) {
	st.cacheMu.Lock()
	cur := st.annotsByPaper[paperID]
	next := make([]Annotation, 0, len(cur))
	for _, a := range cur {
		if a.ID != annotID {
			next = append(next, a)
		}
	}
	st.annotsByPaper[paperID] = next
	st.cacheMu.Unlock()
	if st.ReaderActiveID.Peek() == paperID {
		st.ReaderAnnotations.Set(next)
	}
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == paperID {
			papers[i].AnnotationCount = len(next)
			break
		}
	}
	st.Papers.Set(papers)
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = cl.AnnotationDelete(ctx, paperID, annotID)
			}()
		}
	}
}

// TranslateSelection translates selected text via Host.TranslateText (OMP `translate` role).
func (st *Store) TranslateSelection(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if st.Host.TranslateText != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if translated, err := st.Host.TranslateText(ctx, trimmed); err == nil && strings.TrimSpace(translated) != "" {
			st.ReaderInlineTransText.Set(translated)
			st.ReaderInlineTransOpen.Set(true)
			return translated
		}
	}
	// Check structured bilingual match for offline translation preview.
	if pid := st.ReaderActiveID.Peek(); pid != "" {
		for _, blk := range st.BlocksForPaper(pid) {
			if strings.Contains(blk.Source, trimmed) && strings.TrimSpace(blk.Target) != "" {
				st.ReaderInlineTransText.Set(blk.Target)
				st.ReaderInlineTransOpen.Set(true)
				return blk.Target
			}
		}
	}
	fallback := "请先在 AsterLab「模型与角色」中绑定 translate 角色以启用划词翻译。"
	st.ReaderInlineTransText.Set(fallback)
	st.ReaderInlineTransOpen.Set(true)
	return fallback
}

// OpenPaperURI parses BOTH canonical `paper://doc/<citekey>/page/<n>` AsterLink URIs
// and Rust `library.annotation_upsert` back-anchors (`paper://<citekey>?p=<n>&annot=<id>`),
// jumping the Darkline PDF Reader directly to that paper, page, and optional annotation.
func (st *Store) OpenPaperURI(rawURI string) bool {
	citeKey, page, annotID, ok := parsePaperURI(rawURI)
	if !ok || citeKey == "" {
		return false
	}
	p := st.FindPaper(citeKey)
	if p == nil {
		return false
	}
	if page < 1 {
		page = 1
	}
	st.SelectReaderPaper(p.ID, ReaderOpenOptions{
		Page:      page,
		AnnotID:   annotID,
		OpenNotes: annotID != "",
	})
	return true
}

// SelectReaderPaper switches or adds paperID to ReaderTabs and synchronizes page,
// persisted annotations (`library.annotations_list`), structured OCR blocks, and note
// without spawning an OS window (used both by OpenPDFReader and headless tests).
func (st *Store) SelectReaderPaper(paperID string, opts ReaderOpenOptions) {
	p := st.FindPaper(paperID)
	if p == nil {
		return
	}
	tabs := append([]string(nil), st.ReaderTabs.Peek()...)
	if !slices.Contains(tabs, p.ID) {
		tabs = append(tabs, p.ID)
		st.ReaderTabs.Set(tabs)
	}
	st.ReaderActiveID.Set(p.ID)
	if opts.Page > 0 {
		st.ReaderPage.Set(opts.Page)
	} else {
		st.ReaderPage.Set(1)
	}
	if opts.ViewMode != "" {
		st.ReaderViewMode.Set(opts.ViewMode)
	}
	if opts.PaperTheme != "" {
		st.ReaderPaperTheme.Set(opts.PaperTheme)
	}
	if opts.OpenNotes {
		st.ReaderNoteOpen.Set(true)
	}
	st.ReaderFocusedAnnotID.Set(strings.TrimSpace(opts.AnnotID))
	if strings.TrimSpace(opts.AnnotID) != "" {
		st.ReaderLeftOpen.Set(true)
		st.ReaderLeftTab.Set("markups")
	}
	st.ReaderSelectedBlock.Set("")
	st.ReaderInlineTransOpen.Set(false)
	st.ReaderInlineCommentOpen.Set(false)
	st.loadAnnotationsIntoSignals(p.ID)
	st.loadStructuredBlocksFromDisk(*p)
	st.loadNoteIntoSignals(*p)
	if !st.PDFDoctorChecked.Peek() {
		st.RefreshPDFDoctor()
	}
}

// RunCloudOCR starts real cloud OCR parsing (`ocr.parse`) for paperID in the background,
// streaming stage progress to ReaderOCRStatus and ALWAYS resetting ReaderOCRRunning on
// completion or error (never stuck spinning).
func (st *Store) RunCloudOCR(paperID string) {
	if st == nil || st.ReaderOCRRunning.Peek() {
		return
	}
	p := st.FindPaper(paperID)
	if p == nil {
		st.Notify("未找到待解析文献")
		return
	}
	cfg := st.Config.Peek().Normalize()
	if !cfg.OCRConfigured(st.Host.ResolveModelRole) {
		if st.OnOpenSettings != nil {
			st.OnOpenSettings()
		}
		st.Notify("请先在设置中配置云端 PaddleOCR 或 MinerU 凭据")
		return
	}
	if !p.HasPDF || strings.TrimSpace(p.PDFPath) == "" {
		st.Notify("请先在「原文」或「题录」中关联本地 PDF 文件后再解析")
		return
	}
	if st.demoMode {
		st.runDemoCloudOCR(*p)
		return
	}
	provider, providerCfg, err := buildOCRProviderConfig(cfg, st.Host.ResolveModelRole)
	if err != nil {
		st.Notify("云端解析无法启动：" + err.Error())
		return
	}
	if st.Runtime == nil {
		st.Notify("云端解析失败：PaperForge 运行时未初始化")
		return
	}
	cl := st.Runtime.Client()
	if cl == nil || !cl.Available() {
		st.Notify("云端解析失败：未检测到 paperforge-core 后端服务")
		return
	}

	st.ReaderOCRRunning.Set(true)
	st.ReaderOCRStatus.Set("正在提交云端解析…")
	st.Notify("开始云端解析 @" + p.EffectiveCiteKey())

	paperCopy := *p
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = st.executeCloudOCR(ctx, cl, paperCopy, provider, providerCfg)
	}()
}

// RunCloudOCRSync synchronously executes cloud OCR parsing for paperID (used by tests and CLI/host callers),
// guaranteeing ReaderOCRRunning is always reset on both success and error.
func (st *Store) RunCloudOCRSync(ctx context.Context, paperID string) error {
	if st == nil {
		return fmt.Errorf("store is nil")
	}
	p := st.FindPaper(paperID)
	if p == nil {
		return fmt.Errorf("paper not found: %s", paperID)
	}
	cfg := st.Config.Peek().Normalize()
	if !cfg.OCRConfigured(st.Host.ResolveModelRole) {
		st.Notify("请先在设置中配置云端 PaddleOCR 或 MinerU 凭据")
		return fmt.Errorf("cloud OCR credentials not configured")
	}
	if !p.HasPDF || strings.TrimSpace(p.PDFPath) == "" {
		st.Notify("请先关联本地 PDF 文件后再解析")
		return fmt.Errorf("paper has no local PDF attached")
	}
	if st.demoMode {
		st.runDemoCloudOCR(*p)
		return nil
	}
	provider, providerCfg, err := buildOCRProviderConfig(cfg, st.Host.ResolveModelRole)
	if err != nil {
		st.Notify("云端解析无法启动：" + err.Error())
		return err
	}
	if st.Runtime == nil {
		return fmt.Errorf("paperforge runtime not initialized")
	}
	cl := st.Runtime.Client()
	if cl == nil || !cl.Available() {
		err := fmt.Errorf("paperforge-core unavailable")
		st.Notify("云端解析失败：未检测到 paperforge-core 后端服务")
		return err
	}
	st.ReaderOCRRunning.Set(true)
	st.ReaderOCRStatus.Set("正在提交云端解析…")
	return st.executeCloudOCR(ctx, cl, *p, provider, providerCfg)
}

func (st *Store) executeCloudOCR(
	ctx context.Context,
	cl *CoreClient,
	p Paper,
	provider string,
	providerCfg map[string]any,
) error {
	defer dispatchUI(func() {
		st.ReaderOCRRunning.Set(false)
		st.ReaderOCRStatus.Set("")
	})

	bundleDir := ocrBundleDirFor(st.Runtime.VaultDir, p)
	res, err := cl.OCRParse(ctx, p.PDFPath, bundleDir, OCRParseOptions{
		Provider:       provider,
		ProviderConfig: providerCfg,
		DocID:          p.EffectiveCiteKey(),
		ExportMarkdown: true,
	}, func(ev Event) {
		msg := strings.TrimSpace(ev.Stage)
		if ev.State != "" {
			msg = msg + " · " + ev.State
		}
		if detail, ok := ev.Payload["message"].(string); ok && strings.TrimSpace(detail) != "" {
			msg = strings.TrimSpace(detail)
		}
		if msg != "" {
			dispatchUI(func() {
				st.ReaderOCRStatus.Set(msg)
			})
		}
	})
	if err != nil {
		errMsg := err.Error()
		dispatchUI(func() {
			st.Notify("云端解析失败：" + errMsg)
		})
		return err
	}

	var blocks []StructuredBlock
	if res.MarkdownPath != "" {
		if raw, readErr := os.ReadFile(res.MarkdownPath); readErr == nil && strings.TrimSpace(string(raw)) != "" {
			blocks = parseOCRMarkdownBlocks(p.ID, string(raw))
		}
	}

	updatedPaper := p
	updatedPaper.OCRStatus = "done"
	_, _ = cl.UpsertPaper(ctx, updatedPaper)

	dispatchUI(func() {
		if len(blocks) > 0 {
			st.cacheMu.Lock()
			st.structuredBlocks[p.ID] = blocks
			st.cacheMu.Unlock()
		}
		papers := append([]Paper(nil), st.Papers.Peek()...)
		for i := range papers {
			if papers[i].ID == p.ID {
				papers[i].OCRStatus = "done"
				break
			}
		}
		st.Papers.Set(papers)
		if res.PageCount > 0 && st.ReaderActiveID.Peek() == p.ID {
			st.ReaderPageCount.Set(res.PageCount)
		}
		st.Notify("云端深度解析完成 @" + p.EffectiveCiteKey())
	})
	return nil
}

func (st *Store) runDemoCloudOCR(p Paper) {
	st.ReaderOCRRunning.Set(true)
	st.ReaderOCRStatus.Set("正在解析结构化正文与图表…")
	blocks := []StructuredBlock{
		{
			ID:      "ocr_demo_" + p.ID + "_1",
			Page:    1,
			Heading: "1. Abstract & Injectable Design",
			Source:  p.Abstract,
			Target:  "可注射动态共价腙键交联支架在承重骨缺损中维持 28 天生理剪切模量与自愈合能力。",
		},
		{
			ID:            "ocr_demo_" + p.ID + "_2",
			Page:          3,
			Heading:       "2. Rheological Recovery",
			Source:        "Dynamic hydrazone networks recovered 94% storage modulus within 30 seconds after 300% strain.",
			Target:        "动态腙键网络在经历 300% 应变后 30 秒内恢复 94% 储能模量。",
			FigureLabel:   "Figure 1 · p.3",
			FigureCaption: "Cyclic strain-sweep self-healing rheology of injectable hydrazone scaffolds.",
		},
	}
	st.cacheMu.Lock()
	st.structuredBlocks[p.ID] = blocks
	st.cacheMu.Unlock()
	papers := append([]Paper(nil), st.Papers.Peek()...)
	for i := range papers {
		if papers[i].ID == p.ID {
			papers[i].OCRStatus = "done"
			break
		}
	}
	st.Papers.Set(papers)
	st.ReaderOCRRunning.Set(false)
	st.ReaderOCRStatus.Set("")
	st.Notify("云端深度解析完成 @" + p.EffectiveCiteKey())
}

// SearchOnline runs `ingest.search_online` for free-text academic lookup and populates OnlineSearchResults.
func (st *Store) SearchOnline(query string) {
	q := strings.TrimSpace(query)
	if q == "" {
		st.OnlineSearchResults.Set([]OnlineCandidate{})
		st.OnlineSearchQuery.Set("")
		return
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			st.OnlineSearchQuery.Set(q)
			st.OnlineSearchLoading.Set(true)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				cands, err := cl.SearchOnline(ctx, q, 6)
				dispatchUI(func() {
					st.OnlineSearchLoading.Set(false)
					if err != nil {
						st.Notify("在线检索失败：" + err.Error())
						return
					}
					if cands == nil {
						cands = []OnlineCandidate{}
					}
					st.OnlineSearchResults.Set(cands)
					if len(cands) == 0 {
						st.Notify("在线学术库未找到匹配候选，可尝试粘贴 DOI 或标题全称")
					}
				})
			}()
			return
		}
	}
	// Offline / demo fallback: surface capture curtain prefilled with query.
	st.CaptureText.Set(q)
	st.CaptureOpen.Set(true)
	st.Notify("已将检索词送入在线学术检索与抓取通道")
}

// SearchOnlineSync executes `ingest.search_online` synchronously (for hosts/tests).
func (st *Store) SearchOnlineSync(ctx context.Context, query string, limit int) ([]OnlineCandidate, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if st.Runtime == nil || st.demoMode {
		return nil, fmt.Errorf("paperforge-core unavailable")
	}
	cl := st.Runtime.Client()
	if cl == nil || !cl.Available() {
		return nil, fmt.Errorf("paperforge-core unavailable")
	}
	cands, err := cl.SearchOnline(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	st.OnlineSearchQuery.Set(q)
	st.OnlineSearchResults.Set(cands)
	return cands, nil
}

// IngestOnlineCandidate imports a candidate returned by `ingest.search_online` directly into the library.
func (st *Store) IngestOnlineCandidate(cand OnlineCandidate) {
	if strings.TrimSpace(cand.Paper.DOI) != "" {
		st.IngestCapturedText(cand.Paper.DOI)
		return
	}
	if st.Runtime != nil && !st.demoMode {
		if cl := st.Runtime.Client(); cl != nil && cl.Available() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			saved, err := cl.UpsertPaper(ctx, cand.Paper)
			if err == nil {
				_ = st.RefreshFromCore(ctx)
			}
			cancel()
			if err != nil {
				st.Notify("入库失败：" + err.Error())
				return
			}
			st.Notify("已一键入库 @" + saved.EffectiveCiteKey())
			return
		}
	}
	st.IngestCapturedText(cand.Paper.Title)
}

// CloseReaderTab removes paperID from ReaderTabs.
func (st *Store) CloseReaderTab(paperID string) {
	tabs := append([]string(nil), st.ReaderTabs.Peek()...)
	idx := slices.Index(tabs, paperID)
	if idx < 0 {
		return
	}
	tabs = append(tabs[:idx], tabs[idx+1:]...)
	st.ReaderTabs.Set(tabs)
	if st.ReaderActiveID.Peek() == paperID {
		if len(tabs) > 0 {
			st.SelectReaderPaper(tabs[0], ReaderOpenOptions{})
		} else {
			st.ReaderActiveID.Set("")
		}
	}
}

// --- Tree / Filter Pure Helpers ---

func cloneMemberships(src map[string][]string) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, v := range src {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func foldersForSource(all []Folder, source string) []Folder {
	var out []Folder
	for _, f := range all {
		if f.EffectiveSource() == source {
			out = append(out, f)
		}
	}
	return out
}

func childFolders(all []Folder, source, parentID string) []Folder {
	var out []Folder
	for _, f := range all {
		if f.EffectiveSource() == source && f.ParentID == parentID {
			out = append(out, f)
		}
	}
	return out
}

func folderBreadcrumb(all []Folder, folderID string) []Folder {
	if folderID == "" {
		return nil
	}
	byID := make(map[string]Folder, len(all))
	for _, f := range all {
		byID[f.ID] = f
	}
	var rev []Folder
	cur := folderID
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		f, ok := byID[cur]
		if !ok {
			break
		}
		rev = append(rev, f)
		cur = f.ParentID
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func descendantFolderSet(all []Folder, rootID string) map[string]bool {
	set := map[string]bool{rootID: true}
	changed := true
	for changed {
		changed = false
		for _, f := range all {
			if set[f.ParentID] && !set[f.ID] {
				set[f.ID] = true
				changed = true
			}
		}
	}
	return set
}

func paperInAnyFolder(p Paper, memberships map[string][]string, set map[string]bool) bool {
	for _, fid := range memberships[p.ID] {
		if set[fid] {
			return true
		}
	}
	for _, fid := range p.FolderIDs {
		if set[fid] {
			return true
		}
	}
	return false
}

func countPapersInFolder(papers []Paper, folders []Folder, memberships map[string][]string, folderID string) int {
	set := descendantFolderSet(folders, folderID)
	count := 0
	for _, p := range papers {
		if paperInAnyFolder(p, memberships, set) {
			count++
		}
	}
	return count
}

func filterVisiblePapers(
	papers []Paper,
	folders []Folder,
	memberships map[string][]string,
	sourceMode, localCursor, zoteroCursor, smartFilter, query string,
) []Paper {
	q := strings.ToLower(strings.TrimSpace(query))
	var scopeSet map[string]bool
	switch sourceMode {
	case "local":
		if localCursor != "" {
			scopeSet = descendantFolderSet(folders, localCursor)
		}
	case "zotero":
		if zoteroCursor != "" {
			scopeSet = descendantFolderSet(folders, zoteroCursor)
		}
	}

	var out []Paper
	for _, p := range papers {
		switch sourceMode {
		case "local":
			if scopeSet != nil {
				if !paperInAnyFolder(p, memberships, scopeSet) {
					continue
				}
			} else {
				// Root of 合集 shows all papers belonging to any local folder (or all papers if none assigned yet).
				localSet := map[string]bool{}
				for _, f := range folders {
					if f.EffectiveSource() == "local" {
						localSet[f.ID] = true
					}
				}
				if len(localSet) > 0 && !paperInAnyFolder(p, memberships, localSet) {
					continue
				}
			}
		case "zotero":
			if scopeSet != nil {
				if !paperInAnyFolder(p, memberships, scopeSet) {
					continue
				}
			} else if !p.IsZotero() {
				continue
			}
		}

		switch smartFilter {
		case "unread":
			if !p.Unread {
				continue
			}
		case "starred":
			if !p.Starred {
				continue
			}
		case "unparsed":
			if p.IsParsed() {
				continue
			}
		}

		if q != "" {
			hay := strings.ToLower(strings.Join([]string{
				p.Title, p.CiteKey, p.FirstAuthor, strings.Join(p.Authors, " "),
				p.Journal, p.DOI, p.CSTR, p.Abstract, strings.Join(p.Tags, " "),
			}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Starred != out[j].Starred {
			return out[i].Starred
		}
		return out[i].Year > out[j].Year
	})
	return out
}
