// Package library implements PaperForge Desktop's standalone, zero-Zotero
// Native Library engine backed by pure-Go SQLite WAL (Schema v8, backward
// compatible with paperforge-daemon Schema v7), FTS5 search, human-readable
// file archiving, Better-BibTeX-grade CiteKey pinning, 4-level deduplication,
// lossless merging, and project-level automatic refs.bib synchronization.
package library

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
)

// ItemType classifies a bibliographic work for CSL (e.g. GB/T 7714 [J]/[M]/[D]/[C]).
type ItemType string

const (
	ItemJournalArticle  ItemType = "journal_article"
	ItemConferencePaper ItemType = "conference_paper"
	ItemPreprint        ItemType = "preprint"
	ItemBook            ItemType = "book"
	ItemThesis          ItemType = "thesis"
	ItemPatent          ItemType = "patent"
	ItemWebpage         ItemType = "webpage"
	ItemReport          ItemType = "report"
)

// ArchiveMode controls whether imported PDFs are copied into the library's
// human-readable papers/ directory or linked in place.
type ArchiveMode string

const (
	ArchiveCopy ArchiveMode = "copy"
	ArchiveLink ArchiveMode = "link"
)

// Creator represents a structured scholarly contributor (author, editor, translator).
type Creator struct {
	Role    string `json:"role,omitempty"` // "author" | "editor" | "translator"
	Family  string `json:"family,omitempty"`
	Given   string `json:"given,omitempty"`
	Literal string `json:"literal,omitempty"` // Institutional or single-field name
	ORCID   string `json:"orcid,omitempty"`
}

// DisplayName formats a human-readable full name ("Alice Smith" or "张明").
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
	if ContainsCJK(fam + giv) {
		return fam + giv
	}
	return giv + " " + fam
}

// InvertedName formats "Family, Given" for BibTeX/RIS interchange.
func (c Creator) InvertedName() string {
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
	if ContainsCJK(fam + giv) {
		return fam + giv
	}
	return fam + ", " + giv
}

// Surname returns the primary family name used for citekeys and short citations.
func (c Creator) Surname() string {
	if fam := strings.TrimSpace(c.Family); fam != "" {
		return fam
	}
	if lit := strings.TrimSpace(c.Literal); lit != "" {
		return lit
	}
	return strings.TrimSpace(c.Given)
}

// ParseCreatorString parses either "Family, Given", "Given Family", or a CJK full name.
func ParseCreatorString(raw string) Creator {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Creator{}
	}
	if idx := strings.Index(s, ","); idx > 0 {
		return Creator{
			Role:   "author",
			Family: strings.TrimSpace(s[:idx]),
			Given:  strings.TrimSpace(s[idx+1:]),
		}
	}
	if ContainsCJK(s) && !strings.ContainsAny(s, " \t") {
		runes := []rune(s)
		if len(runes) >= 2 && len(runes) <= 4 {
			return Creator{
				Role:   "author",
				Family: string(runes[:1]),
				Given:  string(runes[1:]),
			}
		}
		return Creator{Role: "author", Literal: s}
	}
	parts := strings.Fields(s)
	if len(parts) == 1 {
		return Creator{Role: "author", Literal: parts[0]}
	}
	return Creator{
		Role:   "author",
		Given:  strings.Join(parts[:len(parts)-1], " "),
		Family: parts[len(parts)-1],
	}
}

