//! Multi-format bibliographic batch parser.
//!
//! Supports automatic format detection and parsing of:
//! - BibTeX (brace-depth & quote-aware, including `@string` expansion)
//! - RIS (`TY  - ... ER  -`)
//! - CSL-JSON (JSON array or single JSON object)
//! - EndNote tagged format (`.enw`, `%0 ...`)
//! - Identifier lists (DOI / arXiv / PMID / PMCID / CSTR / URL)
//! - Plain-text reference lists (GB/T 7714 `[J]`/`[M]`/`[C]`/`[D]` & APA)

use crate::pdfmeta::{
    collapse_ws, normalize_cstr, parse_date_string, scan_arxiv, scan_cstr, scan_doi, scan_pmcid,
    scan_pmid,
};
use crate::IngestError;
use paperforge_library::{normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper};
use regex::Regex;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;
use std::fmt;
use std::sync::OnceLock;

/// Detected bibliographic batch input format.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InputFormat {
    Bibtex,
    Ris,
    CslJson,
    Endnote,
    #[default]
    Identifiers,
    ReferenceList,
}

impl InputFormat {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Bibtex => "bibtex",
            Self::Ris => "ris",
            Self::CslJson => "csl_json",
            Self::Endnote => "endnote",
            Self::Identifiers => "identifiers",
            Self::ReferenceList => "reference_list",
        }
    }
}

impl fmt::Display for InputFormat {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// Detects the most likely bibliographic format of `raw`.
pub fn detect_format(raw: &str) -> InputFormat {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return InputFormat::Identifiers;
    }

    // 1. CSL-JSON (single object or array of objects)
    if (trimmed.starts_with('{') && trimmed.ends_with('}'))
        || (trimmed.starts_with('[') && trimmed.ends_with(']'))
    {
        if let Ok(val) = serde_json::from_str::<Value>(trimmed) {
            if matches!(val, Value::Object(_) | Value::Array(_)) {
                return InputFormat::CslJson;
            }
        }
    }

    // 2. BibTeX (`@article{...}`, `@inproceedings(...)`, etc.)
    static BIB_RE: OnceLock<Regex> = OnceLock::new();
    let bib_re = BIB_RE.get_or_init(|| Regex::new(r"(?m)^\s*@[A-Za-z]+\s*[\{\(]").unwrap());
    if bib_re.is_match(trimmed) {
        return InputFormat::Bibtex;
    }

    // 3. RIS (`TY  - ` or multiple `XX  - ` lines)
    let ris_lines = trimmed
        .lines()
        .filter(|l| {
            let b = l.as_bytes();
            b.len() >= 5
                && b[0].is_ascii_uppercase()
                && b[1].is_ascii_alphanumeric()
                && ((b[2] == b' ' && b[3] == b' ' && b[4] == b'-')
                    || (b[2] == b' ' && b[3] == b'-' && b[4] == b' '))
        })
        .count();
    if ris_lines >= 2
        || trimmed
            .lines()
            .any(|l| l.starts_with("TY  -") || l.starts_with("TY - "))
    {
        return InputFormat::Ris;
    }

    // 4. EndNote tagged (`.enw`: `%0 ...`, `%T ...`, `%A ...`)
    let enw_lines = trimmed
        .lines()
        .filter(|l| {
            let b = l.as_bytes();
            b.len() >= 3
                && b[0] == b'%'
                && (b[1].is_ascii_alphanumeric() || b[1] == b'@')
                && b[2] == b' '
        })
        .count();
    if enw_lines >= 2 || trimmed.lines().any(|l| l.starts_with("%0 ")) {
        return InputFormat::Endnote;
    }

    // 5. Pure identifier lines (DOI / arXiv / PMID / PMCID / CSTR / URL)
    let non_empty_lines: Vec<&str> = trimmed
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty() && !l.starts_with('#'))
        .collect();
    if !non_empty_lines.is_empty() && non_empty_lines.iter().all(|l| is_identifier_line(l)) {
        return InputFormat::Identifiers;
    }

    // 6. Fallback: plain-text reference list (GB/T 7714 / APA / generic)
    InputFormat::ReferenceList
}

/// Automatically detects the format of `raw` and parses all bibliographic entries.
pub fn parse_batch_input(raw: &str) -> Result<(Vec<Paper>, InputFormat), IngestError> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err(IngestError::InvalidInput(
            "batch input text cannot be empty".to_string(),
        ));
    }

    let format = detect_format(trimmed);
    let mut papers = match format {
        InputFormat::Bibtex => parse_bibtex(trimmed),
        InputFormat::Ris => parse_ris(trimmed),
        InputFormat::CslJson => parse_csl_json(trimmed)?,
        InputFormat::Endnote => parse_endnote(trimmed),
        InputFormat::Identifiers => parse_identifier_lines(trimmed),
        InputFormat::ReferenceList => parse_reference_list(trimmed),
    };

    for p in &mut papers {
        if p.source_kind.is_empty() {
            p.source_kind = "bib_import".to_string();
        }
        p.normalize();
    }

    Ok((papers, format))
}

// ---------------------------------------------------------------------------
// 1. Brace-Depth & Quote-Aware BibTeX Parser
// ---------------------------------------------------------------------------

