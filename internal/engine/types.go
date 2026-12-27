// Package engine implements the 3-channel Rust companion engine bridge for
// PaperForge Desktop:
//   - Channel 1: paperforge-daemon (resident NDJSON supervisor, single writer)
//   - Channel 2: paperforge-embed  (serve --stdio warm NDJSON hybrid search)
//   - Channel 3: paperforge-fetch  (127.0.0.1:18738 HTTP/SSE acquisition bridge)
package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// WorkspaceMode distinguishes a standalone PaperForge Desktop library directory
// from a shared Obsidian / AsterLab vault.
type WorkspaceMode string

const (
	WorkspaceStandalone    WorkspaceMode = "standalone"
	WorkspaceObsidianVault WorkspaceMode = "obsidian_vault"
)

// WorkspacePaths holds resolved canonical paths for a PaperForge workspace.
type WorkspacePaths struct {
	RootDir        string        `json:"root_dir"`
	Mode           WorkspaceMode `json:"mode"`
	EngineDir      string        `json:"engine_dir"`
	PaperForgeDB   string        `json:"paperforge_db"`
	EmbedDB        string        `json:"embed_db"`
	OCRDir         string        `json:"ocr_dir"`
	ConfigFilePath string        `json:"config_file_path"`
}

// ResolveWorkspacePaths inspects rootDir/paperforge.json (if present) and computes
// canonical engine paths matching paperforge-daemon's config_ops.rs rules:
//   - if vault_config.system_dir leaf == ".paperforge" -> <root>/.paperforge
//   - otherwise -> <root>/<system_dir>/PaperForge
//   - databases live under <engine_dir>/indexes/{paperforge.db, embed.db}
func ResolveWorkspacePaths(rootDir string, mode WorkspaceMode) WorkspacePaths {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	if mode == "" {
		mode = WorkspaceStandalone
	}
	cfgPath := filepath.Join(cleanRoot, "paperforge.json")
	systemDir := ".paperforge"
	if mode == WorkspaceObsidianVault {
		systemDir = "System"
	}

	if raw, err := os.ReadFile(cfgPath); err == nil {
		var parsed struct {
			WorkspaceMode string `json:"workspace_mode"`
			VaultConfig   struct {
				SystemDir string `json:"system_dir"`
			} `json:"vault_config"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			if sd := strings.TrimSpace(parsed.VaultConfig.SystemDir); sd != "" {
				systemDir = sd
			}
			if wm := strings.TrimSpace(parsed.WorkspaceMode); wm != "" {
				mode = WorkspaceMode(wm)
			}
		}
	}

	var engineDir string
	if filepath.Base(filepath.Clean(systemDir)) == ".paperforge" {
		engineDir = filepath.Join(cleanRoot, systemDir)
	} else {
		engineDir = filepath.Join(cleanRoot, systemDir, "PaperForge")
	}

	return WorkspacePaths{
		RootDir:        cleanRoot,
		Mode:           mode,
		EngineDir:      engineDir,
		PaperForgeDB:   filepath.Join(engineDir, "indexes", "paperforge.db"),
		EmbedDB:        filepath.Join(engineDir, "indexes", "embed.db"),
		OCRDir:         filepath.Join(engineDir, "ocr"),
		ConfigFilePath: cfgPath,
	}
}

// PaperSummary is the lightweight library row returned by paperforge-daemon
// (`vault.papers`) and cached in memory for instant fuzzy lookup.
type PaperSummary struct {
	ZoteroKey        string   `json:"zotero_key"`
	CitationKey      string   `json:"citation_key"`
	Title            string   `json:"title"`
	Year             int      `json:"year"`
	DOI              string   `json:"doi,omitempty"`
	PMID             string   `json:"pmid,omitempty"`
	Journal          string   `json:"journal,omitempty"`
	FirstAuthor      string   `json:"first_author,omitempty"`
	Authors          []string `json:"authors,omitempty"`
	Abstract         string   `json:"abstract,omitempty"`
	ImpactFactor     float64  `json:"impact_factor,omitempty"`
	JournalPartition string   `json:"journal_partition,omitempty"`
	HasPDF           bool     `json:"has_pdf"`
	OCRStatus        string   `json:"ocr_status,omitempty"`
	PDFPath          string   `json:"pdf_path,omitempty"`
}

// EffectiveCiteKey returns citation_key when populated, falling back to zotero_key.
func (p PaperSummary) EffectiveCiteKey() string {
	if k := strings.TrimSpace(p.CitationKey); k != "" {
		return k
	}
	return strings.TrimSpace(p.ZoteroKey)
}

// AuthorsShort formats a compact scholarly author citation ("Smith et al.").
func (p PaperSummary) AuthorsShort() string {
	if len(p.Authors) == 0 {
		if fa := strings.TrimSpace(p.FirstAuthor); fa != "" {
			return fa
		}
		return ""
	}
	first := shortLastName(p.Authors[0])
	if len(p.Authors) == 1 {
		return first
	}
	return first + " et al."
}

func shortLastName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if idx := strings.Index(name, ","); idx > 0 {
		return strings.TrimSpace(name[:idx])
	}
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return name
	}
	return parts[len(parts)-1]
}

// MethodParam captures a single structured experimental parameter extracted from a paper.
type MethodParam struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Unit  string `json:"unit,omitempty"`
	Page  int    `json:"page,omitempty"`
}

// PaperFigure describes an extracted figure or table from PaperForge-ocr DocumentBundle v2.0.
type PaperFigure struct {
	ID        string `json:"id"`
	Label     string `json:"label,omitempty"`
	Caption   string `json:"caption,omitempty"`
	ThumbPath string `json:"thumb_path,omitempty"`
	FullPath  string `json:"full_path,omitempty"`
	Page      int    `json:"page,omitempty"`
}

// PaperCard is the unified structured evidence card returned by GET /v1/papers/{key}/card
// and rendered in the Floating Notebook's "当前文献" tab.
type PaperCard struct {
	CiteKey          string            `json:"cite_key"`
	ZoteroKey        string            `json:"zotero_key,omitempty"`
	Title            string            `json:"title"`
	Authors          []string          `json:"authors,omitempty"`
	Year             int               `json:"year,omitempty"`
	Venue            string            `json:"venue,omitempty"`
	DOI              string            `json:"doi,omitempty"`
	ImpactFactor     float64           `json:"impact_factor,omitempty"`
	JournalPartition string            `json:"journal_partition,omitempty"`
	Summary6D        map[string]string `json:"summary_6d,omitempty"`
	MethodParams     []MethodParam     `json:"method_params,omitempty"`
	Figures          []PaperFigure     `json:"figures,omitempty"`
	BibTeX           string            `json:"bibtex,omitempty"`
	PaperURI         string            `json:"paper_uri,omitempty"`
}

// CiteSuggestion is a single item returned by GET /v1/cite/suggest.
type CiteSuggestion struct {
	CiteKey      string  `json:"cite_key"`
	ZoteroKey    string  `json:"zotero_key,omitempty"`
	Title        string  `json:"title"`
	AuthorsShort string  `json:"authors_short,omitempty"`
	Year         int     `json:"year,omitempty"`
	Journal      string  `json:"journal,omitempty"`
	DOI          string  `json:"doi,omitempty"`
	Snippet      string  `json:"snippet,omitempty"`
	Score        float64 `json:"score,omitempty"`
	HasPDF       bool    `json:"has_pdf"`
	OCRReady     bool    `json:"ocr_ready"`
}

// SearchHit matches PaperForge-embed's src/reranker.rs SearchHit JSON payload.
type SearchHit struct {
	DocID              string         `json:"doc_id"`
	UnitID             string         `json:"unit_id"`
	Kind               string         `json:"kind"`
	SectionPath        string         `json:"section_path"`
	Page               *int           `json:"page,omitempty"`
	BlockID            string         `json:"block_id,omitempty"`
	Text               string         `json:"text"`
	Score              float64        `json:"score"`
	EvidenceConfidence float64        `json:"evidence_confidence,omitempty"`
	RRFScore           float64        `json:"rrf_score,omitempty"`
	BM25Score          float64        `json:"bm25_score,omitempty"`
	VecScore           float64        `json:"vec_score,omitempty"`
	Channels           []string       `json:"channels,omitempty"`
	QueryIntent        string         `json:"query_intent,omitempty"`
	Metadata           map[string]any `json:"metadata,omitempty"`
}

// RelationHit matches PaperForge-embed's relations response item.
type RelationHit struct {
	DocID     string  `json:"doc_id"`
	Score     float64 `json:"score"`
	UnitCount int     `json:"unit_count"`
}

// IdentifierKind classifies a quick-fetch identifier pasted into the Search bar.
type IdentifierKind string

const (
	IdentifierNone  IdentifierKind = ""
	IdentifierDOI   IdentifierKind = "doi"
	IdentifierPMID  IdentifierKind = "pmid"
	IdentifierArXiv IdentifierKind = "arxiv"
)

var (
	doiPattern   = regexp.MustCompile(`(?i)\b(10\.\d{4,9}/[-._;()/:A-Z0-9]+)\b`)
	pmidPattern  = regexp.MustCompile(`(?i)^(?:pmid\s*[:#]?\s*)(\d{6,9})$`)
	arxivPattern = regexp.MustCompile(`(?i)^(?:arxiv\s*[:#]?\s*)?(\d{4}\.\d{4,5}(?:v\d+)?)$`)
)

// DetectPaperIdentifier inspects user search input and extracts a DOI, PMID, or
// arXiv ID when pasted directly, enabling non-intrusive one-click fetch.
func DetectPaperIdentifier(input string) (IdentifierKind, string) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return IdentifierNone, ""
	}
	if m := doiPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		return IdentifierDOI, strings.TrimRight(m[1], ".,;)")
	}
	if m := pmidPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		return IdentifierPMID, m[1]
	}
	if m := arxivPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		return IdentifierArXiv, m[1]
	}
	return IdentifierNone, ""
}
