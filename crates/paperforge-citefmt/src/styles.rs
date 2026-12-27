//! CSL 1.0.2 style registry, 10 built-in scholarly styles (including bilingual
//! GB/T 7714-2025), and runtime custom `.csl` XML parser/renderer.

use crate::csljson::clean_cstr;
use crate::rtf::{render_bibliography, render_spans, StyledSpan};
use crate::CiteFmtError;
use paperforge_library::{
    contains_cjk, normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper,
};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::fmt;
use std::fs;
use std::path::Path;
use std::str::FromStr;
use std::sync::RwLock;

/// Target serialization format for rendered citations and bibliographies.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum OutputFormat {
    #[default]
    Plain,
    Markdown,
    Html,
    Rtf,
}

impl OutputFormat {
    /// Parses a format string case-insensitively (`plain`, `markdown`/`md`, `html`, `rtf`).
    pub fn parse(raw: &str) -> Result<Self, CiteFmtError> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "" | "plain" | "text" | "txt" => Ok(Self::Plain),
            "markdown" | "md" => Ok(Self::Markdown),
            "html" | "htm" => Ok(Self::Html),
            "rtf" | "word" | "wps" => Ok(Self::Rtf),
            other => Err(CiteFmtError::InvalidFormat(other.to_string())),
        }
    }

    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Plain => "plain",
            Self::Markdown => "markdown",
            Self::Html => "html",
            Self::Rtf => "rtf",
        }
    }
}

impl fmt::Display for OutputFormat {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

impl FromStr for OutputFormat {
    type Err = CiteFmtError;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Self::parse(s)
    }
}

/// Descriptive metadata for a built-in or user-registered citation style.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct StyleMeta {
    pub id: String,
    pub name: String,
    pub short_name: String,
    pub category: String,
    pub description: String,
    pub numeric: bool,
    pub bilingual: bool,
    pub custom: bool,
}

/// Parsed configuration extracted from a custom `.csl` 1.0.2 XML stylesheet.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct CustomCslStyle {
    pub id: String,
    pub title: String,
    pub short_title: String,
    pub style_class: String,
    pub citation_format: String,
    pub default_locale: String,
    pub et_al_min: usize,
    pub et_al_use_first: usize,
    pub hanging_indent: bool,
    pub bilingual: bool,
    pub et_al_term: Option<String>,
    pub raw_xml: String,
}

impl CustomCslStyle {
    pub fn to_meta(&self) -> StyleMeta {
        StyleMeta {
            id: self.id.clone(),
            name: self.title.clone(),
            short_name: if self.short_title.is_empty() {
                self.title.clone()
            } else {
                self.short_title.clone()
            },
            category: "custom".to_string(),
            description: format!(
                "Custom CSL ({}, et-al-min={}, et-al-use-first={})",
                self.citation_format, self.et_al_min, self.et_al_use_first
            ),
            numeric: self.is_numeric(),
            bilingual: self.bilingual,
            custom: true,
        }
    }

    pub fn is_numeric(&self) -> bool {
        self.citation_format.eq_ignore_ascii_case("numeric")
            || self.citation_format.eq_ignore_ascii_case("label")
    }
}

/// Thread-safe registry combining the 10 built-in scholarly styles and dynamically
/// loaded custom `.csl` XML stylesheets.
#[derive(Debug, Default)]
pub struct StyleRegistry {
    custom: RwLock<HashMap<String, CustomCslStyle>>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum BuiltinStyle {
    Gbt7714_2025,
    Gbt7714_2025AuthorDate,
    Gbt7714_2015,
    Nature,
    Science,
    Cell,
    Ieee,
    Apa7,
    Vancouver,
    Chicago18,
}

impl BuiltinStyle {
    const ALL: [Self; 10] = [
        Self::Gbt7714_2025,
        Self::Gbt7714_2025AuthorDate,
        Self::Gbt7714_2015,
        Self::Nature,
        Self::Science,
        Self::Cell,
        Self::Ieee,
        Self::Apa7,
        Self::Vancouver,
        Self::Chicago18,
    ];

    fn from_id(raw: &str) -> Option<Self> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "gbt7714-2025" | "gbt7714" | "gb/t 7714-2025" | "gb/t 7714" => Some(Self::Gbt7714_2025),
            "gbt7714-2025-author-date" | "gbt7714-author-date" | "gbt7714-ad" => {
                Some(Self::Gbt7714_2025AuthorDate)
            }
            "gbt7714-2015" | "gb/t 7714-2015" => Some(Self::Gbt7714_2015),
            "nature" => Some(Self::Nature),
            "science" => Some(Self::Science),
            "cell" => Some(Self::Cell),
            "ieee" => Some(Self::Ieee),
            "apa7" | "apa" | "apa-7" => Some(Self::Apa7),
            "vancouver" | "icmje" => Some(Self::Vancouver),
            "chicago18" | "chicago" | "chicago-18" => Some(Self::Chicago18),
            _ => None,
        }
    }

    fn id(self) -> &'static str {
        match self {
            Self::Gbt7714_2025 => "gbt7714-2025",
            Self::Gbt7714_2025AuthorDate => "gbt7714-2025-author-date",
            Self::Gbt7714_2015 => "gbt7714-2015",
            Self::Nature => "nature",
            Self::Science => "science",
            Self::Cell => "cell",
            Self::Ieee => "ieee",
            Self::Apa7 => "apa7",
            Self::Vancouver => "vancouver",
            Self::Chicago18 => "chicago18",
        }
    }

    fn meta(self) -> StyleMeta {
        match self {
            Self::Gbt7714_2025 => StyleMeta {
                id: "gbt7714-2025".to_string(),
                name: "GB/T 7714-2025 (顺序编码制)".to_string(),
                short_name: "GB/T 7714-2025".to_string(),
                category: "chinese".to_string(),
                description:
                    "Official GB/T 7714-2025 bilingual numeric style with CSTR and DOI support."
                        .to_string(),
                numeric: true,
                bilingual: true,
                custom: false,
            },
            Self::Gbt7714_2025AuthorDate => StyleMeta {
                id: "gbt7714-2025-author-date".to_string(),
                name: "GB/T 7714-2025 (著者-出版年制)".to_string(),
                short_name: "GB/T 7714-2025 AD".to_string(),
                category: "chinese".to_string(),
                description:
                    "Official GB/T 7714-2025 bilingual author-date style with CSTR and DOI support."
                        .to_string(),
                numeric: false,
                bilingual: true,
                custom: false,
            },
            Self::Gbt7714_2015 => StyleMeta {
                id: "gbt7714-2015".to_string(),
                name: "GB/T 7714-2015 (顺序编码制)".to_string(),
                short_name: "GB/T 7714-2015".to_string(),
                category: "chinese".to_string(),
                description: "Classic GB/T 7714-2015 bilingual numeric style (without CSTR)."
                    .to_string(),
                numeric: true,
                bilingual: true,
                custom: false,
            },
            Self::Nature => StyleMeta {
                id: "nature".to_string(),
                name: "Nature".to_string(),
                short_name: "Nature".to_string(),
                category: "stem".to_string(),
                description:
                    "Nature Portfolio numeric superscript style with italic journal and bold volume."
                        .to_string(),
                numeric: true,
                bilingual: false,
                custom: false,
            },
            Self::Science => StyleMeta {
                id: "science".to_string(),
                name: "Science".to_string(),
                short_name: "Science".to_string(),
                category: "stem".to_string(),
                description: "AAAS Science numeric style with italic journal and bold volume."
                    .to_string(),
                numeric: true,
                bilingual: false,
                custom: false,
            },
            Self::Cell => StyleMeta {
                id: "cell".to_string(),
                name: "Cell".to_string(),
                short_name: "Cell".to_string(),
                category: "stem".to_string(),
                description: "Cell Press author-date style with italic journal and volume."
                    .to_string(),
                numeric: false,
                bilingual: false,
                custom: false,
            },
            Self::Ieee => StyleMeta {
                id: "ieee".to_string(),
                name: "IEEE".to_string(),
                short_name: "IEEE".to_string(),
                category: "stem".to_string(),
                description: "IEEE numbered bracket style with quoted title and italic journal."
                    .to_string(),
                numeric: true,
                bilingual: false,
                custom: false,
            },
            Self::Apa7 => StyleMeta {
                id: "apa7".to_string(),
                name: "APA 7th Edition".to_string(),
                short_name: "APA 7".to_string(),
                category: "social".to_string(),
                description: "APA 7th Edition author-date style with hanging indent.".to_string(),
                numeric: false,
                bilingual: false,
                custom: false,
            },
            Self::Vancouver => StyleMeta {
                id: "vancouver".to_string(),
                name: "Vancouver (ICMJE)".to_string(),
                short_name: "Vancouver".to_string(),
                category: "medical".to_string(),
                description:
                    "ICMJE/MEDLINE Vancouver numeric style using abbreviated journal titles."
                        .to_string(),
                numeric: true,
                bilingual: false,
                custom: false,
            },
            Self::Chicago18 => StyleMeta {
                id: "chicago18".to_string(),
                name: "Chicago 18th Edition (Author-Date)".to_string(),
                short_name: "Chicago 18".to_string(),
                category: "humanities".to_string(),
                description:
                    "Chicago Manual of Style 18th Edition author-date bibliography style."
                        .to_string(),
                numeric: false,
                bilingual: false,
                custom: false,
            },
        }
    }

    fn hanging_indent(self) -> bool {
        matches!(
            self,
            Self::Gbt7714_2025AuthorDate | Self::Cell | Self::Apa7 | Self::Chicago18
        )
    }
}

