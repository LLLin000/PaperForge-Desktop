//! Bibliographic interchange exporters: BibTeX (`.bib`), RIS (`.ris`),
//! EndNote Refer (`.enw`), and CSL 1.0.2 JSON (`.json`).

use crate::csljson::{clean_cstr, to_csl_json};
use crate::CiteFmtError;
use paperforge_library::{normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper};
use std::fmt::Write as _;

/// Exports papers as clean UTF-8 BibTeX with normalized `--` page ranges,
/// `author = {Family, Given and ...}`, and full identifier fields (`doi`, `pmid`,
/// `eprint`, `cstr`, `issn`, `isbn`, `url`, `abstract`, `keywords`).
pub fn export_bibtex(papers: &[Paper]) -> String {
    if papers.is_empty() {
        return String::new();
    }

    let mut entries = Vec::with_capacity(papers.len());
    for (idx, paper) in papers.iter().enumerate() {
        let entry_type = match paper.item_type {
            ItemType::JournalArticle => "article",
            ItemType::ConferencePaper => "inproceedings",
            ItemType::Preprint => "misc",
            ItemType::Book => "book",
            ItemType::Thesis => "phdthesis",
            ItemType::Patent => "misc",
            ItemType::Webpage => "misc",
            ItemType::Report => "techreport",
        };

        let key = non_empty(&paper.cite_key)
            .or_else(|| non_empty(&paper.id))
            .unwrap_or_else(|| format!("ref{}", idx + 1));

        let mut fields: Vec<(&str, String)> = Vec::new();

        let authors = resolve_authors(paper);
        if !authors.is_empty() {
            let author_val = authors
                .iter()
                .map(Creator::inverted_name)
                .collect::<Vec<_>>()
                .join(" and ");
            fields.push(("author", escape_bibtex(&author_val)));
        }

        if let Some(title) = non_empty(&paper.title) {
            fields.push(("title", escape_bibtex(&title)));
        }

        if let Some(venue) = non_empty(&paper.journal) {
            let venue_key = match paper.item_type {
                ItemType::ConferencePaper => "booktitle",
                _ => "journal",
            };
            fields.push((venue_key, escape_bibtex(&venue)));
        }

        if let Some(publisher) = non_empty(&paper.publisher) {
            let pub_key = match paper.item_type {
                ItemType::Thesis => "school",
                ItemType::Report => "institution",
                _ => "publisher",
            };
            fields.push((pub_key, escape_bibtex(&publisher)));
        }

        if paper.year > 0 {
            fields.push(("year", paper.year.to_string()));
        }
        if let Some(vol) = non_empty(&paper.volume) {
            fields.push(("volume", escape_bibtex(&vol)));
        }
        if let Some(issue) = non_empty(&paper.issue) {
            fields.push(("number", escape_bibtex(&issue)));
        }
        if let Some(pages) = non_empty(&paper.pages) {
            fields.push(("pages", normalize_bibtex_pages(&pages)));
        }

        let doi = normalize_doi(&paper.doi);
        if !doi.is_empty() {
            fields.push(("doi", doi));
        }
        if let Some(pmid) = non_empty(&paper.pmid) {
            fields.push(("pmid", pmid));
        }
        if let Some(pmcid) = non_empty(&paper.pmcid) {
            fields.push(("pmcid", pmcid));
        }
        let arxiv = normalize_arxiv_id(&paper.arxiv_id);
        if !arxiv.is_empty() {
            fields.push(("eprint", arxiv));
            fields.push(("archiveprefix", "arXiv".to_string()));
        }
        let cstr = clean_cstr(&paper.cstr);
        if !cstr.is_empty() {
            fields.push(("cstr", cstr));
        }
        if let Some(issn) = non_empty(&paper.issn) {
            fields.push(("issn", issn));
        }
        if let Some(isbn) = non_empty(&paper.isbn) {
            fields.push(("isbn", isbn));
        }
        if let Some(url) = non_empty(&paper.url) {
            fields.push(("url", url));
        }
        if let Some(abs) = non_empty(&paper.abstract_text) {
            fields.push(("abstract", escape_bibtex(&abs)));
        }
        let tags: Vec<&str> = paper
            .tags
            .iter()
            .map(String::as_str)
            .map(str::trim)
            .filter(|t| !t.is_empty())
            .collect();
        if !tags.is_empty() {
            fields.push(("keywords", escape_bibtex(&tags.join(", "))));
        }

        let mut buf = format!("@{entry_type}{{{key},\n");
        for (k, v) in fields {
            let _ = writeln!(buf, "  {k} = {{{v}}},");
        }
        buf.push('}');
        entries.push(buf);
    }

    let mut out = entries.join("\n\n");
    out.push('\n');
    out
}

