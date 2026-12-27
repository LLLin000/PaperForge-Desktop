package plugin

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"
)

func assertNoUntracked(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func makeDummyPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 240, 140))
	for y := 0; y < 140; y++ {
		for x := 0; x < 240; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 32, G: 36, B: 44, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode dummy png: %v", err)
	}
	return buf.Bytes()
}

func TestSidebarCollectionsZoteroDetailAndBasket(t *testing.T) {
	tokens.SetActiveLook(tokens.PresetPaper, false)
	defer tokens.SetActiveLook(tokens.PresetPaper, false)

	var insertedCite string
	var openedCtrlOTab string
	st := NewDemoStore()
	st.Host.InsertCitation = func(cite string) {
		insertedCite = cite
	}
	st.Host.OnOpenCtrlO = func(tab, _ string) {
		openedCtrlOTab = tab
	}

	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderSidebar(st, HostModeAsterLab)
	}, 360, 780, ui.TesterOptions{Dark: false})
	defer tt.Close()
	tt.Advance(200 * time.Millisecond)
	assertNoUntracked(t, tt)

	if !tt.HasText("全部") || !tt.HasText("合集") || !tt.HasText("Zotero") {
		t.Fatalf("expected [全部 | 合集 | Zotero] top switcher in sidebar")
	}

	// Switch to 合集 and drill down into 水凝胶骨再生 -> verify breadcrumb & subfolders.
	if err := tt.Click("合集"); err != nil {
		t.Fatalf("click 合集: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("水凝胶骨再生") || !tt.HasText("2026 综述写作") {
		t.Fatalf("expected top-level local collections")
	}

	if err := tt.Click("水凝胶骨再生"); err != nil {
		t.Fatalf("click 水凝胶骨再生: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.LocalCursor.Peek() != "col_bone" {
		t.Fatalf("expected LocalCursor=col_bone, got %q", st.LocalCursor.Peek())
	}
	if !tt.HasText("应力松弛机制") || !tt.HasText("体内成骨验证") {
		t.Fatalf("expected live current-level subfolders right above paper list")
	}

	// Create a new subfolder inline via + 子合集.
	if err := tt.Click("+ 子合集"); err != nil {
		t.Fatalf("click + 子合集: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	assertNoUntracked(t, tt)
	st.NewFolderName.Set("降解动力学")
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("降解动力学") {
		t.Fatalf("expected newly created subfolder 降解动力学")
	}

	// Safe 移出 removes paper from current collection WITHOUT deleting it from library!
	beforeCount := len(st.Papers.Peek())
	if err := tt.Click("移出"); err != nil {
		t.Fatalf("click 移出: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if len(st.Papers.Peek()) != beforeCount {
		t.Fatalf("移出 must NEVER delete paper from total library; got %d vs %d", len(st.Papers.Peek()), beforeCount)
	}

	// Switch to Zotero read-only shelf and pull Wang 2025 into a local collection via +合集.
	if err := tt.Click("Zotero"); err != nil {
		t.Fatalf("click Zotero: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("只读档案") || !tt.HasText("Biomaterials Lab") {
		t.Fatalf("expected Zotero read-only pill and root folders")
	}
	st.AssigningPaperID.Set("PF0004")
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if err := tt.Click("加入合集 2026 综述写作"); err != nil {
		t.Fatalf("click inline +合集 option: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	foundAssigned := false
	for _, fid := range st.Memberships.Peek()["PF0004"] {
		if fid == "col_review" {
			foundAssigned = true
		}
	}
	if !foundAssigned {
		t.Fatalf("expected PF0004 assigned to col_review via inline +合集 drawer")
	}

	// Open Basket sheet and test Ctrl+O dock button.
	if err := tt.Click("引文篮 2"); err != nil {
		t.Fatalf("click 引文篮: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !st.BasketOpen.Peek() || !tt.HasText("复制全部") {
		t.Fatalf("expected Basket spring sheet open")
	}
	if err := tt.Click("⌘O 全局检索"); err != nil {
		t.Fatalf("click ⌘O 全局检索: %v", err)
	}
	if openedCtrlOTab != "papers" {
		t.Fatalf("expected OnOpenCtrlO(papers), got %q", openedCtrlOTab)
	}
	st.BasketOpen.Set(false)

	// Open Detail Workbench for Smith 2025 (parsed) -> check all 4 tabs + CiteKey lock toggle.
	st.OpenPaperDetail("PF0001")
	tt.Advance(160 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("@smith2025gel") || !tt.HasText("阅读批注") {
		t.Fatalf("expected Detail Workbench header for smith2025gel")
	}

	for _, tabName := range []string{"图表", "笔记", "题录"} {
		if err := tt.Click(tabName); err != nil {
			t.Fatalf("click detail tab %s: %v", tabName, err)
		}
		tt.Advance(120 * time.Millisecond)
		assertNoUntracked(t, tt)
	}
	if !tt.HasText("在 Zotero 中打开") || !tt.HasText("实时引文预览") {
		t.Fatalf("expected Zotero jump and live citation preview in 题录 tab")
	}
	if err := tt.Click("插入宿主"); err != nil {
		t.Fatalf("click 插入宿主: %v", err)
	}
	if insertedCite != "[@smith2025gel]" {
		t.Fatalf("expected InsertCitation [@smith2025gel], got %q", insertedCite)
	}

	// Open unparsed Chen 2024 -> verify honest Cloud OCR gate.
	st.OpenPaperDetail("PF0002")
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("尚未完成云端深度解析") || !tt.HasText("前往设置配置 OCR") {
		t.Fatalf("expected honest Cloud OCR gate on unparsed Chen 2024")
	}

	// Verify Floating Style-A host mode renders cleanly with 0 untracked reads.
	st.ActivePaperID.Set("")
	ttFloat := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderSidebar(st, HostModeFloating)
	}, 360, 740, ui.TesterOptions{Dark: true})
	defer ttFloat.Close()
	ttFloat.Advance(180 * time.Millisecond)
	assertNoUntracked(t, ttFloat)
}

func TestSidebarAutoHidesZoteroWhenAbsent(t *testing.T) {
	st := NewStore(t.TempDir(), HostCallbacks{})
	st.Installed.Set(true)
	st.Papers.Set([]Paper{
		{ID: "PF1", CiteKey: "local2026", Title: "Local Only Study", Year: 2026, SourceKind: "local"},
	})
	st.Folders.Set([]Folder{
		{ID: "c1", Name: "我的课题", Color: "amber", Source: "local"},
	})

	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderSidebar(st, HostModeAsterLab)
	}, 360, 680, ui.TesterOptions{Dark: false})
	defer tt.Close()
	tt.Advance(160 * time.Millisecond)
	assertNoUntracked(t, tt)

	if tt.HasText("Zotero") {
		t.Fatalf("expected Zotero tab auto-hidden when zero Zotero folders/items exist")
	}
}

func TestSettingsUninstalledAndInstalledPersistence(t *testing.T) {
	vaultDir := t.TempDir()
	var savedCfg PluginConfig
	st := NewStore(vaultDir, HostCallbacks{
		ResolveModelRole: func(role string) string {
			if role == "translate" {
				return "qwen-plus (OMP)"
			}
			return ""
		},
	})

	// Confirm dormant: zero core client started before install.
	if st.Installed.Peek() {
		t.Fatalf("expected new store to start uninstalled")
	}
	if st.Runtime.Client() != nil {
		t.Fatalf("expected nil CoreClient when uninstalled")
	}

	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderSettings(st, false, func(cfg PluginConfig) {
			savedCfg = cfg
		})
	}, 860, 1180, ui.TesterOptions{Dark: false})
	defer tt.Close()
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)

	if !tt.HasText("PaperForge 文献工作台") || !tt.HasText("安装并启用") {
		t.Fatalf("expected crisp Install & Enable card when uninstalled")
	}

	// Click 安装并启用.
	if err := tt.Click("安装并启用"); err != nil {
		t.Fatalf("click 安装并启用: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)

	if !st.Installed.Peek() || !savedCfg.Installed {
		t.Fatalf("expected Installed=true after clicking 安装并启用")
	}
	if !tt.HasText("文档深度解析（OCR）") || !tt.HasText("文献库与阅读批注") || !tt.HasText("学术站点 API") {
		t.Fatalf("expected 3-section settings form when installed")
	}
	if !tt.HasText("待配置") {
		t.Fatalf("expected honest 待配置 status when no OCR credentials provided")
	}
	if !tt.HasText("qwen-plus (OMP)") {
		t.Fatalf("expected read-only OMP translate role display")
	}

	// Configure PaddleOCR -> status flips honestly to 已配置 and persists with 0600 mode.
	st.SettingsPaddleURL.Set("https://ocr.example.com/layout")
	st.SettingsPaddleToken.Set("secret-token-123")
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("已配置") {
		t.Fatalf("expected honest 已配置 status once PaddleOCR URL + Token set")
	}

	// Expand Advanced section.
	if err := tt.Click("高级"); err != nil {
		t.Fatalf("click 高级: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("停用插件") || !tt.HasText("LaTeX refs.bib 路径") {
		t.Fatalf("expected expanded Advanced controls")
	}

	// Save settings and verify atomic persistence at <vault>/config/plugin.json.
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click 保存设置: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)

	cfgPath := ConfigPath(vaultDir)
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("expected persisted config at %s: %v", cfgPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions for secret config file, got %o", info.Mode().Perm())
	}
	loaded, err := LoadConfig(vaultDir)
	if err != nil || !loaded.Installed || loaded.PaddleURL != "https://ocr.example.com/layout" {
		t.Fatalf("unexpected reloaded config: %+v err=%v", loaded, err)
	}
	if red := loaded.RedactedCopy(); red.PaddleToken != "[REDACTED]" {
		t.Fatalf("expected RedactedCopy to mask PaddleToken, got %q", red.PaddleToken)
	}
}

func TestSearchProviderAndCtrlOPreview(t *testing.T) {
	st := NewDemoStore()
	prov := NewSearchProvider(st)

	// Dormant check: returns completely empty when uninstalled.
	st.Installed.Set(false)
	empty := prov.Search(context.Background(), "hydrogel", 10)
	if len(empty.Papers) != 0 || len(empty.Evidence) != 0 || empty.OnlineLookupAvailable {
		t.Fatalf("expected empty SearchBundle when uninstalled, got %+v", empty)
	}

	// Active check: zero-syntax partitioned Papers + Evidence + DOI detection.
	st.Installed.Set(true)
	res := prov.Search(context.Background(), "10.1038/s41563-025-02104-x", 10)
	if res.DetectedDOI != "10.1038/s41563-025-02104-x" || len(res.Papers) != 1 || !res.OnlineLookupAvailable {
		t.Fatalf("unexpected DOI SearchBundle: %+v", res)
	}

	evRes := prov.Search(context.Background(), "42 s", 10)
	if len(evRes.Evidence) == 0 {
		t.Fatalf("expected evidence hits matching body/annotations for '42 s'")
	}

	// Render Ctrl+O preview in both 全部 (Top-3 cap) and 文献 tabs with 0 untracked reads.
	st.CtrlOTab.Set("all")
	st.CtrlOQuery.Set("")
	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderCtrlOPreview(st)
	}, 760, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Advance(180 * time.Millisecond)
	assertNoUntracked(t, tt)

	if !tt.HasText("试剂库") || !tt.HasText("动物房") || !tt.HasText("正文与批注片段") || !tt.HasText("查看全部 4 篇文献") {
		t.Fatalf("expected AsterLab Ctrl+O partitions, evidence block, and Top-3 cap button")
	}

	st.CtrlOQuery.Set("10.1038/s41563-025-02104-x")
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("已识别 DOI · 一键入库") {
		t.Fatalf("expected DOI fast-capture card in Ctrl+O preview")
	}
}

func TestDarklinePDFReaderModesAnnotationsAndOCRGate(t *testing.T) {
	st := NewDemoStore()
	st.ReaderRenderedPNG.Set(makeDummyPNGBytes(t))

	tt := ui.NewTesterWith(func() {
		tokens.ApplyThemes(ui.Current())
		RenderPDFReaderBody(st)
	}, 1140, 780, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Advance(200 * time.Millisecond)
	assertNoUntracked(t, tt)

	// Verify Dark Paper default + multi-PDF tabs + toolbar.
	if !tt.HasText("原版 PDF") || !tt.HasText("双语对照") || !tt.HasText("纯文重排") || !tt.HasText("暗纸") {
		t.Fatalf("expected Darkline toolbar controls")
	}

	// Switch to Bilingual mode and Sepia/Light paper themes.
	if err := tt.Click("双语对照"); err != nil {
		t.Fatalf("click 双语对照: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("天然细胞外基质表现出显著的粘弹性应力松弛行为") {
		t.Fatalf("expected aligned Chinese translation in Bilingual mode")
	}

	if err := tt.Click("羊皮纸"); err != nil {
		t.Fatalf("click 羊皮纸: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	assertNoUntracked(t, tt)
	if st.ReaderPaperTheme.Peek() != "sepia" {
		t.Fatalf("expected sepia paper theme")
	}

	// Select a block -> Translate via OMP translate role -> Save translation annotation -> verify Markups & .md sync!
	if err := tt.Click("选中段落 blk_smith_2"); err != nil {
		t.Fatalf("click reading block: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("译 · 划词翻译") || !tt.HasText("摘入 .md") {
		t.Fatalf("expected floating selection bar")
	}

	if err := tt.Click("译 · 划词翻译"); err != nil {
		t.Fatalf("click 译 · 划词翻译: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !st.ReaderInlineTransOpen.Peek() {
		t.Fatalf("expected inline translation card open")
	}

	beforeAnnots := len(st.ReaderAnnotations.Peek())
	if err := tt.Click("存为译文批注并同步 .md"); err != nil {
		t.Fatalf("click save translation annotation: %v", err)
	}
	tt.Advance(160 * time.Millisecond)
	assertNoUntracked(t, tt)

	if len(st.ReaderAnnotations.Peek()) != beforeAnnots+1 {
		t.Fatalf("expected annotation appended to Markups list")
	}
	if !strings.Contains(st.NoteContent.Peek(), "paper://doc/smith2025gel/page/4") {
		t.Fatalf("expected back-anchored Markdown link synced into NoteContent, got:\n%s", st.NoteContent.Peek())
	}

	// Verify AsterLink paper:// URI navigation jumps to page 7.
	if !st.OpenPaperURI("paper://doc/smith2025gel/page/7") || st.ReaderPage.Peek() != 7 {
		t.Fatalf("expected OpenPaperURI to jump reader to page 7, got page=%d", st.ReaderPage.Peek())
	}

	// Switch tab to unparsed Chen 2024 -> verify honest Cloud OCR gate banner!
	if err := tt.Click("chen2024matrix"); err != nil {
		t.Fatalf("click unparsed chen2024matrix tab: %v", err)
	}
	tt.Advance(160 * time.Millisecond)
	assertNoUntracked(t, tt)
	if !tt.HasText("前往配置 OCR") {
		t.Fatalf("expected honest Cloud OCR gate banner on unparsed Chen 2024")
	}
}

func TestCoreClientLazyZeroSpawnOnInit(t *testing.T) {
	cl := NewCoreClient(CoreClientOptions{
		BinaryPath: filepath.Join(t.TempDir(), "nonexistent-paperforge-core"),
		VaultDir:   t.TempDir(),
	})
	if cl.Running() {
		t.Fatalf("CoreClient must never spawn a child process on construction")
	}
	if err := cl.Close(); err != nil {
		t.Fatalf("Close on unstarted client failed: %v", err)
	}
}
