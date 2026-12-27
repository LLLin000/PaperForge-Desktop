//! Pure-Rust HTML Clipper metadata extractor.
//!
//! Runs a 7-layer priority cascade over an HTML document and its `page_url`:
//! 1. Highwire Press / Google Scholar `<meta name="citation_*">`.
//! 2. Schema.org JSON-LD `<script type="application/ld+json">` (object, array, `@graph`).
//! 3. PRISM `<meta name="prism.*">`.
//! 4. Dublin Core `<meta name="DC.*">` / `dcterms.*`.
//! 5. COinS `<span class="Z3988" title="...">` OpenURL query parameters.
//! 6. OpenGraph (`og:title`, `og:description`), `<title>`, and PDF `<link>`/`<a>` discovery
//!    with relative URL resolution against `page_url`.
//! 7. Native site boosters for arXiv, PubMed, and CNKI / Wanfang (`div.wx-tit`,
//!    `#ChDivSummary`, `h3.author`, `language = "zh"`, CSTR extraction).

use crate::pdfmeta::{
    collapse_ws, normalize_cstr, parse_date_string, scan_arxiv, scan_cstr, scan_doi, scan_pmid,
    strip_xml_tags, xml_unescape,
};
use paperforge_library::{
    contains_cjk, normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper,
};
use regex::Regex;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;
use std::sync::OnceLock;

/// Structured output returned by [`extract_html_metadata`].
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct HtmlExtractResult {
    pub paper: Paper,
    pub pdf_urls: Vec<String>,
    pub sources: Vec<String>,
    pub confidence: f64,
}

/// Extracts bibliographic metadata and PDF links from a web page HTML snapshot.
pub fn extract_html_metadata(page_url: &str, html: &str) -> HtmlExtractResult {
    let mut paper = Paper {
        url: page_url.trim().to_string(),
        source_kind: "clipper".to_string(),
        ..Paper::default()
    };
    let mut pdf_urls: Vec<String> = Vec::new();
    let mut sources: Vec<String> = Vec::new();

    let metas = collect_meta_tags(html);

    // 1. Highwire Press / Google Scholar (`citation_*`)
    if apply_highwire(&metas, page_url, &mut paper, &mut pdf_urls) {
        push_unique(&mut sources, "highwire");
    }

    // 2. Schema.org JSON-LD (`<script type="application/ld+json">`)
    if apply_json_ld(html, page_url, &mut paper, &mut pdf_urls) {
        push_unique(&mut sources, "json_ld");
    }

    // 3. PRISM (`prism.*`)
    if apply_prism(&metas, &mut paper) {
        push_unique(&mut sources, "prism");
    }

    // 4. Dublin Core (`DC.*` / `dcterms.*`)
    if apply_dublin_core(&metas, &mut paper) {
        push_unique(&mut sources, "dublin_core");
    }

    // 5. COinS (`<span class="Z3988" title="...">`)
    if apply_coins(html, &mut paper) {
        push_unique(&mut sources, "coins");
    }

    // 6. OpenGraph, `<title>`, and PDF link discovery
    if apply_opengraph_and_links(html, &metas, page_url, &mut paper, &mut pdf_urls) {
        push_unique(&mut sources, "opengraph");
    }
    if paper.title.trim().is_empty() {
        if let Some(title) = extract_html_title(html) {
            paper.title = title;
            push_unique(&mut sources, "html_title");
        }
    }

    // 7. Native site boosters (arXiv, PubMed, CNKI / Wanfang)
    apply_site_boosters(page_url, html, &mut paper, &mut pdf_urls, &mut sources);

    // Final normalization & fallback title guarantee
    if paper.title.trim().is_empty() && !page_url.trim().is_empty() {
        paper.title = page_url.trim().to_string();
    }
    paper.normalize();

    let confidence = compute_confidence(&paper, &sources, &pdf_urls);

    HtmlExtractResult {
        paper,
        pdf_urls,
        sources,
        confidence,
    }
}

/// Unescapes standard HTML/XML named and numeric character references.
pub fn html_unescape(raw: &str) -> String {
    xml_unescape(raw)
}

/// Resolves a potentially relative URL (`href`) against a base `page_url`.
pub fn resolve_url(base: &str, href: &str) -> String {
    let h = href.trim();
    if h.is_empty() {
        return String::new();
    }
    let lower = h.to_ascii_lowercase();
    if lower.starts_with("http://") || lower.starts_with("https://") {
        return h.to_string();
    }
    let b = base.trim();
    if b.is_empty() {
        return h.to_string();
    }
    let Some(scheme_end) = b.find("://") else {
        return h.to_string();
    };
    let scheme = &b[..scheme_end];
    let after_scheme = &b[scheme_end + 3..];

    if h.starts_with("//") {
        return format!("{scheme}:{h}");
    }

    let authority_end = after_scheme
        .find(['/', '?', '#'])
        .unwrap_or(after_scheme.len());
    let origin = format!("{scheme}://{}", &after_scheme[..authority_end]);

    if h.starts_with('/') {
        return format!("{origin}{h}");
    }

    // Relative path against base directory
    let base_path_raw = &after_scheme[authority_end..];
    let base_path = base_path_raw.split(['?', '#']).next().unwrap_or("/");
    let base_dir = match base_path.rfind('/') {
        Some(idx) => &base_path[..=idx],
        None => "/",
    };

    let joined = format!("{base_dir}{h}");
    let normalized = normalize_url_path(&joined);
    format!("{origin}{normalized}")
}

fn normalize_url_path(path: &str) -> String {
    let (clean_path, suffix) = match path.find(['?', '#']) {
        Some(idx) => (&path[..idx], &path[idx..]),
        None => (path, ""),
    };
    let mut segs: Vec<&str> = Vec::new();
    for seg in clean_path.split('/') {
        match seg {
            "" | "." => {}
            ".." => {
                segs.pop();
            }
            other => segs.push(other),
        }
    }
    let trailing_slash = clean_path.ends_with('/') && !segs.is_empty();
    let mut out = format!("/{}", segs.join("/"));
    if trailing_slash {
        out.push('/');
    }
    out.push_str(suffix);
    out
}

// ---------------------------------------------------------------------------
// Layer 1: Highwire Press / Google Scholar (`citation_*`)
// ---------------------------------------------------------------------------

struct MetaTag {
    key: String,
    content: String,
}

fn collect_meta_tags(html: &str) -> Vec<MetaTag> {
    let mut tags = Vec::new();
    for attrs in iter_opening_tags(html, "meta") {
        let key = attrs
            .get("name")
            .or_else(|| attrs.get("property"))
            .map(|s| s.trim().to_ascii_lowercase())
            .unwrap_or_default();
        let content = attrs
            .get("content")
            .map(|s| html_unescape(s).trim().to_string())
            .unwrap_or_default();
        if !key.is_empty() && !content.is_empty() {
            tags.push(MetaTag { key, content });
        }
    }
    tags
}

