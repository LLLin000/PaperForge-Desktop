//! Data model and normalization helpers for PaperForge's standalone Native Library.
//!
//! Field names and JSON serialization match `internal/library/model.go` 1:1 so the
//! Go desktop UI and Rust backend share a single wire schema.

use paperforge_protocol::BibItem;
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{Map, Value};
use std::collections::HashMap;
use std::fmt;
use std::path::PathBuf;
use std::str::FromStr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};
use unicode_normalization::UnicodeNormalization;

static ID_SEQ: AtomicU64 = AtomicU64::new(1);

const BASE32_ALPHABET: &[u8; 32] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

fn deserialize_null_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    T: Default + Deserialize<'de>,
    D: Deserializer<'de>,
{
    let opt = Option::deserialize(deserializer)?;
    Ok(opt.unwrap_or_default())
}

fn default_true() -> bool {
    true
}

fn deserialize_default_true<'de, D>(deserializer: D) -> Result<bool, D::Error>
where
    D: Deserializer<'de>,
{
    let opt = Option::<bool>::deserialize(deserializer)?;
    Ok(opt.unwrap_or(true))
}

fn default_local_source() -> String {
    "local".to_string()
}

fn deserialize_folder_source<'de, D>(deserializer: D) -> Result<String, D::Error>
where
    D: Deserializer<'de>,
{
    let opt = Option::<String>::deserialize(deserializer)?;
    let trimmed = opt.unwrap_or_default().trim().to_string();
    if trimmed.is_empty() {
        Ok("local".to_string())
    } else {
        Ok(trimmed)
    }
}

fn default_page() -> i32 {
    1
}

fn default_annot_kind() -> String {
    "highlight".to_string()
}

fn default_annot_color() -> String {
    "amber".to_string()
}

fn default_rect_json() -> String {
    "{}".to_string()
}

fn is_zero_i32(v: &i32) -> bool {
    *v == 0
}

fn is_zero_usize(v: &usize) -> bool {
    *v == 0
}

fn is_zero_f64(v: &f64) -> bool {
    *v == 0.0
}

fn is_false(v: &bool) -> bool {
    !*v
}

/// Classifies a bibliographic work for CSL rendering (e.g. GB/T 7714 `[J]`/`[M]`/`[D]`/`[C]`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum ItemType {
    #[default]
    JournalArticle,
    ConferencePaper,
    Preprint,
    Book,
    Thesis,
    Patent,
    Webpage,
    Report,
}

impl ItemType {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::JournalArticle => "journal_article",
            Self::ConferencePaper => "conference_paper",
            Self::Preprint => "preprint",
            Self::Book => "book",
            Self::Thesis => "thesis",
            Self::Patent => "patent",
            Self::Webpage => "webpage",
            Self::Report => "report",
        }
    }

    /// Parse an item type string tolerating empty strings and common CSL/BibTeX aliases.
    pub fn from_str_lossy(raw: &str) -> Self {
        match raw.trim().to_ascii_lowercase().as_str() {
            "" | "journal_article" | "article" | "article-journal" | "journalarticle" => {
                Self::JournalArticle
            }
            "conference_paper"
            | "inproceedings"
            | "conference"
            | "paper-conference"
            | "proceedings-article" => Self::ConferencePaper,
            "preprint" | "manuscript" | "article-preprint" => Self::Preprint,
            "book" | "chapter" | "inbook" | "incollection" | "book_section" => Self::Book,
            "thesis" | "phdthesis" | "mastersthesis" | "dissertation" => Self::Thesis,
            "patent" => Self::Patent,
            "webpage" | "website" | "online" | "misc" => Self::Webpage,
            "report" | "techreport" | "standard" => Self::Report,
            _ => Self::JournalArticle,
        }
    }
}

impl fmt::Display for ItemType {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

impl FromStr for ItemType {
    type Err = std::convert::Infallible;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Ok(Self::from_str_lossy(s))
    }
}

impl<'de> Deserialize<'de> for ItemType {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: Deserializer<'de>,
    {
        let opt = Option::<String>::deserialize(deserializer)?;
        Ok(opt
            .as_deref()
            .map(ItemType::from_str_lossy)
            .unwrap_or_default())
    }
}