/// Exports papers in standard RIS format (`TY  - ...` through `ER  -`).
pub fn export_ris(papers: &[Paper]) -> String {
    if papers.is_empty() {
        return String::new();
    }

    let mut records = Vec::with_capacity(papers.len());
    for paper in papers {
        let ty = match paper.item_type {
            ItemType::JournalArticle => "JOUR",
            ItemType::ConferencePaper => "CONF",
            ItemType::Preprint => "UNPB",
            ItemType::Book => "BOOK",
            ItemType::Thesis => "THES",
            ItemType::Patent => "PAT",
            ItemType::Webpage => "ELEC",
            ItemType::Report => "RPRT",
        };

        let mut lines: Vec<String> = Vec::new();
        lines.push(format!("TY  - {ty}"));

        if let Some(id) = non_empty(&paper.cite_key).or_else(|| non_empty(&paper.id)) {
            lines.push(format!("ID  - {id}"));
        }
        if let Some(title) = non_empty(&paper.title) {
            lines.push(format!("TI  - {}", single_line(&title)));
        }

        let mut has_author = false;
        for creator in &paper.creators {
            let name = creator.inverted_name();
            if name.is_empty() {
                continue;
            }
            if creator.role.trim().eq_ignore_ascii_case("editor") {
                lines.push(format!("ED  - {name}"));
            } else {
                lines.push(format!("AU  - {name}"));
                has_author = true;
            }
        }
        if !has_author && !paper.first_author.trim().is_empty() {
            let parsed = Creator::parse_creator_string(&paper.first_author);
            let name = parsed.inverted_name();
            if !name.is_empty() {
                lines.push(format!("AU  - {name}"));
            }
        }

        if paper.year > 0 {
            lines.push(format!("PY  - {}", paper.year));
        }
        if let Some(date) = non_empty(&paper.published_date) {
            lines.push(format!("DA  - {date}"));
        }
        if let Some(journal) = non_empty(&paper.journal) {
            let tag = match paper.item_type {
                ItemType::ConferencePaper => "T2",
                _ => "JO",
            };
            lines.push(format!("{tag}  - {}", single_line(&journal)));
        }
        if let Some(abbrev) = non_empty(&paper.journal_abbrev) {
            lines.push(format!("J2  - {}", single_line(&abbrev)));
        }
        if let Some(vol) = non_empty(&paper.volume) {
            lines.push(format!("VL  - {vol}"));
        }
        if let Some(issue) = non_empty(&paper.issue) {
            lines.push(format!("IS  - {issue}"));
        }
        if let Some(pages) = non_empty(&paper.pages) {
            let (sp, ep) = split_pages(&pages);
            if !sp.is_empty() {
                lines.push(format!("SP  - {sp}"));
            }
            if let Some(end) = ep {
                lines.push(format!("EP  - {end}"));
            }
        }
        if let Some(publisher) = non_empty(&paper.publisher) {
            lines.push(format!("PB  - {}", single_line(&publisher)));
        }
        if let Some(sn) = non_empty(&paper.issn).or_else(|| non_empty(&paper.isbn)) {
            lines.push(format!("SN  - {sn}"));
        }
        let doi = normalize_doi(&paper.doi);
        if !doi.is_empty() {
            lines.push(format!("DO  - {doi}"));
        }
        if let Some(url) = non_empty(&paper.url) {
            lines.push(format!("UR  - {url}"));
        }
        if let Some(abs) = non_empty(&paper.abstract_text) {
            lines.push(format!("AB  - {}", single_line(&abs)));
        }
        for tag in &paper.tags {
            let trimmed = tag.trim();
            if !trimmed.is_empty() {
                lines.push(format!("KW  - {}", single_line(trimmed)));
            }
        }
        if let Some(lang) = non_empty(&paper.language) {
            lines.push(format!("LA  - {lang}"));
        }
        if let Some(pmid) = non_empty(&paper.pmid) {
            lines.push(format!("N1  - PMID: {pmid}"));
        }
        let arxiv = normalize_arxiv_id(&paper.arxiv_id);
        if !arxiv.is_empty() {
            lines.push(format!("N1  - arXiv: {arxiv}"));
        }
        let cstr = clean_cstr(&paper.cstr);
        if !cstr.is_empty() {
            lines.push(format!("N1  - CSTR: {cstr}"));
        }
        lines.push("ER  -".to_string());
        records.push(lines.join("\n"));
    }

    let mut out = records.join("\n\n");
    out.push('\n');
    out
}