enum ResolvedStyle {
    Builtin(BuiltinStyle),
    Custom(Box<CustomCslStyle>),
}

impl StyleRegistry {
    /// Creates a new registry pre-populated with all 10 built-in styles.
    pub fn new() -> Self {
        Self::default()
    }

    /// Lists all 10 built-in styles followed by registered custom `.csl` styles sorted by `id`.
    pub fn list_styles(&self) -> Vec<StyleMeta> {
        let mut out: Vec<StyleMeta> = BuiltinStyle::ALL.iter().map(|s| s.meta()).collect();
        let guard = self.custom.read().unwrap_or_else(|e| e.into_inner());
        let mut custom_metas: Vec<StyleMeta> =
            guard.values().map(CustomCslStyle::to_meta).collect();
        custom_metas.sort_by(|a, b| a.id.cmp(&b.id));
        out.extend(custom_metas);
        out
    }

    /// Returns metadata for a built-in or custom style ID if registered.
    pub fn get_style_meta(&self, style_id: &str) -> Option<StyleMeta> {
        let key = style_id.trim().to_ascii_lowercase();
        {
            let guard = self.custom.read().unwrap_or_else(|e| e.into_inner());
            if let Some(custom) = guard.get(&key) {
                return Some(custom.to_meta());
            }
        }
        BuiltinStyle::from_id(&key).map(BuiltinStyle::meta)
    }

    /// Resolves a style ID to its canonical registered ID (if known).
    pub fn resolve_style_id(&self, style_id: &str) -> Option<String> {
        let key = style_id.trim().to_ascii_lowercase();
        {
            let guard = self.custom.read().unwrap_or_else(|e| e.into_inner());
            if let Some(custom) = guard.get(&key) {
                return Some(custom.id.clone());
            }
        }
        BuiltinStyle::from_id(&key).map(|s| s.id().to_string())
    }

    /// Parses a `.csl` 1.0.2 XML string and registers it for immediate formatting use.
    pub fn register_csl(&self, xml: &str) -> Result<StyleMeta, CiteFmtError> {
        let parsed = parse_csl_xml(xml)?;
        let meta = parsed.to_meta();
        let key = parsed.id.to_ascii_lowercase();
        let mut guard = self.custom.write().unwrap_or_else(|e| e.into_inner());
        guard.insert(key, parsed);
        Ok(meta)
    }

    /// Reads a `.csl` file from disk and registers it in this registry.
    pub fn register_csl_file(&self, path: &Path) -> Result<StyleMeta, CiteFmtError> {
        let xml = fs::read_to_string(path)?;
        self.register_csl(&xml)
    }

    /// Formats a bibliography for `papers` in `style_id` and renders it into `out_fmt`.
    pub fn format_bibliography(
        &self,
        papers: &[Paper],
        style_id: &str,
        out_fmt: OutputFormat,
    ) -> Result<String, CiteFmtError> {
        let resolved = self.resolve(style_id)?;
        let (entries, hanging_indent) = match resolved {
            ResolvedStyle::Builtin(style) => {
                let entries: Vec<Vec<StyledSpan>> = papers
                    .iter()
                    .enumerate()
                    .map(|(idx, paper)| format_builtin_entry(style, paper, idx + 1))
                    .collect();
                (entries, style.hanging_indent())
            }
            ResolvedStyle::Custom(custom) => {
                let entries: Vec<Vec<StyledSpan>> = papers
                    .iter()
                    .enumerate()
                    .map(|(idx, paper)| format_custom_entry(&custom, paper, idx + 1))
                    .collect();
                (entries, custom.hanging_indent)
            }
        };
        Ok(render_bibliography(&entries, out_fmt, hanging_indent))
    }

    /// Formats an in-text citation for `papers` in `style_id` and renders it into `out_fmt`.
    ///
    /// For numeric styles, `numbers` supplies the citation numbers (defaulting to `1..=papers.len()`
    /// if empty or shorter than `papers`).
    pub fn format_inline(
        &self,
        papers: &[Paper],
        style_id: &str,
        numbers: &[usize],
        out_fmt: OutputFormat,
    ) -> Result<String, CiteFmtError> {
        let resolved = self.resolve(style_id)?;
        let resolved_nums = resolve_inline_numbers(papers.len(), numbers);
        let spans = match resolved {
            ResolvedStyle::Builtin(style) => format_builtin_inline(style, papers, &resolved_nums),
            ResolvedStyle::Custom(custom) => format_custom_inline(&custom, papers, &resolved_nums),
        };
        Ok(render_spans(&spans, out_fmt))
    }

    fn resolve(&self, style_id: &str) -> Result<ResolvedStyle, CiteFmtError> {
        let key = style_id.trim().to_ascii_lowercase();
        {
            let guard = self.custom.read().unwrap_or_else(|e| e.into_inner());
            if let Some(custom) = guard.get(&key) {
                return Ok(ResolvedStyle::Custom(Box::new(custom.clone())));
            }
        }
        if let Some(builtin) = BuiltinStyle::from_id(&key) {
            return Ok(ResolvedStyle::Builtin(builtin));
        }
        Err(CiteFmtError::UnknownStyle(style_id.to_string()))
    }
}

