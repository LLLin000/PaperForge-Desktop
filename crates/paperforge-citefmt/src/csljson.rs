//! CSL 1.0.2 JSON data model and conversion from [`paperforge_library::Paper`].
//!
//! Field names strictly follow the CSL-JSON 1.0.2 specification (`container-title`,
//! `container-title-short`, `date-parts`, `DOI`, `PMID`, `PMCID`, `ISSN`, `ISBN`, `URL`).

use crate::CiteFmtError;
use paperforge_library::{normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper};
use serde::{Deserialize, Serialize};

/// CSL 1.0.2 contributor name object.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct CslName {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub family: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub given: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub literal: Option<String>,
}

impl CslName {
    /// Converts a [`Creator`] into a CSL 1.0.2 name entry.
    pub fn from_creator(creator: &Creator) -> Option<Self> {
        let literal = non_empty(&creator.literal);
        if literal.is_some() {
            return Some(Self {
                family: None,
                given: None,
                literal,
            });
        }
        let family = non_empty(&creator.family);
        let given = non_empty(&creator.given);
        if family.is_none() && given.is_none() {
            return None;
        }
        Some(Self {
            family,
            given,
            literal: None,
        })
    }
}

/// CSL 1.0.2 date object supporting structured `date-parts` as well as `raw`/`literal`.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct CslDate {
    #[serde(rename = "date-parts", default, skip_serializing_if = "Vec::is_empty")]
    pub date_parts: Vec<Vec<i32>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub raw: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub literal: Option<String>,
}

/// CSL 1.0.2 bibliographic item.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct CslItem {
    pub id: String,
    #[serde(rename = "type")]
    pub item_type: String,
    #[serde(rename = "citation-key", skip_serializing_if = "Option::is_none")]
    pub citation_key: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub title: Option<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub author: Vec<CslName>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub editor: Vec<CslName>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub translator: Vec<CslName>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub issued: Option<CslDate>,
    #[serde(rename = "container-title", skip_serializing_if = "Option::is_none")]
    pub container_title: Option<String>,
    #[serde(
        rename = "container-title-short",
        skip_serializing_if = "Option::is_none"
    )]
    pub container_title_short: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub volume: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub issue: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub page: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub publisher: Option<String>,
    #[serde(rename = "DOI", skip_serializing_if = "Option::is_none")]
    pub doi: Option<String>,
    #[serde(rename = "PMID", skip_serializing_if = "Option::is_none")]
    pub pmid: Option<String>,
    #[serde(rename = "PMCID", skip_serializing_if = "Option::is_none")]
    pub pmcid: Option<String>,
    #[serde(rename = "ISSN", skip_serializing_if = "Option::is_none")]
    pub issn: Option<String>,
    #[serde(rename = "ISBN", skip_serializing_if = "Option::is_none")]
    pub isbn: Option<String>,
    #[serde(rename = "URL", skip_serializing_if = "Option::is_none")]
    pub url: Option<String>,
    #[serde(rename = "abstract", skip_serializing_if = "Option::is_none")]
    pub abstract_text: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub language: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub keyword: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub note: Option<String>,
}

/// Maps a PaperForge [`ItemType`] to its standard CSL 1.0.2 item type identifier.
pub fn csl_item_type(item_type: ItemType) -> &'static str {
    match item_type {
        ItemType::JournalArticle => "article-journal",
        ItemType::ConferencePaper => "paper-conference",
        ItemType::Preprint => "manuscript",
        ItemType::Book => "book",
        ItemType::Thesis => "thesis",
        ItemType::Patent => "patent",
        ItemType::Webpage => "webpage",
        ItemType::Report => "report",
    }
}

/// Strips any leading `CSTR:` / `CSTR：` label and outer whitespace from a CSTR identifier.
pub(crate) fn clean_cstr(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let stripped = trimmed
        .strip_prefix("CSTR：")
        .or_else(|| trimmed.strip_prefix("cstr："))
        .or_else(|| {
            if trimmed.len() >= 5 && trimmed[..5].eq_ignore_ascii_case("cstr:") {
                Some(&trimmed[5..])
            } else {
                None
            }
        })
        .unwrap_or(trimmed);
    stripped.trim().to_string()
}