fn apply_highwire(
    metas: &[MetaTag],
    page_url: &str,
    paper: &mut Paper,
    pdf_urls: &mut Vec<String>,
) -> bool {
    let mut matched = false;
    let mut first_page = String::new();
    let mut last_page = String::new();
    let mut authors: Vec<Creator> = Vec::new();

    for tag in metas {
        if !tag.key.starts_with("citation_") {
            continue;
        }
        matched = true;
        match tag.key.as_str() {
            "citation_title" => {
                if paper.title.is_empty() {
                    paper.title = collapse_ws(&tag.content);
                }
            }
            "citation_author" => {
                let c = Creator::parse_creator_string(&tag.content);
                if !c.display_name().is_empty() {
                    authors.push(c);
                }
            }
            "citation_author_orcid" => {
                if let Some(last) = authors.last_mut() {
                    if last.orcid.is_empty() {
                        last.orcid = clean_orcid(&tag.content);
                    }
                }
            }
            "citation_journal_title" => {
                if paper.journal.is_empty() {
                    paper.journal = collapse_ws(&tag.content);
                }
            }
            "citation_conference_title" => {
                if paper.journal.is_empty() {
                    paper.journal = collapse_ws(&tag.content);
                    paper.item_type = ItemType::ConferencePaper;
                }
            }
            "citation_book_title" => {
                if paper.journal.is_empty() {
                    paper.journal = collapse_ws(&tag.content);
                    paper.item_type = ItemType::Book;
                }
            }
            "citation_dissertation_institution" => {
                if paper.publisher.is_empty() {
                    paper.publisher = collapse_ws(&tag.content);
                }
                paper.item_type = ItemType::Thesis;
            }
            "citation_journal_abbrev" => {
                if paper.journal_abbrev.is_empty() {
                    paper.journal_abbrev = collapse_ws(&tag.content);
                }
            }
            "citation_volume" => {
                if paper.volume.is_empty() {
                    paper.volume = tag.content.clone();
                }
            }
            "citation_issue" => {
                if paper.issue.is_empty() {
                    paper.issue = tag.content.clone();
                }
            }
            "citation_firstpage" => {
                if first_page.is_empty() {
                    first_page = tag.content.clone();
                }
            }
            "citation_lastpage" => {
                if last_page.is_empty() {
                    last_page = tag.content.clone();
                }
            }
            "citation_doi" => {
                if paper.doi.is_empty() {
                    paper.doi = normalize_doi(&tag.content);
                }
            }
            "citation_pmid" => {
                if paper.pmid.is_empty() {
                    paper.pmid = digits_only(&tag.content);
                }
            }
            "citation_arxiv_id" => {
                if paper.arxiv_id.is_empty() {
                    paper.arxiv_id = normalize_arxiv_id(&tag.content);
                }
            }
            "citation_cstr" => {
                if paper.cstr.is_empty() {
                    paper.cstr = normalize_cstr(&tag.content);
                }
            }
            "citation_issn" => {
                if paper.issn.is_empty() {
                    paper.issn = tag.content.clone();
                }
            }
            "citation_isbn" => {
                if paper.isbn.is_empty() {
                    paper.isbn = tag.content.clone();
                }
            }
            "citation_publisher" => {
                if paper.publisher.is_empty() {
                    paper.publisher = collapse_ws(&tag.content);
                }
            }
            "citation_abstract" => {
                if paper.abstract_text.is_empty() {
                    paper.abstract_text = collapse_ws(&strip_xml_tags(&tag.content));
                }
            }
            "citation_pdf_url" => {
                let resolved = resolve_url(page_url, &tag.content);
                push_unique(pdf_urls, &resolved);
            }
            "citation_publication_date" | "citation_date" | "citation_online_date" => {
                let (year, date) = parse_date_string(&tag.content);
                if paper.year == 0 && year > 0 {
                    paper.year = year;
                }
                if paper.published_date.is_empty() && !date.is_empty() {
                    paper.published_date = date;
                }
            }
            "citation_keywords" => {
                push_keywords(&mut paper.tags, &tag.content);
            }
            "citation_language" if paper.language.is_empty() => {
                paper.language = normalize_lang(&tag.content);
            }
            _ => {}
        }
    }

    if paper.creators.is_empty() && !authors.is_empty() {
        paper.creators = authors;
    }
    if paper.pages.is_empty() {
        if !first_page.is_empty() && !last_page.is_empty() {
            paper.pages = format!("{first_page}-{last_page}");
        } else if !first_page.is_empty() {
            paper.pages = first_page;
        }
    }

    matched
}

// ---------------------------------------------------------------------------
// Layer 2: Schema.org JSON-LD (`<script type="application/ld+json">`)
// ---------------------------------------------------------------------------

fn apply_json_ld(
    html: &str,
    page_url: &str,
    paper: &mut Paper,
    pdf_urls: &mut Vec<String>,
) -> bool {
    let mut matched = false;
    for script_body in iter_json_ld_scripts(html) {
        let trimmed = script_body.trim();
        if trimmed.is_empty() {
            continue;
        }
        let Ok(val) = serde_json::from_str::<Value>(trimmed) else {
            continue;
        };
        let mut nodes: Vec<&Value> = Vec::new();
        collect_json_ld_nodes(&val, &mut nodes);

        // Prefer scholarly article / book / thesis / preprint nodes over generic ones.
        nodes.sort_by_key(|n| std::cmp::Reverse(json_ld_type_priority(n)));

        for node in nodes {
            if json_ld_type_priority(node) == 0 {
                continue;
            }
            if extract_from_json_ld_node(node, page_url, paper, pdf_urls) {
                matched = true;
            }
        }
    }
    matched
}

fn collect_json_ld_nodes<'a>(val: &'a Value, out: &mut Vec<&'a Value>) {
    match val {
        Value::Array(arr) => {
            for item in arr {
                collect_json_ld_nodes(item, out);
            }
        }
        Value::Object(map) => {
            if let Some(graph) = map.get("@graph") {
                collect_json_ld_nodes(graph, out);
            }
            if map.contains_key("@type") {
                out.push(val);
            }
        }
        _ => {}
    }
}

fn json_ld_types(node: &Value) -> Vec<String> {
    match node.get("@type") {
        Some(Value::String(s)) => vec![s.trim().to_ascii_lowercase()],
        Some(Value::Array(arr)) => arr
            .iter()
            .filter_map(Value::as_str)
            .map(|s| s.trim().to_ascii_lowercase())
            .collect(),
        _ => Vec::new(),
    }
}

fn json_ld_type_priority(node: &Value) -> u8 {
    let mut best = 0u8;
    for t in json_ld_types(node) {
        let short = t.rsplit(['/', ':']).next().unwrap_or(&t);
        let p = match short {
            "scholarlyarticle" | "medicalscholarlyarticle" | "preprint" => 5,
            "thesis" | "book" | "chapter" | "report" | "techarticle" => 4,
            "article" | "newsarticle" => 3,
            "creativework" => 1,
            _ => 0,
        };
        if p > best {
            best = p;
        }
    }
    best
}