/// Controls whether imported PDFs are copied into `<root>/papers/` or linked in place.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum ArchiveMode {
    #[default]
    Copy,
    Link,
}

impl ArchiveMode {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Copy => "copy",
            Self::Link => "link",
        }
    }

    pub fn from_str_lossy(raw: &str) -> Self {
        match raw.trim().to_ascii_lowercase().as_str() {
            "link" | "in_place" | "inplace" => Self::Link,
            _ => Self::Copy,
        }
    }
}

impl fmt::Display for ArchiveMode {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

impl FromStr for ArchiveMode {
    type Err = std::convert::Infallible;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Ok(Self::from_str_lossy(s))
    }
}

impl<'de> Deserialize<'de> for ArchiveMode {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: Deserializer<'de>,
    {
        let opt = Option::<String>::deserialize(deserializer)?;
        Ok(opt
            .as_deref()
            .map(ArchiveMode::from_str_lossy)
            .unwrap_or_default())
    }
}

/// Structured scholarly contributor (author, editor, translator).
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct Creator {
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub role: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub family: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub given: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub literal: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub orcid: String,
}

impl Creator {
    /// Formats a human-readable full name (`"Alice Smith"` or `"张明"`).
    pub fn display_name(&self) -> String {
        let lit = self.literal.trim();
        if !lit.is_empty() {
            return lit.to_string();
        }
        let fam = self.family.trim();
        let giv = self.given.trim();
        if fam.is_empty() {
            return giv.to_string();
        }
        if giv.is_empty() {
            return fam.to_string();
        }
        if contains_cjk(fam) || contains_cjk(giv) {
            format!("{fam}{giv}")
        } else {
            format!("{giv} {fam}")
        }
    }

    /// Formats `"Family, Given"` for BibTeX/RIS interchange (or `"张明"` for CJK).
    pub fn inverted_name(&self) -> String {
        let lit = self.literal.trim();
        if !lit.is_empty() {
            return lit.to_string();
        }
        let fam = self.family.trim();
        let giv = self.given.trim();
        if fam.is_empty() {
            return giv.to_string();
        }
        if giv.is_empty() {
            return fam.to_string();
        }
        if contains_cjk(fam) || contains_cjk(giv) {
            format!("{fam}{giv}")
        } else {
            format!("{fam}, {giv}")
        }
    }

    /// Returns the primary family name used for citekeys and short citations.
    pub fn surname(&self) -> String {
        let fam = self.family.trim();
        if !fam.is_empty() {
            return fam.to_string();
        }
        let lit = self.literal.trim();
        if !lit.is_empty() {
            return lit.to_string();
        }
        self.given.trim().to_string()
    }

    /// Parses `"Family, Given"`, `"Given Family"`, or a CJK full name.
    pub fn parse_creator_string(raw: &str) -> Self {
        let s = raw.trim();
        if s.is_empty() {
            return Self::default();
        }
        if let Some(idx) = s.find(',') {
            if idx > 0 {
                return Self {
                    role: "author".to_string(),
                    family: s[..idx].trim().to_string(),
                    given: s[idx + 1..].trim().to_string(),
                    literal: String::new(),
                    orcid: String::new(),
                };
            }
        }
        if contains_cjk(s) && !s.contains([' ', '\t']) {
            let chars: Vec<char> = s.chars().collect();
            if (2..=4).contains(&chars.len()) {
                return Self {
                    role: "author".to_string(),
                    family: chars[..1].iter().collect(),
                    given: chars[1..].iter().collect(),
                    literal: String::new(),
                    orcid: String::new(),
                };
            }
            return Self {
                role: "author".to_string(),
                literal: s.to_string(),
                ..Self::default()
            };
        }
        let parts: Vec<&str> = s.split_whitespace().collect();
        if parts.len() <= 1 {
            return Self {
                role: "author".to_string(),
                literal: parts.first().copied().unwrap_or("").to_string(),
                ..Self::default()
            };
        }
        Self {
            role: "author".to_string(),
            given: parts[..parts.len() - 1].join(" "),
            family: parts[parts.len() - 1].to_string(),
            literal: String::new(),
            orcid: String::new(),
        }
    }
}

