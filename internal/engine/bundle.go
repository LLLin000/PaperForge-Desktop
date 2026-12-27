package engine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// OCRBlock matches PaperForge-ocr DocumentBundle v2.0 derived/blocks.structured.jsonl.
type OCRBlock struct {
	DocID          string  `json:"doc_id"`
	BlockID        string  `json:"block_id"`
	Page           int     `json:"page"`
	Text           string  `json:"text"`
	Role           string  `json:"role"`
	Zone           string  `json:"zone"`
	ReadingOrder   int     `json:"reading_order"`
	HeadingLevel   *int    `json:"heading_level,omitempty"`
	ObjectConsumed bool    `json:"_object_consumed,omitempty"`
	Confidence     float64 `json:"confidence,omitempty"`
}

// BilingualUnit matches PaperForge-trans v0.1.0 translation.json units[] entries.
type BilingualUnit struct {
	UnitID       string   `json:"unit_id"`
	Kind         string   `json:"kind"`
	Role         string   `json:"role"`
	BlockIDs     []string `json:"block_ids"`
	SourceText   string   `json:"source_text"`
	TargetText   string   `json:"target_text"`
	Context      string   `json:"context"`
	OwnerID      string   `json:"owner_id,omitempty"`
	CaptionLabel string   `json:"caption_label,omitempty"`
	PlacedLines  []struct {
		Page     int        `json:"page"`
		BBox     [4]float64 `json:"bbox"`
		Text     string     `json:"text"`
		FontSize float64    `json:"font_size"`
		Style    string     `json:"style"`
	} `json:"placed_lines,omitempty"`
}

// FirstPage returns the primary 1-based page number of this translated unit.
func (u BilingualUnit) FirstPage() int {
	for _, ln := range u.PlacedLines {
		if ln.Page > 0 {
			return ln.Page
		}
	}
	return 0
}

// BundleArtifacts holds read-only structured artifacts loaded from a paper's
// PaperForge-ocr v2.0 DocumentBundle and PaperForge-trans translation.json.
type BundleArtifacts struct {
	BundleDir      string
	Figures        []PaperFigure
	BilingualUnits []BilingualUnit
	HasTranslation bool
}

type figureInventoryFile struct {
	MatchedFigures []struct {
		FigureID          string  `json:"figure_id"`
		FigureNumber      int     `json:"figure_number"`
		Page              int     `json:"page"`
		Text              string  `json:"text"`
		ImagePath         string  `json:"image_path"`
		AssociationStatus string  `json:"association_status"`
		Confidence        float64 `json:"confidence"`
	} `json:"matched_figures"`
}

type tableInventoryFile struct {
	Tables []struct {
		TableID     string `json:"table_id"`
		TableNumber int    `json:"table_number"`
		Page        int    `json:"page"`
		CaptionText string `json:"caption_text"`
		ImagePath   string `json:"image_path"`
		Status      string `json:"status"`
	} `json:"tables"`
}

type translationJSONFile struct {
	SchemaVersion string          `json:"schema_version"`
	DocID         string          `json:"doc_id"`
	SourceLang    string          `json:"source_lang"`
	TargetLang    string          `json:"target_lang"`
	Units         []BilingualUnit `json:"units"`
}

// LoadBundleArtifacts reads real extracted figures/tables (derived/figure_inventory.json,
// derived/table_inventory.json) and bilingual alignment units (translation.json) from
// <ocrDir>/<paperKey>. Paths are strictly verified to stay confined inside bundleDir.
func LoadBundleArtifacts(ocrDir, paperKey string) BundleArtifacts {
	if strings.TrimSpace(ocrDir) == "" || strings.TrimSpace(paperKey) == "" {
		return BundleArtifacts{}
	}
	bundleDir := filepath.Join(ocrDir, paperKey)
	absBundle, err := filepath.Abs(bundleDir)
	if err != nil {
		return BundleArtifacts{}
	}
	if info, err := os.Stat(absBundle); err != nil || !info.IsDir() {
		return BundleArtifacts{}
	}

	out := BundleArtifacts{BundleDir: absBundle}

	// 1. Load extracted Figures (never emit inner_text below figures — absorbed into cropped PNG).
	if raw, err := os.ReadFile(filepath.Join(absBundle, "derived", "figure_inventory.json")); err == nil {
		var inv figureInventoryFile
		if json.Unmarshal(raw, &inv) == nil {
			for _, f := range inv.MatchedFigures {
				imgAbs, ok := safePathInside(absBundle, f.ImagePath)
				if !ok {
					continue
				}
				lbl := fmt.Sprintf("Figure %d", f.FigureNumber)
				if f.FigureNumber <= 0 {
					lbl = f.FigureID
				}
				out.Figures = append(out.Figures, PaperFigure{
					ID:        f.FigureID,
					Label:     lbl,
					Caption:   strings.TrimSpace(f.Text),
					ThumbPath: imgAbs,
					FullPath:  imgAbs,
					Page:      f.Page,
				})
			}
		}
	}

	// 2. Load extracted Tables.
	if raw, err := os.ReadFile(filepath.Join(absBundle, "derived", "table_inventory.json")); err == nil {
		var inv tableInventoryFile
		if json.Unmarshal(raw, &inv) == nil {
			for _, tb := range inv.Tables {
				imgAbs, ok := safePathInside(absBundle, tb.ImagePath)
				if !ok {
					continue
				}
				lbl := fmt.Sprintf("Table %d", tb.TableNumber)
				if tb.TableNumber <= 0 {
					lbl = tb.TableID
				}
				out.Figures = append(out.Figures, PaperFigure{
					ID:        tb.TableID,
					Label:     lbl,
					Caption:   strings.TrimSpace(tb.CaptionText),
					ThumbPath: imgAbs,
					FullPath:  imgAbs,
					Page:      tb.Page,
				})
			}
		}
	}

	// 3. Load PaperForge-trans translation.json (check canonical root & trans/ subdir).
	for _, cand := range []string{
		filepath.Join(absBundle, "translation.json"),
		filepath.Join(absBundle, "trans", "translation.json"),
	} {
		if raw, err := os.ReadFile(cand); err == nil {
			var tr translationJSONFile
			if json.Unmarshal(raw, &tr) == nil && len(tr.Units) > 0 {
				out.BilingualUnits = tr.Units
				out.HasTranslation = true
				break
			}
		}
	}

	return out
}