fn extract_from_json_ld_node(
    node: &Value,
    page_url: &str,
    paper: &mut Paper,
    pdf_urls: &mut Vec<String>,
) -> bool {
    let mut extracted = false;

    for t in json_ld_types(node) {
        let short = t.rsplit(['/', ':']).next().unwrap_or(&t);
        match short {
            "book" | "chapter" => paper.item_type = ItemType::Book,
            "thesis" => paper.item_type = ItemType::Thesis,
            "preprint" => paper.item_type = ItemType::Preprint,
            "report" => paper.item_type = ItemType::Report,
            _ => {}
        }
    }

    if paper.title.is_empty() {
        for key in ["headline", "name"] {
            if let Some(s) = json_string_value(node.get(key)) {
                paper.title = collapse_ws(&html_unescape(&s));
                extracted = true;
                break;
            }
        }
    }

    if paper.creators.is_empty() {
        if let Some(auth_val) = node.get("author").or_else(|| node.get("creator")) {
            let parsed = parse_json_ld_authors(auth_val);
            if !parsed.is_empty() {
                paper.creators = parsed;
                extracted = true;
            }
        }
    }

    if paper.abstract_text.is_empty() {
        for key in ["abstract", "description"] {
            if let Some(s) = json_string_value(node.get(key)) {
                let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&s)));
                if !cleaned.is_empty() {
                    paper.abstract_text = cleaned;
                    extracted = true;
                    break;
                }
            }
        }
    }

    if paper.year == 0 || paper.published_date.is_empty() {
        for key in ["datePublished", "dateCreated", "copyrightYear"] {
            if let Some(v) = node.get(key) {
                let raw = match v {
                    Value::String(s) => s.clone(),
                    Value::Number(n) => n.to_string(),
                    _ => String::new(),
                };
                if !raw.is_empty() {
                    let (year, date) = parse_date_string(&raw);
                    if paper.year == 0 && year > 0 {
                        paper.year = year;
                        extracted = true;
                    }
                    if paper.published_date.is_empty() && !date.is_empty() {
                        paper.published_date = date;
                        extracted = true;
                    }
                }
            }
        }
    }

    if let Some(is_part_of) = node.get("isPartOf") {
        extract_json_ld_part_of(is_part_of, paper, &mut extracted);
    }

    if paper.pages.is_empty() {
        if let Some(pag) = json_string_value(node.get("pagination")) {
            paper.pages = pag;
            extracted = true;
        } else {
            let ps = json_string_value(node.get("pageStart")).unwrap_or_default();
            let pe = json_string_value(node.get("pageEnd")).unwrap_or_default();
            if !ps.is_empty() && !pe.is_empty() {
                paper.pages = format!("{ps}-{pe}");
                extracted = true;
            } else if !ps.is_empty() {
                paper.pages = ps;
                extracted = true;
            }
        }
    }

    if paper.publisher.is_empty() {
        if let Some(pub_val) = node.get("publisher") {
            if let Some(name) = json_entity_name(pub_val) {
                paper.publisher = name;
                extracted = true;
            }
        }
    }

    for id_key in ["sameAs", "identifier", "@id"] {
        if let Some(v) = node.get(id_key) {
            extract_json_ld_identifiers(v, paper, &mut extracted);
        }
    }

    if let Some(kw) = node.get("keywords") {
        match kw {
            Value::String(s) => {
                push_keywords(&mut paper.tags, s);
                extracted = true;
            }
            Value::Array(arr) => {
                for item in arr {
                    if let Some(s) = item.as_str() {
                        push_keywords(&mut paper.tags, s);
                        extracted = true;
                    }
                }
            }
            _ => {}
        }
    }

    if paper.language.is_empty() {
        if let Some(lang) = json_string_value(node.get("inLanguage")) {
            paper.language = normalize_lang(&lang);
            extracted = true;
        }
    }

    for enc_key in ["encoding", "associatedMedia"] {
        if let Some(enc) = node.get(enc_key) {
            extract_json_ld_pdf_links(enc, page_url, pdf_urls);
        }
    }

    extracted
}

fn extract_json_ld_part_of(val: &Value, paper: &mut Paper, extracted: &mut bool) {
    match val {
        Value::Array(arr) => {
            for item in arr {
                extract_json_ld_part_of(item, paper, extracted);
            }
        }
        Value::Object(map) => {
            if paper.issue.is_empty() {
                if let Some(iss) = json_string_value(map.get("issueNumber")) {
                    paper.issue = iss;
                    *extracted = true;
                }
            }
            if paper.volume.is_empty() {
                if let Some(vol) = json_string_value(map.get("volumeNumber")) {
                    paper.volume = vol;
                    *extracted = true;
                }
            }
            if paper.issn.is_empty() {
                if let Some(issn) = json_string_value(map.get("issn")) {
                    paper.issn = issn;
                    *extracted = true;
                }
            }
            let types = json_ld_types(val);
            let is_periodical = types
                .iter()
                .any(|t| t.contains("periodical") || t.contains("journal") || t.contains("book"))
                || (!map.contains_key("issueNumber") && !map.contains_key("volumeNumber"));
            if paper.journal.is_empty() && is_periodical {
                if let Some(name) = json_string_value(map.get("name")) {
                    paper.journal = collapse_ws(&html_unescape(&name));
                    *extracted = true;
                }
            }
            if let Some(nested) = map.get("isPartOf") {
                extract_json_ld_part_of(nested, paper, extracted);
            }
        }
        _ => {}
    }
}

fn parse_json_ld_authors(val: &Value) -> Vec<Creator> {
    let mut out = Vec::new();
    match val {
        Value::String(s) => {
            let c = Creator::parse_creator_string(s);
            if !c.display_name().is_empty() {
                out.push(c);
            }
        }
        Value::Array(arr) => {
            for item in arr {
                out.extend(parse_json_ld_authors(item));
            }
        }
        Value::Object(map) => {
            let family = json_string_value(map.get("familyName")).unwrap_or_default();
            let given = json_string_value(map.get("givenName")).unwrap_or_default();
            let name = json_string_value(map.get("name")).unwrap_or_default();
            let orcid = json_string_value(map.get("sameAs"))
                .or_else(|| json_string_value(map.get("@id")))
                .filter(|s| s.to_ascii_lowercase().contains("orcid.org"))
                .map(|s| clean_orcid(&s))
                .unwrap_or_default();

            let mut creator = if !family.is_empty() || !given.is_empty() {
                Creator {
                    role: "author".to_string(),
                    family: html_unescape(&family),
                    given: html_unescape(&given),
                    literal: String::new(),
                    orcid,
                }
            } else if !name.is_empty() {
                let mut c = Creator::parse_creator_string(&html_unescape(&name));
                c.orcid = orcid;
                c
            } else {
                Creator::default()
            };
            if !creator.display_name().is_empty() {
                if creator.role.is_empty() {
                    creator.role = "author".to_string();
                }
                out.push(creator);
            }
        }
        _ => {}
    }
    out
}

fn extract_json_ld_identifiers(val: &Value, paper: &mut Paper, extracted: &mut bool) {
    match val {
        Value::String(s) => apply_identifier_string(s, paper, extracted),
        Value::Array(arr) => {
            for item in arr {
                extract_json_ld_identifiers(item, paper, extracted);
            }
        }
        Value::Object(map) => {
            let prop_id = json_string_value(map.get("propertyID"))
                .unwrap_or_default()
                .to_ascii_lowercase();
            let value = json_string_value(map.get("value")).unwrap_or_default();
            if !value.is_empty() {
                match prop_id.as_str() {
                    "doi" if paper.doi.is_empty() => {
                        paper.doi = normalize_doi(&value);
                        *extracted = true;
                    }
                    "pmid" | "pubmed" if paper.pmid.is_empty() => {
                        paper.pmid = digits_only(&value);
                        *extracted = true;
                    }
                    "arxiv" if paper.arxiv_id.is_empty() => {
                        paper.arxiv_id = normalize_arxiv_id(&value);
                        *extracted = true;
                    }
                    "cstr" if paper.cstr.is_empty() => {
                        paper.cstr = normalize_cstr(&value);
                        *extracted = true;
                    }
                    "issn" if paper.issn.is_empty() => {
                        paper.issn = value;
                        *extracted = true;
                    }
                    "isbn" if paper.isbn.is_empty() => {
                        paper.isbn = value;
                        *extracted = true;
                    }
                    _ => apply_identifier_string(&value, paper, extracted),
                }
            }
        }
        _ => {}
    }
}

