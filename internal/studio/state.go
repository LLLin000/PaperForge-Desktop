// Package studio implements Form 2 of PaperForge Desktop: the full Native
// Library, Screening SidePeek, Evidence & Cross-Paper Synthesis, Z1 Immersive
// Reader, and Unified Import Center built on AsterUI + MyGo with AsterLab's
// C1 Calm 90/10 monochrome paper aesthetic.
package studio

import (
	"fmt"
	"sort"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
)

// WorkspaceTab selects the active top-level workspace context in the Studio rail.
type WorkspaceTab string

const (
	TabLibrary  WorkspaceTab = "library"
	TabEvidence WorkspaceTab = "evidence"
	TabReader   WorkspaceTab = "reader"
)

// LibraryViewMode toggles between dense tabular screening and 2-column paper cards.
type LibraryViewMode string

const (
	ViewTable LibraryViewMode = "table"
	ViewCards LibraryViewMode = "cards"
)

// SmartView selects a built-in Organizer filter view.
type SmartView string

const (
	SmartAll           SmartView = "all"
	SmartUncategorized SmartView = "uncategorized"
	SmartMissingPDF    SmartView = "missing_pdf"
	SmartDuplicates    SmartView = "duplicates"
)

// ReadingMode selects one of the 3 clean reading views in the Z1 reader canvas.
type ReadingMode string

const (
	ModeStructured ReadingMode = "structured" // Z1 pure-paper structured reading
	ModeDualPDF    ReadingMode = "dual_pdf"   // Synchronized source + translation dual column
	ModeGallery    ReadingMode = "gallery"    // Native paper figure & table gallery
)

// ImportTab selects one of the 3 tabs inside the Unified Import Center modal.
type ImportTab string

const (
	ImportPDF    ImportTab = "pdf"
	ImportBatch  ImportTab = "batch"
	ImportZotero ImportTab = "zotero"
)

// ZoteroPreviewInfo summarizes a read-only lock-free scan of a Zotero data directory.
type ZoteroPreviewInfo struct {
	DataDir          string
	TotalItems       int
	TotalCollections int
	TotalAttachments int
	HasBBT           bool
	EstimatedSeconds float64
}

// ZoteroMigrateSummary reports the outcome of a lossless Zotero migration.
type ZoteroMigrateSummary struct {
	Imported          int
	SkippedExisting   int
	FoldersCreated    int
	AttachmentsLinked int
	CiteKeysPinned    int
	DurationMs        int64
	Warnings          []string
}

// CitationPreview holds formatted citation outputs for the currently selected style.
type CitationPreview struct {
	StyleID  string
	Plain    string
	Markdown string
	HTML     string
	RTF      string
}

// CapabilityPulse captures honest local library, semantic index, and reading-parse readiness.
type CapabilityPulse struct {
	LibraryReady  bool
	SemanticReady bool
	ReaderReady   bool
	PaperCount    int
	PDFCount      int
	ParsedCount   int
	BusyLabel     string
	BusyProgress  float32
}

// DocumentSection holds one structured heading and body paragraphs for Z1 reading.
type DocumentSection struct {
	ID         string
	Heading    string
	Level      int
	Page       int
	Paragraphs []string
}

// DocumentBundle is the Studio reader's lightweight DTO bridging structured OCR blocks
// and bilingual translation artifacts loaded from internal/engine.
type DocumentBundle struct {
	PaperKey       string
	Sections       []DocumentSection
	Translation    []engine.BilingualUnit
	Figures        []engine.PaperFigure
	HasTranslation bool
}