// MatchBilingualSnippet finds the best matching EN/ZH unit for query or source blockID.
func (b BundleArtifacts) MatchBilingualSnippet(query, blockID string) (en, zh, section string, page int, ok bool) {
	if len(b.BilingualUnits) == 0 {
		return "", "", "", 0, false
	}
	// Exact block_id match wins immediately.
	if blockID != "" {
		for _, u := range b.BilingualUnits {
			for _, bid := range u.BlockIDs {
				if bid == blockID {
					return strings.TrimSpace(u.SourceText), stripInlineHTML(u.TargetText), u.Context, u.FirstPage(), true
				}
			}
		}
	}

	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(terms) == 0 {
		return "", "", "", 0, false
	}
	bestScore := 0
	var best BilingualUnit
	for _, u := range b.BilingualUnits {
		hay := strings.ToLower(u.SourceText + " " + u.TargetText + " " + u.Context)
		sc := 0
		for _, term := range terms {
			if len([]rune(term)) >= 2 && strings.Contains(hay, term) {
				sc++
			}
		}
		if sc > bestScore {
			bestScore = sc
			best = u
		}
	}
	if bestScore == 0 {
		return "", "", "", 0, false
	}
	return strings.TrimSpace(best.SourceText), stripInlineHTML(best.TargetText), best.Context, best.FirstPage(), true
}

// LoadStructuredBlocks streams derived/blocks.structured.jsonl (capped at maxBlocks to keep RAM bounded).
func LoadStructuredBlocks(ocrDir, paperKey string, maxBlocks int) ([]OCRBlock, error) {
	if maxBlocks <= 0 {
		maxBlocks = 500
	}
	p := filepath.Join(ocrDir, paperKey, "derived", "blocks.structured.jsonl")
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var blocks []OCRBlock
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 32*1024), 4*1024*1024)
	for sc.Scan() && len(blocks) < maxBlocks {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var blk OCRBlock
		if json.Unmarshal([]byte(line), &blk) == nil && !blk.ObjectConsumed {
			blocks = append(blocks, blk)
		}
	}
	return blocks, sc.Err()
}

var (
	inlineTagRe = regexp.MustCompile(`</?(?:sup|sub|i|b|em|strong)>`)
	paramTempRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(°C|℃)`)
	paramPHRe   = regexp.MustCompile(`(?i)\bpH\s*[:=]?\s*(\d+(?:\.\d+)?)`)
	paramConcRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(mg/mL|µg/mL|ug/mL|mM|µM|uM|nM|wt%|v/v%)`)
	paramTimeRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(h|hr|hours|min|days)\b`)
)

// ExtractMethodParams heuristically pulls concise quantitative method parameters
// from a paper's 6D methods_params memory text when no structured table is cached yet.
func ExtractMethodParams(methodsText string) []MethodParam {
	text := strings.TrimSpace(methodsText)
	if text == "" {
		return nil
	}
	var out []MethodParam
	seen := make(map[string]bool)
	add := func(name, val, unit string) {
		key := name + ":" + val + ":" + unit
		if seen[key] || len(out) >= 6 {
			return
		}
		seen[key] = true
		out = append(out, MethodParam{Name: name, Value: val, Unit: unit})
	}
	if m := paramPHRe.FindStringSubmatch(text); len(m) == 2 {
		add("pH 条件", m[1], "")
	}
	if m := paramTempRe.FindStringSubmatch(text); len(m) == 3 {
		add("反应 / 培养温度", m[1], "°C")
	}
	if m := paramConcRe.FindStringSubmatch(text); len(m) == 3 {
		u := strings.ReplaceAll(strings.ReplaceAll(m[2], "ug/mL", "µg/mL"), "uM", "µM")
		add("关键浓度", m[1], u)
	}
	if m := paramTimeRe.FindStringSubmatch(text); len(m) == 3 {
		u := m[2]
		if u == "hr" || u == "hours" {
			u = "h"
		}
		add("处理时长", m[1], u)
	}
	return out
}

func stripInlineHTML(raw string) string {
	return strings.TrimSpace(inlineTagRe.ReplaceAllString(raw, ""))
}

func safePathInside(rootAbs, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	cand := rel
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(rootAbs, rel)
	}
	absCand, err := filepath.Abs(cand)
	if err != nil {
		return "", false
	}
	prefix := rootAbs + string(filepath.Separator)
	if absCand != rootAbs && !strings.HasPrefix(absCand, prefix) {
		return "", false
	}
	if info, err := os.Stat(absCand); err != nil || info.IsDir() {
		return "", false
	}
	return absCand, true
}