fn extract_json_ld_pdf_links(val: &Value, page_url: &str, pdf_urls: &mut Vec<String>) {
    match val {
        Value::Array(arr) => {
            for item in arr {
                extract_json_ld_pdf_links(item, page_url, pdf_urls);
            }
        }
        Value::Object(map) => {
            let fmt = json_string_value(map.get("encodingFormat"))
                .or_else(|| json_string_value(map.get("fileFormat")))
                .unwrap_or_default()
                .to_ascii_lowercase();
            let url = json_string_value(map.get("contentUrl"))
                .or_else(|| json_string_value(map.get("url")))
                .unwrap_or_default();
            if !url.is_empty()
                && (fmt.contains("pdf") || url.to_ascii_lowercase().ends_with(".pdf"))
            {
                let resolved = resolve_url(page_url, &url);
                push_unique(pdf_urls, &resolved);
            }
        }
        _ => {}
    }
}

fn json_string_value(v: Option<&Value>) -> Option<String> {
    match v {
        Some(Value::String(s)) => {
            let t = s.trim();
            if t.is_empty() {
                None
            } else {
                Some(t.to_string())
            }
        }
        Some(Value::Number(n)) => Some(n.to_string()),
        Some(Value::Array(arr)) => arr.iter().find_map(|item| json_string_value(Some(item))),
        _ => None,
    }
}

fn json_entity_name(v: &Value) -> Option<String> {
    match v {
        Value::String(s) if !s.trim().is_empty() => Some(collapse_ws(&html_unescape(s))),
        Value::Object(map) => {
            json_string_value(map.get("name")).map(|s| collapse_ws(&html_unescape(&s)))
        }
        Value::Array(arr) => arr.iter().find_map(json_entity_name),
        _ => None,
    }
}

// ---------------------------------------------------------------------------
// Layer 3: PRISM (`prism.*`)
// ---------------------------------------------------------------------------

fn apply_prism(metas: &[MetaTag], paper: &mut Paper) -> bool {
    let mut matched = false;
    let mut sp = String::new();
    let mut ep = String::new();

    for tag in metas {
        if !tag.key.starts_with("prism.") {
            continue;
        }
        matched = true;
        match tag.key.as_str() {
            "prism.title" if paper.title.is_empty() => {
                paper.title = collapse_ws(&tag.content);
            }
            "prism.publicationname" if paper.journal.is_empty() => {
                paper.journal = collapse_ws(&tag.content);
            }
            "prism.volume" if paper.volume.is_empty() => {
                paper.volume = tag.content.clone();
            }
            "prism.number" if paper.issue.is_empty() => {
                paper.issue = tag.content.clone();
            }
            "prism.startingpage" if sp.is_empty() => {
                sp = tag.content.clone();
            }
            "prism.endingpage" if ep.is_empty() => {
                ep = tag.content.clone();
            }
            "prism.doi" if paper.doi.is_empty() => {
                paper.doi = normalize_doi(&tag.content);
            }
            "prism.issn" | "prism.eissn" if paper.issn.is_empty() => {
                paper.issn = tag.content.clone();
            }
            "prism.isbn" if paper.isbn.is_empty() => {
                paper.isbn = tag.content.clone();
            }
            "prism.publicationdate" | "prism.coverdate" => {
                let (year, date) = parse_date_string(&tag.content);
                if paper.year == 0 && year > 0 {
                    paper.year = year;
                }
                if paper.published_date.is_empty() && !date.is_empty() {
                    paper.published_date = date;
                }
            }
            _ => {}
        }
    }

    if paper.pages.is_empty() {
        if !sp.is_empty() && !ep.is_empty() {
            paper.pages = format!("{sp}-{ep}");
        } else if !sp.is_empty() {
            paper.pages = sp;
        }
    }
    matched
}

// ---------------------------------------------------------------------------
// Layer 4: Dublin Core (`DC.*` / `dcterms.*`)
// ---------------------------------------------------------------------------

fn apply_dublin_core(metas: &[MetaTag], paper: &mut Paper) -> bool {
    let mut matched = false;
    let mut authors: Vec<Creator> = Vec::new();

    for tag in metas {
        if !tag.key.starts_with("dc.") && !tag.key.starts_with("dcterms.") {
            continue;
        }
        matched = true;
        match tag.key.as_str() {
            "dc.title" | "dcterms.title" if paper.title.is_empty() => {
                paper.title = collapse_ws(&tag.content);
            }
            "dc.creator" | "dcterms.creator" | "dc.contributor" => {
                let c = Creator::parse_creator_string(&tag.content);
                if !c.display_name().is_empty() {
                    authors.push(c);
                }
            }
            "dc.description" | "dcterms.abstract" | "dcterms.description"
                if paper.abstract_text.is_empty() =>
            {
                paper.abstract_text = collapse_ws(&strip_xml_tags(&tag.content));
            }
            "dc.identifier" | "dcterms.identifier" => {
                let mut dummy = false;
                apply_identifier_string(&tag.content, paper, &mut dummy);
            }
            "dc.date" | "dc.date.issued" | "dcterms.issued" => {
                let (year, date) = parse_date_string(&tag.content);
                if paper.year == 0 && year > 0 {
                    paper.year = year;
                }
                if paper.published_date.is_empty() && !date.is_empty() {
                    paper.published_date = date;
                }
            }
            "dc.publisher" | "dcterms.publisher" if paper.publisher.is_empty() => {
                paper.publisher = collapse_ws(&tag.content);
            }
            "dc.source" | "dcterms.ispartof" if paper.journal.is_empty() => {
                paper.journal = collapse_ws(&tag.content);
            }
            "dc.subject" | "dcterms.subject" => {
                push_keywords(&mut paper.tags, &tag.content);
            }
            "dc.language" | "dcterms.language" if paper.language.is_empty() => {
                paper.language = normalize_lang(&tag.content);
            }
            _ => {}
        }
    }

    if paper.creators.is_empty() && !authors.is_empty() {
        paper.creators = authors;
    }
    matched
}

// ---------------------------------------------------------------------------
// Layer 5: COinS (`<span class="Z3988" title="...">`)
// ---------------------------------------------------------------------------