fn resolve_inline_numbers(paper_count: usize, numbers: &[usize]) -> Vec<usize> {
    if !numbers.is_empty() {
        return numbers.to_vec();
    }
    if paper_count == 0 {
        return Vec::new();
    }
    (1..=paper_count).collect()
}

/// Compresses numeric citation lists following CSL `collapse="citation-number"` rules
/// (3+ consecutive numbers collapse to `a-b`; pairs remain separated).
fn format_number_list(numbers: &[usize], sep: &str) -> String {
    if numbers.is_empty() {
        return String::new();
    }
    let mut parts: Vec<String> = Vec::new();
    let mut i = 0;
    while i < numbers.len() {
        let start = numbers[i];
        let mut end = start;
        let mut j = i + 1;
        while j < numbers.len() && numbers[j] == end + 1 {
            end = numbers[j];
            j += 1;
        }
        let run_len = j - i;
        if run_len >= 3 {
            parts.push(format!("{start}-{end}"));
        } else {
            for &n in &numbers[i..j] {
                parts.push(n.to_string());
            }
        }
        i = j;
    }
    parts.join(sep)
}

// ---------------------------------------------------------------------------
// Author / paper extraction helpers
// ---------------------------------------------------------------------------

fn primary_authors(paper: &Paper) -> Vec<Creator> {
    let mut authors: Vec<Creator> = paper
        .creators
        .iter()
        .filter(|c| {
            let r = c.role.trim();
            r.is_empty() || r.eq_ignore_ascii_case("author")
        })
        .cloned()
        .collect();
    if authors.is_empty() {
        authors = paper.creators.clone();
    }
    if authors.is_empty() && !paper.first_author.trim().is_empty() {
        let parsed = Creator::parse_creator_string(&paper.first_author);
        if !parsed.display_name().is_empty() {
            authors.push(parsed);
        }
    }
    authors
}

fn is_cjk_creator(creator: &Creator) -> bool {
    contains_cjk(&creator.family) || contains_cjk(&creator.given) || contains_cjk(&creator.literal)
}

fn is_zh_paper(paper: &Paper, authors: &[Creator]) -> bool {
    let lang = paper.language.trim().to_ascii_lowercase();
    lang == "zh"
        || lang.starts_with("zh-")
        || lang.starts_with("zh_")
        || authors.iter().any(is_cjk_creator)
}

/// Extracts uppercase initials from a Latin given name (e.g., `"Alice Marie"` -> `["A", "M"]`).
fn extract_initials(given: &str) -> Vec<String> {
    given
        .split(|c: char| c.is_whitespace() || c == '-' || c == '.')
        .filter(|tok| !tok.is_empty())
        .filter_map(|tok| tok.chars().find(|c| c.is_alphabetic()))
        .map(|ch| ch.to_uppercase().to_string())
        .collect()
}

fn initials_no_dots(given: &str, sep: &str) -> String {
    extract_initials(given).join(sep)
}

fn initials_with_dots(given: &str) -> String {
    extract_initials(given)
        .into_iter()
        .map(|init| format!("{init}."))
        .collect::<Vec<_>>()
        .join(" ")
}

/// Formats one author for GB/T 7714 (`SMITH A` for Latin, `张明` for CJK).
fn format_author_gbt(creator: &Creator) -> String {
    if is_cjk_creator(creator) {
        return creator.display_name();
    }
    let lit = creator.literal.trim();
    if !lit.is_empty() {
        return lit.to_string();
    }
    let fam = creator.family.trim();
    let giv = creator.given.trim();
    if fam.is_empty() {
        return giv.to_uppercase();
    }
    let upper_fam = fam.to_uppercase();
    let inits = initials_no_dots(giv, " ");
    if inits.is_empty() {
        upper_fam
    } else {
        format!("{upper_fam} {inits}")
    }
}

/// Formats one author as `Family, G. M.` (Nature, Cell, APA 7) or full CJK name.
fn format_author_family_initials_dot(creator: &Creator) -> String {
    if is_cjk_creator(creator) {
        return creator.display_name();
    }
    let lit = creator.literal.trim();
    if !lit.is_empty() {
        return lit.to_string();
    }
    let fam = creator.family.trim();
    let giv = creator.given.trim();
    if fam.is_empty() {
        return giv.to_string();
    }
    let inits = initials_with_dots(giv);
    if inits.is_empty() {
        fam.to_string()
    } else {
        format!("{fam}, {inits}")
    }
}

/// Formats one author as `G. M. Family` (Science, IEEE) or full CJK name.
fn format_author_initials_first(creator: &Creator) -> String {
    if is_cjk_creator(creator) {
        return creator.display_name();
    }
    let lit = creator.literal.trim();
    if !lit.is_empty() {
        return lit.to_string();
    }
    let fam = creator.family.trim();
    let giv = creator.given.trim();
    if fam.is_empty() {
        return giv.to_string();
    }
    let inits = initials_with_dots(giv);
    if inits.is_empty() {
        fam.to_string()
    } else {
        format!("{inits} {fam}")
    }
}

/// Formats one author for Vancouver (`Smith AM`, no dots, mixed case) or full CJK name.
fn format_author_vancouver(creator: &Creator) -> String {
    if is_cjk_creator(creator) {
        return creator.display_name();
    }
    let lit = creator.literal.trim();
    if !lit.is_empty() {
        return lit.to_string();
    }
    let fam = creator.family.trim();
    let giv = creator.given.trim();
    if fam.is_empty() {
        return giv.to_string();
    }
    let inits = initials_no_dots(giv, "");
    if inits.is_empty() {
        fam.to_string()
    } else {
        format!("{fam} {inits}")
    }
}

fn author_short_label(creator: &Creator, is_zh: bool) -> String {
    if is_zh || is_cjk_creator(creator) {
        creator.display_name()
    } else {
        creator.surname()
    }
}

fn clean_title(paper: &Paper) -> &str {
    paper.title.trim().trim_end_matches('.')
}

fn title_ends_terminal_punct(title: &str) -> bool {
    title.ends_with(['.', '?', '!', '。', '？', '！'])
}

fn gbt_doc_code(item_type: ItemType) -> &'static str {
    match item_type {
        ItemType::JournalArticle => "[J]",
        ItemType::Book => "[M]",
        ItemType::Thesis => "[D]",
        ItemType::ConferencePaper => "[C]",
        ItemType::Patent => "[P]",
        ItemType::Report => "[R]",
        ItemType::Webpage => "[EB/OL]",
        ItemType::Preprint => "[J/OL]",
    }
}

fn preferred_venue(paper: &Paper) -> String {
    if !paper.journal.trim().is_empty() {
        return paper.journal.trim().to_string();
    }
    if !paper.journal_abbrev.trim().is_empty() {
        return paper.journal_abbrev.trim().to_string();
    }
    if paper.item_type == ItemType::Preprint && !paper.arxiv_id.trim().is_empty() {
        return format!("arXiv:{}", normalize_arxiv_id(&paper.arxiv_id));
    }
    if !paper.publisher.trim().is_empty() {
        return paper.publisher.trim().to_string();
    }
    String::new()
}

fn push_plain(spans: &mut Vec<StyledSpan>, text: impl Into<String>) {
    let s = text.into();
    if s.is_empty() {
        return;
    }
    if let Some(StyledSpan::Plain(last)) = spans.last_mut() {
        last.push_str(&s);
    } else {
        spans.push(StyledSpan::Plain(s));
    }
}