// Attachment represents a single file attached to a paper (main PDF, SI, XML, etc.).
type Attachment struct {
	ID        string `json:"id"`
	PaperID   string `json:"paper_id"`
	Role      string `json:"role"` // "main_pdf" | "supplementary" | "preprint" | "jats_xml" | "html"
	RelPath   string `json:"rel_path"`
	AbsPath   string `json:"abs_path,omitempty"`
	MIME      string `json:"mime"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256,omitempty"`
	Label     string `json:"label,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// Paper is PaperForge Native Library's complete, Zotero-independent bibliographic record.
type Paper struct {
	ID                 string            `json:"id"` // stored in papers.zotero_key for v7 compat
	CiteKey            string            `json:"cite_key"`
	CiteKeyPinned      bool              `json:"cite_key_pinned"`
	ItemType           ItemType          `json:"item_type"`
	Language           string            `json:"language"` // "en" | "zh" | ...
	Title              string            `json:"title"`
	Creators           []Creator         `json:"creators,omitempty"`
	FirstAuthor        string            `json:"first_author,omitempty"`
	Year               int               `json:"year,omitempty"`
	PublishedDate      string            `json:"published_date,omitempty"` // YYYY-MM-DD
	Journal            string            `json:"journal,omitempty"`
	JournalAbbrev      string            `json:"journal_abbrev,omitempty"`
	Volume             string            `json:"volume,omitempty"`
	Issue              string            `json:"issue,omitempty"`
	Pages              string            `json:"pages,omitempty"`
	ISSN               string            `json:"issn,omitempty"`
	ISBN               string            `json:"isbn,omitempty"`
	Publisher          string            `json:"publisher,omitempty"`
	DOI                string            `json:"doi,omitempty"`
	PMID               string            `json:"pmid,omitempty"`
	PMCID              string            `json:"pmcid,omitempty"`
	ArXivID            string            `json:"arxiv_id,omitempty"`
	CSTR               string            `json:"cstr,omitempty"` // China Science & Technology Resource ID (GB/T 7714-2025)
	URL                string            `json:"url,omitempty"`
	Abstract           string            `json:"abstract,omitempty"`
	Domain             string            `json:"domain,omitempty"`
	Tags               []string          `json:"tags,omitempty"`
	Collections        []string          `json:"collections,omitempty"`
	Extra              map[string]string `json:"extra,omitempty"`
	ImpactFactor       float64           `json:"impact_factor,omitempty"`
	ImpactFactorSource string            `json:"impact_factor_source,omitempty"`
	JournalPartition   string            `json:"journal_partition,omitempty"`
	CitationCount      int               `json:"citation_count,omitempty"`
	HasPDF             bool              `json:"has_pdf"`
	PDFPath            string            `json:"pdf_path,omitempty"`
	PDFSHA256          string            `json:"pdf_sha256,omitempty"`
	OCRStatus          string            `json:"ocr_status,omitempty"`
	DeepReadingStatus  string            `json:"deep_reading_status,omitempty"`
	SourceKind         string            `json:"source_kind,omitempty"`        // native_drop | clipper | fetch | zotero_import | bib_import
	SourceExternalID   string            `json:"source_external_id,omitempty"` // original Zotero key when imported
	CreatedAt          string            `json:"created_at,omitempty"`
	UpdatedAt          string            `json:"updated_at,omitempty"`

	// Hydrated relations (populated on detail reads)
	Attachments []Attachment `json:"attachments,omitempty"`
	FolderIDs   []string     `json:"folder_ids,omitempty"`
	Aliases     []string     `json:"aliases,omitempty"`
}

// Normalize fills derived defaults (ItemType, Language, FirstAuthor, normalized DOI).
func (p *Paper) Normalize() {
	p.Title = strings.TrimSpace(p.Title)
	p.Journal = strings.TrimSpace(p.Journal)
	p.DOI = NormalizeDOI(p.DOI)
	p.PMID = strings.TrimSpace(p.PMID)
	p.PMCID = strings.TrimSpace(p.PMCID)
	p.ArXivID = NormalizeArXivID(p.ArXivID)
	p.CSTR = strings.TrimSpace(p.CSTR)
	if p.ItemType == "" {
		if p.ArXivID != "" && p.Journal == "" {
			p.ItemType = ItemPreprint
		} else {
			p.ItemType = ItemJournalArticle
		}
	}
	if p.Year == 0 && len(p.PublishedDate) >= 4 {
		if y, err := strconv.Atoi(p.PublishedDate[:4]); err == nil && y >= 1500 && y <= 2200 {
			p.Year = y
		}
	}
	if p.FirstAuthor == "" && len(p.Creators) > 0 {
		p.FirstAuthor = p.Creators[0].DisplayName()
	}
	if p.Language == "" {
		p.Language = DetectLanguage(p.Title, p.Journal, p.Creators)
	}
	if p.PDFPath != "" {
		p.HasPDF = true
	}
}

// AuthorsList returns flat display names for all creators.
func (p Paper) AuthorsList() []string {
	out := make([]string, 0, len(p.Creators))
	for _, c := range p.Creators {
		if name := c.DisplayName(); name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 && strings.TrimSpace(p.FirstAuthor) != "" {
		out = append(out, strings.TrimSpace(p.FirstAuthor))
	}
	return out
}

// AuthorsShort formats compact localized attribution ("Smith et al." or "张明 等").
func (p Paper) AuthorsShort() string {
	if len(p.Creators) == 0 {
		return strings.TrimSpace(p.FirstAuthor)
	}
	first := p.Creators[0].DisplayName()
	if p.Language != "zh" && !ContainsCJK(first) {
		first = p.Creators[0].Surname()
	}
	if len(p.Creators) == 1 {
		return first
	}
	if p.Language == "zh" || ContainsCJK(first) {
		return first + " 等"
	}
	return first + " et al."
}

// ToPaperSummary converts this native Paper into the lightweight engine.PaperSummary
// consumed by the Floating Companion Notebook and Studio views.
func (p Paper) ToPaperSummary() engine.PaperSummary {
	return engine.PaperSummary{
		ZoteroKey:        p.ID,
		CitationKey:      p.CiteKey,
		Title:            p.Title,
		Year:             p.Year,
		DOI:              p.DOI,
		PMID:             p.PMID,
		Journal:          p.Journal,
		FirstAuthor:      p.FirstAuthor,
		Authors:          p.AuthorsList(),
		Abstract:         p.Abstract,
		ImpactFactor:     p.ImpactFactor,
		JournalPartition: p.JournalPartition,
		HasPDF:           p.HasPDF,
		OCRStatus:        p.OCRStatus,
		PDFPath:          p.PDFPath,
	}
}

// ToPaperCard converts this native Paper into an engine.PaperCard.
func (p Paper) ToPaperCard() *engine.PaperCard {
	key := p.CiteKey
	if key == "" {
		key = p.ID
	}
	summary := map[string]string{}
	if p.Abstract != "" {
		summary["overview"] = p.Abstract
	}
	return &engine.PaperCard{
		CiteKey:          key,
		ZoteroKey:        p.ID,
		Title:            p.Title,
		Authors:          p.AuthorsList(),
		Year:             p.Year,
		Venue:            p.Journal,
		DOI:              p.DOI,
		ImpactFactor:     p.ImpactFactor,
		JournalPartition: p.JournalPartition,
		Summary6D:        summary,
		PaperURI:         "paper://doc/" + key,
	}
}

// Folder represents a user project folder in the unified SQLite Organizer.
type Folder struct {
	ID        string `json:"id"`
	ParentID  string `json:"parent_id,omitempty"`
	Name      string `json:"name"`
	Color     string `json:"color,omitempty"`
	SortOrder int    `json:"sort_order"`
	Count     int    `json:"count,omitempty"`
}

// OrgCounts summarizes smart-view counters for the Organizer Tree.
type OrgCounts struct {
	Total         int `json:"total"`
	Uncategorized int `json:"uncategorized"`
	MissingPDF    int `json:"missing_pdf"`
	Duplicates    int `json:"duplicates"`
}

// OrgTree holds the full project hierarchy and memberships.
type OrgTree struct {
	Folders     []Folder            `json:"folders"`
	Memberships map[string][]string `json:"memberships"` // paper_id -> []folder_id
	Counts      OrgCounts           `json:"counts"`
}

// DedupCandidate identifies two papers suspected to represent the same work.
type DedupCandidate struct {
	PrimaryID         string  `json:"primary_id"`
	SecondaryID       string  `json:"secondary_id"`
	Level             int     `json:"level"` // 1=SHA256, 2=DOI/PMID/arXiv, 3=Preprint->Published, 4=FuzzyTitle
	Score             float64 `json:"score"`
	Reason            string  `json:"reason"`
	IsPreprintUpgrade bool    `json:"is_preprint_upgrade,omitempty"`
}

// BibExportTarget configures automatic .bib synchronization for a project folder (or whole library when FolderID == "").
type BibExportTarget struct {
	ID         string `json:"id"`
	FolderID   string `json:"folder_id,omitempty"`
	OutputPath string `json:"output_path"`
	Enabled    bool   `json:"enabled"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

// ListOptions filters and sorts papers returned by Store.ListPapers.
type ListOptions struct {
	Query      string
	FolderID   string
	SmartView  string // "" | "all" | "uncategorized" | "missing_pdf" | "recent"
	HasPDFOnly bool
	Language   string
	MinYear    int
	MaxYear    int
	Limit      int
	Offset     int
}

// ContainsCJK reports whether s contains any Han/Hiragana/Katakana/Hangul rune.
func ContainsCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

// DetectLanguage infers "zh" vs "en" from title, journal, and creator names.
func DetectLanguage(title, journal string, creators []Creator) string {
	cjkCount := 0
	latinCount := 0
	for _, r := range title + " " + journal {
		if unicode.In(r, unicode.Han) {
			cjkCount++
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			latinCount++
		}
	}
	if cjkCount >= 2 && cjkCount*3 >= latinCount {
		return "zh"
	}
	if cjkCount == 0 && len(creators) > 0 && ContainsCJK(creators[0].DisplayName()) && latinCount == 0 {
		return "zh"
	}
	return "en"
}

// NormalizeDOI strips URL prefixes, full-width punctuation, and trailing punctuation.
func NormalizeDOI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Replace Chinese full-width punctuation variants commonly copied from CNKI/PDFs.
	replacer := strings.NewReplacer("：", ":", "．", ".", "／", "/", "－", "-", "—", "-")
	s = replacer.Replace(s)
	lower := strings.ToLower(s)
	for _, pref := range []string{"https://doi.org/", "http://doi.org/", "https://dx.doi.org/", "http://dx.doi.org/", "doi:", "doi "} {
		if strings.HasPrefix(lower, pref) {
			s = strings.TrimSpace(s[len(pref):])
			lower = strings.ToLower(s)
		}
	}
	s = strings.TrimRight(s, ".,;)]}>")
	return strings.TrimSpace(s)
}

// NormalizeArXivID strips "arXiv:" / URL prefixes and trailing version whitespace.
func NormalizeArXivID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	for _, pref := range []string{"https://arxiv.org/abs/", "http://arxiv.org/abs/", "https://arxiv.org/pdf/", "http://arxiv.org/pdf/", "arxiv:"} {
		if strings.HasPrefix(lower, pref) {
			s = strings.TrimSpace(s[len(pref):])
			lower = strings.ToLower(s)
		}
	}
	s = strings.TrimSuffix(s, ".pdf")
	return strings.TrimSpace(s)
}

// NewPaperID generates a short, stable, URL-safe native PaperForge ID ("PF" + 6 base32 chars).
func NewPaperID() string {
	var buf [5]byte
	_, _ = rand.Read(buf[:])
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf[:])
	return "PF" + enc[:6]
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func marshalJSONString(v any) string {
	if v == nil {
		return "[]"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}