fn apply_coins(html: &str, paper: &mut Paper) -> bool {
    let mut matched = false;
    for attrs in iter_opening_tags(html, "span") {
        let Some(class_val) = attrs.get("class") else {
            continue;
        };
        if !class_val
            .split_whitespace()
            .any(|cls| cls.eq_ignore_ascii_case("z3988"))
        {
            continue;
        }
        let Some(title_raw) = attrs.get("title") else {
            continue;
        };
        let query = html_unescape(title_raw);
        let params = parse_query_params(&query);
        if params.is_empty() {
            continue;
        }
        matched = true;

        let mut sp = String::new();
        let mut ep = String::new();
        let mut aulast = String::new();
        let mut aufirst = String::new();
        let mut au_list: Vec<Creator> = Vec::new();

        for (k, v) in params {
            let val = collapse_ws(&v);
            if val.is_empty() {
                continue;
            }
            match k.as_str() {
                "rft.atitle" | "rft.btitle" | "rft.title" if paper.title.is_empty() => {
                    paper.title = val;
                }
                "rft.jtitle" if paper.journal.is_empty() => {
                    paper.journal = val;
                }
                "rft.stitle" => {
                    if paper.journal_abbrev.is_empty() {
                        paper.journal_abbrev = val.clone();
                    }
                    if paper.journal.is_empty() {
                        paper.journal = val;
                    }
                }
                "rft.au" => {
                    let c = Creator::parse_creator_string(&val);
                    if !c.display_name().is_empty() {
                        au_list.push(c);
                    }
                }
                "rft.aulast" => aulast = val,
                "rft.aufirst" | "rft.auinit" => {
                    if aufirst.is_empty() {
                        aufirst = val;
                    }
                }
                "rft.date" => {
                    let (year, date) = parse_date_string(&val);
                    if paper.year == 0 && year > 0 {
                        paper.year = year;
                    }
                    if paper.published_date.is_empty() && !date.is_empty() {
                        paper.published_date = date;
                    }
                }
                "rft.volume" if paper.volume.is_empty() => paper.volume = val,
                "rft.issue" if paper.issue.is_empty() => paper.issue = val,
                "rft.spage" if sp.is_empty() => sp = val,
                "rft.epage" if ep.is_empty() => ep = val,
                "rft.pages" if paper.pages.is_empty() => paper.pages = val,
                "rft.issn" | "rft.eissn" if paper.issn.is_empty() => paper.issn = val,
                "rft.isbn" if paper.isbn.is_empty() => paper.isbn = val,
                "rft.pub" if paper.publisher.is_empty() => paper.publisher = val,
                "rft.genre" => match val.to_ascii_lowercase().as_str() {
                    "book" | "bookitem" => paper.item_type = ItemType::Book,
                    "proceeding" | "conference" => paper.item_type = ItemType::ConferencePaper,
                    "dissertation" => paper.item_type = ItemType::Thesis,
                    "preprint" => paper.item_type = ItemType::Preprint,
                    _ => {}
                },
                "rft_id" => {
                    let mut dummy = false;
                    let cleaned = val
                        .strip_prefix("info:doi/")
                        .or_else(|| val.strip_prefix("INFO:DOI/"))
                        .map(|d| format!("doi:{d}"))
                        .or_else(|| {
                            val.strip_prefix("info:pmid/")
                                .or_else(|| val.strip_prefix("INFO:PMID/"))
                                .map(|p| format!("pmid:{p}"))
                        })
                        .or_else(|| {
                            val.strip_prefix("info:arxiv/")
                                .or_else(|| val.strip_prefix("INFO:ARXIV/"))
                                .map(|a| format!("arXiv:{a}"))
                        })
                        .unwrap_or(val);
                    apply_identifier_string(&cleaned, paper, &mut dummy);
                }
                _ => {}
            }
        }

        if paper.creators.is_empty() {
            if !au_list.is_empty() {
                paper.creators = au_list;
            } else if !aulast.is_empty() {
                paper.creators.push(Creator {
                    role: "author".to_string(),
                    family: aulast,
                    given: aufirst,
                    ..Creator::default()
                });
            }
        }

        if paper.pages.is_empty() {
            if !sp.is_empty() && !ep.is_empty() {
                paper.pages = format!("{sp}-{ep}");
            } else if !sp.is_empty() {
                paper.pages = sp;
            }
        }
    }
    matched
}

fn parse_query_params(query: &str) -> Vec<(String, String)> {
    let mut out = Vec::new();
    for pair in query.split('&') {
        if pair.is_empty() {
            continue;
        }
        let (k, v) = match pair.split_once('=') {
            Some((k, v)) => (k, v),
            None => (pair, ""),
        };
        let key = percent_decode(k).trim().to_ascii_lowercase();
        let val = percent_decode(v);
        if !key.is_empty() {
            out.push((key, val));
        }
    }
    out
}

fn percent_decode(s: &str) -> String {
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0usize;
    while i < bytes.len() {
        match bytes[i] {
            b'+' => {
                out.push(b' ');
                i += 1;
            }
            b'%' if i + 2 < bytes.len() => {
                if let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2])) {
                    out.push((hi << 4) | lo);
                    i += 3;
                    continue;
                }
                out.push(b'%');
                i += 1;
            }
            b => {
                out.push(b);
                i += 1;
            }
        }
    }
    String::from_utf8_lossy(&out).into_owned()
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

// ---------------------------------------------------------------------------
// Layer 6: OpenGraph, `<title>`, and PDF Link Discovery
// ---------------------------------------------------------------------------

fn apply_opengraph_and_links(
    html: &str,
    metas: &[MetaTag],
    page_url: &str,
    paper: &mut Paper,
    pdf_urls: &mut Vec<String>,
) -> bool {
    let mut matched = false;
    for tag in metas {
        match tag.key.as_str() {
            "og:title" if paper.title.is_empty() => {
                paper.title = clean_html_title(&tag.content);
                matched = true;
            }
            "og:description" | "description" if paper.abstract_text.is_empty() => {
                let cleaned = collapse_ws(&strip_xml_tags(&tag.content));
                if !cleaned.is_empty() {
                    paper.abstract_text = cleaned;
                    matched = true;
                }
            }
            "article:published_time" => {
                let (year, date) = parse_date_string(&tag.content);
                if paper.year == 0 && year > 0 {
                    paper.year = year;
                    matched = true;
                }
                if paper.published_date.is_empty() && !date.is_empty() {
                    paper.published_date = date;
                    matched = true;
                }
            }
            "article:tag" => {
                push_keywords(&mut paper.tags, &tag.content);
            }
            _ => {}
        }
    }

    // `<link type="application/pdf" href="...">`
    for attrs in iter_opening_tags(html, "link") {
        let is_pdf_type = attrs
            .get("type")
            .is_some_and(|t| t.to_ascii_lowercase().contains("application/pdf"));
        if is_pdf_type {
            if let Some(href) = attrs.get("href") {
                let resolved = resolve_url(page_url, &html_unescape(href));
                push_unique(pdf_urls, &resolved);
            }
        }
    }

    // `<a href="...pdf">` discovery (capped to keep noise bounded)
    for attrs in iter_opening_tags(html, "a") {
        if pdf_urls.len() >= 10 {
            break;
        }
        let Some(href_raw) = attrs.get("href") else {
            continue;
        };
        let href = html_unescape(href_raw);
        let lower = href.to_ascii_lowercase();
        let path_part = lower.split(['?', '#']).next().unwrap_or("");
        if path_part.ends_with(".pdf")
            || lower.contains("/pdf/")
            || lower.contains("downloadpdf")
            || attrs
                .get("type")
                .is_some_and(|t| t.to_ascii_lowercase().contains("application/pdf"))
        {
            let resolved = resolve_url(page_url, &href);
            push_unique(pdf_urls, &resolved);
        }
    }

    matched
}

fn extract_html_title(html: &str) -> Option<String> {
    static TITLE_RE: OnceLock<Regex> = OnceLock::new();
    let re = TITLE_RE.get_or_init(|| Regex::new(r"(?is)<title\b[^>]*>(.*?)</title>").unwrap());
    let cap = re.captures(html)?;
    let cleaned = clean_html_title(&html_unescape(&strip_xml_tags(&cap[1])));
    if cleaned.is_empty() {
        None
    } else {
        Some(cleaned)
    }
}