/// Convenience free-function alias for [`Creator::parse_creator_string`].
pub fn parse_creator_string(raw: &str) -> Creator {
    Creator::parse_creator_string(raw)
}

/// Single file attached to a paper (main PDF, SI, preprint, XML, HTML, etc.).
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct Attachment {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub paper_id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub role: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub rel_path: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub abs_path: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub mime: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub bytes: u64,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub sha256: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub label: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub created_at: String,
}

/// Complete, Zotero-independent bibliographic record matching `internal/library/model.go`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Paper {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub cite_key: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub cite_key_pinned: bool,
    #[serde(default)]
    pub item_type: ItemType,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub language: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub title: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub creators: Vec<Creator>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub first_author: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "is_zero_i32"
    )]
    pub year: i32,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub published_date: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub journal: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub journal_abbrev: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub volume: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub issue: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub pages: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub issn: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub isbn: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub publisher: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub doi: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub pmid: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub pmcid: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub arxiv_id: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub cstr: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub url: String,
    #[serde(
        default,
        rename = "abstract",
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub abstract_text: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub domain: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub tags: Vec<String>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub collections: Vec<String>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "HashMap::is_empty"
    )]
    pub extra: HashMap<String, String>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "is_zero_f64"
    )]
    pub impact_factor: f64,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub impact_factor_source: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub journal_partition: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "is_zero_i32"
    )]
    pub citation_count: i32,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub has_pdf: bool,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub pdf_path: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub pdf_sha256: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub ocr_status: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub deep_reading_status: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub source_kind: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub source_external_id: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub created_at: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub updated_at: String,
    #[serde(
        default = "default_true",
        deserialize_with = "deserialize_default_true"
    )]
    pub unread: bool,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub starred: bool,

    // Hydrated relations
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub attachments: Vec<Attachment>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub folder_ids: Vec<String>,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "Vec::is_empty"
    )]
    pub aliases: Vec<String>,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub annotation_count: usize,
}

impl Default for Paper {
    fn default() -> Self {
        Self {
            id: String::new(),
            cite_key: String::new(),
            cite_key_pinned: false,
            item_type: ItemType::default(),
            language: String::new(),
            title: String::new(),
            creators: Vec::new(),
            first_author: String::new(),
            year: 0,
            published_date: String::new(),
            journal: String::new(),
            journal_abbrev: String::new(),
            volume: String::new(),
            issue: String::new(),
            pages: String::new(),
            issn: String::new(),
            isbn: String::new(),
            publisher: String::new(),
            doi: String::new(),
            pmid: String::new(),
            pmcid: String::new(),
            arxiv_id: String::new(),
            cstr: String::new(),
            url: String::new(),
            abstract_text: String::new(),
            domain: String::new(),
            tags: Vec::new(),
            collections: Vec::new(),
            extra: HashMap::new(),
            impact_factor: 0.0,
            impact_factor_source: String::new(),
            journal_partition: String::new(),
            citation_count: 0,
            has_pdf: false,
            pdf_path: String::new(),
            pdf_sha256: String::new(),
            ocr_status: String::new(),
            deep_reading_status: String::new(),
            source_kind: String::new(),
            source_external_id: String::new(),
            created_at: String::new(),
            updated_at: String::new(),
            unread: true,
            starred: false,
            attachments: Vec::new(),
            folder_ids: Vec::new(),
            aliases: Vec::new(),
            annotation_count: 0,
        }
    }
}