/// Exports papers in EndNote Refer (`.enw`) format.
pub fn export_endnote(papers: &[Paper]) -> String {
    if papers.is_empty() {
        return String::new();
    }

    let mut records = Vec::with_capacity(papers.len());
    for paper in papers {
        let kind = match paper.item_type {
            ItemType::JournalArticle => "Journal Article",
            ItemType::ConferencePaper => "Conference Proceedings",
            ItemType::Preprint => "Manuscript",
            ItemType::Book => "Book",
            ItemType::Thesis => "Thesis",
            ItemType::Patent => "Patent",
            ItemType::Webpage => "Web Page",
            ItemType::Report => "Report",
        };

        let mut lines: Vec<String> = Vec::new();
        lines.push(format!("%0 {kind}"));

        if let Some(title) = non_empty(&paper.title) {
            lines.push(format!("%T {}", single_line(&title)));
        }
        for author in resolve_authors(paper) {
            let name = author.inverted_name();
            if !name.is_empty() {
                lines.push(format!("%A {name}"));
            }
        }
        if let Some(journal) = non_empty(&paper.journal) {
            lines.push(format!("%J {}", single_line(&journal)));
        }
        if paper.year > 0 {
            lines.push(format!("%D {}", paper.year));
        }
        if let Some(vol) = non_empty(&paper.volume) {
            lines.push(format!("%V {vol}"));
        }
        if let Some(issue) = non_empty(&paper.issue) {
            lines.push(format!("%N {issue}"));
        }
        if let Some(pages) = non_empty(&paper.pages) {
            lines.push(format!("%P {pages}"));
        }
        if let Some(publisher) = non_empty(&paper.publisher) {
            lines.push(format!("%I {}", single_line(&publisher)));
        }
        let doi = normalize_doi(&paper.doi);
        if !doi.is_empty() {
            lines.push(format!("%R {doi}"));
        }
        if let Some(sn) = non_empty(&paper.issn).or_else(|| non_empty(&paper.isbn)) {
            lines.push(format!("%@ {sn}"));
        }
        if let Some(abs) = non_empty(&paper.abstract_text) {
            lines.push(format!("%X {}", single_line(&abs)));
        }
        for tag in &paper.tags {
            let trimmed = tag.trim();
            if !trimmed.is_empty() {
                lines.push(format!("%K {}", single_line(trimmed)));
            }
        }
        if let Some(url) = non_empty(&paper.url) {
            lines.push(format!("%U {url}"));
        }
        if let Some(pmid) = non_empty(&paper.pmid) {
            lines.push(format!("%M {pmid}"));
        }
        if let Some(key) = non_empty(&paper.cite_key) {
            lines.push(format!("%F {key}"));
        }
        let cstr = clean_cstr(&paper.cstr);
        if !cstr.is_empty() {
            lines.push(format!("%Z CSTR: {cstr}"));
        }
        let arxiv = normalize_arxiv_id(&paper.arxiv_id);
        if !arxiv.is_empty() {
            lines.push(format!("%Z arXiv: {arxiv}"));
        }

        records.push(lines.join("\n"));
    }

    let mut out = records.join("\n\n");
    out.push('\n');
    out
}

/// Exports papers as pretty-printed CSL 1.0.2 JSON.
pub fn export_csl_json(papers: &[Paper]) -> Result<String, CiteFmtError> {
    to_csl_json(papers)
}

fn resolve_authors(paper: &Paper) -> Vec<Creator> {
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

fn normalize_bibtex_pages(raw: &str) -> String {
    let normalized = raw.replace(['–', '—'], "-");
    if let Some((left, right)) = split_on_dash_range(&normalized) {
        format!("{left}--{right}")
    } else {
        normalized.trim().to_string()
    }
}

fn split_pages(raw: &str) -> (String, Option<String>) {
    let normalized = raw.replace(['–', '—'], "-");
    if let Some((left, right)) = split_on_dash_range(&normalized) {
        (left.to_string(), Some(right.to_string()))
    } else {
        (raw.trim().to_string(), None)
    }
}

fn split_on_dash_range(s: &str) -> Option<(&str, &str)> {
    let trimmed = s.trim();
    if let Some(idx) = trimmed.find("--") {
        let left = trimmed[..idx].trim();
        let right = trimmed[idx + 2..].trim_start_matches('-').trim();
        if !left.is_empty() && !right.is_empty() {
            return Some((left, right));
        }
    }
    if let Some(idx) = trimmed.find('-') {
        let left = trimmed[..idx].trim();
        let right = trimmed[idx + 1..].trim();
        if !left.is_empty() && !right.is_empty() {
            return Some((left, right));
        }
    }
    None
}

fn escape_bibtex(raw: &str) -> String {
    let collapsed = single_line(raw);
    let mut out = String::with_capacity(collapsed.len());
    let mut prev_backslash = false;
    for ch in collapsed.chars() {
        match ch {
            '%' if !prev_backslash => out.push_str(r"\%"),
            '{' if !prev_backslash => out.push_str(r"\{"),
            '}' if !prev_backslash => out.push_str(r"\}"),
            other => out.push(other),
        }
        prev_backslash = ch == '\\' && !prev_backslash;
    }
    out
}

fn single_line(raw: &str) -> String {
    raw.split_whitespace().collect::<Vec<_>>().join(" ")
}

fn non_empty(s: &str) -> Option<String> {
    let trimmed = s.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}
