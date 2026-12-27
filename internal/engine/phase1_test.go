package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadBundleArtifactsFiguresTablesTranslationAndPathGuard(t *testing.T) {
	ocrDir := t.TempDir()
	key := "AB12CD34"
	bundle := filepath.Join(ocrDir, key)
	if err := os.MkdirAll(filepath.Join(bundle, "derived"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundle, "assets", "figures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundle, "assets", "tables"), 0o755); err != nil {
		t.Fatal(err)
	}

	figPNG := filepath.Join(bundle, "assets", "figures", "figure_001.png")
	tblPNG := filepath.Join(bundle, "assets", "tables", "table_001.png")
	_ = os.WriteFile(figPNG, []byte{0x89, 'P', 'N', 'G'}, 0o600)
	_ = os.WriteFile(tblPNG, []byte{0x89, 'P', 'N', 'G'}, 0o600)

	// Include a malicious traversal path "../secret.png" that MUST be rejected.
	figInv := `{
		"matched_figures": [
			{"figure_id":"figure_001","figure_number":1,"page":4,"text":"Figure 1. Antibiofilm activity at pH 5.5.","image_path":"assets/figures/figure_001.png"},
			{"figure_id":"evil","figure_number":2,"page":5,"text":"Escape","image_path":"../../etc/passwd"}
		]
	}`
	_ = os.WriteFile(filepath.Join(bundle, "derived", "figure_inventory.json"), []byte(figInv), 0o600)

	tblInv := `{
		"tables": [
			{"table_id":"table_001","table_number":1,"page":3,"caption_text":"Table 1. Hydrogel formulations.","image_path":"assets/tables/table_001.png"}
		]
	}`
	_ = os.WriteFile(filepath.Join(bundle, "derived", "table_inventory.json"), []byte(tblInv), 0o600)

	trans := `{
		"schema_version":"0.1.0",
		"doc_id":"AB12CD34",
		"source_lang":"en",
		"target_lang":"zh",
		"units":[
			{
				"unit_id":"u1",
				"kind":"body",
				"block_ids":["b12"],
				"source_text":"Hydrogel degraded selectively at pH 5.5 and eradicated MRSA biofilm.",
				"target_text":"水凝胶在 pH 5.5 条件下选择性降解并清除 MRSA 生物膜<sup>1</sup>。",
				"context":"Results 3.2",
				"placed_lines":[{"page":4,"bbox":[54,120,288,132],"text":"水凝胶在 pH 5.5","font_size":9.5,"style":"body"}]
			}
		]
	}`
	_ = os.WriteFile(filepath.Join(bundle, "translation.json"), []byte(trans), 0o600)

	art := LoadBundleArtifacts(ocrDir, key)
	if len(art.Figures) != 2 {
		t.Fatalf("expected 2 valid media assets (figure_001 + table_001, traversal rejected), got %d: %+v", len(art.Figures), art.Figures)
	}
	if art.Figures[0].Label != "Figure 1" || art.Figures[0].FullPath != figPNG {
		t.Fatalf("unexpected figure_001: %+v", art.Figures[0])
	}
	if !art.HasTranslation {
		t.Fatal("expected HasTranslation=true")
	}

	en, zh, sec, page, ok := art.MatchBilingualSnippet("MRSA biofilm", "b12")
	if !ok || page != 4 || sec != "Results 3.2" || !strings.Contains(en, "pH 5.5") || strings.Contains(zh, "<sup>") || !strings.Contains(zh, "MRSA 生物膜") {
		t.Fatalf("unexpected bilingual match: ok=%v page=%d sec=%q en=%q zh=%q", ok, page, sec, en, zh)
	}
}

func TestManagerSearchEvidenceHydrationAndMethodParams(t *testing.T) {
	root := t.TempDir()
	ws, err := EnsureStandaloneWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws.ConfigFilePath); err != nil {
		t.Fatalf("expected standalone paperforge.json created: %v", err)
	}

	// Stage a real OCR figure + translation.json for AB12CD34.
	bundle := filepath.Join(ws.OCRDir, "AB12CD34")
	_ = os.MkdirAll(filepath.Join(bundle, "derived"), 0o755)
	_ = os.MkdirAll(filepath.Join(bundle, "assets", "figures"), 0o755)
	_ = os.WriteFile(filepath.Join(bundle, "assets", "figures", "figure_002.png"), []byte{0x89, 'P', 'N', 'G'}, 0o600)
	_ = os.WriteFile(filepath.Join(bundle, "derived", "figure_inventory.json"), []byte(`{
		"matched_figures":[{"figure_id":"figure_002","figure_number":2,"page":4,"text":"Figure 2. In vivo wound healing.","image_path":"assets/figures/figure_002.png"}]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(bundle, "translation.json"), []byte(`{
		"schema_version":"0.1.0","doc_id":"AB12CD34","source_lang":"en","target_lang":"zh",
		"units":[{"unit_id":"u1","block_ids":["b1"],"source_text":"MRSA biofilm cleared at pH 5.5.","target_text":"在 pH 5.5 条件下完全清除 MRSA 生物膜。","context":"Results","placed_lines":[{"page":4,"bbox":[0,0,10,10],"text":"x","font_size":9,"style":"body"}]}]
	}`), 0o600)

	mgr := NewManager(ManagerOptions{Workspace: ws})
	defer mgr.Close()

	mgr.SeedPapers([]PaperSummary{
		{
			ZoteroKey:        "AB12CD34",
			CitationKey:      "smith2025gel",
			Title:            "pH-responsive hydrogel against MRSA biofilm",
			Authors:          []string{"Alice Smith", "Bo Chen"},
			FirstAuthor:      "Alice Smith",
			Year:             2025,
			Journal:          "Biomaterials",
			ImpactFactor:     12.8,
			JournalPartition: "Q1",
			HasPDF:           true,
			OCRStatus:        "done",
		},
	})

	evs, mode, err := mgr.SearchEvidence(context.Background(), "MRSA biofilm", 8, "auto")
	if err != nil || mode != "fuzzy" || len(evs) != 1 {
		t.Fatalf("unexpected SearchEvidence: evs=%+v mode=%q err=%v", evs, mode, err)
	}
	if !strings.Contains(evs[0].SnippetZH, "清除 MRSA 生物膜") || len(evs[0].MatchedFigures) != 1 {
		t.Fatalf("expected bilingual ZH snippet + figure thumbnail on evidence card: %+v", evs[0])
	}

	card, err := mgr.GetPaperCard(context.Background(), "smith2025gel")
	if err != nil || card == nil || len(card.Figures) != 1 || card.Figures[0].ID != "figure_002" {
		t.Fatalf("unexpected hydrated PaperCard: %+v err=%v", card, err)
	}

	params := ExtractMethodParams("Incubated at 37 °C for 24 h at pH 5.5 with 2.5 mg/mL vancomycin.")
	raw, _ := json.Marshal(params)
	if len(params) < 4 || !strings.Contains(string(raw), "2.5") || !strings.Contains(string(raw), "37") {
		t.Fatalf("expected 4 extracted method params, got %s", raw)
	}
}