impl Paper {
    /// Fills derived defaults (`item_type`, `year`, `language`, `first_author`, normalized IDs).
    pub fn normalize(&mut self) {
        self.id = self.id.trim().to_string();
        self.cite_key = self.cite_key.trim().to_string();
        self.title = self.title.trim().to_string();
        self.journal = self.journal.trim().to_string();
        self.journal_abbrev = self.journal_abbrev.trim().to_string();
        self.volume = self.volume.trim().to_string();
        self.issue = self.issue.trim().to_string();
        self.pages = self.pages.trim().to_string();
        self.issn = self.issn.trim().to_string();
        self.isbn = self.isbn.trim().to_string();
        self.publisher = self.publisher.trim().to_string();
        self.doi = normalize_doi(&self.doi);
        self.pmid = self.pmid.trim().to_string();
        self.pmcid = self.pmcid.trim().to_string();
        self.arxiv_id = normalize_arxiv_id(&self.arxiv_id);
        self.cstr = self.cstr.trim().to_string();
        self.url = self.url.trim().to_string();
        self.abstract_text = self.abstract_text.trim().to_string();
        self.domain = self.domain.trim().to_string();
        self.pdf_path = self.pdf_path.trim().to_string();
        self.pdf_sha256 = self.pdf_sha256.trim().to_ascii_lowercase();

        if self.item_type == ItemType::JournalArticle
            && !self.arxiv_id.is_empty()
            && self.journal.is_empty()
        {
            self.item_type = ItemType::Preprint;
        }

        if self.year == 0 && self.published_date.len() >= 4 {
            if let Ok(y) = self.published_date[..4].parse::<i32>() {
                if (1500..=2200).contains(&y) {
                    self.year = y;
                }
            }
        }

        if self.creators.is_empty() && !self.first_author.trim().is_empty() {
            let parsed = Creator::parse_creator_string(&self.first_author);
            if !parsed.display_name().is_empty() {
                self.creators.push(parsed);
            }
        }

        if self.first_author.trim().is_empty() {
            if let Some(first) = self.creators.first() {
                self.first_author = first.display_name();
            }
        } else {
            self.first_author = self.first_author.trim().to_string();
        }

        if self.language.trim().is_empty() {
            self.language = detect_language(&self.title, &self.journal, &self.creators);
        } else {
            self.language = self.language.trim().to_ascii_lowercase();
        }

        if !self.pdf_path.is_empty() {
            self.has_pdf = true;
        }
    }

    /// Flat display names for all creators (falls back to `first_author`).
    pub fn authors_list(&self) -> Vec<String> {
        let mut out: Vec<String> = self
            .creators
            .iter()
            .map(Creator::display_name)
            .filter(|name| !name.is_empty())
            .collect();
        if out.is_empty() {
            let fa = self.first_author.trim();
            if !fa.is_empty() {
                out.push(fa.to_string());
            }
        }
        out
    }

    /// Compact localized attribution (`"Smith et al."` or `"张明 等"`).
    pub fn authors_short(&self) -> String {
        if self.creators.is_empty() {
            return self.first_author.trim().to_string();
        }
        let mut first = self.creators[0].display_name();
        if self.language != "zh" && !contains_cjk(&first) {
            first = self.creators[0].surname();
        }
        if self.creators.len() == 1 {
            return first;
        }
        if self.language == "zh" || contains_cjk(&first) {
            format!("{first} 等")
        } else {
            format!("{first} et al.")
        }
    }

