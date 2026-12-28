package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// HostMode selects the visual framing of RenderSidebar.
type HostMode uint8

const (
	// HostModeAsterLab renders a clean 360px right drawer embedded natively inside AsterLab.
	HostModeAsterLab HostMode = iota
	// HostModeFloating renders the Style-A punched-hole companion spine framing.
	HostModeFloating
)

// Creator mirrors the optional structured author record from Rust `paperforge-library`.
type Creator struct {
	Role    string `json:"role,omitempty"`
	Family  string `json:"family,omitempty"`
	Given   string `json:"given,omitempty"`
	Literal string `json:"literal,omitempty"`
}

// DisplayName formats `"Alice Smith"` or `"张明"`.
func (c Creator) DisplayName() string {
	if lit := strings.TrimSpace(c.Literal); lit != "" {
		return lit
	}
	fam := strings.TrimSpace(c.Family)
	giv := strings.TrimSpace(c.Given)
	if fam == "" {
		return giv
	}
	if giv == "" {
		return fam
	}
	if containsCJK(fam) || containsCJK(giv) {
		return fam + giv
	}
	return giv + " " + fam
}

// Paper is the canonical wire model matching Rust `paperforge-library` & `paperforge-core`
// Protocol 0.1.0.
type Paper struct {
	ID               string    `json:"id"`
	CiteKey          string    `json:"cite_key"`
	CiteKeyPinned    bool      `json:"cite_key_pinned,omitempty"`
	Title            string    `json:"title"`
	Authors          []string  `json:"authors,omitempty"`
	Creators         []Creator `json:"creators,omitempty"`
	FirstAuthor      string    `json:"first_author,omitempty"`
	Year             int       `json:"year,omitempty"`
	Journal          string    `json:"journal,omitempty"`
	Volume           string    `json:"volume,omitempty"`
	Issue            string    `json:"issue,omitempty"`
	Pages            string    `json:"pages,omitempty"`
	DOI              string    `json:"doi,omitempty"`
	CSTR             string    `json:"cstr,omitempty"`
	Abstract         string    `json:"abstract,omitempty"`
	ImpactFactor     float64   `json:"impact_factor,omitempty"`
	JournalPartition string    `json:"journal_partition,omitempty"`
	HasPDF           bool      `json:"has_pdf,omitempty"`
	PDFPath          string    `json:"pdf_path,omitempty"`
	OCRStatus        string    `json:"ocr_status,omitempty"`
	SourceKind       string    `json:"source_kind,omitempty"`
	SourceExternalID string    `json:"source_external_id,omitempty"`
	Unread           bool      `json:"unread,omitempty"`
	Starred          bool      `json:"starred,omitempty"`
	AnnotationCount  int       `json:"annotation_count,omitempty"`
	Tags             []string  `json:"tags,omitempty"`
	Collections      []string  `json:"collections,omitempty"`
	FolderIDs        []string  `json:"folder_ids,omitempty"`
}

// UnmarshalJSON hydrates Authors from Creators when the Rust backend emits
// `creators` without a flat `authors` slice.
func (p *Paper) UnmarshalJSON(data []byte) error {
	type alias Paper
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	*p = Paper(tmp)
	p.Hydrate()
	return nil
}

// Hydrate normalizes derived author/citekey fields after loading or decoding.
func (p *Paper) Hydrate() {
	if len(p.Authors) == 0 && len(p.Creators) > 0 {
		authors := make([]string, 0, len(p.Creators))
		for _, c := range p.Creators {
			if name := c.DisplayName(); name != "" {
				authors = append(authors, name)
			}
		}
		p.Authors = authors
	}
	if strings.TrimSpace(p.FirstAuthor) == "" && len(p.Authors) > 0 {
		p.FirstAuthor = p.Authors[0]
	}
	if strings.TrimSpace(p.PDFPath) != "" {
		p.HasPDF = true
	}
}

// EffectiveCiteKey returns CiteKey or falls back to ID.
func (p Paper) EffectiveCiteKey() string {
	if ck := strings.TrimSpace(p.CiteKey); ck != "" {
		return ck
	}
	return strings.TrimSpace(p.ID)
}

// ShortAuthors returns `"Smith et al."` or `"张明 等"`.
func (p Paper) ShortAuthors() string {
	if len(p.Authors) == 0 {
		return strings.TrimSpace(p.FirstAuthor)
	}
	first := strings.TrimSpace(p.Authors[0])
	if len(p.Authors) == 1 {
		return first
	}
	if containsCJK(first) {
		return first + " 等"
	}
	parts := strings.Fields(first)
	surname := first
	if len(parts) > 1 {
		surname = parts[len(parts)-1]
	}
	return surname + " et al."
}