// ---------------------------------------------------------------------------
// Built-in bibliography formatters (all 10 styles)
// ---------------------------------------------------------------------------

fn format_builtin_entry(style: BuiltinStyle, paper: &Paper, index: usize) -> Vec<StyledSpan> {
    match style {
        BuiltinStyle::Gbt7714_2025 => {
            format_gbt7714_entry(paper, Some(index), false, true, 4, 3, None)
        }
        BuiltinStyle::Gbt7714_2025AuthorDate => {
            format_gbt7714_entry(paper, None, true, true, 4, 3, None)
        }
        BuiltinStyle::Gbt7714_2015 => {
            format_gbt7714_entry(paper, Some(index), false, false, 4, 3, None)
        }
        BuiltinStyle::Nature => format_nature_entry(paper, index),
        BuiltinStyle::Science => format_science_entry(paper, index),
        BuiltinStyle::Cell => format_cell_entry(paper),
        BuiltinStyle::Ieee => format_ieee_entry(paper, index),
        BuiltinStyle::Apa7 => format_apa7_entry(paper),
        BuiltinStyle::Vancouver => format_vancouver_entry(paper, index),
        BuiltinStyle::Chicago18 => format_chicago18_entry(paper),
    }
}

fn format_gbt7714_authors(
    authors: &[Creator],
    is_zh: bool,
    et_al_min: usize,
    et_al_use_first: usize,
    et_al_override: Option<&str>,
) -> String {
    if authors.is_empty() {
        return String::new();
    }
    let should_truncate =
        et_al_min > 0 && authors.len() >= et_al_min && et_al_use_first < authors.len();
    let take = if should_truncate {
        et_al_use_first.max(1).min(authors.len())
    } else {
        authors.len()
    };
    let mut parts: Vec<String> = authors[..take].iter().map(format_author_gbt).collect();
    if should_truncate {
        let et_al = et_al_override.unwrap_or(if is_zh { "等" } else { "et al." });
        parts.push(et_al.to_string());
    }
    parts.join(", ")
}

fn format_gbt7714_entry(
    paper: &Paper,
    number: Option<usize>,
    author_date: bool,
    include_cstr: bool,
    et_al_min: usize,
    et_al_use_first: usize,
    et_al_override: Option<&str>,
) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    let authors = primary_authors(paper);
    let is_zh = is_zh_paper(paper, &authors);

    if let Some(n) = number {
        push_plain(&mut spans, format!("[{n}] "));
    }

    let author_str =
        format_gbt7714_authors(&authors, is_zh, et_al_min, et_al_use_first, et_al_override);
    if !author_str.is_empty() {
        let ends_dot = author_str.ends_with('.');
        push_plain(&mut spans, author_str);
        if author_date && paper.year > 0 {
            if ends_dot {
                push_plain(&mut spans, format!(" {}. ", paper.year));
            } else {
                push_plain(&mut spans, format!(". {}. ", paper.year));
            }
        } else if ends_dot {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    } else if author_date && paper.year > 0 {
        push_plain(&mut spans, format!("{}. ", paper.year));
    }

    let title = clean_title(paper);
    if !title.is_empty() {
        push_plain(
            &mut spans,
            format!("{}{}. ", title, gbt_doc_code(paper.item_type)),
        );
    }

    let venue = preferred_venue(paper);
    let mut source = String::new();
    match paper.item_type {
        ItemType::Book | ItemType::Thesis | ItemType::Report => {
            if !paper.publisher.trim().is_empty() {
                source.push_str(paper.publisher.trim());
            } else if !venue.is_empty() {
                source.push_str(&venue);
            }
            if !author_date && paper.year > 0 {
                if !source.is_empty() {
                    source.push_str(", ");
                }
                source.push_str(&paper.year.to_string());
            }
            if !paper.pages.trim().is_empty() {
                source.push_str(": ");
                source.push_str(paper.pages.trim());
            }
        }
        ItemType::Webpage => {
            if !venue.is_empty() {
                source.push_str(&venue);
            }
            if !author_date && paper.year > 0 {
                if !source.is_empty() {
                    source.push_str(", ");
                }
                source.push_str(&paper.year.to_string());
            }
            if !paper.url.trim().is_empty() {
                if !source.is_empty() {
                    source.push_str(". ");
                }
                source.push_str(paper.url.trim());
            }
        }
        _ => {
            if !venue.is_empty() {
                source.push_str(&venue);
            }
            if !author_date && paper.year > 0 {
                if !source.is_empty() {
                    source.push_str(", ");
                }
                source.push_str(&paper.year.to_string());
            }
            let vol = paper.volume.trim();
            let issue = paper.issue.trim();
            if !vol.is_empty() || !issue.is_empty() {
                if !source.is_empty() {
                    source.push_str(", ");
                }
                source.push_str(vol);
                if !issue.is_empty() {
                    source.push('(');
                    source.push_str(issue);
                    source.push(')');
                }
            }
            if !paper.pages.trim().is_empty() {
                source.push_str(": ");
                source.push_str(paper.pages.trim());
            }
        }
    }

    if !source.is_empty() {
        let ends_dot = source.ends_with('.');
        push_plain(&mut spans, source);
        if !ends_dot {
            push_plain(&mut spans, ".");
        }
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" DOI: {doi}."));
    }

    if include_cstr {
        let cstr = clean_cstr(&paper.cstr);
        if !cstr.is_empty() {
            push_plain(&mut spans, format!(" CSTR: {cstr}."));
        }
    }

    spans
}