/// Parses BibTeX entries (`@article{...}`, `@inproceedings{...}`, etc.) with full
/// brace-depth tracking, quoted strings, `#` concatenation, and `@string` macro expansion.
pub fn parse_bibtex(raw: &str) -> Vec<Paper> {
    let mut macros: HashMap<String, String> = default_month_macros();
    let mut papers = Vec::new();
    let bytes = raw.as_bytes();
    let mut i = 0usize;

    while i < bytes.len() {
        let Some(rel) = raw[i..].find('@') else {
            break;
        };
        i += rel + 1;

        // Read entry type identifier
        let type_start = i;
        while i < bytes.len()
            && (bytes[i].is_ascii_alphanumeric() || bytes[i] == b'_' || bytes[i] == b'-')
        {
            i += 1;
        }
        let entry_type = raw[type_start..i].trim().to_ascii_lowercase();
        if entry_type.is_empty() {
            continue;
        }
        skip_ws(bytes, &mut i);
        if i >= bytes.len() {
            break;
        }

        let (open_ch, close_ch) = match bytes[i] {
            b'{' => (b'{', b'}'),
            b'(' => (b'(', b')'),
            _ => continue,
        };
        i += 1; // skip opening delimiter

        // Find matching closing delimiter tracking nested braces and quotes
        let body_start = i;
        let Some(body_end) = find_matching_delim(bytes, i, open_ch, close_ch) else {
            break;
        };
        let body = &raw[body_start..body_end];
        i = body_end + 1;

        if entry_type == "comment" || entry_type == "preamble" {
            continue;
        }
        if entry_type == "string" {
            let fields = parse_bibtex_fields(body, &macros);
            for (k, v) in fields {
                macros.insert(k, v);
            }
            continue;
        }

        // First comma separates cite_key from field assignments
        let Some(comma_idx) = body.find(',') else {
            continue;
        };
        let cite_key = body[..comma_idx].trim().to_string();
        let fields = parse_bibtex_fields(&body[comma_idx + 1..], &macros);
        if fields.is_empty() && cite_key.is_empty() {
            continue;
        }

        let mut paper = Paper {
            cite_key,
            item_type: bibtex_entry_to_item_type(&entry_type),
            source_kind: "bib_import".to_string(),
            ..Paper::default()
        };

        let mut author_raw = String::new();
        let mut editor_raw = String::new();
        let mut journal = String::new();
        let mut booktitle = String::new();

        for (k, v) in fields {
            let clean = clean_bibtex_value(&v);
            if clean.is_empty() {
                continue;
            }
            match k.as_str() {
                "title" => paper.title = clean,
                "author" => author_raw = v, // keep braces while splitting ` and `
                "editor" => editor_raw = v,
                "year" => {
                    let (y, _) = parse_date_string(&clean);
                    if y > 0 {
                        paper.year = y;
                    }
                }
                "date" => {
                    let (y, d) = parse_date_string(&clean);
                    if paper.year == 0 && y > 0 {
                        paper.year = y;
                    }
                    if paper.published_date.is_empty() && !d.is_empty() {
                        paper.published_date = d;
                    }
                }
                "journal" | "journaltitle" => journal = clean,
                "booktitle" => booktitle = clean,
                "shortjournal" => paper.journal_abbrev = clean,
                "volume" => paper.volume = clean,
                "number" | "issue" => paper.issue = clean,
                "pages" => paper.pages = clean.replace("--", "-"),
                "doi" => paper.doi = normalize_doi(&clean),
                "pmid" => paper.pmid = digits_only(&clean),
                "pmcid" => paper.pmcid = clean.to_ascii_uppercase(),
                "eprint" | "arxiv" => {
                    if paper.arxiv_id.is_empty() {
                        paper.arxiv_id = normalize_arxiv_id(&clean);
                    }
                }
                "cstr" => paper.cstr = normalize_cstr(&clean),
                "issn" => paper.issn = clean,
                "isbn" => paper.isbn = clean,
                "publisher" | "school" | "institution" => {
                    if paper.publisher.is_empty() {
                        paper.publisher = clean;
                    }
                }
                "url" => paper.url = clean,
                "abstract" => paper.abstract_text = clean,
                "keywords" => {
                    for kw in clean.split([',', ';', '，', '；']) {
                        let t = collapse_ws(kw);
                        if !t.is_empty() {
                            paper.tags.push(t);
                        }
                    }
                }
                "language" | "langid" => paper.language = clean.to_ascii_lowercase(),
                _ => {}
            }
        }

        paper.journal = if !journal.is_empty() {
            journal
        } else {
            booktitle
        };

        let chosen_authors = if !author_raw.is_empty() {
            author_raw
        } else {
            editor_raw
        };
        if !chosen_authors.is_empty() {
            for part in split_bibtex_authors(&chosen_authors) {
                let cleaned = clean_bibtex_value(&part);
                let creator = Creator::parse_creator_string(&cleaned);
                if !creator.display_name().is_empty() {
                    paper.creators.push(creator);
                }
            }
        }

        if paper.title.is_empty() && !paper.cite_key.is_empty() {
            paper.title = paper.cite_key.clone();
        }
        paper.normalize();
        papers.push(paper);
    }

    papers
}

fn default_month_macros() -> HashMap<String, String> {
    [
        ("jan", "January"),
        ("feb", "February"),
        ("mar", "March"),
        ("apr", "April"),
        ("may", "May"),
        ("jun", "June"),
        ("jul", "July"),
        ("aug", "August"),
        ("sep", "September"),
        ("oct", "October"),
        ("nov", "November"),
        ("dec", "December"),
    ]
    .into_iter()
    .map(|(k, v)| (k.to_string(), v.to_string()))
    .collect()
}

fn find_matching_delim(bytes: &[u8], start: usize, open_ch: u8, close_ch: u8) -> Option<usize> {
    let mut i = start;
    let mut depth = 1usize;
    let mut in_quotes = false;
    while i < bytes.len() {
        let b = bytes[i];
        if b == b'\\' && i + 1 < bytes.len() {
            i += 2;
            continue;
        }
        if b == b'"' && depth == 1 {
            in_quotes = !in_quotes;
        } else if !in_quotes {
            if b == open_ch {
                depth += 1;
            } else if b == close_ch {
                depth -= 1;
                if depth == 0 {
                    return Some(i);
                }
            }
        }
        i += 1;
    }
    None
}