    /// Converts this native `Paper` into the shared SDK Protocol `BibItem` DTO.
    pub fn to_bib_item(&self) -> BibItem {
        let non_empty = |s: &str| {
            let trimmed = s.trim();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed.to_string())
            }
        };

        let mut attachments: Vec<PathBuf> = Vec::new();
        for att in &self.attachments {
            let p = if !att.abs_path.trim().is_empty() {
                att.abs_path.trim()
            } else {
                att.rel_path.trim()
            };
            if !p.is_empty() {
                let pb = PathBuf::from(p);
                if !attachments.contains(&pb) {
                    attachments.push(pb);
                }
            }
        }
        if !self.pdf_path.trim().is_empty() {
            let pb = PathBuf::from(self.pdf_path.trim());
            if !attachments.contains(&pb) {
                attachments.push(pb);
            }
        }

        let mut metadata = Map::new();
        metadata.insert(
            "item_type".to_string(),
            Value::String(self.item_type.as_str().to_string()),
        );
        if !self.language.is_empty() {
            metadata.insert("language".to_string(), Value::String(self.language.clone()));
        }
        for (key, val) in [
            ("journal_abbrev", &self.journal_abbrev),
            ("volume", &self.volume),
            ("issue", &self.issue),
            ("pages", &self.pages),
            ("issn", &self.issn),
            ("isbn", &self.isbn),
            ("publisher", &self.publisher),
            ("pmcid", &self.pmcid),
            ("cstr", &self.cstr),
            ("published_date", &self.published_date),
            ("domain", &self.domain),
            ("journal_partition", &self.journal_partition),
            ("impact_factor_source", &self.impact_factor_source),
            ("pdf_sha256", &self.pdf_sha256),
            ("ocr_status", &self.ocr_status),
        ] {
            if !val.trim().is_empty() {
                metadata.insert(key.to_string(), Value::String(val.clone()));
            }
        }
        if self.impact_factor > 0.0 {
            metadata.insert("impact_factor".to_string(), Value::from(self.impact_factor));
        }
        if self.citation_count > 0 {
            metadata.insert(
                "citation_count".to_string(),
                Value::from(self.citation_count),
            );
        }

        BibItem {
            item_key: self.id.clone(),
            cite_key: non_empty(&self.cite_key),
            title: self.title.clone(),
            authors: self.authors_list(),
            year: if self.year > 0 { Some(self.year) } else { None },
            venue: non_empty(&self.journal),
            doi: non_empty(&self.doi),
            pmid: non_empty(&self.pmid),
            arxiv_id: non_empty(&self.arxiv_id),
            url: non_empty(&self.url),
            abstract_text: non_empty(&self.abstract_text),
            tags: self.tags.clone(),
            collections: self.collections.clone(),
            attachments,
            metadata,
        }
    }
}

/// Project folder in the unified SQLite Organizer (`source`: `"local"` or `"zotero"`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Folder {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub id: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub parent_id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub name: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub color: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub sort_order: i32,
    #[serde(
        default = "default_local_source",
        deserialize_with = "deserialize_folder_source"
    )]
    pub source: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub external_key: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "is_zero_usize"
    )]
    pub count: usize,
}

impl Default for Folder {
    fn default() -> Self {
        Self {
            id: String::new(),
            parent_id: String::new(),
            name: String::new(),
            color: String::new(),
            sort_order: 0,
            source: "local".to_string(),
            external_key: String::new(),
            count: 0,
        }
    }
}

/// Smart-view counters for the Organizer Tree.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct OrgCounts {
    #[serde(default)]
    pub total: usize,
    #[serde(default)]
    pub uncategorized: usize,
    #[serde(default)]
    pub missing_pdf: usize,
    #[serde(default)]
    pub duplicates: usize,
    #[serde(default)]
    pub unread: usize,
    #[serde(default)]
    pub starred: usize,
}

/// Full project hierarchy, memberships (`paper_id -> folder_ids`), and smart counts.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct OrgTree {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub folders: Vec<Folder>,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub memberships: HashMap<String, Vec<String>>,
    #[serde(default)]
    pub counts: OrgCounts,
}

/// Two papers suspected to represent the same scholarly work.
#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct DedupCandidate {
    #[serde(default)]
    pub primary_id: String,
    #[serde(default)]
    pub secondary_id: String,
    /// `1` = SHA-256, `2` = DOI/PMID/arXiv/CSTR, `3` = Preprint->Published, `4` = FuzzyTitle.
    #[serde(default)]
    pub level: u8,
    #[serde(default)]
    pub score: f64,
    #[serde(default)]
    pub reason: String,
    #[serde(default, skip_serializing_if = "is_false")]
    pub is_preprint_upgrade: bool,
}

/// Automatic `.bib` export configuration for a project folder (or whole library when `folder_id` is empty).
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct BibExportTarget {
    #[serde(default)]
    pub id: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub folder_id: String,
    #[serde(default)]
    pub output_path: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub updated_at: String,
}