fn clean_html_title(raw: &str) -> String {
    let mut s = collapse_ws(raw);
    for suffix in [
        " - PubMed",
        " - PMC",
        " | Nature",
        " | Science",
        " - ScienceDirect",
        " - SpringerLink",
        " - IEEE Xplore",
        " - 中国知网",
        " - CNKI",
        " - 万方数据",
    ] {
        if s.len() > suffix.len() + 4 && s.ends_with(suffix) {
            s.truncate(s.len() - suffix.len());
            s = s.trim_end().to_string();
        }
    }
    s
}

// ---------------------------------------------------------------------------
// Layer 7: Native Site Boosters (arXiv, PubMed, CNKI / Wanfang)
// ---------------------------------------------------------------------------

fn apply_site_boosters(
    page_url: &str,
    html: &str,
    paper: &mut Paper,
    pdf_urls: &mut Vec<String>,
    sources: &mut Vec<String>,
) {
    let url_lower = page_url.to_ascii_lowercase();

    // 7a. arXiv booster
    if url_lower.contains("arxiv.org/") {
        static ARXIV_URL_RE: OnceLock<Regex> = OnceLock::new();
        let re = ARXIV_URL_RE.get_or_init(|| {
            Regex::new(
                r"(?i)arxiv\.org/(?:abs|pdf|html)/(\d{4}\.\d{4,5}(?:v\d+)?|[a-z-]+(?:\.[a-z]{2})?/\d{7}(?:v\d+)?)",
            )
            .unwrap()
        });
        if let Some(cap) = re.captures(page_url) {
            let ax = normalize_arxiv_id(&cap[1]);
            if !ax.is_empty() {
                if paper.arxiv_id.is_empty() {
                    paper.arxiv_id = ax.clone();
                }
                let pdf_url = format!("https://arxiv.org/pdf/{ax}.pdf");
                push_unique(pdf_urls, &pdf_url);
                if paper.journal.is_empty() {
                    paper.item_type = ItemType::Preprint;
                }
                push_unique(sources, "site_arxiv");
            }
        }
        if paper.title.is_empty() {
            if let Some(inner) = extract_element_by_class(html, "h1", "title") {
                let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&inner)));
                let stripped = cleaned
                    .strip_prefix("Title:")
                    .unwrap_or(&cleaned)
                    .trim()
                    .to_string();
                if !stripped.is_empty() {
                    paper.title = stripped;
                    push_unique(sources, "site_arxiv");
                }
            }
        }
        if paper.abstract_text.is_empty() {
            if let Some(inner) = extract_element_by_class(html, "blockquote", "abstract") {
                let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&inner)));
                let stripped = cleaned
                    .strip_prefix("Abstract:")
                    .unwrap_or(&cleaned)
                    .trim()
                    .to_string();
                if !stripped.is_empty() {
                    paper.abstract_text = stripped;
                    push_unique(sources, "site_arxiv");
                }
            }
        }
        if paper.creators.is_empty() {
            if let Some(inner) = extract_element_by_class(html, "div", "authors") {
                let names = extract_anchor_texts(&inner);
                for n in names {
                    let c = Creator::parse_creator_string(&n);
                    if !c.display_name().is_empty() {
                        paper.creators.push(c);
                    }
                }
                if !paper.creators.is_empty() {
                    push_unique(sources, "site_arxiv");
                }
            }
        }
    }

    // 7b. PubMed booster
    if url_lower.contains("pubmed.ncbi.nlm.nih.gov/") {
        static PM_URL_RE: OnceLock<Regex> = OnceLock::new();
        let re = PM_URL_RE
            .get_or_init(|| Regex::new(r"(?i)pubmed\.ncbi\.nlm\.nih\.gov/(\d{6,9})\b").unwrap());
        if let Some(cap) = re.captures(page_url) {
            if paper.pmid.is_empty() {
                paper.pmid = cap[1].to_string();
            }
            push_unique(sources, "site_pubmed");
        }
        if paper.title.is_empty() {
            if let Some(inner) = extract_element_by_class(html, "h1", "heading-title") {
                let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&inner)));
                if !cleaned.is_empty() {
                    paper.title = cleaned;
                    push_unique(sources, "site_pubmed");
                }
            }
        }
        if paper.abstract_text.is_empty() {
            if let Some(inner) = extract_element_by_class(html, "div", "abstract-content") {
                let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&inner)));
                if !cleaned.is_empty() {
                    paper.abstract_text = cleaned;
                    push_unique(sources, "site_pubmed");
                }
            }
        }
        if paper.creators.is_empty() {
            let mut found_authors = Vec::new();
            for inner in iter_elements_by_class(html, "a", "full-name") {
                let name = collapse_ws(&html_unescape(&strip_xml_tags(&inner)));
                let c = Creator::parse_creator_string(&name);
                if !c.display_name().is_empty() {
                    found_authors.push(c);
                }
            }
            if !found_authors.is_empty() {
                paper.creators = found_authors;
                push_unique(sources, "site_pubmed");
            }
        }
    }

    // 7c. CNKI / Wanfang booster
    let is_cn_academic = url_lower.contains("cnki.net")
        || url_lower.contains("wanfangdata.com.cn")
        || url_lower.contains("cqvip.com")
        || html.contains("wx-tit")
        || html.contains("ChDivSummary");

    if is_cn_academic {
        let mut cnki_hit = false;

        if let Some(tit_html) = extract_element_by_class(html, "div", "wx-tit") {
            let inner_h1 = extract_first_tag_inner(&tit_html, "h1").unwrap_or(tit_html);
            let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&inner_h1)));
            if !cleaned.is_empty() && (paper.title.is_empty() || contains_cjk(&cleaned)) {
                paper.title = cleaned;
                cnki_hit = true;
            }
        }

        if let Some(abs_html) = extract_element_by_id(html, "ChDivSummary") {
            let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&abs_html)));
            if !cleaned.is_empty() && paper.abstract_text.is_empty() {
                paper.abstract_text = cleaned;
                cnki_hit = true;
            }
        }

        if paper.creators.is_empty() {
            if let Some(auth_html) = extract_element_by_class(html, "h3", "author") {
                let mut names = extract_anchor_texts(&auth_html);
                if names.is_empty() {
                    // Fallback: span-wrapped or space/comma separated names
                    let plain = collapse_ws(&html_unescape(&strip_xml_tags(&auth_html)));
                    for tok in plain.split([',', '，', ';', '；', '、', ' ']) {
                        let clean = strip_affiliation_digits(tok);
                        if !clean.is_empty() {
                            names.push(clean);
                        }
                    }
                }
                for n in names {
                    let clean = strip_affiliation_digits(&n);
                    let c = Creator::parse_creator_string(&clean);
                    if !c.display_name().is_empty() {
                        paper.creators.push(c);
                    }
                }
                if !paper.creators.is_empty() {
                    cnki_hit = true;
                }
            }
        }

        if paper.cstr.is_empty() {
            if let Some(cstr) = scan_cstr(html) {
                paper.cstr = cstr;
                cnki_hit = true;
            }
        }
        if paper.doi.is_empty() {
            if let Some(doi) = scan_doi(html) {
                paper.doi = doi;
                cnki_hit = true;
            }
        }

        if cnki_hit || url_lower.contains("cnki.net") || url_lower.contains("wanfangdata.com.cn") {
            paper.language = "zh".to_string();
            let src = if url_lower.contains("wanfangdata.com.cn") {
                "site_wanfang"
            } else {
                "site_cnki"
            };
            push_unique(sources, src);
        }
    }
}