fn parse_bibtex_fields(body: &str, macros: &HashMap<String, String>) -> Vec<(String, String)> {
    let mut out = Vec::new();
    let bytes = body.as_bytes();
    let mut i = 0usize;

    while i < bytes.len() {
        skip_ws_and_commas(bytes, &mut i);
        if i >= bytes.len() {
            break;
        }
        let name_start = i;
        while i < bytes.len()
            && (bytes[i].is_ascii_alphanumeric() || bytes[i] == b'_' || bytes[i] == b'-')
        {
            i += 1;
        }
        let name = body[name_start..i].trim().to_ascii_lowercase();
        skip_ws(bytes, &mut i);
        if name.is_empty() || i >= bytes.len() || bytes[i] != b'=' {
            while i < bytes.len() && bytes[i] != b',' {
                i += 1;
            }
            continue;
        }
        i += 1; // skip `=`

        // Parse concatenated value parts separated by `#`
        let mut combined = String::new();
        loop {
            skip_ws(bytes, &mut i);
            if i >= bytes.len() {
                break;
            }
            let part = match bytes[i] {
                b'{' => {
                    i += 1;
                    let start = i;
                    let mut depth = 1usize;
                    while i < bytes.len() && depth > 0 {
                        if bytes[i] == b'\\' && i + 1 < bytes.len() {
                            i += 2;
                            continue;
                        }
                        if bytes[i] == b'{' {
                            depth += 1;
                        } else if bytes[i] == b'}' {
                            depth -= 1;
                            if depth == 0 {
                                break;
                            }
                        }
                        i += 1;
                    }
                    let slice = &body[start..i];
                    if i < bytes.len() && bytes[i] == b'}' {
                        i += 1;
                    }
                    slice.to_string()
                }
                b'"' => {
                    i += 1;
                    let start = i;
                    let mut brace_depth = 0usize;
                    while i < bytes.len() {
                        if bytes[i] == b'\\' && i + 1 < bytes.len() {
                            i += 2;
                            continue;
                        }
                        if bytes[i] == b'{' {
                            brace_depth += 1;
                        } else if bytes[i] == b'}' && brace_depth > 0 {
                            brace_depth -= 1;
                        } else if bytes[i] == b'"' && brace_depth == 0 {
                            break;
                        }
                        i += 1;
                    }
                    let slice = &body[start..i];
                    if i < bytes.len() && bytes[i] == b'"' {
                        i += 1;
                    }
                    slice.to_string()
                }
                _ => {
                    let start = i;
                    while i < bytes.len()
                        && !bytes[i].is_ascii_whitespace()
                        && bytes[i] != b','
                        && bytes[i] != b'#'
                    {
                        i += 1;
                    }
                    let tok = body[start..i].trim();
                    macros
                        .get(&tok.to_ascii_lowercase())
                        .cloned()
                        .unwrap_or_else(|| tok.to_string())
                }
            };
            combined.push_str(&part);

            skip_ws(bytes, &mut i);
            if i < bytes.len() && bytes[i] == b'#' {
                i += 1;
                continue;
            }
            break;
        }

        out.push((name, combined));
    }

    out
}

fn split_bibtex_authors(raw: &str) -> Vec<String> {
    let mut parts = Vec::new();
    let mut cur = String::new();
    let chars: Vec<char> = raw.chars().collect();
    let mut i = 0usize;
    let mut depth = 0usize;

    while i < chars.len() {
        let ch = chars[i];
        if ch == '{' {
            depth += 1;
            cur.push(ch);
            i += 1;
            continue;
        }
        if ch == '}' {
            depth = depth.saturating_sub(1);
            cur.push(ch);
            i += 1;
            continue;
        }
        if depth == 0 && i + 5 <= chars.len() && chars[i].is_whitespace() {
            let word: String = chars[i + 1..i + 4].iter().collect();
            if word.eq_ignore_ascii_case("and") && chars[i + 4].is_whitespace() {
                let trimmed = cur.trim();
                if !trimmed.is_empty() {
                    parts.push(trimmed.to_string());
                }
                cur.clear();
                i += 5;
                continue;
            }
        }
        cur.push(ch);
        i += 1;
    }

    let trimmed = cur.trim();
    if !trimmed.is_empty() {
        parts.push(trimmed.to_string());
    }
    parts
}

fn clean_bibtex_value(raw: &str) -> String {
    let mut s = raw
        .replace("\\&", "&")
        .replace("\\%", "%")
        .replace("\\_", "_")
        .replace("\\$", "$")
        .replace("\\#", "#")
        .replace('~', " ");

    // Common LaTeX diacritics
    for (pat, rep) in [
        ("\\\"a", "ä"),
        ("\\\"o", "ö"),
        ("\\\"u", "ü"),
        ("\\\"A", "Ä"),
        ("\\\"O", "Ö"),
        ("\\\"U", "Ü"),
        ("\\'e", "é"),
        ("\\'a", "á"),
        ("\\'i", "í"),
        ("\\'o", "ó"),
        ("\\'u", "ú"),
        ("\\`e", "è"),
        ("\\^e", "ê"),
        ("\\~n", "ñ"),
        ("\\c{c}", "ç"),
        ("\\ss", "ß"),
        ("\\o", "ø"),
    ] {
        if s.contains(pat) {
            s = s.replace(pat, rep);
        }
    }

    // Strip protective curly braces
    let unbraced: String = s.chars().filter(|&c| c != '{' && c != '}').collect();
    collapse_ws(&unbraced)
}

fn bibtex_entry_to_item_type(entry_type: &str) -> ItemType {
    match entry_type {
        "article" => ItemType::JournalArticle,
        "inproceedings" | "conference" | "proceedings" => ItemType::ConferencePaper,
        "book" | "inbook" | "incollection" | "booklet" => ItemType::Book,
        "phdthesis" | "mastersthesis" | "thesis" => ItemType::Thesis,
        "techreport" | "manual" => ItemType::Report,
        "patent" => ItemType::Patent,
        "online" | "electronic" | "webpage" => ItemType::Webpage,
        "unpublished" | "preprint" => ItemType::Preprint,
        _ => ItemType::JournalArticle,
    }
}

fn skip_ws(bytes: &[u8], i: &mut usize) {
    while *i < bytes.len() && bytes[*i].is_ascii_whitespace() {
        *i += 1;
    }
}

fn skip_ws_and_commas(bytes: &[u8], i: &mut usize) {
    while *i < bytes.len() && (bytes[*i].is_ascii_whitespace() || bytes[*i] == b',') {
        *i += 1;
    }
}

// ---------------------------------------------------------------------------
// 2. Standard RIS Parser
// ---------------------------------------------------------------------------