/// Cached EasyScholar / local journal metric entry (90-day hit / 7-day miss TTL).
#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct JournalMetric {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub norm_name: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub journal: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub issn: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub impact_factor: f64,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub partition: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub source: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub is_miss: bool,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub fetched_at: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub expires_at: String,
}

/// Structured PDF annotation (highlight, translation, comment, or area clipping).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Annotation {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub paper_id: String,
    #[serde(default = "default_page")]
    pub page: i32,
    #[serde(
        default = "default_annot_kind",
        deserialize_with = "deserialize_null_default"
    )]
    pub kind: String,
    #[serde(
        default = "default_annot_color",
        deserialize_with = "deserialize_null_default"
    )]
    pub color: String,
    #[serde(
        default = "default_rect_json",
        deserialize_with = "deserialize_null_default"
    )]
    pub rect_json: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub quote: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub translation: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub comment: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub area_image: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub created_at: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub updated_at: String,
}

impl Default for Annotation {
    fn default() -> Self {
        Self {
            id: String::new(),
            paper_id: String::new(),
            page: 1,
            kind: "highlight".to_string(),
            color: "amber".to_string(),
            rect_json: "{}".to_string(),
            quote: String::new(),
            translation: String::new(),
            comment: String::new(),
            area_image: String::new(),
            created_at: String::new(),
            updated_at: String::new(),
        }
    }
}

/// Human-sovereign pure Markdown note stored at `<root_dir>/notes/<safe_citekey>.md`.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct PaperNote {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub paper_id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub cite_key: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub path: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub content: String,
    #[serde(default)]
    pub exists: bool,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub updated_at: String,
}

/// Matched annotation or Markdown note evidence entry from unified library search.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct EvidenceHit {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub paper_id: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub cite_key: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub title: String,
    #[serde(default)]
    pub page: i32,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub annot_id: String,
    /// `"annotation"` or `"note"`.
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub kind: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub snippet: String,
    #[serde(
        default,
        deserialize_with = "deserialize_null_default",
        skip_serializing_if = "String::is_empty"
    )]
    pub heading: String,
}

/// Unified zero-syntax search bundle combining paper matches and annotation/note evidence.
#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct SearchBundle {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub papers: Vec<Paper>,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub evidence: Vec<EvidenceHit>,
}

/// Filtering and pagination options for [`crate::LibraryStore::list_papers`].
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct ListOptions {
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub query: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub folder_id: String,
    /// `""` | `"all"` | `"uncategorized"` | `"missing_pdf"` | `"recent"` | `"unread"` | `"starred"`
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub smart_view: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub has_pdf_only: bool,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub unread_only: bool,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub starred_only: bool,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub missing_pdf_only: bool,
    /// `""` | `"local"` | `"zotero"`
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub folder_source: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub include_subfolders: bool,
    /// `""` | `"year"` | `"impact_factor"` | `"updated"`
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub sort_by: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub language: String,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub min_year: i32,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub max_year: i32,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub limit: usize,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub offset: usize,
}

/// Field-resolution policy for [`crate::LibraryStore::merge_papers`].
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct MergeOptions {
    #[serde(default)]
    pub prefer_secondary_title: bool,
    #[serde(default)]
    pub prefer_secondary_venue: bool,
    #[serde(default = "default_true")]
    pub keep_secondary_as_alias: bool,
}

impl Default for MergeOptions {
    fn default() -> Self {
        Self {
            prefer_secondary_title: false,
            prefer_secondary_venue: false,
            keep_secondary_as_alias: true,
        }
    }
}

/// Reports whether `c` is a Han (CJK ideograph) scalar.
pub(crate) fn is_han(c: char) -> bool {
    matches!(
        c as u32,
        0x3400..=0x4DBF
            | 0x4E00..=0x9FFF
            | 0xF900..=0xFAFF
            | 0x20000..=0x2A6DF
            | 0x2A700..=0x2B73F
            | 0x2B740..=0x2B81F
            | 0x2B820..=0x2CEAF
            | 0x2CEB0..=0x2EBEF
            | 0x2F800..=0x2FA1F
            | 0x30000..=0x323AF
    )
}