fn strip_affiliation_digits(s: &str) -> String {
    s.trim()
        .trim_end_matches(|c: char| c.is_ascii_digit() || matches!(c, ',' | '*' | '†' | '‡' | ' '))
        .trim()
        .to_string()
}

// ---------------------------------------------------------------------------
// Fast HTML Tag & Attribute Scanners
// ---------------------------------------------------------------------------

fn iter_opening_tags(html: &str, target_tag: &str) -> Vec<HashMap<String, String>> {
    let mut results = Vec::new();
    let bytes = html.as_bytes();
    let target_bytes = target_tag.as_bytes();
    let target_len = target_bytes.len();
    let mut i = 0usize;

    while i + target_len + 2 <= bytes.len() {
        let Some(rel) = html[i..].find('<') else {
            break;
        };
        let lt = i + rel;
        let name_start = lt + 1;
        let name_end = name_start + target_len;
        if name_end >= bytes.len() {
            break;
        }

        let after_char = bytes[name_end];
        if bytes[name_start..name_end].eq_ignore_ascii_case(target_bytes)
            && (after_char.is_ascii_whitespace() || after_char == b'>' || after_char == b'/')
        {
            if let Some(tag_end) = find_tag_end(bytes, name_end) {
                let attr_slice = &html[name_end..tag_end];
                results.push(parse_html_attributes(attr_slice));
                i = tag_end + 1;
                continue;
            }
        }
        i = lt + 1;
    }

    results
}

fn find_tag_end(bytes: &[u8], start: usize) -> Option<usize> {
    let mut i = start;
    let mut quote: Option<u8> = None;
    while i < bytes.len() {
        let b = bytes[i];
        match quote {
            Some(q) => {
                if b == q {
                    quote = None;
                }
            }
            None => match b {
                b'"' | b'\'' => quote = Some(b),
                b'>' => return Some(i),
                _ => {}
            },
        }
        i += 1;
    }
    None
}

fn parse_html_attributes(slice: &str) -> HashMap<String, String> {
    let mut map = HashMap::new();
    let bytes = slice.as_bytes();
    let mut i = 0usize;

    while i < bytes.len() {
        while i < bytes.len() && (bytes[i].is_ascii_whitespace() || bytes[i] == b'/') {
            i += 1;
        }
        if i >= bytes.len() {
            break;
        }
        let name_start = i;
        while i < bytes.len()
            && !bytes[i].is_ascii_whitespace()
            && bytes[i] != b'='
            && bytes[i] != b'/'
            && bytes[i] != b'>'
        {
            i += 1;
        }
        let name = slice[name_start..i].trim().to_ascii_lowercase();
        if name.is_empty() {
            i += 1;
            continue;
        }
        while i < bytes.len() && bytes[i].is_ascii_whitespace() {
            i += 1;
        }
        if i >= bytes.len() || bytes[i] != b'=' {
            map.insert(name, String::new());
            continue;
        }
        i += 1; // skip `=`
        while i < bytes.len() && bytes[i].is_ascii_whitespace() {
            i += 1;
        }
        if i >= bytes.len() {
            break;
        }
        let val = if bytes[i] == b'"' || bytes[i] == b'\'' {
            let q = bytes[i];
            i += 1;
            let val_start = i;
            while i < bytes.len() && bytes[i] != q {
                i += 1;
            }
            let v = slice[val_start..i].to_string();
            if i < bytes.len() {
                i += 1;
            }
            v
        } else {
            let val_start = i;
            while i < bytes.len() && !bytes[i].is_ascii_whitespace() && bytes[i] != b'>' {
                i += 1;
            }
            slice[val_start..i].to_string()
        };
        map.insert(name, val);
    }

    map
}

fn iter_json_ld_scripts(html: &str) -> Vec<String> {
    let mut out = Vec::new();
    let bytes = html.as_bytes();
    let mut i = 0usize;

    while i < bytes.len() {
        let Some(rel) = html[i..].find('<') else {
            break;
        };
        let lt = i + rel;
        if lt + 7 <= bytes.len() && bytes[lt + 1..lt + 7].eq_ignore_ascii_case(b"script") {
            let after = bytes.get(lt + 7).copied().unwrap_or(0);
            if after.is_ascii_whitespace() || after == b'>' {
                if let Some(tag_end) = find_tag_end(bytes, lt + 7) {
                    let attrs = parse_html_attributes(&html[lt + 7..tag_end]);
                    let is_ld = attrs
                        .get("type")
                        .is_some_and(|t| t.to_ascii_lowercase().contains("ld+json"));
                    let content_start = tag_end + 1;
                    if let Some(close_pos) = find_closing_tag_ci(html, content_start, "script") {
                        if is_ld {
                            out.push(html[content_start..close_pos].to_string());
                        }
                        i = find_tag_end(bytes, close_pos + 8)
                            .map(|e| e + 1)
                            .unwrap_or(bytes.len());
                        continue;
                    }
                }
            }
        }
        i = lt + 1;
    }
    out
}

fn find_closing_tag_ci(html: &str, start: usize, tag: &str) -> Option<usize> {
    let bytes = html.as_bytes();
    let tag_bytes = tag.as_bytes();
    let mut i = start;
    while i < bytes.len() {
        let rel = html[i..].find("</")?;
        let pos = i + rel;
        let name_start = pos + 2;
        let name_end = name_start + tag_bytes.len();
        if name_end <= bytes.len() && bytes[name_start..name_end].eq_ignore_ascii_case(tag_bytes) {
            let next = bytes.get(name_end).copied().unwrap_or(0);
            if next == b'>' || next.is_ascii_whitespace() {
                return Some(pos);
            }
        }
        i = pos + 2;
    }
    None
}

fn extract_element_by_class(html: &str, tag: &str, class_name: &str) -> Option<String> {
    iter_elements_by_class(html, tag, class_name)
        .into_iter()
        .next()
}

fn iter_elements_by_class(html: &str, tag: &str, class_name: &str) -> Vec<String> {
    let mut out = Vec::new();
    let bytes = html.as_bytes();
    let tag_bytes = tag.as_bytes();
    let tag_len = tag_bytes.len();
    let mut i = 0usize;

    while i + tag_len + 2 <= bytes.len() {
        let Some(rel) = html[i..].find('<') else {
            break;
        };
        let lt = i + rel;
        let name_start = lt + 1;
        let name_end = name_start + tag_len;
        if name_end < bytes.len() && bytes[name_start..name_end].eq_ignore_ascii_case(tag_bytes) {
            let after = bytes[name_end];
            if after.is_ascii_whitespace() || after == b'>' {
                if let Some(tag_end) = find_tag_end(bytes, name_end) {
                    let attrs = parse_html_attributes(&html[name_end..tag_end]);
                    let has_cls = attrs.get("class").is_some_and(|cls| {
                        cls.split_whitespace()
                            .any(|token| token.eq_ignore_ascii_case(class_name))
                    });
                    if has_cls {
                        if let Some((inner, next_pos)) =
                            extract_balanced_inner(html, tag_end + 1, tag)
                        {
                            out.push(inner);
                            i = next_pos;
                            continue;
                        }
                    }
                }
            }
        }
        i = lt + 1;
    }
    out
}