/// Parses RIS (`TY  - ... ER  -`) records.
pub fn parse_ris(raw: &str) -> Vec<Paper> {
    let mut papers = Vec::new();
    let mut cur: Option<Paper> = None;
    let mut start_page = String::new();
    let mut end_page = String::new();
    let mut last_tag = String::new();

    let flush =
        |cur: &mut Option<Paper>, sp: &mut String, ep: &mut String, out: &mut Vec<Paper>| {
            if let Some(mut p) = cur.take() {
                if p.pages.is_empty() {
                    if !sp.is_empty() && !ep.is_empty() {
                        p.pages = format!("{sp}-{ep}");
                    } else if !sp.is_empty() {
                        p.pages = sp.clone();
                    }
                }
                if !p.title.trim().is_empty() || !p.doi.is_empty() {
                    p.normalize();
                    out.push(p);
                }
            }
            sp.clear();
            ep.clear();
        };

    for line in raw.lines() {
        let trimmed_end = line.trim_end_matches('\r');
        if let Some((tag, val)) = parse_ris_line(trimmed_end) {
            last_tag = tag.clone();
            match tag.as_str() {
                "TY" => {
                    flush(&mut cur, &mut start_page, &mut end_page, &mut papers);
                    let mut p = Paper {
                        item_type: ris_type_to_item_type(&val),
                        source_kind: "bib_import".to_string(),
                        ..Paper::default()
                    };
                    if val.eq_ignore_ascii_case("UNPB") {
                        p.item_type = ItemType::Preprint;
                    }
                    cur = Some(p);
                }
                "ER" => {
                    flush(&mut cur, &mut start_page, &mut end_page, &mut papers);
                    last_tag.clear();
                }
                _ => {
                    let p = cur.get_or_insert_with(|| Paper {
                        source_kind: "bib_import".to_string(),
                        ..Paper::default()
                    });
                    apply_ris_field(p, &tag, &val, &mut start_page, &mut end_page);
                }
            }
        } else if !trimmed_end.trim().is_empty() {
            // Continuation line for abstract or title
            if let Some(p) = cur.as_mut() {
                match last_tag.as_str() {
                    "AB" | "N2" => {
                        if !p.abstract_text.is_empty() {
                            p.abstract_text.push(' ');
                        }
                        p.abstract_text.push_str(trimmed_end.trim());
                    }
                    "TI" | "T1" => {
                        if !p.title.is_empty() {
                            p.title.push(' ');
                        }
                        p.title.push_str(trimmed_end.trim());
                    }
                    _ => {}
                }
            }
        }
    }

    flush(&mut cur, &mut start_page, &mut end_page, &mut papers);
    papers
}

fn parse_ris_line(line: &str) -> Option<(String, String)> {
    let b = line.as_bytes();
    if b.len() >= 5
        && b[0].is_ascii_uppercase()
        && b[1].is_ascii_alphanumeric()
        && b[2] == b' '
        && b[3] == b' '
        && b[4] == b'-'
    {
        let tag = line[..2].to_string();
        let val = line.get(5..).unwrap_or("").trim().to_string();
        return Some((tag, val));
    }
    if b.len() >= 4
        && b[0].is_ascii_uppercase()
        && b[1].is_ascii_alphanumeric()
        && b[2] == b' '
        && b[3] == b'-'
    {
        let tag = line[..2].to_string();
        let val = line.get(4..).unwrap_or("").trim().to_string();
        return Some((tag, val));
    }
    None
}

fn ris_type_to_item_type(ty: &str) -> ItemType {
    match ty.trim().to_ascii_uppercase().as_str() {
        "JOUR" | "EJOUR" | "MGZN" => ItemType::JournalArticle,
        "CONF" | "CPAPER" => ItemType::ConferencePaper,
        "BOOK" | "CHAP" | "EBOOK" | "ECHAP" => ItemType::Book,
        "THES" => ItemType::Thesis,
        "PAT" => ItemType::Patent,
        "RPRT" | "STD" => ItemType::Report,
        "ELEC" | "WEB" | "BLOG" => ItemType::Webpage,
        "UNPB" | "MANSCPT" => ItemType::Preprint,
        _ => ItemType::JournalArticle,
    }
}

fn apply_ris_field(
    p: &mut Paper,
    tag: &str,
    val: &str,
    start_page: &mut String,
    end_page: &mut String,
) {
    let v = val.trim();
    if v.is_empty() {
        return;
    }
    match tag {
        "TI" | "T1" => {
            if p.title.is_empty() {
                p.title = collapse_ws(v);
            }
        }
        "AU" | "A1" => {
            let c = Creator::parse_creator_string(v);
            if !c.display_name().is_empty() {
                p.creators.push(c);
            }
        }
        "JO" | "JF" | "T2" => {
            if p.journal.is_empty() {
                p.journal = collapse_ws(v);
            }
        }
        "JA" | "J2" => {
            if p.journal_abbrev.is_empty() {
                p.journal_abbrev = collapse_ws(v);
            }
            if p.journal.is_empty() {
                p.journal = collapse_ws(v);
            }
        }
        "PY" | "Y1" | "DA" => {
            let (year, date) = parse_date_string(v);
            if p.year == 0 && year > 0 {
                p.year = year;
            }
            if p.published_date.is_empty() && !date.is_empty() {
                p.published_date = date;
            }
        }
        "VL" => p.volume = v.to_string(),
        "IS" => p.issue = v.to_string(),
        "SP" => *start_page = v.to_string(),
        "EP" => *end_page = v.to_string(),
        "DO" => p.doi = normalize_doi(v),
        "SN" => {
            let alnum_len = v.chars().filter(char::is_ascii_alphanumeric).count();
            if alnum_len == 10 || alnum_len == 13 {
                if p.isbn.is_empty() {
                    p.isbn = v.to_string();
                }
            } else if p.issn.is_empty() {
                p.issn = v.to_string();
            }
        }
        "PB" => {
            if p.publisher.is_empty() {
                p.publisher = collapse_ws(v);
            }
        }
        "UR" | "L1" => {
            if p.url.is_empty() {
                p.url = v.to_string();
            }
        }
        "AB" | "N2" => {
            if p.abstract_text.is_empty() {
                p.abstract_text = collapse_ws(v);
            }
        }
        "KW" => {
            let kw = collapse_ws(v);
            if !kw.is_empty() && !p.tags.iter().any(|t| t.eq_ignore_ascii_case(&kw)) {
                p.tags.push(kw);
            }
        }
        "LA" => {
            if p.language.is_empty() {
                p.language = v.to_ascii_lowercase();
            }
        }
        "C1" | "M1" | "N1" => {
            if p.cstr.is_empty() {
                if let Some(cstr) = scan_cstr(v) {
                    p.cstr = cstr;
                }
            }
            if p.pmid.is_empty() {
                if let Some(pm) = scan_pmid(v) {
                    p.pmid = pm;
                }
            }
            if p.arxiv_id.is_empty() {
                if let Some(ax) = scan_arxiv(v) {
                    p.arxiv_id = ax;
                }
            }
        }
        _ => {}
    }
}

// ---------------------------------------------------------------------------
// 3. CSL-JSON Parser (Array & Single Object)
// ---------------------------------------------------------------------------