// BuildDocumentBundle converts engine OCR blocks and BundleArtifacts into a Studio DocumentBundle.
func BuildDocumentBundle(paperKey string, blocks []engine.OCRBlock, art engine.BundleArtifacts) *DocumentBundle {
	b := &DocumentBundle{
		PaperKey:       paperKey,
		Translation:    append([]engine.BilingualUnit(nil), art.BilingualUnits...),
		Figures:        append([]engine.PaperFigure(nil), art.Figures...),
		HasTranslation: art.HasTranslation || len(art.BilingualUnits) > 0,
	}

	var cur *DocumentSection
	flush := func() {
		if cur != nil && (cur.Heading != "" || len(cur.Paragraphs) > 0) {
			b.Sections = append(b.Sections, *cur)
		}
		cur = nil
	}

	for i, blk := range blocks {
		if blk.ObjectConsumed {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(blk.Role))
		if role == "header" || role == "footer" || role == "page_number" || role == "figure_inner_text" {
			continue
		}
		txt := strings.TrimSpace(blk.Text)
		if txt == "" {
			continue
		}
		isHeading := role == "heading" || role == "section_heading" || role == "title" || (blk.HeadingLevel != nil && *blk.HeadingLevel > 0)
		if isHeading {
			flush()
			lvl := 2
			if blk.HeadingLevel != nil && *blk.HeadingLevel > 0 {
				lvl = *blk.HeadingLevel
			}
			cur = &DocumentSection{
				ID:      fmt.Sprintf("sec_%d", i+1),
				Heading: txt,
				Level:   lvl,
				Page:    blk.Page,
			}
			continue
		}
		if cur == nil {
			cur = &DocumentSection{
				ID:      fmt.Sprintf("sec_%d", i+1),
				Heading: "正文",
				Level:   2,
				Page:    blk.Page,
			}
		}
		cur.Paragraphs = append(cur.Paragraphs, txt)
	}
	flush()
	return b
}

// Actions wires Studio UI interactions back to the desktop host application.
type Actions struct {
	OnSearch            func(query string, folderID string, smart SmartView)
	OnSelectPaper       func(paperID string)
	OnOpenReader        func(paperID string)
	OnSummonFloatBook   func()
	OnSyncZotero        func() // Kept compatible with existing cmd/paperforge-desktop wiring
	OnImportPDF         func(pdfPath string, folderID string, mode library.ArchiveMode)
	OnImportBatch       func(rawText string, folderID string)
	OnPreviewZotero     func(dataDir string)
	OnMigrateZotero     func(dataDir string, mode library.ArchiveMode)
	OnCreateFolder      func(name, parentID string)
	OnDeleteFolder      func(folderID string)
	OnAssignFolder      func(folderID string, paperIDs []string)
	OnMergeDuplicate    func(primaryID, secondaryID string)
	OnIgnoreDuplicate   func(primaryID, secondaryID string)
	OnPinCiteKey        func(paperID, citeKey string, pinned bool)
	OnEnrichPaper       func(paperID string)
	OnFormatCitation    func(paperIDs []string, styleID string) CitationPreview
	OnCopyText          func(text string, label string)
	OnExportBibTeX      func(paperIDs []string)
	OnRegisterBibExport func(folderID, outputPath string)
	OnEvidenceSearch    func(query string)
	OnRunOCR            func(paperID string)
	OnInsertCite        func(citeKey string)
	OnApplyPreset       func(preset string)
	OnToggleDark        func()
}

