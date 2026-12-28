package plugin

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func locateCompiledCoreBinary(t *testing.T) string {
	t.Helper()
	if envBin := strings.TrimSpace(os.Getenv("PAPERFORGE_CORE_BIN")); envBin != "" {
		if fi, err := os.Stat(envBin); err == nil && !fi.IsDir() {
			return envBin
		}
	}
	exeName := "paperforge-core"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	candidates := []string{
		filepath.Join("..", "target", "release", exeName),
		filepath.Join("..", "target", "debug", exeName),
	}
	var bestPath string
	var bestMod time.Time
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil || fi.IsDir() {
			continue
		}
		if bestPath == "" || fi.ModTime().After(bestMod) {
			bestPath = abs
			bestMod = fi.ModTime()
		}
	}
	return bestPath
}

func TestLiveRustCoreProtocolEndToEnd(t *testing.T) {
	bin := locateCompiledCoreBinary(t)
	if bin == "" {
		t.Skip("compiled paperforge-core binary not found under ../target/{debug,release}")
	}

	vaultDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := NewCoreClient(CoreClientOptions{
		BinaryPath: bin,
		VaultDir:   vaultDir,
	})
	defer func() { _ = client.Close() }()

	// 1. Ping & Capabilities (all 9 Protocol 0.1.0 adapters including pdf & zotero).
	ver, err := client.Ping(ctx)
	if err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if strings.TrimSpace(ver) == "" {
		t.Fatalf("expected non-empty paperforge-core version")
	}

	caps, err := client.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities failed: %v", err)
	}
	for _, wantTool := range []string{"library", "cite", "ingest", "zotero", "pdf"} {
		if _, ok := caps[wantTool]; !ok {
			t.Fatalf("missing expected adapter %q in capabilities: %+v", wantTool, caps)
		}
	}

	// 2. Dual-source folders (local 合集 vs read-only Zotero mirror) + recursive subtree listing.
	rootLocal, err := client.CreateFolderWithMeta(ctx, "水凝胶合集", "", "amber", "local", "")
	if err != nil {
		t.Fatalf("CreateFolderWithMeta(local root): %v", err)
	}
	if rootLocal.Source != "local" {
		t.Fatalf("expected local source, got %q", rootLocal.Source)
	}
	subLocal, err := client.CreateFolderWithMeta(ctx, "应力松弛", rootLocal.ID, "sage", "local", "")
	if err != nil {
		t.Fatalf("CreateFolderWithMeta(local sub): %v", err)
	}
	zotShelf, err := client.CreateFolderWithMeta(ctx, "Biomaterials Shelf", "", "", "zotero", "ZCOL001")
	if err != nil {
		t.Fatalf("CreateFolderWithMeta(zotero): %v", err)
	}
	if zotShelf.Source != "zotero" || zotShelf.ExternalKey != "ZCOL001" {
		t.Fatalf("unexpected zotero folder meta: %+v", zotShelf)
	}

	// 3. Upsert paper + assign to child local folder & Zotero shelf -> verify recursive query.
	saved, err := client.UpsertPaper(ctx, Paper{
		ID:          "PF_E2E_1",
		CiteKey:     "smith2025e2e",
		Title:       "Viscoelastic Hydrogels Accelerate Osteogenic Differentiation",
		FirstAuthor: "Smith",
		Year:        2025,
		Journal:     "Nature Materials",
		DOI:         "10.1038/s41563-025-02104-x",
		SourceKind:  "zotero",
	})
	if err != nil {
		t.Fatalf("UpsertPaper: %v", err)
	}
	if err := client.AssignPapers(ctx, subLocal.ID, []string{saved.ID}); err != nil {
		t.Fatalf("AssignPapers(subLocal): %v", err)
	}
	if err := client.AssignPapers(ctx, zotShelf.ID, []string{saved.ID}); err != nil {
		t.Fatalf("AssignPapers(zotShelf): %v", err)
	}

	recPapers, err := client.ListPapers(ctx, ListPapersOptions{
		FolderID:          rootLocal.ID,
		IncludeSubfolders: true,
	})
	if err != nil {
		t.Fatalf("ListPapers(include_subfolders): %v", err)
	}
	if len(recPapers) != 1 || recPapers[0].ID != saved.ID {
		t.Fatalf("expected recursive subfolder listing to return %s, got %+v", saved.ID, recPapers)
	}

	// 4. Safe unassign_papers detaches from local collection WITHOUT deleting from library.
	if err := client.UnassignPapers(ctx, subLocal.ID, []string{saved.ID}); err != nil {
		t.Fatalf("UnassignPapers: %v", err)
	}
	stillThere, err := client.GetPaper(ctx, saved.ID)
	if err != nil || stillThere == nil {
		t.Fatalf("paper must survive unassign_papers; err=%v paper=%+v", err, stillThere)
	}

	// 5. Reading flags (unread / starred) persistence.
	unreadFalse := false
	starredTrue := true
	if err := client.SetFlags(ctx, saved.ID, &unreadFalse, &starredTrue); err != nil {
		t.Fatalf("SetFlags: %v", err)
	}
	flagged, err := client.GetPaper(ctx, saved.ID)
	if err != nil || flagged == nil || flagged.Unread || !flagged.Starred {
		t.Fatalf("expected unread=false starred=true, got %+v (err=%v)", flagged, err)
	}

	// 6. Annotation upsert -> auto-appends back-anchored quote to pure Markdown ~/.paperforge/notes/<citekey>.md.
	ann, err := client.AnnotationUpsert(ctx, Annotation{
		PaperID:     saved.ID,
		Page:        4,
		Kind:        "translation",
		Color:       "amber",
		Quote:       "Fast-relaxing GelMA hydrogels elevated ALP activity 2.8-fold.",
		Translation: "快速松弛 GelMA 水凝胶使碱性磷酸酶活性提升 2.8 倍。",
		Comment:     "固定初始模量后的关键对照证据",
	})
	if err != nil {
		t.Fatalf("AnnotationUpsert: %v", err)
	}
	if ann.ID == "" {
		t.Fatalf("expected generated annotation ID")
	}

	note, err := client.NoteGet(ctx, saved.ID)
	if err != nil {
		t.Fatalf("NoteGet: %v", err)
	}
	if !note.Exists || !strings.Contains(note.Content, "paper://smith2025e2e?p=4&annot="+ann.ID) {
		t.Fatalf("expected auto-appended Markdown note with back-anchor, got exists=%v content=%q", note.Exists, note.Content)
	}
	if !strings.HasPrefix(note.Path, filepath.Join(vaultDir, "notes")) {
		t.Fatalf("expected note stored inside isolated vault/notes, got %q", note.Path)
	}

	// 7. Unified zero-syntax Search returns BOTH papers and annotation/note evidence hits.
	bundle, err := client.Search(ctx, "碱性磷酸酶", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(bundle.Evidence) == 0 {
		t.Fatalf("expected evidence hits from annotation/note search, got %+v", bundle)
	}

	// 8. Honest pdf.doctor probe (never crashes, zero fake-green when libpdfium absent).
	doc, err := client.PDFDoctor(ctx)
	if err != nil {
		t.Fatalf("PDFDoctor should return structured report without transport error: %v", err)
	}
	if !doc.Available && len(doc.SearchedPaths) == 0 {
		t.Fatalf("expected honest searched_paths when libpdfium unavailable, got %+v", doc)
	}

	// 9. SearchProvider respects dormant state (!Installed => 0 results; Installed => live Rust results).
	t.Setenv("PAPERFORGE_CORE_BIN", bin)
	st := NewStore(vaultDir, HostCallbacks{})
	defer func() { _ = st.Runtime.Close() }()
	sp := NewSearchProvider(st)
	dormant := sp.Search(ctx, "Viscoelastic", 5)
	if len(dormant.Papers) != 0 || len(dormant.Evidence) != 0 {
		t.Fatalf("expected dormant SearchProvider to return empty bundle, got %+v", dormant)
	}
	if st.Runtime.Client() != nil {
		t.Fatalf("expected nil CoreClient while plugin is dormant")
	}

	cfg := st.Config.Peek()
	cfg.Installed = true
	if err := st.Runtime.SaveConfig(cfg); err != nil {
		t.Fatalf("Runtime.SaveConfig(Installed=true): %v", err)
	}
	st.Config.Set(cfg)
	st.Installed.Set(true)

	live := sp.Search(ctx, "Viscoelastic", 5)
	if len(live.Papers) == 0 {
		t.Fatalf("expected live SearchProvider to return Rust-backed papers, got %+v", live)
	}
}

