package sdk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/library"
)

func findCompiledCoreForTest(t *testing.T) string {
	t.Helper()
	if p := DiscoverCoreBinary(); p != "" {
		return p
	}
	// Resolve relative to internal/sdk/ -> repo root target/{release,debug}/paperforge-core
	for _, rel := range []string{
		filepath.Join("..", "..", "target", "release", "paperforge-core"),
		filepath.Join("..", "..", "target", "debug", "paperforge-core"),
	} {
		if abs, err := filepath.Abs(rel); err == nil {
			if info, statErr := os.Stat(abs); statErr == nil && !info.IsDir() {
				return abs
			}
		}
	}
	return ""
}

func TestCoreBridgeLiveRustE2E(t *testing.T) {
	bin := findCompiledCoreForTest(t)
	if bin == "" {
		t.Skip("compiled Rust paperforge-core binary not found; run `cargo build -p paperforge-core` to enable live E2E test")
	}

	vaultDir := t.TempDir()
	bridge := NewCoreBridge(CoreBridgeOptions{
		BinaryPath: bin,
		VaultDir:   vaultDir,
	})
	defer func() { _ = bridge.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Ping & Capabilities via persistent stdio NDJSON.
	ver, err := bridge.Ping(ctx)
	if err != nil {
		t.Fatalf("bridge.Ping failed: %v", err)
	}
	if ver == "" {
		t.Fatalf("expected non-empty version from paperforge-core")
	}

	client := NewClient(ClientOptions{})
	bridge.RegisterAllAdapters(client)
	caps := client.Capabilities(ctx)
	for _, tool := range []string{"library", "ingest", "cite", "zotero"} {
		capInfo, ok := caps[tool]
		if !ok || !capInfo.Available {
			t.Fatalf("expected native Rust SDK tool %q to be available, got %+v", tool, capInfo)
		}
	}

	// 2. Batch ingest bilingual BibTeX (EN + ZH with CSTR) via Rust ingest.batch.
	bibInput := `@article{smith2025gel,
  title = {Tunable Viscoelastic Hydrogels for Osteogenic Differentiation},
  author = {Smith, Alice and Chen, Wei and Rossi, Marco and Lin, Mei},
  journal = {Nature Materials},
  year = {2025},
  volume = {24},
  number = {3},
  pages = {412--424},
  doi = {10.1038/s41563-025-02104-x}
}

@article{zhang2026ferro,
  title = {微塑料诱导肝细胞铁死亡分子机制研究},
  author = {张明 and 李华 and 王强 and 赵敏},
  journal = {环境科学学报},
  year = {2026},
  volume = {46},
  number = {2},
  pages = {88--96},
  cstr = {32018.14.hjkxxb.202602088}
}
`
	batchRes, err := bridge.IngestBatch(ctx, bibInput, "", true)
	if err != nil || !batchRes.IsOK() {
		t.Fatalf("IngestBatch failed: err=%v res=%+v", err, batchRes)
	}

	// 3. Query via Latin FTS5 and Chinese substring search.
	allPapers, err := bridge.ListPapers(ctx, library.ListOptions{})
	if err != nil || len(allPapers) != 2 {
		t.Fatalf("expected 2 papers after batch ingest, got %d err=%v", len(allPapers), err)
	}
	zhHits, err := bridge.ListPapers(ctx, library.ListOptions{Query: "铁死亡"})
	if err != nil || len(zhHits) != 1 || zhHits[0].Language != "zh" {
		t.Fatalf("CJK substring query failed: hits=%+v err=%v", zhHits, err)
	}
	enHits, err := bridge.ListPapers(ctx, library.ListOptions{Query: "Viscoelastic"})
	if err != nil || len(enHits) != 1 {
		t.Fatalf("FTS5 English query failed: hits=%+v err=%v", enHits, err)
	}
	enPaper, zhPaper := enHits[0], zhHits[0]

	// 4. Unified Organizer + Project Auto-Synced refs.bib powered by Rust paperforge-citefmt!
	folder, err := bridge.CreateFolder(ctx, "水凝胶课题", "", "#2563EB")
	if err != nil || folder.ID == "" {
		t.Fatalf("CreateFolder failed: %+v err=%v", folder, err)
	}
	bibOut := filepath.Join(t.TempDir(), "refs.bib")
	if _, err := bridge.RegisterBibExport(ctx, folder.ID, bibOut); err != nil {
		t.Fatalf("RegisterBibExport failed: %v", err)
	}
	if err := bridge.AssignPapers(ctx, folder.ID, []string{enPaper.ID}, nil); err != nil {
		t.Fatalf("AssignPapers failed: %v", err)
	}
	bibBytes, err := os.ReadFile(bibOut)
	if err != nil || !strings.Contains(string(bibBytes), enPaper.CiteKey) || strings.Contains(string(bibBytes), zhPaper.CiteKey) {
		t.Fatalf("unexpected auto-synced refs.bib: err=%v content=%s", err, string(bibBytes))
	}

	// 5. Official GB/T 7714-2025 bilingual formatting (Plain + Markdown + HTML + Word/WPS RTF).
	formatted, err := bridge.FormatCitation(ctx, []string{zhPaper.ID, enPaper.ID}, "gbt7714-2025")
	if err != nil {
		t.Fatalf("FormatCitation failed: %v", err)
	}
	if !strings.Contains(formatted.Plain, "等") || !strings.Contains(formatted.Plain, "et al.") {
		t.Fatalf("expected bilingual 等 and et al. in GB/T 7714-2025 output, got:\n%s", formatted.Plain)
	}
	if !strings.Contains(formatted.Plain, "[J]") || !strings.Contains(formatted.Plain, "32018.14.hjkxxb.202602088") {
		t.Fatalf("expected [J] and CSTR in GB/T 7714-2025 output, got:\n%s", formatted.Plain)
	}
	if !strings.HasPrefix(formatted.RTF, `{\rtf1`) || !strings.Contains(formatted.RTF, `\u`) {
		t.Fatalf("expected valid RTF with Unicode CJK escapes, got: %s", formatted.RTF)
	}

	// 6. Live Clipper preview detects duplicate DOI instantaneously.
	clipHTML := `<html><head>
		<meta name="citation_title" content="Tunable Viscoelastic Hydrogels for Osteogenic Differentiation">
		<meta name="citation_doi" content="10.1038/s41563-025-02104-x">
		<meta name="citation_journal_title" content="Nature Materials">
	</head><body></body></html>`
	prevRes, err := bridge.PreviewClipper(ctx, "https://www.nature.com/articles/s41563-025-02104-x", clipHTML)
	if err != nil || !prevRes.IsOK() {
		t.Fatalf("PreviewClipper failed: err=%v res=%+v", err, prevRes)
	}
	if prevRes.Metadata["duplicate"] == nil {
		t.Fatalf("expected live duplicate match in Clipper preview, got %+v", prevRes.Metadata)
	}

	// 7. 4-level dedup + ACID lossless merge + zero-broken-link alias lookup.
	preprint, err := bridge.UpsertPaper(ctx, library.Paper{
		ItemType: library.ItemPreprint,
		Title:    "Tunable Viscoelastic Hydrogels for Osteogenic Differentiation",
		Year:     2024,
		ArXivID:  "2408.09123",
		Creators: []library.Creator{{Role: "author", Family: "Smith", Given: "Alice"}},
	})
	if err != nil || preprint == nil {
		t.Fatalf("UpsertPaper(preprint) failed: %v", err)
	}
	dups, err := bridge.FindDuplicates(ctx)
	if err != nil || len(dups) != 1 || dups[0].Level != 3 {
		t.Fatalf("expected L3 preprint upgrade duplicate, got %+v err=%v", dups, err)
	}
	merged, err := bridge.MergePapers(ctx, dups[0].PrimaryID, dups[0].SecondaryID)
	if err != nil || merged == nil || merged.ArXivID != "2408.09123" {
		t.Fatalf("MergePapers failed: %+v err=%v", merged, err)
	}
	resolved, err := bridge.ResolvePaper(ctx, preprint.CiteKey)
	if err != nil || resolved == nil || resolved.ID != merged.ID {
		t.Fatalf("ResolvePaper(%q) failed after merge: got=%+v err=%v", preprint.CiteKey, resolved, err)
	}

	// 8. Verify warm persistent stdio NDJSON latency is ultra-fast.
	t0 := time.Now()
	if _, err := bridge.ListPapers(ctx, library.ListOptions{}); err != nil {
		t.Fatalf("warm ListPapers failed: %v", err)
	}
	elapsed := time.Since(t0)
	t.Logf("live Rust paperforge-core warm stdio NDJSON round-trip: %v", elapsed)
	if elapsed > 250*time.Millisecond {
		t.Fatalf("unexpectedly slow warm stdio NDJSON round-trip: %v", elapsed)
	}
}