// IsParsed reports whether structured full-text OCR has completed.
func (p Paper) IsParsed() bool {
	s := strings.ToLower(strings.TrimSpace(p.OCRStatus))
	return s == "done" || s == "completed" || s == "ready"
}

// IsZotero reports whether this paper originates from a read-only Zotero sync.
func (p Paper) IsZotero() bool {
	return strings.EqualFold(strings.TrimSpace(p.SourceKind), "zotero") ||
		strings.TrimSpace(p.SourceExternalID) != ""
}

// NoteFilename returns the canonical pure-Markdown note basename (`<citekey>.md`).
func (p Paper) NoteFilename() string {
	ck := strings.TrimSpace(p.EffectiveCiteKey())
	if ck == "" {
		ck = "untitled"
	}
	return ck + ".md"
}

// FormatBibliography renders a deterministic client-side citation string for
// `"gbt7714"`, `"nature"`, `"apa7"`, or `"bibtex"` when offline or before RPC completes.
func (p Paper) FormatBibliography(styleID string) string {
	authors := p.Authors
	if len(authors) == 0 && strings.TrimSpace(p.FirstAuthor) != "" {
		authors = []string{strings.TrimSpace(p.FirstAuthor)}
	}
	authorStr := strings.Join(authors, ", ")
	if authorStr == "" {
		authorStr = "Anonymous"
	}
	yearStr := ""
	if p.Year > 0 {
		yearStr = strconv.Itoa(p.Year)
	}
	switch strings.ToLower(strings.TrimSpace(styleID)) {
	case "bibtex":
		var b strings.Builder
		b.WriteString("@article{")
		b.WriteString(p.EffectiveCiteKey())
		b.WriteString(",\n")
		fmt.Fprintf(&b, "  title = {%s},\n", p.Title)
		fmt.Fprintf(&b, "  author = {%s},\n", strings.Join(authors, " and "))
		if p.Journal != "" {
			fmt.Fprintf(&b, "  journal = {%s},\n", p.Journal)
		}
		if yearStr != "" {
			fmt.Fprintf(&b, "  year = {%s},\n", yearStr)
		}
		if p.Volume != "" {
			fmt.Fprintf(&b, "  volume = {%s},\n", p.Volume)
		}
		if p.Issue != "" {
			fmt.Fprintf(&b, "  number = {%s},\n", p.Issue)
		}
		if p.Pages != "" {
			fmt.Fprintf(&b, "  pages = {%s},\n", p.Pages)
		}
		if p.DOI != "" {
			fmt.Fprintf(&b, "  doi = {%s},\n", p.DOI)
		}
		b.WriteString("}")
		return b.String()
	case "nature":
		parts := []string{authorStr + ".", p.Title + "."}
		venue := p.Journal
		if p.Volume != "" {
			venue += " " + p.Volume
		}
		if p.Pages != "" {
			venue += ", " + p.Pages
		}
		if yearStr != "" {
			venue += " (" + yearStr + ")"
		}
		if strings.TrimSpace(venue) != "" {
			parts = append(parts, strings.TrimSpace(venue)+".")
		}
		return strings.Join(parts, " ")
	case "apa7":
		yr := "(n.d.)."
		if yearStr != "" {
			yr = "(" + yearStr + ")."
		}
		out := fmt.Sprintf("%s %s %s.", authorStr, yr, p.Title)
		if p.Journal != "" {
			out += " " + p.Journal
			if p.Volume != "" {
				out += ", " + p.Volume
				if p.Issue != "" {
					out += "(" + p.Issue + ")"
				}
			}
			if p.Pages != "" {
				out += ", " + p.Pages
			}
			out += "."
		}
		if p.DOI != "" {
			out += " https://doi.org/" + p.DOI
		}
		return out
	default: // gbt7714 (GB/T 7714-2025)
		out := fmt.Sprintf("%s. %s[J].", authorStr, p.Title)
		if p.Journal != "" {
			out += " " + p.Journal
		}
		if yearStr != "" {
			out += ", " + yearStr
		}
		if p.Volume != "" {
			out += ", " + p.Volume
			if p.Issue != "" {
				out += "(" + p.Issue + ")"
			}
		}
		if p.Pages != "" {
			out += ": " + p.Pages
		}
		out += "."
		if p.DOI != "" {
			out += " DOI:" + p.DOI + "."
		} else if p.CSTR != "" {
			out += " CSTR:" + p.CSTR + "."
		}
		return out
	}
}