// State holds all reactive MyGo Signals for the Main Studio window.
// All mutations from background goroutines MUST be marshaled via mygo.RunOnMain.
type State struct {
	ActiveTab            *ui.Signal[WorkspaceTab]
	WorkspaceLabel       *ui.Signal[string]
	LibraryPapers        *ui.Signal[[]library.Paper]
	Papers               *ui.Signal[[]engine.PaperSummary]
	OrgTree              *ui.Signal[library.OrgTree]
	Duplicates           *ui.Signal[[]library.DedupCandidate]
	SelectedFolderID     *ui.Signal[string]
	SmartView            *ui.Signal[SmartView]
	ViewMode             *ui.Signal[LibraryViewMode]
	SearchQuery          *ui.Signal[string]
	CheckedIDs           *ui.Signal[map[string]bool]
	SelectedPaper        *ui.Signal[*library.Paper]
	SelectedKey          *ui.Signal[string]
	ScreeningOpen        *ui.Signal[bool]
	ActiveCard           *ui.Signal[*engine.PaperCard]
	ActiveBundle         *ui.Signal[*DocumentBundle]
	OpenTabs             *ui.Signal[[]library.Paper]
	ReadingMode          *ui.Signal[ReadingMode]
	MemoryOpen           *ui.Signal[bool]
	CitationStyleID      *ui.Signal[string]
	CitationPreview      *ui.Signal[CitationPreview]
	EvidenceQuery        *ui.Signal[string]
	EvidenceResults      *ui.Signal[[]engine.EvidenceResult]
	ImportOpen           *ui.Signal[bool]
	ImportTab            *ui.Signal[ImportTab]
	ImportPDFPath        *ui.Signal[string]
	ImportBatchText      *ui.Signal[string]
	ImportArchiveMode    *ui.Signal[library.ArchiveMode]
	ImportZoteroDir      *ui.Signal[string]
	ZoteroPreview        *ui.Signal[*ZoteroPreviewInfo]
	ZoteroReport         *ui.Signal[*ZoteroMigrateSummary]
	ImportBusy           *ui.Signal[bool]
	ImportStatus         *ui.Signal[string]
	SettingsOpen         *ui.Signal[bool]
	SettingsAdvancedOpen *ui.Signal[bool]
	NewFolderOpen        *ui.Signal[bool]
	NewFolderName        *ui.Signal[string]
	BibExports           *ui.Signal[[]library.BibExportTarget]
	BibExportPath        *ui.Signal[string]
	PresetKey            *ui.Signal[string]
	DarkMode             *ui.Signal[bool]
	Pulse                *ui.Signal[CapabilityPulse]

	Lightbox *uikit.LightboxState
	ImgCache *uikit.ImageCache
	Layers   uikit.LayerStack
	Actions  Actions

	// Pooled ephemeral UI signals so interactive buttons preserve state cleanly.
	citeKeyDraft       *ui.Signal[string]
	copyPlainDone      *ui.Signal[bool]
	copyMarkdownDone   *ui.Signal[bool]
	copyRTFDone        *ui.Signal[bool]
	copyReaderCiteDone *ui.Signal[bool]
}

// NewState initializes a ready-to-render Studio window state with scholarly defaults.
func NewState(actions Actions) *State {
	cache := uikit.NewImageCache(48)
	return &State{
		ActiveTab:            ui.NewSignal(TabLibrary),
		WorkspaceLabel:       ui.NewSignal("文献库"),
		LibraryPapers:        ui.NewSignalFunc[[]library.Paper](nil, nil),
		Papers:               ui.NewSignalFunc[[]engine.PaperSummary](nil, nil),
		OrgTree:              ui.NewSignalFunc(library.OrgTree{}, nil),
		Duplicates:           ui.NewSignalFunc[[]library.DedupCandidate](nil, nil),
		SelectedFolderID:     ui.NewSignal(""),
		SmartView:            ui.NewSignal(SmartAll),
		ViewMode:             ui.NewSignal(ViewTable),
		SearchQuery:          ui.NewSignal(""),
		CheckedIDs:           ui.NewSignalFunc(map[string]bool{}, nil),
		SelectedPaper:        ui.NewSignalFunc[*library.Paper](nil, nil),
		SelectedKey:          ui.NewSignal(""),
		ScreeningOpen:        ui.NewSignal(false),
		ActiveCard:           ui.NewSignalFunc[*engine.PaperCard](nil, nil),
		ActiveBundle:         ui.NewSignalFunc[*DocumentBundle](nil, nil),
		OpenTabs:             ui.NewSignalFunc[[]library.Paper](nil, nil),
		ReadingMode:          ui.NewSignal(ModeStructured),
		MemoryOpen:           ui.NewSignal(false),
		CitationStyleID:      ui.NewSignal("gbt7714-2025"),
		CitationPreview:      ui.NewSignal(CitationPreview{StyleID: "gbt7714-2025"}),
		EvidenceQuery:        ui.NewSignal(""),
		EvidenceResults:      ui.NewSignalFunc[[]engine.EvidenceResult](nil, nil),
		ImportOpen:           ui.NewSignal(false),
		ImportTab:            ui.NewSignal(ImportPDF),
		ImportPDFPath:        ui.NewSignal(""),
		ImportBatchText:      ui.NewSignal(""),
		ImportArchiveMode:    ui.NewSignal(library.ArchiveCopy),
		ImportZoteroDir:      ui.NewSignal(""),
		ZoteroPreview:        ui.NewSignalFunc[*ZoteroPreviewInfo](nil, nil),
		ZoteroReport:         ui.NewSignalFunc[*ZoteroMigrateSummary](nil, nil),
		ImportBusy:           ui.NewSignal(false),
		ImportStatus:         ui.NewSignal(""),
		SettingsOpen:         ui.NewSignal(false),
		SettingsAdvancedOpen: ui.NewSignal(false),
		NewFolderOpen:        ui.NewSignal(false),
		NewFolderName:        ui.NewSignal(""),
		BibExports:           ui.NewSignalFunc[[]library.BibExportTarget](nil, nil),
		BibExportPath:        ui.NewSignal(""),
		PresetKey:            ui.NewSignal(string(tokens.PresetPaper)),
		DarkMode:             ui.NewSignal(false),
		Pulse:                ui.NewSignal(CapabilityPulse{LibraryReady: true}),

		Lightbox: uikit.NewLightboxState(cache),
		ImgCache: cache,
		Actions:  actions,

		citeKeyDraft:       ui.NewSignal(""),
		copyPlainDone:      ui.NewSignal(false),
		copyMarkdownDone:   ui.NewSignal(false),
		copyRTFDone:        ui.NewSignal(false),
		copyReaderCiteDone: ui.NewSignal(false),
	}
}