fn format_nature_entry(paper: &Paper, index: usize) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    push_plain(&mut spans, format!("{index}. "));

    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 5 {
            format!("{} et al.", format_author_family_initials_dot(&authors[0]))
        } else if authors.len() == 1 {
            format_author_family_initials_dot(&authors[0])
        } else {
            let head: Vec<String> = authors[..authors.len() - 1]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            let tail = format_author_family_initials_dot(&authors[authors.len() - 1]);
            format!("{} & {}", head.join(", "), tail)
        };
        let ends_dot = formatted.ends_with('.');
        push_plain(&mut spans, formatted);
        if ends_dot {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    let vol = paper.volume.trim();
    if !vol.is_empty() {
        if !spans.is_empty() {
            push_plain(&mut spans, " ");
        }
        spans.push(StyledSpan::bold(vol));
    }

    if !paper.pages.trim().is_empty() {
        push_plain(&mut spans, format!(", {}", paper.pages.trim()));
    }

    if paper.year > 0 {
        push_plain(&mut spans, format!(" ({}).", paper.year));
    } else if !spans.is_empty() {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

fn format_science_entry(paper: &Paper, index: usize) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    push_plain(&mut spans, format!("{index}. "));

    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 5 {
            format!("{} et al.", format_author_initials_first(&authors[0]))
        } else {
            authors
                .iter()
                .map(format_author_initials_first)
                .collect::<Vec<_>>()
                .join(", ")
        };
        push_plain(&mut spans, format!("{formatted}, "));
    }

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    let vol = paper.volume.trim();
    if !vol.is_empty() {
        push_plain(&mut spans, " ");
        spans.push(StyledSpan::bold(vol));
    }

    if !paper.pages.trim().is_empty() {
        push_plain(&mut spans, format!(", {}", paper.pages.trim()));
    }

    if paper.year > 0 {
        push_plain(&mut spans, format!(" ({}).", paper.year));
    } else {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

fn format_cell_entry(paper: &Paper) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 10 {
            let head: Vec<String> = authors[..10]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            format!("{}, et al.", head.join(", "))
        } else if authors.len() == 1 {
            format_author_family_initials_dot(&authors[0])
        } else {
            let head: Vec<String> = authors[..authors.len() - 1]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            let tail = format_author_family_initials_dot(&authors[authors.len() - 1]);
            format!("{}, and {}", head.join(", "), tail)
        };
        push_plain(&mut spans, formatted);
    }

    if paper.year > 0 {
        if !spans.is_empty() {
            push_plain(&mut spans, " ");
        }
        push_plain(&mut spans, format!("({}). ", paper.year));
    } else if !spans.is_empty() {
        push_plain(&mut spans, " ");
    }

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    let vol = paper.volume.trim();
    if !vol.is_empty() {
        push_plain(&mut spans, " ");
        spans.push(StyledSpan::italic(vol));
    }

    if !paper.pages.trim().is_empty() {
        push_plain(&mut spans, format!(", {}.", paper.pages.trim()));
    } else {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

fn format_ieee_entry(paper: &Paper, index: usize) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    push_plain(&mut spans, format!("[{index}] "));

    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 6 {
            format!("{} et al.", format_author_initials_first(&authors[0]))
        } else if authors.len() == 1 {
            format_author_initials_first(&authors[0])
        } else if authors.len() == 2 {
            format!(
                "{} and {}",
                format_author_initials_first(&authors[0]),
                format_author_initials_first(&authors[1])
            )
        } else {
            let head: Vec<String> = authors[..authors.len() - 1]
                .iter()
                .map(format_author_initials_first)
                .collect();
            let tail = format_author_initials_first(&authors[authors.len() - 1]);
            format!("{}, and {}", head.join(", "), tail)
        };
        push_plain(&mut spans, format!("{formatted}, "));
    }

    let title = clean_title(paper);
    if !title.is_empty() {
        push_plain(&mut spans, format!("\"{title},\" "));
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    if !paper.volume.trim().is_empty() {
        push_plain(&mut spans, format!(", vol. {}", paper.volume.trim()));
    }
    if !paper.issue.trim().is_empty() {
        push_plain(&mut spans, format!(", no. {}", paper.issue.trim()));
    }
    if !paper.pages.trim().is_empty() {
        let pages = paper.pages.trim();
        let prefix = if pages.contains('-') || pages.contains('–') {
            "pp."
        } else {
            "p."
        };
        push_plain(&mut spans, format!(", {prefix} {pages}"));
    }
    if paper.year > 0 {
        push_plain(&mut spans, format!(", {}", paper.year));
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(", doi: {doi}."));
    } else {
        push_plain(&mut spans, ".");
    }

    spans
}

fn format_apa7_entry(paper: &Paper) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 20 {
            let head: Vec<String> = authors[..19]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            let tail = format_author_family_initials_dot(&authors[authors.len() - 1]);
            format!("{}, ... {}", head.join(", "), tail)
        } else if authors.len() == 1 {
            format_author_family_initials_dot(&authors[0])
        } else {
            let head: Vec<String> = authors[..authors.len() - 1]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            let tail = format_author_family_initials_dot(&authors[authors.len() - 1]);
            format!("{}, & {}", head.join(", "), tail)
        };
        push_plain(&mut spans, formatted);
    }

    let year_part = if paper.year > 0 {
        format!("({}). ", paper.year)
    } else {
        "(n.d.). ".to_string()
    };
    if !spans.is_empty() {
        push_plain(&mut spans, " ");
    }
    push_plain(&mut spans, year_part);

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    let vol = paper.volume.trim();
    let issue = paper.issue.trim();
    if !vol.is_empty() {
        push_plain(&mut spans, ", ");
        spans.push(StyledSpan::italic(vol));
        if !issue.is_empty() {
            push_plain(&mut spans, format!("({issue})"));
        }
    } else if !issue.is_empty() {
        push_plain(&mut spans, format!(", ({issue})"));
    }

    if !paper.pages.trim().is_empty() {
        push_plain(&mut spans, format!(", {}.", paper.pages.trim()));
    } else {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

fn format_vancouver_entry(paper: &Paper, index: usize) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    push_plain(&mut spans, format!("{index}. "));

    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 6 {
            let head: Vec<String> = authors[..6].iter().map(format_author_vancouver).collect();
            format!("{}, et al", head.join(", "))
        } else {
            authors
                .iter()
                .map(format_author_vancouver)
                .collect::<Vec<_>>()
                .join(", ")
        };
        let ends_dot = formatted.ends_with('.');
        push_plain(&mut spans, formatted);
        if ends_dot {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = if !paper.journal_abbrev.trim().is_empty() {
        paper.journal_abbrev.trim().to_string()
    } else {
        preferred_venue(paper)
    };
    if !venue.is_empty() {
        let v = venue.trim_end_matches('.');
        push_plain(&mut spans, format!("{v}. "));
    }

    let mut loc = String::new();
    if paper.year > 0 {
        loc.push_str(&paper.year.to_string());
    }
    let vol = paper.volume.trim();
    let issue = paper.issue.trim();
    if !vol.is_empty() || !issue.is_empty() {
        if !loc.is_empty() {
            loc.push(';');
        }
        loc.push_str(vol);
        if !issue.is_empty() {
            loc.push('(');
            loc.push_str(issue);
            loc.push(')');
        }
    }
    if !paper.pages.trim().is_empty() {
        loc.push(':');
        loc.push_str(paper.pages.trim());
    }
    if !loc.is_empty() {
        push_plain(&mut spans, format!("{loc}."));
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" doi:{doi}"));
    }

    spans
}