// Folder represents either a local user collection (`Source: "local"`) or a
// read-only synced Zotero collection (`Source: "zotero"`).
type Folder struct {
	ID          string `json:"id"`
	ParentID    string `json:"parent_id,omitempty"`
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Source      string `json:"source,omitempty"` // "local" | "zotero"
	ExternalKey string `json:"external_key,omitempty"`
	Count       int    `json:"count,omitempty"`
}

// EffectiveSource normalizes empty source values to `"local"`.
func (f Folder) EffectiveSource() string {
	if strings.EqualFold(strings.TrimSpace(f.Source), "zotero") {
		return "zotero"
	}
	return "local"
}

// OrgTree holds the unified local + Zotero hierarchy and paper memberships (`paper_id -> []folder_id`).
type OrgTree struct {
	Folders     []Folder            `json:"folders"`
	Memberships map[string][]string `json:"memberships"`
}

// Annotation represents a highlight, inline translation, cropped figure area, or
// note anchored to a page of a paper.
type Annotation struct {
	ID          string `json:"id"`
	PaperID     string `json:"paper_id"`
	Page        int    `json:"page"`
	Kind        string `json:"kind"` // "highlight" | "translation" | "area" | "note"
	Color       string `json:"color,omitempty"`
	RectJSON    string `json:"rect_json,omitempty"`
	Quote       string `json:"quote,omitempty"`
	Translation string `json:"translation,omitempty"`
	Comment     string `json:"comment,omitempty"`
	AreaImage   string `json:"area_image,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// PaperNote represents a paper's pure-Markdown note stored at `~/.paperforge/notes/<citekey>.md`.
type PaperNote struct {
	PaperID string `json:"paper_id"`
	CiteKey string `json:"cite_key"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Exists  bool   `json:"exists"`
}

// EvidenceHit is a matched full-text, annotation, or note passage surfaced by SearchProvider.
type EvidenceHit struct {
	PaperID string `json:"paper_id"`
	CiteKey string `json:"cite_key"`
	Title   string `json:"title"`
	Page    int    `json:"page"`
	AnnotID string `json:"annot_id,omitempty"`
	Kind    string `json:"kind"` // "text" | "highlight" | "translation" | "note"
	Snippet string `json:"snippet"`
	Heading string `json:"heading,omitempty"`
}

// SearchBundle is the zero-syntax partitioned payload returned to AsterLab `Ctrl+O`.
type SearchBundle struct {
	Papers                []Paper       `json:"papers"`
	Evidence              []EvidenceHit `json:"evidence"`
	DetectedDOI           string        `json:"detected_doi,omitempty"`
	OnlineLookupAvailable bool          `json:"online_lookup_available"`
}

// PDFRenderPage holds a rasterized PDF page returned by `pdf.render_page` (libpdfium).
type PDFRenderPage struct {
	Page       int    `json:"page"`
	PageCount  int    `json:"page_count"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	PaperTheme string `json:"paper_theme"`
	PNGBase64  string `json:"png_base64"`
	RenderMS   int64  `json:"render_ms"`
}

// PDFDoctorReport describes local libpdfium availability reported by `pdf.doctor`.
type PDFDoctorReport struct {
	Available     bool     `json:"available"`
	Engine        string   `json:"engine,omitempty"`
	LibraryPath   string   `json:"library_path,omitempty"`
	SearchedPaths []string `json:"searched_paths,omitempty"`
	Error         string   `json:"error,omitempty"`
	Message       string   `json:"message,omitempty"`
}

// ZoteroProfile mirrors `zotero.discover` output.
type ZoteroProfile struct {
	DataDir     string `json:"data_dir"`
	SQLitePath  string `json:"sqlite_path"`
	HasBBT      bool   `json:"has_bbt"`
	HasStorage  bool   `json:"has_storage"`
	Recommended bool   `json:"recommended"`
}

// ZoteroSyncReport summarizes a Zotero sync (`zotero.sync`) or migrate (`zotero.migrate`) run.
type ZoteroSyncReport struct {
	Added             int      `json:"added,omitempty"`
	Updated           int      `json:"updated,omitempty"`
	FoldersSynced     int      `json:"folders_synced,omitempty"`
	Imported          int      `json:"imported,omitempty"`
	SkippedExisting   int      `json:"skipped_existing,omitempty"`
	FoldersCreated    int      `json:"folders_created,omitempty"`
	AttachmentsLinked int      `json:"attachments_linked,omitempty"`
	CiteKeysPinned    int      `json:"cite_keys_pinned,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	DurationMS        int64    `json:"duration_ms,omitempty"`
}