/// Reports whether `c` is Han, Hiragana, Katakana, or Hangul.
pub(crate) fn is_cjk_char(c: char) -> bool {
    is_han(c)
        || matches!(
            c as u32,
            0x1100..=0x11FF
                | 0x3040..=0x309F
                | 0x30A0..=0x30FF
                | 0x3130..=0x318F
                | 0x31F0..=0x31FF
                | 0xAC00..=0xD7AF
        )
}

/// Reports whether `s` contains any Han, Hiragana, Katakana, or Hangul character.
pub fn contains_cjk(s: &str) -> bool {
    s.chars().any(is_cjk_char)
}

/// Infers `"zh"` vs `"en"` from title, journal, and creator names.
pub fn detect_language(title: &str, journal: &str, creators: &[Creator]) -> String {
    let mut cjk_count = 0usize;
    let mut latin_count = 0usize;
    for ch in title
        .chars()
        .chain(std::iter::once(' '))
        .chain(journal.chars())
    {
        if is_han(ch) {
            cjk_count += 1;
        } else if ch.is_ascii_alphabetic() {
            latin_count += 1;
        }
    }
    if cjk_count >= 2 && cjk_count * 3 >= latin_count {
        return "zh".to_string();
    }
    if cjk_count == 0
        && latin_count == 0
        && creators
            .first()
            .is_some_and(|c| contains_cjk(&c.display_name()))
    {
        return "zh".to_string();
    }
    "en".to_string()
}

/// Strips DOI URL prefixes, Chinese full-width punctuation (`：／．－—`), and trailing delimiters.
pub fn normalize_doi(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let mut s = String::with_capacity(trimmed.len());
    for ch in trimmed.chars() {
        match ch {
            '：' => s.push(':'),
            '．' => s.push('.'),
            '／' => s.push('/'),
            '－' | '—' | '–' => s.push('-'),
            '　' => s.push(' '),
            other => s.push(other),
        }
    }
    let mut cur = s.trim();
    const PREFIXES: &[&str] = &[
        "https://doi.org/",
        "http://doi.org/",
        "https://dx.doi.org/",
        "http://dx.doi.org/",
        "doi:",
        "doi ",
    ];
    loop {
        let lower = cur.to_ascii_lowercase();
        let mut matched = false;
        for pref in PREFIXES {
            if lower.starts_with(pref) {
                cur = cur[pref.len()..].trim();
                matched = true;
                break;
            }
        }
        if !matched {
            break;
        }
    }
    cur.trim_end_matches(['.', ',', ';', ')', ']', '}', '>'])
        .trim()
        .to_string()
}

/// Strips `arXiv:` / URL prefixes and `.pdf` suffix.
pub fn normalize_arxiv_id(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let mut cur = trimmed;
    const PREFIXES: &[&str] = &[
        "https://arxiv.org/abs/",
        "http://arxiv.org/abs/",
        "https://arxiv.org/pdf/",
        "http://arxiv.org/pdf/",
        "arxiv:",
    ];
    loop {
        let lower = cur.to_ascii_lowercase();
        let mut matched = false;
        for pref in PREFIXES {
            if lower.starts_with(pref) {
                cur = cur[pref.len()..].trim();
                matched = true;
                break;
            }
        }
        if !matched {
            break;
        }
    }
    if cur.len() >= 4 && cur[cur.len() - 4..].eq_ignore_ascii_case(".pdf") {
        cur = &cur[..cur.len() - 4];
    }
    cur.trim().to_string()
}

/// Strips a trailing arXiv version suffix (`2401.12345v2` -> `2401.12345`) for dedup matching.
pub fn strip_arxiv_version(raw: &str) -> String {
    let norm = normalize_arxiv_id(raw);
    if let Some(pos) = norm.rfind(['v', 'V']) {
        let suffix = &norm[pos + 1..];
        if !suffix.is_empty() && suffix.chars().all(|c| c.is_ascii_digit()) && pos > 0 {
            return norm[..pos].to_string();
        }
    }
    norm
}