fn extract_element_by_id(html: &str, target_id: &str) -> Option<String> {
    let bytes = html.as_bytes();
    let mut i = 0usize;
    while i < bytes.len() {
        let rel = html[i..].find('<')?;
        let lt = i + rel;
        if bytes.get(lt + 1) == Some(&b'/') || bytes.get(lt + 1) == Some(&b'!') {
            i = lt + 2;
            continue;
        }
        let mut name_end = lt + 1;
        while name_end < bytes.len() && bytes[name_end].is_ascii_alphanumeric() {
            name_end += 1;
        }
        if name_end == lt + 1 {
            i = lt + 1;
            continue;
        }
        let tag_name = &html[lt + 1..name_end];
        if let Some(tag_end) = find_tag_end(bytes, name_end) {
            let attrs = parse_html_attributes(&html[name_end..tag_end]);
            if attrs
                .get("id")
                .is_some_and(|id| id.trim().eq_ignore_ascii_case(target_id))
            {
                if let Some((inner, _)) = extract_balanced_inner(html, tag_end + 1, tag_name) {
                    return Some(inner);
                }
            }
            i = tag_end + 1;
        } else {
            break;
        }
    }
    None
}

fn extract_first_tag_inner(html: &str, tag: &str) -> Option<String> {
    let bytes = html.as_bytes();
    let tag_bytes = tag.as_bytes();
    let tag_len = tag_bytes.len();
    let mut i = 0usize;
    while i + tag_len + 2 <= bytes.len() {
        let rel = html[i..].find('<')?;
        let lt = i + rel;
        let name_start = lt + 1;
        let name_end = name_start + tag_len;
        if name_end < bytes.len() && bytes[name_start..name_end].eq_ignore_ascii_case(tag_bytes) {
            let after = bytes[name_end];
            if after.is_ascii_whitespace() || after == b'>' {
                if let Some(tag_end) = find_tag_end(bytes, name_end) {
                    return extract_balanced_inner(html, tag_end + 1, tag).map(|(inner, _)| inner);
                }
            }
        }
        i = lt + 1;
    }
    None
}

fn extract_balanced_inner(html: &str, content_start: usize, tag: &str) -> Option<(String, usize)> {
    let bytes = html.as_bytes();
    let tag_bytes = tag.as_bytes();
    let tag_len = tag_bytes.len();
    let mut depth = 1usize;
    let mut i = content_start;

    while i < bytes.len() {
        let rel = html[i..].find('<')?;
        let lt = i + rel;
        if bytes.get(lt + 1) == Some(&b'/') {
            let name_start = lt + 2;
            let name_end = name_start + tag_len;
            if name_end <= bytes.len()
                && bytes[name_start..name_end].eq_ignore_ascii_case(tag_bytes)
            {
                let after = bytes.get(name_end).copied().unwrap_or(0);
                if after == b'>' || after.is_ascii_whitespace() {
                    depth -= 1;
                    let close_end = find_tag_end(bytes, name_end).unwrap_or(name_end) + 1;
                    if depth == 0 {
                        return Some((html[content_start..lt].to_string(), close_end));
                    }
                    i = close_end;
                    continue;
                }
            }
        } else {
            let name_start = lt + 1;
            let name_end = name_start + tag_len;
            if name_end < bytes.len() && bytes[name_start..name_end].eq_ignore_ascii_case(tag_bytes)
            {
                let after = bytes[name_end];
                if after.is_ascii_whitespace() || after == b'>' {
                    if let Some(open_end) = find_tag_end(bytes, name_end) {
                        if open_end == 0 || bytes[open_end - 1] != b'/' {
                            depth += 1;
                        }
                        i = open_end + 1;
                        continue;
                    }
                }
            }
        }
        i = lt + 1;
    }
    None
}

fn extract_anchor_texts(fragment: &str) -> Vec<String> {
    static ANCHOR_RE: OnceLock<Regex> = OnceLock::new();
    let re = ANCHOR_RE.get_or_init(|| Regex::new(r"(?is)<a\b[^>]*>(.*?)</a>").unwrap());
    let mut out = Vec::new();
    for cap in re.captures_iter(fragment) {
        let cleaned = collapse_ws(&html_unescape(&strip_xml_tags(&cap[1])));
        if !cleaned.is_empty() {
            out.push(cleaned);
        }
    }
    out
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

fn apply_identifier_string(raw: &str, paper: &mut Paper, extracted: &mut bool) {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return;
    }
    if paper.doi.is_empty() {
        if let Some(doi) = scan_doi(trimmed) {
            paper.doi = doi;
            *extracted = true;
        }
    }
    if paper.pmid.is_empty() {
        if let Some(pm) = scan_pmid(trimmed) {
            paper.pmid = pm;
            *extracted = true;
        }
    }
    if paper.arxiv_id.is_empty() {
        if let Some(ax) = scan_arxiv(trimmed) {
            paper.arxiv_id = ax;
            *extracted = true;
        }
    }
    if paper.cstr.is_empty() {
        if let Some(cstr) = scan_cstr(trimmed) {
            paper.cstr = cstr;
            *extracted = true;
        }
    }
}

fn clean_orcid(raw: &str) -> String {
    let trimmed = raw.trim();
    for pref in ["https://orcid.org/", "http://orcid.org/", "orcid:"] {
        if trimmed.len() > pref.len() && trimmed[..pref.len()].eq_ignore_ascii_case(pref) {
            return trimmed[pref.len()..].trim().to_string();
        }
    }
    trimmed.to_string()
}

fn digits_only(raw: &str) -> String {
    raw.chars().filter(char::is_ascii_digit).collect()
}

fn normalize_lang(raw: &str) -> String {
    let lower = raw.trim().to_ascii_lowercase();
    if lower.starts_with("zh") || lower.contains("chinese") || lower.contains("中文") {
        "zh".to_string()
    } else if lower.starts_with("en") || lower.contains("english") {
        "en".to_string()
    } else {
        lower.split(['-', '_']).next().unwrap_or("").to_string()
    }
}

fn push_keywords(tags: &mut Vec<String>, raw: &str) {
    for part in raw.split([';', '；', ',', '，', '、']) {
        let item = collapse_ws(part);
        if !item.is_empty() && !tags.iter().any(|e| e.eq_ignore_ascii_case(&item)) {
            tags.push(item);
        }
    }
}

fn push_unique(list: &mut Vec<String>, item: &str) {
    let trimmed = item.trim();
    if !trimmed.is_empty() && !list.iter().any(|existing| existing == trimmed) {
        list.push(trimmed.to_string());
    }
}

fn compute_confidence(paper: &Paper, sources: &[String], pdf_urls: &[String]) -> f64 {
    let mut score = 0.0_f64;
    if !paper.title.trim().is_empty() {
        score += 0.25;
    }
    if !paper.creators.is_empty() {
        score += 0.20;
    }
    if !paper.doi.is_empty()
        || !paper.pmid.is_empty()
        || !paper.arxiv_id.is_empty()
        || !paper.cstr.is_empty()
    {
        score += 0.25;
    }
    if !paper.journal.is_empty() || paper.year > 0 {
        score += 0.10;
    }
    if !paper.abstract_text.is_empty() {
        score += 0.08;
    }
    if !pdf_urls.is_empty() {
        score += 0.04;
    }
    if sources.iter().any(|s| {
        matches!(
            s.as_str(),
            "highwire" | "json_ld" | "prism" | "coins" | "site_arxiv" | "site_pubmed" | "site_cnki"
        )
    }) {
        score += 0.08;
    }
    score.min(1.0)
}