// SetLibraryPapers replaces the active library rows and keeps derived summary
// projections and coverage metrics synchronized.
func (st *State) SetLibraryPapers(papers []library.Paper) {
	cp := make([]library.Paper, len(papers))
	summaries := make([]engine.PaperSummary, len(papers))
	pdfCount := 0
	parsedCount := 0
	selID := ""
	if cur := st.SelectedPaper.Peek(); cur != nil {
		selID = cur.ID
	}
	var refreshedSel *library.Paper

	for i, p := range papers {
		cp[i] = p
		summaries[i] = p.ToPaperSummary()
		if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
			pdfCount++
		}
		if isPaperParsed(p) {
			parsedCount++
		}
		if selID != "" && p.ID == selID {
			pCopy := p
			refreshedSel = &pCopy
		}
	}

	st.LibraryPapers.Set(cp)
	st.Papers.Set(summaries)

	pulse := st.Pulse.Peek()
	pulse.LibraryReady = true
	pulse.PaperCount = len(cp)
	pulse.PDFCount = pdfCount
	pulse.ParsedCount = parsedCount
	st.Pulse.Set(pulse)

	if refreshedSel != nil {
		st.SelectedPaper.Set(refreshedSel)
		st.citeKeyDraft.Set(refreshedSel.CiteKey)
	}
}

// OpenPaperForReading activates the Reader workspace for paper p, appending or
// refreshing its tab and populating the active PaperCard and DocumentBundle.
func (st *State) OpenPaperForReading(p library.Paper, card *engine.PaperCard, bundle *DocumentBundle) {
	pCopy := p
	tabs := append([]library.Paper(nil), st.OpenTabs.Peek()...)
	found := false
	for i := range tabs {
		if tabs[i].ID == pCopy.ID {
			tabs[i] = pCopy
			found = true
			break
		}
	}
	if !found {
		const maxTabs = 12
		if len(tabs) >= maxTabs {
			tabs = tabs[1:]
		}
		tabs = append(tabs, pCopy)
	}
	st.OpenTabs.Set(tabs)

	if card == nil {
		card = pCopy.ToPaperCard()
	}
	if bundle != nil && len(card.Figures) == 0 && len(bundle.Figures) > 0 {
		cardCopy := *card
		cardCopy.Figures = append([]engine.PaperFigure(nil), bundle.Figures...)
		card = &cardCopy
	}

	st.SelectedPaper.Set(&pCopy)
	st.SelectedKey.Set(effectivePaperKey(pCopy))
	st.citeKeyDraft.Set(pCopy.CiteKey)
	st.ActiveCard.Set(card)
	st.ActiveBundle.Set(bundle)
	st.ScreeningOpen.Set(false)
	st.ActiveTab.Set(TabReader)
}