/// Parses CSL-JSON input containing either a single JSON object or an array of objects.
pub fn parse_csl_json(raw: &str) -> Result<Vec<Paper>, IngestError> {
    let val: Value = serde_json::from_str(raw.trim())?;
    let items: Vec<&Value> = match &val {
        Value::Array(arr) => arr.iter().collect(),
        Value::Object(_) => vec![&val],
        _ => {
            return Err(IngestError::InvalidInput(
                "CSL-JSON must be a JSON object or array of objects".to_string(),
            ))
        }
    };

    let mut out = Vec::new();
    for item in items {
        let Some(obj) = item.as_object() else {
            continue;
        };
        let mut p = Paper {
            source_kind: "bib_import".to_string(),
            ..Paper::default()
        };

        if let Some(id) = csl_str(obj, &["id"]) {
            p.cite_key = id;
        }
        if let Some(ty) = csl_str(obj, &["type"]) {
            p.item_type = ItemType::from_str_lossy(&ty);
        }
        if let Some(title) = csl_str(obj, &["title"]) {
            p.title = collapse_ws(&title);
        }
        if let Some(Value::Array(authors)) = obj.get("author") {
            for a in authors {
                if let Some(amap) = a.as_object() {
                    let c = Creator {
                        role: "author".to_string(),
                        family: csl_str(amap, &["family"]).unwrap_or_default(),
                        given: csl_str(amap, &["given"]).unwrap_or_default(),
                        literal: csl_str(amap, &["literal"]).unwrap_or_default(),
                        orcid: csl_str(amap, &["ORCID", "orcid"]).unwrap_or_default(),
                    };
                    if !c.display_name().is_empty() {
                        p.creators.push(c);
                    }
                } else if let Some(s) = a.as_str() {
                    let c = Creator::parse_creator_string(s);
                    if !c.display_name().is_empty() {
                        p.creators.push(c);
                    }
                }
            }
        }

        if let Some(issued) = obj.get("issued") {
            extract_csl_date(issued, &mut p);
        }

        if let Some(j) = csl_str(obj, &["container-title", "journal"]) {
            p.journal = collapse_ws(&j);
        }
        if let Some(ja) = csl_str(obj, &["container-title-short", "journalAbbreviation"]) {
            p.journal_abbrev = collapse_ws(&ja);
        }
        if let Some(vol) = csl_str(obj, &["volume"]) {
            p.volume = vol;
        }
        if let Some(iss) = csl_str(obj, &["issue"]) {
            p.issue = iss;
        }
        if let Some(pg) = csl_str(obj, &["page", "pages"]) {
            p.pages = pg;
        }
        if let Some(doi) = csl_str(obj, &["DOI", "doi"]) {
            p.doi = normalize_doi(&doi);
        }
        if let Some(pmid) = csl_str(obj, &["PMID", "pmid"]) {
            p.pmid = digits_only(&pmid);
        }
        if let Some(pmcid) = csl_str(obj, &["PMCID", "pmcid"]) {
            p.pmcid = pmcid.to_ascii_uppercase();
        }
        if let Some(issn) = csl_str(obj, &["ISSN", "issn"]) {
            p.issn = issn;
        }
        if let Some(isbn) = csl_str(obj, &["ISBN", "isbn"]) {
            p.isbn = isbn;
        }
        if let Some(pub_name) = csl_str(obj, &["publisher"]) {
            p.publisher = pub_name;
        }
        if let Some(url) = csl_str(obj, &["URL", "url"]) {
            p.url = url;
        }
        if let Some(abs) = csl_str(obj, &["abstract"]) {
            p.abstract_text = collapse_ws(&abs);
        }
        if let Some(lang) = csl_str(obj, &["language"]) {
            p.language = lang.to_ascii_lowercase();
        }
        if let Some(kw) = csl_str(obj, &["keyword", "keywords"]) {
            for item in kw.split([',', ';', '，', '；']) {
                let t = collapse_ws(item);
                if !t.is_empty() {
                    p.tags.push(t);
                }
            }
        }
        if let Some(note) = csl_str(obj, &["note"]) {
            if p.arxiv_id.is_empty() {
                if let Some(ax) = scan_arxiv(&note) {
                    p.arxiv_id = ax;
                }
            }
            if p.cstr.is_empty() {
                if let Some(cstr) = scan_cstr(&note) {
                    p.cstr = cstr;
                }
            }
        }

        p.normalize();
        out.push(p);
    }

    Ok(out)
}

fn csl_str(obj: &serde_json::Map<String, Value>, keys: &[&str]) -> Option<String> {
    for k in keys {
        match obj.get(*k) {
            Some(Value::String(s)) if !s.trim().is_empty() => return Some(s.trim().to_string()),
            Some(Value::Number(n)) => return Some(n.to_string()),
            _ => {}
        }
    }
    None
}

fn extract_csl_date(issued: &Value, p: &mut Paper) {
    if let Some(parts) = issued
        .get("date-parts")
        .and_then(Value::as_array)
        .and_then(|outer| outer.first())
        .and_then(Value::as_array)
    {
        let nums: Vec<i32> = parts
            .iter()
            .filter_map(|v| {
                v.as_i64()
                    .map(|n| n as i32)
                    .or_else(|| v.as_str().and_then(|s| s.parse::<i32>().ok()))
            })
            .collect();
        if let Some(&year) = nums.first() {
            if (1500..=2200).contains(&year) {
                p.year = year;
                p.published_date = match nums.as_slice() {
                    [y, m, d, ..] => format!("{y:04}-{m:02}-{d:02}"),
                    [y, m] => format!("{y:04}-{m:02}"),
                    [y] => format!("{y:04}"),
                    _ => String::new(),
                };
            }
        }
    } else if let Some(raw) = issued
        .get("raw")
        .or_else(|| issued.get("literal"))
        .and_then(Value::as_str)
    {
        let (y, d) = parse_date_string(raw);
        if y > 0 {
            p.year = y;
        }
        if !d.is_empty() {
            p.published_date = d;
        }
    }
}

// ---------------------------------------------------------------------------
// 4. EndNote Tagged Format (`.enw`) Parser
// ---------------------------------------------------------------------------