fn format_chicago18_entry(paper: &Paper) -> Vec<StyledSpan> {
    let mut spans = Vec::new();
    let authors = primary_authors(paper);
    if !authors.is_empty() {
        let formatted = if authors.len() > 6 {
            let first = authors[0].inverted_name();
            let rest: Vec<String> = authors[1..3].iter().map(Creator::display_name).collect();
            format!("{first}, {}, et al.", rest.join(", "))
        } else if authors.len() == 1 {
            let s = authors[0].inverted_name();
            if s.ends_with('.') {
                s
            } else {
                format!("{s}.")
            }
        } else if authors.len() == 2 {
            let s = format!(
                "{}, and {}",
                authors[0].inverted_name(),
                authors[1].display_name()
            );
            if s.ends_with('.') {
                s
            } else {
                format!("{s}.")
            }
        } else {
            let mut list = vec![authors[0].inverted_name()];
            for c in &authors[1..authors.len() - 1] {
                list.push(c.display_name());
            }
            let tail = authors[authors.len() - 1].display_name();
            let s = format!("{}, and {tail}", list.join(", "));
            if s.ends_with('.') {
                s
            } else {
                format!("{s}.")
            }
        };
        push_plain(&mut spans, formatted);
        push_plain(&mut spans, " ");
    }

    if paper.year > 0 {
        push_plain(&mut spans, format!("{}. ", paper.year));
    }

    let title = clean_title(paper);
    if !title.is_empty() {
        push_plain(&mut spans, format!("\"{title}.\" "));
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    let vol = paper.volume.trim();
    let issue = paper.issue.trim();
    let pages = paper.pages.trim();
    if !vol.is_empty() {
        push_plain(&mut spans, format!(" {vol}"));
        if !issue.is_empty() {
            push_plain(&mut spans, format!(" ({issue})"));
        }
    } else if !issue.is_empty() {
        push_plain(&mut spans, format!(" ({issue})"));
    }
    if !pages.is_empty() {
        push_plain(&mut spans, format!(": {pages}."));
    } else {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

// ---------------------------------------------------------------------------
// Built-in inline citation formatters
// ---------------------------------------------------------------------------

fn format_builtin_inline(
    style: BuiltinStyle,
    papers: &[Paper],
    numbers: &[usize],
) -> Vec<StyledSpan> {
    match style {
        BuiltinStyle::Gbt7714_2025 | BuiltinStyle::Gbt7714_2015 => {
            let list = format_number_list(numbers, ", ");
            if list.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::super_text(format!("[{list}]"))]
            }
        }
        BuiltinStyle::Nature => {
            let list = format_number_list(numbers, ",");
            if list.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::super_text(list)]
            }
        }
        BuiltinStyle::Science => {
            let list = format_number_list(numbers, ", ");
            if list.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({list})"))]
            }
        }
        BuiltinStyle::Vancouver => {
            let list = format_number_list(numbers, ",");
            if list.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({list})"))]
            }
        }
        BuiltinStyle::Ieee => {
            let list = format_number_list(numbers, ", ");
            if list.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("[{list}]"))]
            }
        }
        BuiltinStyle::Gbt7714_2025AuthorDate => {
            let items: Vec<String> = papers
                .iter()
                .map(|p| format_author_date_piece(p, true, ", ", ", "))
                .filter(|s| !s.is_empty())
                .collect();
            if items.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({})", items.join("; ")))]
            }
        }
        BuiltinStyle::Cell => {
            let items: Vec<String> = papers
                .iter()
                .map(|p| format_author_date_piece(p, false, " and ", ", "))
                .filter(|s| !s.is_empty())
                .collect();
            if items.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({})", items.join("; ")))]
            }
        }
        BuiltinStyle::Apa7 => {
            let items: Vec<String> = papers
                .iter()
                .map(|p| format_author_date_piece(p, false, " & ", ", "))
                .filter(|s| !s.is_empty())
                .collect();
            if items.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({})", items.join("; ")))]
            }
        }
        BuiltinStyle::Chicago18 => {
            let items: Vec<String> = papers
                .iter()
                .map(|p| format_author_date_piece(p, false, " and ", " "))
                .filter(|s| !s.is_empty())
                .collect();
            if items.is_empty() {
                Vec::new()
            } else {
                vec![StyledSpan::plain(format!("({})", items.join("; ")))]
            }
        }
    }
}

fn format_author_date_piece(
    paper: &Paper,
    bilingual: bool,
    two_author_join: &str,
    year_sep: &str,
) -> String {
    let authors = primary_authors(paper);
    let is_zh = bilingual && is_zh_paper(paper, &authors);

    let author_text = if authors.is_empty() {
        clean_title(paper).to_string()
    } else if authors.len() == 1 {
        author_short_label(&authors[0], is_zh)
    } else if authors.len() == 2 {
        let a1 = author_short_label(&authors[0], is_zh);
        let a2 = author_short_label(&authors[1], is_zh);
        let joiner = if is_zh {
            two_author_join
        } else if bilingual {
            " & "
        } else {
            two_author_join
        };
        format!("{a1}{joiner}{a2}")
    } else {
        let a1 = author_short_label(&authors[0], is_zh);
        if is_zh {
            format!("{a1} 等")
        } else {
            format!("{a1} et al.")
        }
    };

    if paper.year > 0 {
        format!("{author_text}{year_sep}{}", paper.year)
    } else {
        author_text
    }
}

// ---------------------------------------------------------------------------
// Custom .csl XML parser and renderer
// ---------------------------------------------------------------------------

/// Parses a CSL 1.0.2 XML stylesheet into a [`CustomCslStyle`] ready for runtime registration.
///
/// Extracts `<style class="..." default-locale="...">`, `<info><title>`, `<title-short>`,
/// `<id>`, `<category citation-format="...">`, `<bibliography et-al-min="..."
/// et-al-use-first="..." hanging-indent="...">`, and `<locale xml:lang="...">` (including
/// optional `<term name="et-al">`).
pub fn parse_csl_xml(xml: &str) -> Result<CustomCslStyle, CiteFmtError> {
    let stripped_bom = xml.trim_start_matches('\u{FEFF}').trim();
    if stripped_bom.is_empty() {
        return Err(CiteFmtError::InvalidCsl("empty CSL XML".to_string()));
    }
    let clean_xml = strip_xml_comments(stripped_bom);

    let style_attrs = find_first_tag_attrs(&clean_xml, "style")
        .ok_or_else(|| CiteFmtError::InvalidCsl("missing <style> root element".to_string()))?;
    if !clean_xml.contains("</style>") && !clean_xml.contains("/>") {
        return Err(CiteFmtError::InvalidCsl(
            "unclosed <style> element".to_string(),
        ));
    }

    let style_class = style_attrs
        .get("class")
        .cloned()
        .unwrap_or_else(|| "in-text".to_string());
    let mut default_locale = style_attrs
        .get("default-locale")
        .cloned()
        .unwrap_or_default();

    let info_section = find_tag_inner(&clean_xml, "info").unwrap_or(&clean_xml);
    let title = find_tag_text(info_section, "title").unwrap_or_default();
    let short_title = find_tag_text(info_section, "title-short").unwrap_or_default();
    let raw_id = find_tag_text(info_section, "id").unwrap_or_default();

    if title.is_empty() && raw_id.is_empty() {
        return Err(CiteFmtError::InvalidCsl(
            "CSL <info> must define <title> or <id>".to_string(),
        ));
    }

    let id = derive_csl_style_id(&raw_id, &title);
    let title = if title.is_empty() { id.clone() } else { title };

    let mut citation_format = String::new();
    for attrs in find_all_tag_attrs(info_section, "category") {
        if let Some(cf) = attrs.get("citation-format") {
            let trimmed = cf.trim().to_ascii_lowercase();
            if !trimmed.is_empty() {
                citation_format = trimmed;
                break;
            }
        }
    }
    if citation_format.is_empty() {
        citation_format = if style_class.eq_ignore_ascii_case("note") {
            "note".to_string()
        } else {
            "author-date".to_string()
        };
    }

    let bib_attrs = find_first_tag_attrs(&clean_xml, "bibliography").unwrap_or_default();
    let hanging_indent = bib_attrs
        .get("hanging-indent")
        .map(|v| v.eq_ignore_ascii_case("true"))
        .unwrap_or_else(|| citation_format == "author-date");

    let mut locale_langs: Vec<String> = Vec::new();
    for attrs in find_all_tag_attrs(&clean_xml, "locale") {
        if let Some(lang) = attrs.get("xml:lang").or_else(|| attrs.get("lang")) {
            let trimmed = lang.trim();
            if !trimmed.is_empty() {
                locale_langs.push(trimmed.to_string());
            }
        }
    }
    if default_locale.is_empty() {
        if let Some(first_lang) = locale_langs.first() {
            default_locale = first_lang.clone();
        }
    }

    let bilingual = default_locale.to_ascii_lowercase().starts_with("zh")
        || locale_langs
            .iter()
            .any(|l| l.to_ascii_lowercase().starts_with("zh"))
        || contains_cjk(&title)
        || title.to_ascii_uppercase().contains("GB/T");

    let et_al_min = bib_attrs
        .get("et-al-min")
        .and_then(|v| v.trim().parse::<usize>().ok())
        .unwrap_or(if bilingual { 4 } else { 7 });
    let et_al_use_first = bib_attrs
        .get("et-al-use-first")
        .and_then(|v| v.trim().parse::<usize>().ok())
        .unwrap_or_else(|| et_al_min.saturating_sub(1).max(1));

    let et_al_term = extract_et_al_term(&clean_xml);

    Ok(CustomCslStyle {
        id,
        title,
        short_title,
        style_class,
        citation_format,
        default_locale,
        et_al_min,
        et_al_use_first,
        hanging_indent,
        bilingual,
        et_al_term,
        raw_xml: xml.to_string(),
    })
}