// CloseReaderTab removes paperID from open reader tabs and falls back cleanly.
func (st *State) CloseReaderTab(paperID string) {
	curTabs := st.OpenTabs.Peek()
	next := make([]library.Paper, 0, len(curTabs))
	closedIdx := -1
	for i, tab := range curTabs {
		if tab.ID == paperID {
			closedIdx = i
			continue
		}
		next = append(next, tab)
	}
	st.OpenTabs.Set(next)
	if len(next) == 0 {
		if st.ActiveTab.Peek() == TabReader {
			st.ActiveTab.Set(TabLibrary)
		}
		return
	}
	if sel := st.SelectedPaper.Peek(); sel != nil && sel.ID == paperID {
		idx := closedIdx
		if idx >= len(next) {
			idx = len(next) - 1
		}
		if idx < 0 {
			idx = 0
		}
		target := next[idx]
		st.OpenPaperForReading(target, target.ToPaperCard(), nil)
		if st.Actions.OnOpenReader != nil {
			st.Actions.OnOpenReader(target.ID)
		}
	}
}

// ToggleChecked toggles selection membership for paper id in the bulk action dock.
func (st *State) ToggleChecked(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	prev := st.CheckedIDs.Peek()
	next := make(map[string]bool, len(prev)+1)
	for k, v := range prev {
		if v {
			next[k] = true
		}
	}
	if next[id] {
		delete(next, id)
	} else {
		next[id] = true
	}
	st.CheckedIDs.Set(next)
}

// ClearChecked clears all checked paper rows and dismisses the floating selection dock.
func (st *State) ClearChecked() {
	st.CheckedIDs.Set(map[string]bool{})
}