/// Parses EndNote tagged export (`.enw`) entries.
pub fn parse_endnote(raw: &str) -> Vec<Paper> {
    let mut papers = Vec::new();
    let mut cur: Option<Paper> = None;

    let flush = |cur: &mut Option<Paper>, out: &mut Vec<Paper>| {
        if let Some(mut p) = cur.take() {
            if !p.title.trim().is_empty() || !p.doi.is_empty() {
                p.normalize();
                out.push(p);
            }
        }
    };

    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            flush(&mut cur, &mut papers);
            continue;
        }
        let b = trimmed.as_bytes();
        if b.len() >= 3 && b[0] == b'%' && b[2] == b' ' {
            let tag = b[1] as char;
            let val = trimmed[3..].trim();
            if tag == '0' {
                flush(&mut cur, &mut papers);
                cur = Some(Paper {
                    item_type: endnote_type_to_item_type(val),
                    source_kind: "bib_import".to_string(),
                    ..Paper::default()
                });
                continue;
            }
            let p = cur.get_or_insert_with(|| Paper {
                source_kind: "bib_import".to_string(),
                ..Paper::default()
            });
            match tag {
                'T' => p.title = collapse_ws(val),
                'A' => {
                    let c = Creator::parse_creator_string(val);
                    if !c.display_name().is_empty() {
                        p.creators.push(c);
                    }
                }
                'J' => p.journal = collapse_ws(val),
                'B' if p.journal.is_empty() => p.journal = collapse_ws(val),
                'D' => {
                    let (y, d) = parse_date_string(val);
                    if y > 0 {
                        p.year = y;
                    }
                    if !d.is_empty() {
                        p.published_date = d;
                    }
                }
                'V' => p.volume = val.to_string(),
                'N' => p.issue = val.to_string(),
                'P' => p.pages = val.to_string(),
                'R' => {
                    if let Some(cstr) = scan_cstr(val) {
                        p.cstr = cstr;
                    } else {
                        p.doi = normalize_doi(val);
                    }
                }
                '@' => {
                    let alnum = val.chars().filter(char::is_ascii_alphanumeric).count();
                    if alnum == 10 || alnum == 13 {
                        p.isbn = val.to_string();
                    } else {
                        p.issn = val.to_string();
                    }
                }
                'I' => p.publisher = collapse_ws(val),
                'U' => p.url = val.to_string(),
                'X' => p.abstract_text = collapse_ws(val),
                'K' => {
                    for kw in val.split(['\n', ',', ';', '，', '；']) {
                        let t = collapse_ws(kw);
                        if !t.is_empty() && !p.tags.iter().any(|e| e.eq_ignore_ascii_case(&t)) {
                            p.tags.push(t);
                        }
                    }
                }
                'M' => {
                    let d = digits_only(val);
                    if d.len() >= 6 && p.pmid.is_empty() {
                        p.pmid = d;
                    }
                }
                'G' => p.language = val.to_ascii_lowercase(),
                'F' => p.cite_key = val.to_string(),
                _ => {}
            }
        }
    }

    flush(&mut cur, &mut papers);
    papers
}

fn endnote_type_to_item_type(raw: &str) -> ItemType {
    match raw.trim().to_ascii_lowercase().as_str() {
        "journal article" => ItemType::JournalArticle,
        "conference paper" | "conference proceedings" => ItemType::ConferencePaper,
        "book" | "book section" | "edited book" => ItemType::Book,
        "thesis" => ItemType::Thesis,
        "patent" => ItemType::Patent,
        "report" | "standard" => ItemType::Report,
        "web page" | "electronic article" => ItemType::Webpage,
        "preprint" | "unpublished work" => ItemType::Preprint,
        _ => ItemType::JournalArticle,
    }
}

// ---------------------------------------------------------------------------
// 5. Identifier Line Parser (DOI / arXiv / PMID / PMCID / CSTR / URL)
// ---------------------------------------------------------------------------

fn strip_list_prefix(line: &str) -> &str {
    static PREFIX_RE: OnceLock<Regex> = OnceLock::new();
    let re = PREFIX_RE.get_or_init(|| {
        Regex::new(r"^(?:\[\d+\]\s*|\(\d+\)\s*|\d+[.)]\s+|\d+、\s*|[-*•]\s+)").unwrap()
    });
    if let Some(m) = re.find(line.trim()) {
        line.trim()[m.end()..].trim()
    } else {
        line.trim()
    }
}

fn is_identifier_line(line: &str) -> bool {
    let clean = strip_list_prefix(line);
    if clean.is_empty() {
        return false;
    }
    let lower = clean.to_ascii_lowercase();
    // Single-token or identifier-only line (reject full prose bibliography lines with many spaces)
    let word_count = clean.split_whitespace().count();
    if word_count > 3 {
        return false;
    }
    if lower.starts_with("http://") || lower.starts_with("https://") {
        return word_count == 1;
    }
    if lower.starts_with("doi:")
        || lower.starts_with("doi：")
        || lower.starts_with("10.")
        || lower.starts_with("arxiv:")
        || lower.starts_with("pmid:")
        || lower.starts_with("pmid：")
        || lower.starts_with("cstr:")
        || lower.starts_with("cstr：")
    {
        return true;
    }
    if scan_pmcid(clean).is_some() && word_count == 1 {
        return true;
    }
    // Bare modern arXiv ID (`2401.12345` or `2401.12345v2`)
    static BARE_ARXIV_RE: OnceLock<Regex> = OnceLock::new();
    let ax_re = BARE_ARXIV_RE.get_or_init(|| Regex::new(r"^\d{4}\.\d{4,5}(?:v\d+)?$").unwrap());
    if ax_re.is_match(clean) {
        return true;
    }
    // Bare CSTR (`32001.14.TB.2025.00412`)
    static BARE_CSTR_RE: OnceLock<Regex> = OnceLock::new();
    let cstr_re =
        BARE_CSTR_RE.get_or_init(|| Regex::new(r"^\d{5}\.\d{2}\.[A-Za-z0-9._/-]{4,}$").unwrap());
    cstr_re.is_match(clean)
}

/// Parses lines containing individual scholarly identifiers (DOI, arXiv, PMID, PMCID, CSTR, URL).
pub fn parse_identifier_lines(raw: &str) -> Vec<Paper> {
    let mut out = Vec::new();

    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        let item = strip_list_prefix(trimmed);
        if item.is_empty() {
            continue;
        }

        let mut p = Paper {
            source_kind: "bib_import".to_string(),
            ..Paper::default()
        };

        let lower = item.to_ascii_lowercase();
        if lower.starts_with("http://") || lower.starts_with("https://") {
            p.url = item.to_string();
        }
        if let Some(doi) = scan_doi(item) {
            p.doi = doi;
        }
        if let Some(ax) = scan_arxiv(item) {
            p.arxiv_id = ax;
            p.item_type = ItemType::Preprint;
        } else {
            static BARE_ARXIV_RE: OnceLock<Regex> = OnceLock::new();
            let ax_re =
                BARE_ARXIV_RE.get_or_init(|| Regex::new(r"^\d{4}\.\d{4,5}(?:v\d+)?$").unwrap());
            if ax_re.is_match(item) {
                p.arxiv_id = normalize_arxiv_id(item);
                p.item_type = ItemType::Preprint;
            }
        }
        if let Some(pm) = scan_pmid(item) {
            p.pmid = pm;
        }
        if let Some(pmc) = scan_pmcid(item) {
            p.pmcid = pmc;
        }
        if let Some(cstr) = scan_cstr(item) {
            p.cstr = cstr;
        } else {
            static BARE_CSTR_RE: OnceLock<Regex> = OnceLock::new();
            let cstr_re = BARE_CSTR_RE
                .get_or_init(|| Regex::new(r"^\d{5}\.\d{2}\.[A-Za-z0-9._/-]{4,}$").unwrap());
            if cstr_re.is_match(item) {
                p.cstr = normalize_cstr(item);
            }
        }

        // Guarantee non-empty placeholder title (zero-orphan)
        p.title = if !p.doi.is_empty() {
            format!("DOI {}", p.doi)
        } else if !p.arxiv_id.is_empty() {
            format!("arXiv:{}", p.arxiv_id)
        } else if !p.pmid.is_empty() {
            format!("PMID {}", p.pmid)
        } else if !p.pmcid.is_empty() {
            p.pmcid.clone()
        } else if !p.cstr.is_empty() {
            format!("CSTR:{}", p.cstr)
        } else {
            item.to_string()
        };

        p.normalize();
        out.push(p);
    }

    out
}