/// Normalizes an ISSN to compact uppercase alphanumerics (`1078-8956` -> `10788956`).
pub(crate) fn normalize_issn(raw: &str) -> String {
    raw.chars()
        .filter(|c| c.is_ascii_alphanumeric())
        .map(|c| c.to_ascii_uppercase())
        .collect()
}

/// Produces a stable lookup key from a journal title and/or ISSN.
pub fn normalize_journal_key(journal: &str, issn: &str) -> String {
    let mut norm = String::new();
    let mut last_space = true;
    for ch in journal.trim().nfd() {
        if unicode_is_combining_mark(ch) {
            continue;
        }
        if ch.is_alphanumeric() {
            for lc in ch.to_lowercase() {
                norm.push(lc);
            }
            last_space = false;
        } else if !last_space {
            norm.push(' ');
            last_space = true;
        }
    }
    let cleaned = norm.trim();
    if !cleaned.is_empty() {
        return cleaned.to_string();
    }
    let clean_issn = normalize_issn(issn);
    if !clean_issn.is_empty() {
        return format!("issn:{clean_issn}");
    }
    String::new()
}

pub(crate) fn unicode_is_combining_mark(c: char) -> bool {
    matches!(
        c as u32,
        0x0300..=0x036F | 0x1AB0..=0x1AFF | 0x1DC0..=0x1DFF | 0x20D0..=0x20FF | 0xFE20..=0xFE2F
    )
}

fn splitmix64(mut x: u64) -> u64 {
    x = x.wrapping_add(0x9E37_79B9_7F4A_7C15);
    x = (x ^ (x >> 30)).wrapping_mul(0xBF58_476D_1CE4_E5B9);
    x = (x ^ (x >> 27)).wrapping_mul(0x94D0_49BB_1331_11EB);
    x ^ (x >> 31)
}

/// Generates a short, URL-safe native PaperForge ID (`PF` + 6 uppercase base32 chars)
/// using an atomic counter + system time nanos with zero external RNG crate.
pub fn new_paper_id() -> String {
    let seq = ID_SEQ.fetch_add(1, Ordering::Relaxed);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seed = (nanos as u64)
        ^ ((nanos >> 64) as u64)
        ^ ((std::process::id() as u64).rotate_left(17))
        ^ seq.wrapping_mul(0x9E37_79B9_7F4A_7C15);
    let mixed = splitmix64(seed);
    let mut out = String::with_capacity(8);
    out.push_str("PF");
    for shift in 0..6 {
        let idx = ((mixed >> (shift * 5)) & 0x1F) as usize;
        out.push(BASE32_ALPHABET[idx] as char);
    }
    out
}

pub(crate) fn next_scoped_id(prefix: &str) -> String {
    let seq = ID_SEQ.fetch_add(1, Ordering::Relaxed);
    let ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0);
    format!("{prefix}_{ms:x}_{seq}")
}

/// Formats a Unix timestamp (seconds since 1970-01-01T00:00:00Z) as UTC RFC3339
/// using pure std civil-date arithmetic (Howard Hinnant's algorithm).
pub fn unix_secs_to_iso(secs: i64) -> String {
    let days = secs.div_euclid(86_400);
    let rem = secs.rem_euclid(86_400);
    let hour = rem / 3_600;
    let minute = (rem % 3_600) / 60;
    let second = rem % 60;

    let z = days + 719_468;
    let era = if z >= 0 { z } else { z - 146_096 } / 146_097;
    let doe = (z - era * 146_097) as u64;
    let yoe = (doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe as i64 + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    let y = if m <= 2 { y + 1 } else { y };
    format!("{y:04}-{m:02}-{d:02}T{hour:02}:{minute:02}:{second:02}Z")
}

fn current_unix_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

/// Current UTC timestamp formatted as RFC3339 (`YYYY-MM-DDTHH:MM:SSZ`).
pub fn now_iso() -> String {
    unix_secs_to_iso(current_unix_secs())
}

/// UTC RFC3339 timestamp offset by `days` days from now (negative values produce past timestamps).
pub fn iso_after_days(days: i64) -> String {
    let secs = current_unix_secs().saturating_add(days.saturating_mul(86_400));
    unix_secs_to_iso(secs)
}
