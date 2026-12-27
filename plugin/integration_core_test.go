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