// ---------------------------------------------------------------------------
// 6. Plain-Text Reference List Parser (GB/T 7714 `[J]` + APA)
// ---------------------------------------------------------------------------

/// Parses a plain-text reference list supporting GB/T 7714 (`[J]`/`[M]`/`[C]`/`[D]`) and APA.
pub fn parse_reference_list(raw: &str) -> Vec<Paper> {
    let mut out = Vec::new();
    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        let cleaned = strip_list_prefix(trimmed);
        if cleaned.is_empty() {
            continue;
        }
        if let Some(p) = parse_gbt7714_line(cleaned)
            .or_else(|| parse_apa_line(cleaned))
            .or_else(|| parse_generic_ref_line(cleaned))
        {
            out.push(p);
        }
    }
    out
}

fn parse_gbt7714_line(line: &str) -> Option<Paper> {
    static GBT_MARKER_RE: OnceLock<Regex> = OnceLock::new();
    let marker_re =
        GBT_MARKER_RE.get_or_init(|| Regex::new(r"\[([A-Za-z]{1,2}(?:/[A-Za-z]{2})?)\]").unwrap());
    let m = marker_re.find(line)?;
    let cap = marker_re.captures(line)?;
    let code = cap[1].to_ascii_uppercase();

    let mut paper = Paper {
        item_type: match code.split('/').next().unwrap_or("") {
            "J" => ItemType::JournalArticle,
            "C" => ItemType::ConferencePaper,
            "M" => ItemType::Book,
            "D" => ItemType::Thesis,
            "P" => ItemType::Patent,
            "R" | "S" => ItemType::Report,
            "EB" => ItemType::Webpage,
            _ => ItemType::JournalArticle,
        },
        source_kind: "bib_import".to_string(),
        ..Paper::default()
    };

    // Extract any trailing DOI/CSTR/arXiv/PMID/URL from full line
    extract_trailing_identifiers(line, &mut paper);

    let before = line[..m.start()].trim();
    let after = line[m.end()..]
        .trim()
        .trim_start_matches(['.', '。', ' '])
        .trim();

    // Split `before` into authors and title at the period separating author list from title
    if let Some((auth_part, title_part)) = split_gbt_authors_and_title(before) {
        for raw_au in auth_part.split([',', '，', '、', ';', '；']) {
            let au = raw_au.trim().trim_end_matches('.');
            if au.is_empty() || au.eq_ignore_ascii_case("et al") || au == "等" {
                continue;
            }
            let c = Creator::parse_creator_string(au);
            if !c.display_name().is_empty() {
                paper.creators.push(c);
            }
        }
        paper.title = collapse_ws(title_part);
    } else {
        paper.title = collapse_ws(before);
    }

    // Parse venue segment after `[J].`: e.g. `环境科学学报, 2025, 42(3): 112-120.`
    let venue_clean = strip_trailing_identifier_clauses(after);
    static GBT_VENUE_RE: OnceLock<Regex> = OnceLock::new();
    let venue_re = GBT_VENUE_RE.get_or_init(|| {
        Regex::new(
            r"^(?P<journal>[^,，]+?)\s*[,，]\s*(?P<year>(?:19|20)\d{2})(?:\s*[,，]\s*(?P<vol>\d+)(?:\s*[\(（](?P<iss>[^)）]+)[\)）])?)?(?:\s*[:：]\s*(?P<pages>[A-Za-z]?\d+\s*[-–—~]\s*[A-Za-z]?\d+|\d+))?",
        )
        .unwrap()
    });
    if let Some(vcap) = venue_re.captures(&venue_clean) {
        paper.journal = collapse_ws(&vcap["journal"]);
        if let Ok(y) = vcap["year"].parse::<i32>() {
            paper.year = y;
        }
        if let Some(vol) = vcap.name("vol") {
            paper.volume = vol.as_str().trim().to_string();
        }
        if let Some(iss) = vcap.name("iss") {
            paper.issue = iss.as_str().trim().to_string();
        }
        if let Some(pg) = vcap.name("pages") {
            paper.pages = pg.as_str().replace(['–', '—', '~'], "-").replace(' ', "");
        }
    } else if !venue_clean.is_empty() {
        let (y, _) = parse_date_string(&venue_clean);
        if y > 0 {
            paper.year = y;
        }
        if let Some(j) = venue_clean.split([',', '，', '.']).next() {
            let cleaned = collapse_ws(j);
            if !cleaned.is_empty() {
                paper.journal = cleaned;
            }
        }
    }

    paper.normalize();
    Some(paper)
}

fn split_gbt_authors_and_title(before: &str) -> Option<(&str, &str)> {
    // Prefer splitting at `。` if present, else `. ` (skipping single-letter initials if possible)
    if let Some(idx) = before.find('。') {
        let left = before[..idx].trim();
        let right = before[idx + '。'.len_utf8()..].trim();
        if !left.is_empty() && !right.is_empty() {
            return Some((left, right));
        }
    }
    let bytes = before.as_bytes();
    for (idx, &b) in bytes.iter().enumerate() {
        if b == b'.' {
            let right = before[idx + 1..].trim();
            let left = before[..idx].trim();
            if left.is_empty() || right.is_empty() {
                continue;
            }
            // If next char starts a comma (like `A., B.`), skip
            if right.starts_with(',') {
                continue;
            }
            // If `left` ends with `et al` or `等`, definitely split here!
            if left.to_ascii_lowercase().ends_with("et al") || left.ends_with('等') {
                return Some((left, right));
            }
            // If right starts with uppercase single initial followed by `.`, skip
            let rchars: Vec<char> = right.chars().collect();
            if rchars.len() >= 2 && rchars[0].is_ascii_uppercase() && rchars[1] == '.' {
                continue;
            }
            return Some((left, right));
        }
    }
    None
}