fn format_custom_entry(style: &CustomCslStyle, paper: &Paper, index: usize) -> Vec<StyledSpan> {
    if style.bilingual {
        return format_gbt7714_entry(
            paper,
            if style.is_numeric() {
                Some(index)
            } else {
                None
            },
            !style.is_numeric(),
            true,
            style.et_al_min,
            style.et_al_use_first,
            style.et_al_term.as_deref(),
        );
    }

    let mut spans = Vec::new();
    let authors = primary_authors(paper);
    let et_al = style.et_al_term.as_deref().unwrap_or("et al.");

    if style.is_numeric() {
        push_plain(&mut spans, format!("[{index}] "));
    }

    if !authors.is_empty() {
        let should_truncate = style.et_al_min > 0
            && authors.len() >= style.et_al_min
            && style.et_al_use_first < authors.len();
        let take = if should_truncate {
            style.et_al_use_first.max(1).min(authors.len())
        } else {
            authors.len()
        };

        let formatted_authors = if style.is_numeric() {
            let mut parts: Vec<String> = authors[..take]
                .iter()
                .map(format_author_vancouver)
                .collect();
            if should_truncate {
                parts.push(et_al.to_string());
            }
            parts.join(", ")
        } else if should_truncate {
            let head: Vec<String> = authors[..take]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            format!("{}, {et_al}", head.join(", "))
        } else if take == 1 {
            format_author_family_initials_dot(&authors[0])
        } else {
            let head: Vec<String> = authors[..take - 1]
                .iter()
                .map(format_author_family_initials_dot)
                .collect();
            let tail = format_author_family_initials_dot(&authors[take - 1]);
            format!("{}, & {tail}", head.join(", "))
        };

        let ends_dot = formatted_authors.ends_with('.');
        push_plain(&mut spans, formatted_authors);
        if style.is_numeric() {
            if ends_dot {
                push_plain(&mut spans, " ");
            } else {
                push_plain(&mut spans, ". ");
            }
        } else if paper.year > 0 {
            push_plain(&mut spans, format!(" ({}). ", paper.year));
        } else if ends_dot {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    } else if !style.is_numeric() && paper.year > 0 {
        push_plain(&mut spans, format!("({}). ", paper.year));
    }

    let title = paper.title.trim();
    if !title.is_empty() {
        push_plain(&mut spans, title);
        if title_ends_terminal_punct(title) {
            push_plain(&mut spans, " ");
        } else {
            push_plain(&mut spans, ". ");
        }
    }

    let venue = preferred_venue(paper);
    if !venue.is_empty() {
        spans.push(StyledSpan::italic(venue));
    }

    if style.is_numeric() && paper.year > 0 {
        push_plain(&mut spans, format!(", {}", paper.year));
    }
    let vol = paper.volume.trim();
    let issue = paper.issue.trim();
    if !vol.is_empty() {
        push_plain(&mut spans, format!(", {vol}"));
        if !issue.is_empty() {
            push_plain(&mut spans, format!("({issue})"));
        }
    } else if !issue.is_empty() {
        push_plain(&mut spans, format!(", ({issue})"));
    }
    if !paper.pages.trim().is_empty() {
        if style.is_numeric() {
            push_plain(&mut spans, format!(": {}.", paper.pages.trim()));
        } else {
            push_plain(&mut spans, format!(", {}.", paper.pages.trim()));
        }
    } else {
        push_plain(&mut spans, ".");
    }

    let doi = normalize_doi(&paper.doi);
    if !doi.is_empty() {
        push_plain(&mut spans, format!(" https://doi.org/{doi}"));
    }

    spans
}

fn format_custom_inline(
    style: &CustomCslStyle,
    papers: &[Paper],
    numbers: &[usize],
) -> Vec<StyledSpan> {
    if style.is_numeric() {
        let list = format_number_list(numbers, ", ");
        if list.is_empty() {
            return Vec::new();
        }
        return if style.bilingual {
            vec![StyledSpan::super_text(format!("[{list}]"))]
        } else {
            vec![StyledSpan::plain(format!("[{list}]"))]
        };
    }

    let items: Vec<String> = papers
        .iter()
        .map(|p| {
            let authors = primary_authors(p);
            let is_zh = style.bilingual && is_zh_paper(p, &authors);
            let label = if authors.is_empty() {
                clean_title(p).to_string()
            } else if authors.len() == 1 {
                author_short_label(&authors[0], is_zh)
            } else if authors.len() == 2 && style.et_al_min > 2 {
                let a1 = author_short_label(&authors[0], is_zh);
                let a2 = author_short_label(&authors[1], is_zh);
                if is_zh {
                    format!("{a1}, {a2}")
                } else {
                    format!("{a1} & {a2}")
                }
            } else {
                let a1 = author_short_label(&authors[0], is_zh);
                let et_al =
                    style
                        .et_al_term
                        .as_deref()
                        .unwrap_or(if is_zh { "等" } else { "et al." });
                format!("{a1} {et_al}")
            };
            if p.year > 0 {
                format!("{label}, {}", p.year)
            } else {
                label
            }
        })
        .filter(|s| !s.is_empty())
        .collect();

    if items.is_empty() {
        Vec::new()
    } else {
        vec![StyledSpan::plain(format!("({})", items.join("; ")))]
    }
}

// ---------------------------------------------------------------------------
// Minimal zero-dependency XML scanner tailored to CSL 1.0.2 documents
// ---------------------------------------------------------------------------

fn strip_xml_comments(xml: &str) -> String {
    let mut out = String::with_capacity(xml.len());
    let mut rest = xml;
    while let Some(start) = rest.find("<!--") {
        out.push_str(&rest[..start]);
        let after = &rest[start + 4..];
        if let Some(end) = after.find("-->") {
            rest = &after[end + 3..];
        } else {
            return out;
        }
    }
    out.push_str(rest);
    out
}

fn find_first_tag_attrs(xml: &str, tag: &str) -> Option<HashMap<String, String>> {
    find_all_tag_attrs(xml, tag).into_iter().next()
}

fn find_all_tag_attrs(xml: &str, tag: &str) -> Vec<HashMap<String, String>> {
    let mut results = Vec::new();
    let bytes = xml.as_bytes();
    let mut pos = 0;

    while pos < bytes.len() {
        let Some(rel_lt) = xml[pos..].find('<') else {
            break;
        };
        let lt = pos + rel_lt;
        let after_lt = &xml[lt + 1..];
        if after_lt.starts_with('/') || after_lt.starts_with('?') || after_lt.starts_with('!') {
            pos = lt + 1;
            continue;
        }
        let Some(tag_end_rel) = find_tag_close(after_lt) else {
            break;
        };
        let header = &after_lt[..tag_end_rel];
        let trimmed_header = header.trim_end_matches('/').trim();
        let name_end = trimmed_header
            .find(|c: char| c.is_whitespace())
            .unwrap_or(trimmed_header.len());
        let found_name = &trimmed_header[..name_end];
        let local_name = found_name.rsplit(':').next().unwrap_or(found_name);

        if local_name.eq_ignore_ascii_case(tag) {
            let attr_slice = &trimmed_header[name_end..];
            results.push(parse_xml_attrs(attr_slice));
        }

        pos = lt + 1 + tag_end_rel + 1;
    }

    results
}

fn find_tag_inner<'a>(xml: &'a str, tag: &str) -> Option<&'a str> {
    let open_end = find_open_tag_end(xml, tag)?;
    let rest = &xml[open_end..];
    let close_pat = format!("</{tag}>");
    if let Some(close_idx) = rest.find(&close_pat) {
        return Some(&rest[..close_idx]);
    }
    // Case-insensitive closing tag fallback
    let lower_rest = rest.to_ascii_lowercase();
    let lower_close = close_pat.to_ascii_lowercase();
    let close_idx = lower_rest.find(&lower_close)?;
    Some(&rest[..close_idx])
}