/// Parses a `Paper`'s `published_date` / `year` into a CSL 1.0.2 [`CslDate`].
fn build_csl_date(paper: &Paper) -> Option<CslDate> {
    let raw = paper.published_date.trim();
    if !raw.is_empty() {
        let nums: Vec<i32> = raw
            .split(|c: char| !c.is_ascii_digit())
            .filter(|part| !part.is_empty())
            .filter_map(|part| part.parse::<i32>().ok())
            .collect();
        if let Some(&y) = nums.first() {
            if (1000..=2500).contains(&y) {
                let mut parts = vec![y];
                if let Some(&m) = nums.get(1) {
                    if (1..=12).contains(&m) {
                        parts.push(m);
                        if let Some(&d) = nums.get(2) {
                            if (1..=31).contains(&d) {
                                parts.push(d);
                            }
                        }
                    }
                }
                return Some(CslDate {
                    date_parts: vec![parts],
                    raw: None,
                    literal: None,
                });
            }
        }
    }
    if paper.year > 0 {
        return Some(CslDate {
            date_parts: vec![vec![paper.year]],
            raw: None,
            literal: None,
        });
    }
    if !raw.is_empty() {
        return Some(CslDate {
            date_parts: Vec::new(),
            raw: None,
            literal: Some(raw.to_string()),
        });
    }
    None
}

/// Converts a single [`Paper`] into a CSL 1.0.2 [`CslItem`].
///
/// Encodes `CSTR` and `arXiv` identifiers in the CSL `note` field when present.
pub fn to_csl_item(paper: &Paper) -> CslItem {
    let mut author = Vec::new();
    let mut editor = Vec::new();
    let mut translator = Vec::new();

    for creator in &paper.creators {
        let Some(name) = CslName::from_creator(creator) else {
            continue;
        };
        match creator.role.trim().to_ascii_lowercase().as_str() {
            "editor" => editor.push(name),
            "translator" => translator.push(name),
            _ => author.push(name),
        }
    }

    if author.is_empty() && !paper.first_author.trim().is_empty() {
        let fallback = Creator::parse_creator_string(&paper.first_author);
        if let Some(name) = CslName::from_creator(&fallback) {
            author.push(name);
        }
    }

    let id = non_empty(&paper.cite_key)
        .or_else(|| non_empty(&paper.id))
        .unwrap_or_else(|| "item".to_string());

    let doi = non_empty(&normalize_doi(&paper.doi));
    let arxiv = non_empty(&normalize_arxiv_id(&paper.arxiv_id));
    let cstr = non_empty(&clean_cstr(&paper.cstr));

    let mut note_lines: Vec<String> = Vec::new();
    if let Some(cstr_val) = cstr {
        note_lines.push(format!("CSTR: {cstr_val}"));
    }
    if let Some(arxiv_val) = arxiv {
        note_lines.push(format!("arXiv: {arxiv_val}"));
    }
    let note = if note_lines.is_empty() {
        None
    } else {
        Some(note_lines.join("\n"))
    };

    let keyword = {
        let cleaned: Vec<&str> = paper
            .tags
            .iter()
            .map(String::as_str)
            .map(str::trim)
            .filter(|t| !t.is_empty())
            .collect();
        if cleaned.is_empty() {
            None
        } else {
            Some(cleaned.join(", "))
        }
    };

    CslItem {
        id,
        item_type: csl_item_type(paper.item_type).to_string(),
        citation_key: non_empty(&paper.cite_key),
        title: non_empty(&paper.title),
        author,
        editor,
        translator,
        issued: build_csl_date(paper),
        container_title: non_empty(&paper.journal),
        container_title_short: non_empty(&paper.journal_abbrev),
        volume: non_empty(&paper.volume),
        issue: non_empty(&paper.issue),
        page: non_empty(&paper.pages),
        publisher: non_empty(&paper.publisher),
        doi,
        pmid: non_empty(&paper.pmid),
        pmcid: non_empty(&paper.pmcid),
        issn: non_empty(&paper.issn),
        isbn: non_empty(&paper.isbn),
        url: non_empty(&paper.url),
        abstract_text: non_empty(&paper.abstract_text),
        language: non_empty(&paper.language),
        keyword,
        note,
    }
}

/// Serializes a slice of [`Paper`]s as pretty-printed CSL 1.0.2 JSON.
pub fn to_csl_json(papers: &[Paper]) -> Result<String, CiteFmtError> {
    let items: Vec<CslItem> = papers.iter().map(to_csl_item).collect();
    Ok(serde_json::to_string_pretty(&items)?)
}

fn non_empty(s: &str) -> Option<String> {
    let trimmed = s.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}