fn parse_apa_line(line: &str) -> Option<Paper> {
    static APA_RE: OnceLock<Regex> = OnceLock::new();
    let re = APA_RE.get_or_init(|| {
        Regex::new(r"^(?P<authors>.+?)\s*\((?P<year>(?:19|20)\d{2})[a-z]?\)\.\s*(?P<rest>.+)$")
            .unwrap()
    });
    let cap = re.captures(line)?;

    let mut paper = Paper {
        source_kind: "bib_import".to_string(),
        ..Paper::default()
    };

    extract_trailing_identifiers(line, &mut paper);

    paper.creators = parse_apa_authors(&cap["authors"]);
    if let Ok(y) = cap["year"].parse::<i32>() {
        paper.year = y;
    }

    let rest_clean = strip_trailing_identifier_clauses(&cap["rest"]);
    // Split title from journal/volume/pages at first sentence boundary `. ` / `? ` / `! `
    if let Some((title_part, venue_part)) = split_first_sentence(&rest_clean) {
        paper.title = collapse_ws(title_part);
        parse_apa_venue(venue_part, &mut paper);
    } else {
        paper.title = collapse_ws(rest_clean.trim_end_matches('.'));
    }

    paper.normalize();
    Some(paper)
}

fn parse_apa_authors(raw: &str) -> Vec<Creator> {
    let mut out = Vec::new();
    // Normalize `, & ` / ` & ` / `, and ` into a clear delimiter
    let cleaned = raw
        .replace(", & ", " | ")
        .replace(" & ", " | ")
        .replace(", and ", " | ")
        .replace(" and ", " | ");

    // Also split after initials followed by comma: e.g. `Smith, A. B., Chen, W.`
    static INITIAL_SPLIT_RE: OnceLock<Regex> = OnceLock::new();
    let split_re = INITIAL_SPLIT_RE.get_or_init(|| Regex::new(r"\.,\s+").unwrap());
    let delimited = split_re.replace_all(&cleaned, ". | ");

    for chunk in delimited.split('|') {
        let t = chunk.trim().trim_end_matches(',').trim();
        if t.is_empty() || t == "..." || t.eq_ignore_ascii_case("et al.") {
            continue;
        }
        let c = Creator::parse_creator_string(t);
        if !c.display_name().is_empty() {
            out.push(c);
        }
    }
    out
}

fn split_first_sentence(s: &str) -> Option<(&str, &str)> {
    let bytes = s.as_bytes();
    for (i, &b) in bytes.iter().enumerate() {
        if matches!(b, b'.' | b'?' | b'!') && bytes.get(i + 1).is_some_and(u8::is_ascii_whitespace)
        {
            let left = s[..i].trim();
            let right = s[i + 1..].trim();
            if left.len() >= 4 && !right.is_empty() {
                return Some((left, right));
            }
        }
    }
    None
}

fn parse_apa_venue(venue: &str, paper: &mut Paper) {
    static APA_VENUE_RE: OnceLock<Regex> = OnceLock::new();
    let re = APA_VENUE_RE.get_or_init(|| {
        Regex::new(
            r"^(?P<journal>[^,]+?),\s*(?P<vol>\d+)(?:\((?P<iss>[^)]+)\))?(?:,\s*(?P<pages>[A-Za-z]?\d+\s*[-–—]\s*[A-Za-z]?\d+|\d+))?",
        )
        .unwrap()
    });
    let trimmed = venue.trim().trim_end_matches('.');
    if let Some(cap) = re.captures(trimmed) {
        paper.journal = collapse_ws(&cap["journal"]);
        paper.volume = cap["vol"].trim().to_string();
        if let Some(iss) = cap.name("iss") {
            paper.issue = iss.as_str().trim().to_string();
        }
        if let Some(pg) = cap.name("pages") {
            paper.pages = pg.as_str().replace(['–', '—'], "-").replace(' ', "");
        }
    } else if !trimmed.is_empty() {
        paper.journal = collapse_ws(trimmed);
    }
}

fn parse_generic_ref_line(line: &str) -> Option<Paper> {
    let mut paper = Paper {
        source_kind: "bib_import".to_string(),
        ..Paper::default()
    };
    extract_trailing_identifiers(line, &mut paper);
    let (y, _) = parse_date_string(line);
    if y > 0 {
        paper.year = y;
    }
    let title = collapse_ws(&strip_trailing_identifier_clauses(line));
    paper.title = if title.is_empty() {
        collapse_ws(line)
    } else {
        title
    };
    paper.normalize();
    Some(paper)
}

fn extract_trailing_identifiers(text: &str, paper: &mut Paper) {
    if paper.doi.is_empty() {
        if let Some(doi) = scan_doi(text) {
            paper.doi = doi;
        }
    }
    if paper.cstr.is_empty() {
        if let Some(cstr) = scan_cstr(text) {
            paper.cstr = cstr;
        }
    }
    if paper.arxiv_id.is_empty() {
        if let Some(ax) = scan_arxiv(text) {
            paper.arxiv_id = ax;
        }
    }
    if paper.pmid.is_empty() {
        if let Some(pm) = scan_pmid(text) {
            paper.pmid = pm;
        }
    }
    if paper.pmcid.is_empty() {
        if let Some(pmc) = scan_pmcid(text) {
            paper.pmcid = pmc;
        }
    }
}

fn strip_trailing_identifier_clauses(s: &str) -> String {
    static TRAIL_RE: OnceLock<Regex> = OnceLock::new();
    let re = TRAIL_RE.get_or_init(|| {
        Regex::new(r"(?i)\s*(?:https?://\S+|DOI\s*[:：]\s*\S+|CSTR\s*[:：]\s*\S+|PMID\s*[:：]\s*\S+|arXiv\s*[:：]\s*\S+).*$")
            .unwrap()
    });
    re.replace(s, "")
        .trim()
        .trim_end_matches('.')
        .trim()
        .to_string()
}

fn digits_only(raw: &str) -> String {
    raw.chars().filter(char::is_ascii_digit).collect()
}