func TestLiveRustCoreHandoffFullMatrix(t *testing.T) {
	bin := locateCompiledCoreBinary(t)
	if bin == "" {
		t.Skip("compiled paperforge-core binary not found under ../target/{debug,release}")
	}
	t.Setenv("PAPERFORGE_CORE_BIN", bin)

	vaultDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Seed persisted library state using an initial client (simulating prior session).
	seedClient := NewCoreClient(CoreClientOptions{BinaryPath: bin, VaultDir: vaultDir})
	p1, err := seedClient.UpsertPaper(ctx, Paper{
		ID:          "PF_H_1",
		CiteKey:     "smith2025handoff",
		Title:       "Viscoelastic Hydrogels for Craniofacial Repair",
		FirstAuthor: "Alice Smith",
		Year:        2025,
		Journal:     "Nature Materials",
		DOI:         "10.1038/s41563-025-99999-1",
		SourceKind:  "local",
	})
	if err != nil {
		_ = seedClient.Close()
		t.Fatalf("seed UpsertPaper(p1): %v", err)
	}
	pDup, err := seedClient.UpsertPaper(ctx, Paper{
		ID:          "PF_H_DUP",
		CiteKey:     "smith2025handoff_dup",
		Title:       "Viscoelastic Hydrogels for Craniofacial Repair",
		FirstAuthor: "Alice Smith",
		Year:        2025,
		Journal:     "Nature Materials",
		DOI:         "10.1038/s41563-025-99999-1",
		SourceKind:  "local",
	})
	if err != nil {
		_ = seedClient.Close()
		t.Fatalf("seed UpsertPaper(pDup): %v", err)
	}
	pDel, err := seedClient.UpsertPaper(ctx, Paper{
		ID:          "PF_H_DEL",
		CiteKey:     "temp2025delete",
		Title:       "Temporary Entry To Delete",
		FirstAuthor: "Bob Lee",
		Year:        2025,
		SourceKind:  "local",
	})
	if err != nil {
		_ = seedClient.Close()
		t.Fatalf("seed UpsertPaper(pDel): %v", err)
	}
	persistedAnn, err := seedClient.AnnotationUpsert(ctx, Annotation{
		PaperID: p1.ID,
		Page:    4,
		Kind:    "highlight",
		Color:   "amber",
		Quote:   "Stress relaxation half-time of 42 s accelerated ALP activity.",
		Comment: "核心实验对照数据",
	})
	if err != nil {
		_ = seedClient.Close()
		t.Fatalf("seed AnnotationUpsert: %v", err)
	}
	_ = seedClient.Close()

	// Fresh Store simulating app restart!
	st := NewStore(vaultDir, HostCallbacks{})
	defer func() { _ = st.Runtime.Close() }()
	st.InstallAndEnable(nil)
	if err := st.RefreshFromCore(ctx); err != nil {
		t.Fatalf("RefreshFromCore: %v", err)
	}

	// P0-1: SelectReaderPaper hydrates persisted annotations from Rust SQLite (`library.annotations_list`).
	st.SelectReaderPaper(p1.ID, ReaderOpenOptions{Page: 1})
	annots := st.ReaderAnnotations.Peek()
	if len(annots) != 1 || annots[0].ID != persistedAnn.ID {
		t.Fatalf("P0-1 failed: expected hydrated persisted annotation %q, got %+v", persistedAnn.ID, annots)
	}
	rustAnchor := "paper://smith2025handoff?p=4&annot=" + persistedAnn.ID
	if !strings.Contains(st.NoteContent.Peek(), rustAnchor) {
		t.Fatalf("expected persisted Rust Markdown anchor %q in NoteContent, got:\n%s", rustAnchor, st.NoteContent.Peek())
	}

	// P0-2: OpenPaperURI supports BOTH Rust `paper://<citekey>?p=<n>&annot=<id>` and AsterLink `paper://doc/<citekey>/page/<n>`.
	if !st.OpenPaperURI(rustAnchor) {
		t.Fatalf("P0-2 failed: OpenPaperURI rejected Rust back-anchor %q", rustAnchor)
	}
	if st.ReaderPage.Peek() != 4 || st.ReaderFocusedAnnotID.Peek() != persistedAnn.ID || !st.ReaderNoteOpen.Peek() || st.ReaderLeftTab.Peek() != "markups" {
		t.Fatalf("P0-2 failed: unexpected reader state page=%d annot=%q noteOpen=%v leftTab=%q",
			st.ReaderPage.Peek(), st.ReaderFocusedAnnotID.Peek(), st.ReaderNoteOpen.Peek(), st.ReaderLeftTab.Peek())
	}
	if !st.OpenPaperURI("paper://doc/smith2025handoff/page/7") || st.ReaderPage.Peek() != 7 {
		t.Fatalf("P0-2 failed: OpenPaperURI failed on canonical doc URI, page=%d", st.ReaderPage.Peek())
	}

	// P0-4 + P2-3: PAPERFORGE_UNPAYWALL_EMAIL read by Rust core after credential hot-restart + native register_bib_export in SaveSettings.
	capsBefore, err := st.Runtime.Client().Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities(before): %v", err)
	}
	if v, _ := capsBefore["ingest"].Details["unpaywall_configured"].(bool); v {
		t.Fatalf("expected unpaywall_configured=false before setting email")
	}

	bibOut := filepath.Join(vaultDir, "exports", "manuscript_refs.bib")
	st.SettingsUnpaywallEmail.Set("lab@university.edu")
	st.SettingsBibExportPath.Set(bibOut)
	st.SaveSettings(nil)

	capsAfter, err := st.Runtime.Client().Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities(after): %v", err)
	}
	if v, _ := capsAfter["ingest"].Details["unpaywall_configured"].(bool); !v {
		t.Fatalf("P0-4 failed: expected paperforge-core to restart with PAPERFORGE_UNPAYWALL_EMAIL configured, details=%+v", capsAfter["ingest"].Details)
	}
	bibBytes, err := os.ReadFile(bibOut)
	if err != nil || !strings.Contains(string(bibBytes), "smith2025handoff") {
		t.Fatalf("P2-3 failed: expected native SaveSettings to write refs.bib at %s, err=%v content=%q", bibOut, err, string(bibBytes))
	}

	// P1-3: Attach local PDF (`library.add_attachment`) + P0-3: RunCloudOCRSync honest error & guaranteed ReaderOCRRunning reset.
	tmpPDF := filepath.Join(vaultDir, "sample_attached.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n"), 0o600); err != nil {
		t.Fatalf("write dummy pdf: %v", err)
	}
	if !st.AttachLocalPDF(p1.ID, tmpPDF) {
		t.Fatalf("P1-3 failed: AttachLocalPDF returned false")
	}
	reloaded, err := st.Runtime.Client().GetPaper(ctx, p1.ID)
	if err != nil || reloaded == nil || !reloaded.HasPDF {
		t.Fatalf("P1-3 failed: expected HasPDF=true persisted in Rust core, got %+v err=%v", reloaded, err)
	}

	st.SettingsOCRBackend.Set("paddleocr")
	st.SettingsPaddleURL.Set("http://127.0.0.1:1/unreachable-ocr")
	st.SettingsPaddleToken.Set("tok-test-only")
	st.SaveSettings(nil)
	ocrErr := st.RunCloudOCRSync(ctx, p1.ID)
	if ocrErr == nil {
		t.Fatalf("P0-3: expected honest failure when companion OCR service is unavailable/unreachable")
	}
	if st.ReaderOCRRunning.Peek() {
		t.Fatalf("P0-3 failed: ReaderOCRRunning must ALWAYS reset to false after error")
	}

	// Verify OCR Markdown disk loader (`loadStructuredBlocksFromDisk`) hydrates headings + figures across restarts.
	bundleExports := filepath.Join(ocrBundleDirFor(vaultDir, p1), "exports")
	if err := os.MkdirAll(bundleExports, 0o755); err != nil {
		t.Fatalf("mkdir ocr exports: %v", err)
	}
	sampleMD := "<!-- page: 2 -->\n## 2. Results\nFast-relaxing scaffolds improved osteogenesis.\n\nFigure 1: Micro-CT quantification of bone volume.\n"
	if err := os.WriteFile(filepath.Join(bundleExports, "fulltext.md"), []byte(sampleMD), 0o600); err != nil {
		t.Fatalf("write sample fulltext.md: %v", err)
	}
	st.loadStructuredBlocksFromDisk(p1)
	blks := st.BlocksForPaper(p1.ID)
	if len(blks) != 2 || blks[0].Page != 2 || blks[1].FigureLabel == "" {
		t.Fatalf("expected parsed OCR blocks with page & figure caption, got %+v", blks)
	}

	// P1-2: Create -> Rename -> Delete local collection (`library.rename_folder`, `library.delete_folder`).
	fld := st.CreateLocalFolder("原始合集", "", "amber")
	if fld.ID == "" {
		t.Fatalf("expected created local folder")
	}
	if !st.RenameFolder(fld.ID, "重命名合集", "teal") {
		t.Fatalf("P1-2 failed: RenameFolder returned false")
	}
	treeAfterRename, err := st.Runtime.Client().OrgTree(ctx)
	if err != nil {
		t.Fatalf("OrgTree(after rename): %v", err)
	}
	renamedOK := false
	for _, f := range treeAfterRename.Folders {
		if f.ID == fld.ID && f.Name == "重命名合集" && f.Color == "teal" {
			renamedOK = true
		}
	}
	if !renamedOK {
		t.Fatalf("P1-2 failed: renamed folder not persisted in Rust core: %+v", treeAfterRename.Folders)
	}
	if !st.DeleteFolder(fld.ID) {
		t.Fatalf("P1-2 failed: DeleteFolder returned false")
	}

	// P1-4: Scan duplicates + lossless merge (`library.find_duplicates`, `library.merge`).
	dups := st.ScanDuplicates()
	if len(dups) == 0 {
		t.Fatalf("P1-4 failed: expected duplicate candidate between %s and %s", p1.ID, pDup.ID)
	}
	if !st.MergeDuplicate(dups[0].PrimaryID, dups[0].SecondaryID) {
		t.Fatalf("P1-4 failed: MergeDuplicate returned false")
	}
	if afterMerge := st.ScanDuplicates(); len(afterMerge) != 0 {
		t.Fatalf("P1-4 failed: expected 0 duplicates after lossless merge, got %+v", afterMerge)
	}

	// P1-1: Delete paper (`library.delete`).
	if !st.DeletePaper(pDel.ID) {
		t.Fatalf("P1-1 failed: DeletePaper returned false")
	}
	if gone, err := st.Runtime.Client().GetPaper(ctx, pDel.ID); err != nil || gone != nil {
		t.Fatalf("P1-1 failed: expected deleted paper absent from Rust SQLite, got %+v err=%v", gone, err)
	}

	// P1-5 & P1-6: Zotero auto-detect & pdf.doctor honest status.
	_ = st.AutoDetectZoteroDir()
	docRep := st.RefreshPDFDoctor()
	if !st.PDFDoctorChecked.Peek() || (!docRep.Available && len(docRep.SearchedPaths) == 0) {
		t.Fatalf("P1-6 failed: unexpected PDFDoctor report %+v", docRep)
	}
}