// CheckedPaperIDs returns checked paper IDs in deterministic library order.
func (st *State) CheckedPaperIDs() []string {
	checked := st.CheckedIDs.Peek()
	if len(checked) == 0 {
		return nil
	}
	papers := st.LibraryPapers.Peek()
	seen := make(map[string]bool, len(checked))
	out := make([]string, 0, len(checked))
	for _, p := range papers {
		if checked[p.ID] {
			out = append(out, p.ID)
			seen[p.ID] = true
		}
	}
	var extras []string
	for id, ok := range checked {
		if ok && !seen[id] {
			extras = append(extras, id)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

// SelectPaper focuses paper p, opens the Screening SidePeek, and triggers host lookup.
func (st *State) SelectPaper(p library.Paper) {
	pCopy := p
	st.SelectedPaper.Set(&pCopy)
	st.SelectedKey.Set(effectivePaperKey(pCopy))
	st.citeKeyDraft.Set(pCopy.CiteKey)
	st.ScreeningOpen.Set(true)
	if st.Actions.OnFormatCitation != nil {
		prev := st.Actions.OnFormatCitation([]string{pCopy.ID}, st.CitationStyleID.Peek())
		if prev.StyleID == "" {
			prev.StyleID = st.CitationStyleID.Peek()
		}
		st.CitationPreview.Set(prev)
	}
	if st.Actions.OnSelectPaper != nil {
		st.Actions.OnSelectPaper(pCopy.ID)
	}
}

// citationStyleOptions returns the 8 canonical scholarly citation styles.
func citationStyleOptions() []components.SelectOption[string] {
	return []components.SelectOption[string]{
		{Value: "gbt7714-2025", Label: "GB/T 7714-2025"},
		{Value: "nature", Label: "Nature"},
		{Value: "apa-7", Label: "APA 7th"},
		{Value: "ieee", Label: "IEEE"},
		{Value: "vancouver", Label: "Vancouver"},
		{Value: "science", Label: "Science"},
		{Value: "cell", Label: "Cell"},
		{Value: "chicago-18", Label: "Chicago 18th"},
	}
}

func citationStyleLabel(styleID string) string {
	for _, opt := range citationStyleOptions() {
		if opt.Value == styleID {
			return opt.Label
		}
	}
	if strings.TrimSpace(styleID) == "" {
		return "GB/T 7714-2025"
	}
	return styleID
}

func effectivePaperKey(p library.Paper) string {
	if k := strings.TrimSpace(p.CiteKey); k != "" {
		return k
	}
	return strings.TrimSpace(p.ID)
}

func isPaperParsed(p library.Paper) bool {
	s := strings.ToLower(strings.TrimSpace(p.OCRStatus))
	d := strings.ToLower(strings.TrimSpace(p.DeepReadingStatus))
	return s == "done" || s == "ready" || s == "completed" || d == "done" || d == "ready" || d == "completed"
}

func paperCompletenessFraction(p library.Paper) float32 {
	score := float32(0.20) // base bibliographic record
	if strings.TrimSpace(p.DOI) != "" || strings.TrimSpace(p.PMID) != "" || strings.TrimSpace(p.ArXivID) != "" || strings.TrimSpace(p.CSTR) != "" {
		score += 0.15
	}
	if strings.TrimSpace(p.Abstract) != "" {
		score += 0.15
	}
	if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
		score += 0.25
	}
	if isPaperParsed(p) {
		score += 0.25
	}
	if score > 1 {
		return 1
	}
	return score
}

// resolveCitationPreview computes a live formatted citation preview using the host
// callback when available, or a deterministic local scholarly fallback otherwise.
func (st *State) resolveCitationPreview(p library.Paper, styleID string) CitationPreview {
	if cached := st.CitationPreview.Peek(); cached.StyleID == styleID && strings.TrimSpace(cached.Plain) != "" {
		// Check if cached belongs to this paper when no callback is wired.
		if st.Actions.OnFormatCitation == nil && strings.Contains(cached.Plain, p.Title) {
			return cached
		}
	}
	if st.Actions.OnFormatCitation != nil {
		prev := st.Actions.OnFormatCitation([]string{p.ID}, styleID)
		if strings.TrimSpace(prev.Plain) != "" || strings.TrimSpace(prev.Markdown) != "" {
			if prev.StyleID == "" {
				prev.StyleID = styleID
			}
			return prev
		}
	}
	return fallbackCitationPreview(p, styleID)
}

func fallbackCitationPreview(p library.Paper, styleID string) CitationPreview {
	authors := strings.TrimRight(strings.TrimSpace(p.AuthorsShort()), ".")
	if authors == "" {
		authors = "Unknown"
	}
	journal := strings.TrimSpace(p.Journal)
	yearStr := ""
	if p.Year > 0 {
		yearStr = fmt.Sprintf("%d", p.Year)
	}
	volPages := formatVolIssuePages(p)

	var plain string
	switch styleID {
	case "nature", "science", "cell":
		parts := []string{authors + ".", p.Title + "."}
		if journal != "" {
			parts = append(parts, journal)
		}
		if volPages != "" {
			parts = append(parts, volPages)
		}
		if yearStr != "" {
			parts = append(parts, fmt.Sprintf("(%s).", yearStr))
		}
		plain = strings.Join(parts, " ")
	case "apa-7":
		plain = fmt.Sprintf("%s (%s). %s. %s", authors, yearStr, p.Title, journal)
		if volPages != "" {
			plain += ", " + volPages
		}
		plain += "."
	case "ieee":
		plain = fmt.Sprintf("%s, \"%s,\" %s", authors, p.Title, journal)
		if volPages != "" {
			plain += ", " + volPages
		}
		if yearStr != "" {
			plain += ", " + yearStr
		}
		plain += "."
	default: // gbt7714-2025, vancouver, chicago-18
		typeMark := "[J]"
		if p.ItemType == library.ItemPreprint {
			typeMark = "[EB/OL]"
		} else if p.ItemType == library.ItemConferencePaper {
			typeMark = "[C]"
		} else if p.ItemType == library.ItemBook {
			typeMark = "[M]"
		} else if p.ItemType == library.ItemThesis {
			typeMark = "[D]"
		}
		plain = fmt.Sprintf("%s. %s%s. %s, %s", authors, p.Title, typeMark, journal, yearStr)
		if volPages != "" {
			plain += ", " + volPages
		}
		plain += "."
		if p.DOI != "" {
			plain += " DOI:" + p.DOI + "."
		}
		if p.CSTR != "" {
			plain += " CSTR:" + p.CSTR + "."
		}
	}

	key := effectivePaperKey(p)
	md := fmt.Sprintf("%s ([@%s])", plain, key)
	if p.DOI != "" {
		md = fmt.Sprintf("%s ([DOI](https://doi.org/%s))", plain, p.DOI)
	}
	rtf := `{\rtf1\ansi ` + strings.ReplaceAll(plain, `\`, `\\`) + `}`
	return CitationPreview{
		StyleID:  styleID,
		Plain:    plain,
		Markdown: md,
		HTML:     "<p>" + plain + "</p>",
		RTF:      rtf,
	}
}

func formatVolIssuePages(p library.Paper) string {
	var b strings.Builder
	if v := strings.TrimSpace(p.Volume); v != "" {
		b.WriteString(v)
		if iss := strings.TrimSpace(p.Issue); iss != "" {
			b.WriteString("(")
			b.WriteString(iss)
			b.WriteString(")")
		}
	}
	if pg := strings.TrimSpace(p.Pages); pg != "" {
		if b.Len() > 0 {
			b.WriteString(": ")
		}
		b.WriteString(pg)
	}
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// reactivePapers reads LibraryPapers, falling back gracefully to legacy Engine PaperSummary
// records so existing main.go bindings render cleanly prior to full store cutover.
func (st *State) reactivePapers() []library.Paper {
	if lp := st.LibraryPapers.Get(); len(lp) > 0 {
		return lp
	}
	legacy := st.Papers.Get()
	if len(legacy) == 0 {
		return nil
	}
	out := make([]library.Paper, len(legacy))
	for i, s := range legacy {
		creators := make([]library.Creator, 0, len(s.Authors))
		for _, a := range s.Authors {
			creators = append(creators, library.ParseCreatorString(a))
		}
		id := s.ZoteroKey
		if id == "" {
			id = s.CitationKey
		}
		out[i] = library.Paper{
			ID:               id,
			CiteKey:          s.EffectiveCiteKey(),
			ItemType:         library.ItemJournalArticle,
			Title:            s.Title,
			Creators:         creators,
			FirstAuthor:      s.FirstAuthor,
			Year:             s.Year,
			Journal:          s.Journal,
			DOI:              s.DOI,
			PMID:             s.PMID,
			Abstract:         s.Abstract,
			ImpactFactor:     s.ImpactFactor,
			JournalPartition: s.JournalPartition,
			HasPDF:           s.HasPDF,
			PDFPath:          s.PDFPath,
			OCRStatus:        s.OCRStatus,
		}
	}
	return out
}

func paperInFolder(p library.Paper, folderID string, tree library.OrgTree) bool {
	for _, fid := range p.FolderIDs {
		if fid == folderID {
			return true
		}
	}
	if tree.Memberships != nil {
		for _, fid := range tree.Memberships[p.ID] {
			if fid == folderID {
				return true
			}
		}
	}
	return false
}

func paperHasAnyFolder(p library.Paper, tree library.OrgTree) bool {
	if len(p.FolderIDs) > 0 {
		return true
	}
	if tree.Memberships != nil && len(tree.Memberships[p.ID]) > 0 {
		return true
	}
	return false
}

// reactiveFilteredPapers filters library papers by active folder, smart view, and search query.
func (st *State) reactiveFilteredPapers() []library.Paper {
	all := st.reactivePapers()
	folderID := strings.TrimSpace(st.SelectedFolderID.Get())
	smart := st.SmartView.Get()
	query := strings.ToLower(strings.TrimSpace(st.SearchQuery.Get()))
	tree := st.OrgTree.Get()

	out := make([]library.Paper, 0, len(all))
	for _, p := range all {
		if folderID != "" {
			if !paperInFolder(p, folderID, tree) {
				continue
			}
		} else {
			switch smart {
			case SmartUncategorized:
				if paperHasAnyFolder(p, tree) {
					continue
				}
			case SmartMissingPDF:
				if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
					continue
				}
			}
		}
		if query != "" {
			hay := strings.ToLower(strings.Join([]string{
				p.Title, p.CiteKey, p.Journal, p.FirstAuthor, p.DOI, p.PMID, p.ArXivID, p.CSTR, p.Abstract,
				strings.Join(p.AuthorsList(), " "),
			}, " "))
			if !strings.Contains(hay, query) {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func findPaperByID(papers []library.Paper, id string) *library.Paper {
	for i := range papers {
		if papers[i].ID == id || papers[i].CiteKey == id {
			p := papers[i]
			return &p
		}
	}
	return nil
}

func (st *State) triggerSearch() {
	if st.Actions.OnSearch != nil {
		st.Actions.OnSearch(st.SearchQuery.Peek(), st.SelectedFolderID.Peek(), st.SmartView.Peek())
	}
}