fn find_tag_text(xml: &str, tag: &str) -> Option<String> {
    let inner = find_tag_inner(xml, tag)?;
    let decoded = decode_xml_entities(inner.trim());
    if decoded.is_empty() {
        None
    } else {
        Some(decoded)
    }
}

fn find_open_tag_end(xml: &str, tag: &str) -> Option<usize> {
    let bytes = xml.as_bytes();
    let mut pos = 0;

    while pos < bytes.len() {
        let rel_lt = xml[pos..].find('<')?;
        let lt = pos + rel_lt;
        let after_lt = &xml[lt + 1..];
        if after_lt.starts_with('/') || after_lt.starts_with('?') || after_lt.starts_with('!') {
            pos = lt + 1;
            continue;
        }
        let tag_end_rel = find_tag_close(after_lt)?;
        let header = &after_lt[..tag_end_rel];
        let self_closing = header.trim_end().ends_with('/');
        let trimmed = header.trim_end_matches('/').trim();
        let name_end = trimmed
            .find(|c: char| c.is_whitespace())
            .unwrap_or(trimmed.len());
        let found_name = &trimmed[..name_end];
        let local_name = found_name.rsplit(':').next().unwrap_or(found_name);

        if local_name.eq_ignore_ascii_case(tag) && !self_closing {
            return Some(lt + 1 + tag_end_rel + 1);
        }
        pos = lt + 1 + tag_end_rel + 1;
    }

    None
}

fn find_tag_close(s: &str) -> Option<usize> {
    let mut in_quote: Option<char> = None;
    for (idx, ch) in s.char_indices() {
        match in_quote {
            Some(q) if ch == q => in_quote = None,
            Some(_) => {}
            None if ch == '"' || ch == '\'' => in_quote = Some(ch),
            None if ch == '>' => return Some(idx),
            None => {}
        }
    }
    None
}

fn parse_xml_attrs(input: &str) -> HashMap<String, String> {
    let mut map = HashMap::new();
    let mut rest = input.trim();

    while !rest.is_empty() {
        let Some(eq_idx) = rest.find('=') else {
            break;
        };
        let name = rest[..eq_idx].trim();
        let after_eq = rest[eq_idx + 1..].trim_start();
        let mut chars = after_eq.chars();
        let Some(quote) = chars.next() else {
            break;
        };
        if quote != '"' && quote != '\'' {
            break;
        }
        let val_start = quote.len_utf8();
        let Some(val_end_rel) = after_eq[val_start..].find(quote) else {
            break;
        };
        let raw_val = &after_eq[val_start..val_start + val_end_rel];
        if !name.is_empty() {
            map.insert(name.to_string(), decode_xml_entities(raw_val));
        }
        rest = after_eq[val_start + val_end_rel + val_start..].trim_start();
    }

    map
}

fn extract_et_al_term(xml: &str) -> Option<String> {
    let bytes = xml.as_bytes();
    let mut pos = 0;

    while pos < bytes.len() {
        let rel_lt = xml[pos..].find('<')?;
        let lt = pos + rel_lt;
        let after_lt = &xml[lt + 1..];
        let tag_end_rel = find_tag_close(after_lt)?;
        let header = &after_lt[..tag_end_rel];
        let self_closing = header.trim_end().ends_with('/');
        let trimmed = header.trim_end_matches('/').trim();
        let name_end = trimmed
            .find(|c: char| c.is_whitespace())
            .unwrap_or(trimmed.len());
        let found_name = &trimmed[..name_end];
        let local_name = found_name.rsplit(':').next().unwrap_or(found_name);

        let next_pos = lt + 1 + tag_end_rel + 1;
        if local_name.eq_ignore_ascii_case("term") && !self_closing {
            let attrs = parse_xml_attrs(&trimmed[name_end..]);
            if attrs
                .get("name")
                .is_some_and(|n| n.eq_ignore_ascii_case("et-al"))
            {
                if let Some(close_rel) = xml[next_pos..].find("</term>") {
                    let val = decode_xml_entities(xml[next_pos..next_pos + close_rel].trim());
                    if !val.is_empty() {
                        return Some(val);
                    }
                }
            }
        }
        pos = next_pos;
    }

    None
}

fn decode_xml_entities(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut rest = raw;
    while let Some(amp) = rest.find('&') {
        out.push_str(&rest[..amp]);
        let after = &rest[amp + 1..];
        if let Some(semi) = after.find(';') {
            let entity = &after[..semi];
            match entity {
                "amp" => out.push('&'),
                "lt" => out.push('<'),
                "gt" => out.push('>'),
                "quot" => out.push('"'),
                "apos" => out.push('\''),
                num if num.starts_with("#x") || num.starts_with("#X") => {
                    if let Some(ch) = u32::from_str_radix(&num[2..], 16)
                        .ok()
                        .and_then(char::from_u32)
                    {
                        out.push(ch);
                    }
                }
                num if num.starts_with('#') => {
                    if let Some(ch) = num[1..].parse::<u32>().ok().and_then(char::from_u32) {
                        out.push(ch);
                    }
                }
                _ => {
                    out.push('&');
                    out.push_str(entity);
                    out.push(';');
                }
            }
            rest = &after[semi + 1..];
        } else {
            out.push('&');
            rest = after;
        }
    }
    out.push_str(rest);
    out
}

fn derive_csl_style_id(raw_id: &str, title: &str) -> String {
    let candidate = raw_id.trim();
    if !candidate.is_empty() {
        if let Some(last_seg) = candidate
            .trim_end_matches('/')
            .rsplit('/')
            .next()
            .filter(|s| !s.is_empty())
        {
            let cleaned = last_seg.trim_end_matches(".csl").trim();
            if !cleaned.is_empty() {
                return cleaned.to_ascii_lowercase();
            }
        }
    }

    let mut slug = String::new();
    let mut last_dash = true;
    for ch in title.trim().chars() {
        if ch.is_ascii_alphanumeric() {
            slug.push(ch.to_ascii_lowercase());
            last_dash = false;
        } else if !last_dash {
            slug.push('-');
            last_dash = true;
        }
    }
    let slug = slug.trim_matches('-').to_string();
    if slug.is_empty() {
        "custom-csl".to_string()
    } else {
        slug
    }
}