// FormattedCitation bundles citation renderings returned by `cite.format`.
type FormattedCitation struct {
	StyleID  string `json:"style_id"`
	Plain    string `json:"plain"`
	Markdown string `json:"markdown"`
	HTML     string `json:"html"`
	RTF      string `json:"rtf"`
}

// StructuredBlock holds one interactive reading paragraph/section or figure block
// for the Detail Workbench and Darkline Popup PDF Reader.
type StructuredBlock struct {
	ID            string `json:"id"`
	Page          int    `json:"page"`
	Heading       string `json:"heading,omitempty"`
	Source        string `json:"source"`
	Target        string `json:"target,omitempty"`
	FigureLabel   string `json:"figure_label,omitempty"`
	FigureCaption string `json:"figure_caption,omitempty"`
}

// Attachment mirrors a file attached to a paper via `library.add_attachment`.
type Attachment struct {
	ID        string `json:"id"`
	PaperID   string `json:"paper_id"`
	Role      string `json:"role"`
	RelPath   string `json:"rel_path"`
	AbsPath   string `json:"abs_path,omitempty"`
	MIME      string `json:"mime"`
	Bytes     uint64 `json:"bytes"`
	SHA256    string `json:"sha256,omitempty"`
	Label     string `json:"label,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// DedupCandidate mirrors a duplicate paper pair returned by `library.find_duplicates`.
type DedupCandidate struct {
	PrimaryID         string  `json:"primary_id"`
	SecondaryID       string  `json:"secondary_id"`
	Level             uint8   `json:"level"`
	Score             float64 `json:"score"`
	Reason            string  `json:"reason"`
	IsPreprintUpgrade bool    `json:"is_preprint_upgrade,omitempty"`
}

// BibExportTarget mirrors an automatic `.bib` export target registered via `library.register_bib_export`.
type BibExportTarget struct {
	ID         string `json:"id"`
	FolderID   string `json:"folder_id,omitempty"`
	OutputPath string `json:"output_path"`
	Enabled    bool   `json:"enabled"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

// OnlineCandidate mirrors one scholarly search candidate returned by `ingest.search_online`.
type OnlineCandidate struct {
	Paper   Paper    `json:"paper"`
	PDFURLs []string `json:"pdf_urls,omitempty"`
	Sources []string `json:"sources,omitempty"`
}

// OCRParseOptions configures a cloud or companion `ocr.parse` request.
type OCRParseOptions struct {
	Provider       string
	ProviderConfig map[string]any
	DocID          string
	ExportMarkdown bool
}

// OCRParseResult summarizes a completed `ocr.parse` run and its output artifact paths.
type OCRParseResult struct {
	BundleDir    string   `json:"bundle_dir,omitempty"`
	MarkdownPath string   `json:"markdown_path,omitempty"`
	IRPath       string   `json:"ir_path,omitempty"`
	PageCount    int      `json:"page_count,omitempty"`
	BlockCount   int      `json:"block_count,omitempty"`
	FigureCount  int      `json:"figure_count,omitempty"`
	TableCount   int      `json:"table_count,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// ViewBookmark remembers an optional per-workspace default source mode and folder
// inside `~/.paperforge/config/plugin.json` (never couples to AsterLab project files).
type ViewBookmark struct {
	SourceMode string `json:"source_mode"`
	FolderID   string `json:"folder_id,omitempty"`
}

// ReaderOpenOptions configures OpenPDFReader when launching or focusing the popup reader.
type ReaderOpenOptions struct {
	Page       int
	AnnotID    string
	ViewMode   string // "pdf" | "bilingual" | "reflow"
	PaperTheme string // "dark" | "sepia" | "light"
	OpenNotes  bool
}

// HostCallbacks defines the minimal host bridge AsterLab passes when embedding PaperForge.
type HostCallbacks struct {
	WorkspaceKey           func() string
	InsertCitation         func(citeText string)
	OpenMarkdownFile       func(absPath string)
	CopyToWorkspace        func(srcPath, suggestedName string) error
	OpenSystemPath         func(pathOrURL string)
	OpenModelRolesSettings func()
	ResolveModelRole       func(role string) string
	TranslateText          func(ctx context.Context, text string) (string, error)
	OnOpenCtrlO            func(initialTab, initialQuery string)
	OnToast                func(msg string)
}

func containsCJK(s string) bool {
	for _, r := range s {
		if (r >= 0x3400 && r <= 0x4DBF) ||
			(r >= 0x4E00 && r <= 0x9FFF) ||
			(r >= 0xF900 && r <= 0xFAFF) ||
			(r >= 0x3040 && r <= 0x30FF) ||
			(r >= 0xAC00 && r <= 0xD7AF) {
			return true
		}
	}
	return false
}
