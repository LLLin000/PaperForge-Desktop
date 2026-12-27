//! Pure-Rust, zero-cloud PDF metadata and opening-page stream parser.
//!
//! Uses strictly bounded I/O and memory budgets (max 6 MiB head + 256 KiB tail,
//! max 28 content streams, max 2 MiB total decompressed bytes) so arbitrarily
//! large PDFs never bloat RAM.
//!
//! Six-stage extraction pipeline:
//! 1. Embedded XMP XML packet (`<x:xmpmeta>` / `<rdf:RDF>`).
//! 2. Classic PDF Info dictionary (`/Title`, `/Author`, `/Subject`, `/Keywords`, `/CreationDate`).
//! 3. Opening-page content streams (`FlateDecode` via `flate2::read::ZlibDecoder`,
//!    skipping `/Subtype /Image`, parsing `BT ... ET` `Tf`/`Tm`/`Tj`/`TJ`/`'`/`"`).
//! 4. Geometric largest-font title heuristic ([`infer_largest_font_title`]).
//! 5. Chinese CNKI/Wanfang academic PDF cues + persistent identifier scanners
//!    (DOI with full-width punctuation normalization, arXiv, PMID, PMCID, CSTR, ISBN).
//! 6. Scanned-PDF detection (`has_text_layer` / `needs_first_page_ocr`) and
//!    zero-orphan filename fallback ([`PdfMetadata::to_paper`]).

use crate::IngestError;
use flate2::read::{DeflateDecoder, ZlibDecoder};
use paperforge_library::{
    contains_cjk, detect_language, normalize_arxiv_id, normalize_doi, Creator, ItemType, Paper,
};
use regex::Regex;
use serde::{Deserialize, Serialize};
use std::fs::File;
use std::io::{Read, Seek, SeekFrom};
use std::path::Path;
use std::sync::OnceLock;

/// Maximum bytes read from the beginning of a PDF file (6 MiB).
pub const MAX_HEAD_BYTES: usize = 6 * 1024 * 1024;
/// Maximum bytes read from the end of a PDF file (256 KiB).
pub const MAX_TAIL_BYTES: usize = 256 * 1024;
/// Maximum number of PDF streams inspected.
pub const MAX_STREAMS: usize = 28;
/// Maximum total decompressed bytes across all inspected streams (2 MiB).
pub const MAX_DECOMPRESSED_BYTES: usize = 2 * 1024 * 1024;
/// Maximum per-stream decompressed bytes (512 KiB) to neutralize zip-bomb streams.
const MAX_SINGLE_STREAM_BYTES: usize = 512 * 1024;
/// Maximum UTF-8 bytes stored in `PdfMetadata::opening_text`.
const MAX_OPENING_TEXT_BYTES: usize = 16 * 1024;
/// Minimum alphanumeric/CJK characters required to consider a PDF as having a text layer.
const MIN_TEXT_LAYER_CHARS: usize = 40;

/// Single text run extracted from a PDF content stream with its effective font size.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct TextSpan {
    pub text: String,
    pub font_size: f32,
    pub line_idx: usize,
}

/// Structured metadata extracted purely locally from a PDF file.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct PdfMetadata {
    pub title: String,
    pub authors: Vec<String>,
    pub abstract_text: String,
    pub keywords: Vec<String>,
    pub journal: String,
    pub volume: String,
    pub issue: String,
    pub pages: String,
    pub issn: String,
    pub isbn: String,
    pub publisher: String,
    pub year: i32,
    pub published_date: String,
    pub doi: String,
    pub arxiv_id: String,
    pub pmid: String,
    pub pmcid: String,
    pub cstr: String,
    pub language: String,
    pub opening_text: String,
    pub has_text_layer: bool,
    pub needs_first_page_ocr: bool,
    pub has_image_xobject: bool,
    pub sources: Vec<String>,
}

impl PdfMetadata {
    /// Converts extracted local PDF metadata into a normalized [`Paper`],
    /// guaranteeing a non-empty title via zero-orphan filename fallback.
    pub fn to_paper(&self, fallback_filename: &str) -> Paper {
        let fb = parse_filename_fallback(fallback_filename);

        let title = if !self.title.trim().is_empty() {
            self.title.trim().to_string()
        } else {
            fb.title.clone()
        };

        let mut creators: Vec<Creator> = self
            .authors
            .iter()
            .map(|a| Creator::parse_creator_string(a))
            .filter(|c| !c.display_name().is_empty())
            .collect();
        if creators.is_empty() {
            if let Some(author) = fb.author.as_deref() {
                let parsed = Creator::parse_creator_string(author);
                if !parsed.display_name().is_empty() {
                    creators.push(parsed);
                }
            }
        }

        let year = if self.year > 0 {
            self.year
        } else {
            fb.year.unwrap_or(0)
        };

        let mut paper = Paper {
            item_type: if !self.arxiv_id.is_empty() && self.journal.is_empty() {
                ItemType::Preprint
            } else {
                ItemType::JournalArticle
            },
            language: self.language.clone(),
            title,
            creators,
            year,
            published_date: self.published_date.clone(),
            journal: self.journal.clone(),
            volume: self.volume.clone(),
            issue: self.issue.clone(),
            pages: self.pages.clone(),
            issn: self.issn.clone(),
            isbn: self.isbn.clone(),
            publisher: self.publisher.clone(),
            doi: self.doi.clone(),
            pmid: self.pmid.clone(),
            pmcid: self.pmcid.clone(),
            arxiv_id: self.arxiv_id.clone(),
            cstr: self.cstr.clone(),
            abstract_text: self.abstract_text.clone(),
            tags: self.keywords.clone(),
            source_kind: "native_drop".to_string(),
            ..Paper::default()
        };

        if paper.title.trim().is_empty() {
            paper.title = "Untitled PDF".to_string();
        }
        paper.normalize();
        paper
    }
}

/// Parses a PDF file from disk using strictly bounded head/tail reads.
pub fn parse_pdf_file(path: &Path) -> Result<PdfMetadata, IngestError> {
    let mut file = File::open(path).map_err(|e| {
        if e.kind() == std::io::ErrorKind::NotFound {
            IngestError::NotFound(format!("PDF not found: {}", path.display()))
        } else {
            IngestError::Io(e)
        }
    })?;
    let file_len = file.metadata()?.len();

    let head_len = (file_len as usize).min(MAX_HEAD_BYTES);
    let mut head = vec![0u8; head_len];
    file.read_exact(&mut head)?;

    let mut tail = Vec::new();
    if file_len as usize > MAX_HEAD_BYTES {
        let tail_start = file_len.saturating_sub(MAX_TAIL_BYTES as u64);
        let read_start = tail_start.max(head_len as u64);
        let tail_len = file_len.saturating_sub(read_start) as usize;
        if tail_len > 0 {
            file.seek(SeekFrom::Start(read_start))?;
            tail.resize(tail_len, 0);
            file.read_exact(&mut tail)?;
        }
    }

    Ok(parse_pdf_bytes(&head, &tail))
}

/// Parses an in-memory PDF slice using the same bounded rules as [`parse_pdf_file`].
pub fn parse_pdf_slice(bytes: &[u8]) -> PdfMetadata {
    if bytes.len() <= MAX_HEAD_BYTES {
        parse_pdf_bytes(bytes, &[])
    } else {
        let head = &bytes[..MAX_HEAD_BYTES];
        let tail_start = bytes
            .len()
            .saturating_sub(MAX_TAIL_BYTES)
            .max(MAX_HEAD_BYTES);
        let tail = &bytes[tail_start..];
        parse_pdf_bytes(head, tail)
    }
}

/// Core 6-stage pure-Rust PDF parser operating on bounded head and tail slices.
pub fn parse_pdf_bytes(head: &[u8], tail: &[u8]) -> PdfMetadata {
    let mut meta = PdfMetadata::default();

    // Stage 1: Embedded XMP XML packet (search head, then tail).
    let xmp_found = parse_xmp_packet(head, &mut meta)
        || (!tail.is_empty() && parse_xmp_packet(tail, &mut meta));
    if xmp_found {
        push_source(&mut meta.sources, "pdf_xmp");
    }

    // Stage 2: Classic PDF Info dictionary (Info dict is frequently near EOF, so check tail too).
    let info_tail = !tail.is_empty() && parse_info_dict(tail, &mut meta);
    let info_head = parse_info_dict(head, &mut meta);
    if info_tail || info_head {
        push_source(&mut meta.sources, "pdf_info");
    }

    // Stage 3: Content streams (`stream ... endstream`, skipping `/Subtype /Image`).
    let stream_out = extract_content_streams(head);
    meta.has_image_xobject = stream_out.has_image_xobject
        || contains_subslice(head, b"/Subtype /Image")
        || contains_subslice(head, b"/Subtype/Image");
    if !stream_out.text.is_empty() {
        meta.opening_text = truncate_utf8(&stream_out.text, MAX_OPENING_TEXT_BYTES);
        push_source(&mut meta.sources, "pdf_stream");
    }

    // Stage 4: Geometric largest-font title heuristic.
    if meta.title.trim().is_empty() {
        if let Some(inferred) = infer_largest_font_title(&stream_out.spans) {
            meta.title = inferred;
            push_source(&mut meta.sources, "pdf_largest_font");
        }
    }

    // Stage 5: Chinese CNKI/Wanfang cues + persistent identifier scanners.
    let mut scan_corpus = String::new();
    if !meta.opening_text.is_empty() {
        scan_corpus.push_str(&meta.opening_text);
        scan_corpus.push('\n');
    }
    if !meta.abstract_text.is_empty() {
        scan_corpus.push_str(&meta.abstract_text);
        scan_corpus.push('\n');
    }
    if !meta.title.is_empty() {
        scan_corpus.push_str(&meta.title);
        scan_corpus.push('\n');
    }

    if !scan_corpus.is_empty() {
        scan_identifiers_into(&scan_corpus, &mut meta);
    }
    if !stream_out.text.is_empty() && parse_cnki_cues(&stream_out.text, &mut meta) {
        push_source(&mut meta.sources, "pdf_cnki");
    }

    // Stage 6: Scanned PDF detection.
    let meaningful_chars = count_meaningful_chars(&stream_out.text);
    meta.has_text_layer = meaningful_chars >= MIN_TEXT_LAYER_CHARS;
    meta.needs_first_page_ocr = !meta.has_text_layer;

    if meta.language.trim().is_empty() {
        let probe = if !meta.title.is_empty() {
            meta.title.as_str()
        } else {
            meta.opening_text.as_str()
        };
        let creators: Vec<Creator> = meta
            .authors
            .iter()
            .map(|a| Creator::parse_creator_string(a))
            .collect();
        meta.language = detect_language(probe, &meta.journal, &creators);
    }

    meta
}

// ---------------------------------------------------------------------------
// Stage 1: Embedded XMP XML Packet
// ---------------------------------------------------------------------------

fn parse_xmp_packet(buf: &[u8], meta: &mut PdfMetadata) -> bool {
    let packet = if let Some(s) = slice_between(buf, b"<x:xmpmeta", b"</x:xmpmeta>") {
        s
    } else if let Some(s) = slice_between(buf, b"<rdf:RDF", b"</rdf:RDF>") {
        s
    } else {
        return false;
    };

    let xml = String::from_utf8_lossy(packet);
    let mut extracted_any = false;

    if meta.title.is_empty() {
        if let Some(title) = extract_xmp_first_value(&xml, "dc:title") {
            let cleaned = clean_title_candidate(&title);
            if is_plausible_title(&cleaned) {
                meta.title = cleaned;
                extracted_any = true;
            }
        }
    }

    if meta.authors.is_empty() {
        let creators = extract_xmp_list(&xml, "dc:creator");
        if !creators.is_empty() {
            meta.authors = creators;
            extracted_any = true;
        }
    }

    if meta.abstract_text.is_empty() {
        if let Some(desc) = extract_xmp_first_value(&xml, "dc:description") {
            let trimmed = collapse_ws(&desc);
            if !trimmed.is_empty() {
                meta.abstract_text = trimmed;
                extracted_any = true;
            }
        }
    }

    if meta.keywords.is_empty() {
        let subjects = extract_xmp_list(&xml, "dc:subject");
        if !subjects.is_empty() {
            meta.keywords = subjects;
            extracted_any = true;
        }
    }

    for tag in ["prism:doi", "pdfx:doi", "crossmark:DOI", "prism:DOI"] {
        if meta.doi.is_empty() {
            if let Some(v) = extract_xmp_first_value(&xml, tag) {
                let norm = normalize_doi(&v);
                if norm.starts_with("10.") {
                    meta.doi = norm;
                    extracted_any = true;
                }
            }
        }
    }
    if meta.doi.is_empty() {
        if let Some(id_val) = extract_xmp_first_value(&xml, "dc:identifier") {
            if let Some(doi) = scan_doi(&id_val) {
                meta.doi = doi;
                extracted_any = true;
            }
        }
    }

    if meta.journal.is_empty() {
        if let Some(pub_name) = extract_xmp_first_value(&xml, "prism:publicationName") {
            let cleaned = collapse_ws(&pub_name);
            if !cleaned.is_empty() {
                meta.journal = cleaned;
                extracted_any = true;
            }
        }
    }

    if meta.volume.is_empty() {
        if let Some(v) = extract_xmp_first_value(&xml, "prism:volume") {
            meta.volume = v.trim().to_string();
            extracted_any = true;
        }
    }

    if meta.issue.is_empty() {
        if let Some(v) = extract_xmp_first_value(&xml, "prism:number") {
            meta.issue = v.trim().to_string();
            extracted_any = true;
        }
    }

    if meta.pages.is_empty() {
        let sp = extract_xmp_first_value(&xml, "prism:startingPage")
            .unwrap_or_default()
            .trim()
            .to_string();
        let ep = extract_xmp_first_value(&xml, "prism:endingPage")
            .unwrap_or_default()
            .trim()
            .to_string();
        if !sp.is_empty() && !ep.is_empty() {
            meta.pages = format!("{sp}-{ep}");
            extracted_any = true;
        } else if !sp.is_empty() {
            meta.pages = sp;
            extracted_any = true;
        }
    }

    if meta.issn.is_empty() {
        for tag in ["prism:issn", "prism:eIssn"] {
            if let Some(v) = extract_xmp_first_value(&xml, tag) {
                let trimmed = v.trim().to_string();
                if !trimmed.is_empty() {
                    meta.issn = trimmed;
                    extracted_any = true;
                    break;
                }
            }
        }
    }

    if meta.isbn.is_empty() {
        if let Some(v) = extract_xmp_first_value(&xml, "prism:isbn") {
            let trimmed = v.trim().to_string();
            if !trimmed.is_empty() {
                meta.isbn = trimmed;
                extracted_any = true;
            }
        }
    }

    if meta.publisher.is_empty() {
        if let Some(v) = extract_xmp_first_value(&xml, "dc:publisher") {
            let cleaned = collapse_ws(&v);
            if !cleaned.is_empty() {
                meta.publisher = cleaned;
                extracted_any = true;
            }
        }
    }

    for date_tag in [
        "prism:coverDate",
        "prism:publicationDate",
        "dc:date",
        "xmp:CreateDate",
    ] {
        if meta.year == 0 || meta.published_date.is_empty() {
            if let Some(v) = extract_xmp_first_value(&xml, date_tag) {
                let (year, date) = parse_date_string(&v);
                if meta.year == 0 && year > 0 {
                    meta.year = year;
                    extracted_any = true;
                }
                if meta.published_date.is_empty() && !date.is_empty() {
                    meta.published_date = date;
                    extracted_any = true;
                }
            }
        }
    }

    extracted_any
}

fn slice_between<'a>(haystack: &'a [u8], start_pat: &[u8], end_pat: &[u8]) -> Option<&'a [u8]> {
    let start = find_subslice(haystack, start_pat)?;
    let rest = &haystack[start..];
    let end_rel = find_subslice(rest, end_pat)?;
    Some(&rest[..end_rel + end_pat.len()])
}

fn extract_xmp_tag_body<'a>(xml: &'a str, tag: &str) -> Option<&'a str> {
    let open = format!("<{tag}");
    let close = format!("</{tag}>");
    let start = xml.find(&open)?;
    let after_open = &xml[start + open.len()..];
    // Ensure tag boundary (space, `>`, or `/`)
    let next_ch = after_open.chars().next()?;
    if next_ch != '>' && !next_ch.is_whitespace() && next_ch != '/' {
        return None;
    }
    let gt = after_open.find('>')?;
    if gt > 0 && after_open.as_bytes()[gt - 1] == b'/' {
        return None;
    }
    let inner = &after_open[gt + 1..];
    let end = inner.find(&close)?;
    Some(&inner[..end])
}

fn extract_xmp_attr(xml: &str, attr: &str) -> Option<String> {
    for quote in ['"', '\''] {
        let needle = format!("{attr}={quote}");
        if let Some(idx) = xml.find(&needle) {
            let rest = &xml[idx + needle.len()..];
            if let Some(end) = rest.find(quote) {
                let val = xml_unescape(&rest[..end]);
                let trimmed = val.trim();
                if !trimmed.is_empty() {
                    return Some(trimmed.to_string());
                }
            }
        }
    }
    None
}

fn extract_rdf_li_items(body: &str) -> Vec<String> {
    static LI_RE: OnceLock<Regex> = OnceLock::new();
    let re = LI_RE.get_or_init(|| Regex::new(r"(?is)<rdf:li\b[^>]*>(.*?)</rdf:li>").unwrap());
    let mut out = Vec::new();
    for cap in re.captures_iter(body) {
        let raw = strip_xml_tags(&cap[1]);
        let unescaped = collapse_ws(&xml_unescape(&raw));
        if !unescaped.is_empty() {
            out.push(unescaped);
        }
    }
    out
}

fn extract_xmp_list(xml: &str, tag: &str) -> Vec<String> {
    if let Some(body) = extract_xmp_tag_body(xml, tag) {
        let items = extract_rdf_li_items(body);
        if !items.is_empty() {
            return items;
        }
        let plain = collapse_ws(&xml_unescape(&strip_xml_tags(body)));
        if !plain.is_empty() {
            return vec![plain];
        }
    }
    if let Some(attr) = extract_xmp_attr(xml, tag) {
        return vec![attr];
    }
    Vec::new()
}

fn extract_xmp_first_value(xml: &str, tag: &str) -> Option<String> {
    extract_xmp_list(xml, tag).into_iter().next()
}

// ---------------------------------------------------------------------------
// Stage 2: Classic PDF Info Dictionary
// ---------------------------------------------------------------------------

fn parse_info_dict(buf: &[u8], meta: &mut PdfMetadata) -> bool {
    let mut extracted = false;

    if meta.title.is_empty() {
        if let Some(raw) = find_pdf_dict_string(buf, b"/Title") {
            let cleaned = clean_title_candidate(&raw);
            if is_plausible_title(&cleaned) {
                meta.title = cleaned;
                extracted = true;
            }
        }
    }

    if meta.authors.is_empty() {
        if let Some(raw) = find_pdf_dict_string(buf, b"/Author") {
            let parsed = split_author_field(&raw);
            if !parsed.is_empty() {
                meta.authors = parsed;
                extracted = true;
            }
        }
    }

    if let Some(subject) = find_pdf_dict_string(buf, b"/Subject") {
        let trimmed = collapse_ws(&subject);
        if !trimmed.is_empty() {
            extracted = true;
            scan_identifiers_into(&trimmed, meta);
            if meta.abstract_text.is_empty() && trimmed.chars().count() >= 60 {
                meta.abstract_text = trimmed;
            }
        }
    }

    if meta.keywords.is_empty() {
        if let Some(kw) = find_pdf_dict_string(buf, b"/Keywords") {
            let list = split_keywords(&kw);
            if !list.is_empty() {
                meta.keywords = list;
                extracted = true;
            }
        }
    }

    for key in [b"/CreationDate".as_slice(), b"/ModDate".as_slice()] {
        if meta.year == 0 {
            if let Some(raw_date) = find_pdf_dict_string(buf, key) {
                let (year, date) = parse_date_string(&raw_date);
                if year > 0 {
                    meta.year = year;
                    if meta.published_date.is_empty() && !date.is_empty() {
                        meta.published_date = date;
                    }
                    extracted = true;
                }
            }
        }
    }

    extracted
}

fn find_pdf_dict_string(buf: &[u8], key: &[u8]) -> Option<String> {
    let mut offset = 0usize;
    while offset < buf.len() {
        let rel = find_subslice(&buf[offset..], key)?;
        let pos = offset + rel + key.len();
        offset = pos;

        if pos >= buf.len() {
            break;
        }
        // Key must be delimited (whitespace, `(`, or `<`)
        let next = buf[pos];
        if !next.is_ascii_whitespace() && next != b'(' && next != b'<' {
            continue;
        }
        let mut cursor = pos;
        while cursor < buf.len() && buf[cursor].is_ascii_whitespace() {
            cursor += 1;
        }
        if cursor >= buf.len() {
            break;
        }
        match buf[cursor] {
            b'(' => {
                if let Some((raw_bytes, _)) = parse_pdf_literal_string(buf, cursor) {
                    let s = decode_pdf_bytes(&raw_bytes);
                    let trimmed = s.trim();
                    if !trimmed.is_empty() {
                        return Some(trimmed.to_string());
                    }
                }
            }
            b'<' if cursor + 1 < buf.len() && buf[cursor + 1] != b'<' => {
                if let Some((raw_bytes, _)) = parse_pdf_hex_string(buf, cursor) {
                    let s = decode_pdf_bytes(&raw_bytes);
                    let trimmed = s.trim();
                    if !trimmed.is_empty() {
                        return Some(trimmed.to_string());
                    }
                }
            }
            _ => {}
        }
    }
    None
}

fn parse_pdf_literal_string(buf: &[u8], start: usize) -> Option<(Vec<u8>, usize)> {
    if buf.get(start) != Some(&b'(') {
        return None;
    }
    let mut out = Vec::new();
    let mut i = start + 1;
    let mut depth = 1usize;
    let max_len = 64 * 1024;

    while i < buf.len() && out.len() < max_len {
        let b = buf[i];
        match b {
            b'\\' => {
                i += 1;
                if i >= buf.len() {
                    break;
                }
                match buf[i] {
                    b'n' => {
                        out.push(b'\n');
                        i += 1;
                    }
                    b'r' => {
                        out.push(b'\r');
                        i += 1;
                    }
                    b't' => {
                        out.push(b'\t');
                        i += 1;
                    }
                    b'b' => {
                        out.push(0x08);
                        i += 1;
                    }
                    b'f' => {
                        out.push(0x0C);
                        i += 1;
                    }
                    b'(' | b')' | b'\\' => {
                        out.push(buf[i]);
                        i += 1;
                    }
                    b'\r' => {
                        i += 1;
                        if buf.get(i) == Some(&b'\n') {
                            i += 1;
                        }
                    }
                    b'\n' => {
                        i += 1;
                    }
                    c if (b'0'..=b'7').contains(&c) => {
                        let mut val = (c - b'0') as u32;
                        i += 1;
                        for _ in 0..2 {
                            if let Some(&d) = buf.get(i) {
                                if (b'0'..=b'7').contains(&d) {
                                    val = (val << 3) | (d - b'0') as u32;
                                    i += 1;
                                    continue;
                                }
                            }
                            break;
                        }
                        out.push((val & 0xFF) as u8);
                    }
                    other => {
                        out.push(other);
                        i += 1;
                    }
                }
            }
            b'(' => {
                depth += 1;
                out.push(b'(');
                i += 1;
            }
            b')' => {
                depth -= 1;
                i += 1;
                if depth == 0 {
                    return Some((out, i));
                }
                out.push(b')');
            }
            other => {
                out.push(other);
                i += 1;
            }
        }
    }
    None
}

fn parse_pdf_hex_string(buf: &[u8], start: usize) -> Option<(Vec<u8>, usize)> {
    if buf.get(start) != Some(&b'<') || buf.get(start + 1) == Some(&b'<') {
        return None;
    }
    let mut hex_chars = Vec::new();
    let mut i = start + 1;
    let max_nibbles = 128 * 1024;

    while i < buf.len() && hex_chars.len() < max_nibbles {
        let b = buf[i];
        i += 1;
        if b == b'>' {
            if hex_chars.len() % 2 == 1 {
                hex_chars.push(b'0');
            }
            let decoded = hex::decode(&hex_chars).ok()?;
            return Some((decoded, i));
        }
        if b.is_ascii_whitespace() {
            continue;
        }
        if b.is_ascii_hexdigit() {
            hex_chars.push(b);
        } else {
            return None;
        }
    }
    None
}

fn decode_pdf_bytes(bytes: &[u8]) -> String {
    if bytes.is_empty() {
        return String::new();
    }
    // UTF-16BE BOM
    if bytes.len() >= 2 && bytes[0] == 0xFE && bytes[1] == 0xFF {
        let units: Vec<u16> = bytes[2..]
            .as_chunks::<2>()
            .0
            .iter()
            .map(|&c| u16::from_be_bytes(c))
            .collect();
        return char::decode_utf16(units)
            .map(|r| r.unwrap_or('\u{FFFD}'))
            .collect();
    }
    // UTF-16LE BOM
    if bytes.len() >= 2 && bytes[0] == 0xFF && bytes[1] == 0xFE {
        let units: Vec<u16> = bytes[2..]
            .as_chunks::<2>()
            .0
            .iter()
            .map(|&c| u16::from_le_bytes(c))
            .collect();
        return char::decode_utf16(units)
            .map(|r| r.unwrap_or('\u{FFFD}'))
            .collect();
    }
    // UTF-8 BOM
    if bytes.len() >= 3 && bytes[0] == 0xEF && bytes[1] == 0xBB && bytes[2] == 0xBF {
        return String::from_utf8_lossy(&bytes[3..]).into_owned();
    }
    // Valid UTF-8 (covers ASCII and modern UTF-8 PDFs/CJK streams)
    if let Ok(s) = std::str::from_utf8(bytes) {
        return s.to_string();
    }
    // PDFDocEncoding / WinAnsi fallback
    let mut out = String::with_capacity(bytes.len());
    for &b in bytes {
        out.push(winansi_byte_to_char(b));
    }
    out
}

fn winansi_byte_to_char(b: u8) -> char {
    match b {
        0x80 => '\u{20AC}',
        0x82 => '\u{201A}',
        0x83 => '\u{0192}',
        0x84 => '\u{201E}',
        0x85 => '\u{2026}',
        0x86 => '\u{2020}',
        0x87 => '\u{2021}',
        0x88 => '\u{02C6}',
        0x89 => '\u{2030}',
        0x8A => '\u{0160}',
        0x8B => '\u{2039}',
        0x8C => '\u{0152}',
        0x8E => '\u{017D}',
        0x91 => '\u{2018}',
        0x92 => '\u{2019}',
        0x93 => '\u{201C}',
        0x94 => '\u{201D}',
        0x95 => '\u{2022}',
        0x96 => '\u{2013}',
        0x97 => '\u{2014}',
        0x98 => '\u{02DC}',
        0x99 => '\u{2122}',
        0x9A => '\u{0161}',
        0x9B => '\u{203A}',
        0x9C => '\u{0153}',
        0x9E => '\u{017E}',
        0x9F => '\u{0178}',
        other => other as char,
    }
}

// ---------------------------------------------------------------------------
// Stage 3: Content Stream Extraction & BT...ET Operator Parser
// ---------------------------------------------------------------------------

struct StreamExtraction {
    spans: Vec<TextSpan>,
    text: String,
    has_image_xobject: bool,
}

fn extract_content_streams(buf: &[u8]) -> StreamExtraction {
    let mut out = StreamExtraction {
        spans: Vec::new(),
        text: String::new(),
        has_image_xobject: false,
    };

    let mut pos = 0usize;
    let mut streams_seen = 0usize;
    let mut total_decompressed = 0usize;
    let mut line_counter = 0usize;

    while pos < buf.len()
        && streams_seen < MAX_STREAMS
        && total_decompressed < MAX_DECOMPRESSED_BYTES
    {
        let Some(rel) = find_subslice(&buf[pos..], b"stream") else {
            break;
        };
        let kw_pos = pos + rel;
        let after_kw = kw_pos + 6;
        pos = after_kw;

        // Verify token boundary before `stream` (avoid matching `endstream`).
        if kw_pos > 0 {
            let prev = buf[kw_pos - 1];
            if prev.is_ascii_alphanumeric() || prev == b'/' || prev == b'_' {
                continue;
            }
        }

        // Verify line ending immediately after `stream` per PDF spec.
        let data_start =
            if buf.get(after_kw) == Some(&b'\r') && buf.get(after_kw + 1) == Some(&b'\n') {
                after_kw + 2
            } else if buf.get(after_kw) == Some(&b'\n') || buf.get(after_kw) == Some(&b'\r') {
                after_kw + 1
            } else {
                continue;
            };

        // Inspect preceding dictionary `<< ... >>` (bounded lookback 2 KiB).
        let lookback_start = kw_pos.saturating_sub(2048);
        let dict_slice = extract_preceding_dict(&buf[lookback_start..kw_pos]);

        if is_image_or_binary_stream(dict_slice) {
            if is_image_dict(dict_slice) {
                out.has_image_xobject = true;
            }
            if let Some(end_rel) = find_subslice(&buf[data_start..], b"endstream") {
                pos = data_start + end_rel + 9;
            }
            continue;
        }

        let Some(end_rel) = find_subslice(&buf[data_start..], b"endstream") else {
            break;
        };
        let mut raw_stream = &buf[data_start..data_start + end_rel];
        pos = data_start + end_rel + 9;

        // Strip single trailing EOL before `endstream`.
        if raw_stream.ends_with(b"\r\n") {
            raw_stream = &raw_stream[..raw_stream.len() - 2];
        } else if raw_stream.ends_with(b"\n") || raw_stream.ends_with(b"\r") {
            raw_stream = &raw_stream[..raw_stream.len() - 1];
        }

        streams_seen += 1;

        let remaining_budget = MAX_DECOMPRESSED_BYTES
            .saturating_sub(total_decompressed)
            .min(MAX_SINGLE_STREAM_BYTES);
        if remaining_budget == 0 {
            break;
        }

        let is_flate = contains_subslice(dict_slice, b"/FlateDecode");
        let decoded: Vec<u8> = if is_flate {
            match decompress_flate_bounded(raw_stream, remaining_budget) {
                Some(bytes) => bytes,
                None => continue,
            }
        } else if contains_subslice(dict_slice, b"/Filter") {
            // Skip other non-Flate binary filters.
            continue;
        } else {
            let take_len = raw_stream.len().min(remaining_budget);
            raw_stream[..take_len].to_vec()
        };

        total_decompressed += decoded.len();

        if !contains_subslice(&decoded, b"BT") {
            continue;
        }

        let (stream_spans, stream_text) = parse_bt_et_stream(&decoded, &mut line_counter);
        if !stream_text.is_empty() {
            if !out.text.is_empty() {
                out.text.push('\n');
            }
            out.text.push_str(&stream_text);
        }
        out.spans.extend(stream_spans);
    }

    out
}

fn extract_preceding_dict(slice: &[u8]) -> &[u8] {
    if let Some(start) = rfind_subslice(slice, b"<<") {
        &slice[start..]
    } else {
        slice
    }
}

fn is_image_dict(dict: &[u8]) -> bool {
    contains_subslice(dict, b"/Subtype /Image")
        || contains_subslice(dict, b"/Subtype/Image")
        || contains_subslice(dict, b"/DCTDecode")
        || contains_subslice(dict, b"/JPXDecode")
        || contains_subslice(dict, b"/JBIG2Decode")
        || contains_subslice(dict, b"/CCITTFaxDecode")
}

fn is_image_or_binary_stream(dict: &[u8]) -> bool {
    is_image_dict(dict)
        || contains_subslice(dict, b"/Type /XRef")
        || contains_subslice(dict, b"/Type/XRef")
        || contains_subslice(dict, b"/Type /Metadata")
        || contains_subslice(dict, b"/Type/Metadata")
        || contains_subslice(dict, b"/Subtype /XML")
        || contains_subslice(dict, b"/Subtype/XML")
        || contains_subslice(dict, b"/Length1")
        || contains_subslice(dict, b"/FontFile")
}

fn decompress_flate_bounded(data: &[u8], limit: usize) -> Option<Vec<u8>> {
    let mut buf = Vec::new();
    let mut decoder = ZlibDecoder::new(data).take(limit as u64);
    if decoder.read_to_end(&mut buf).is_ok() && !buf.is_empty() {
        return Some(buf);
    }
    // Fallback for raw deflate streams without zlib wrapper.
    buf.clear();
    let mut raw_dec = DeflateDecoder::new(data).take(limit as u64);
    if raw_dec.read_to_end(&mut buf).is_ok() && !buf.is_empty() {
        return Some(buf);
    }
    None
}

#[derive(Debug, Clone)]
enum PdfToken {
    Str(Vec<u8>),
    Array(Vec<PdfToken>),
    Num(f32),
    Name,
    Op(String),
}

fn parse_bt_et_stream(data: &[u8], line_counter: &mut usize) -> (Vec<TextSpan>, String) {
    let mut spans = Vec::new();
    let mut lines: Vec<String> = Vec::new();
    let mut current_line = String::new();

    let mut in_text = false;
    let mut font_size: f32 = 10.0;
    let mut tm_scale: f32 = 1.0;
    let mut last_y: Option<f32> = None;
    let mut operands: Vec<PdfToken> = Vec::new();

    let mut i = 0usize;
    while i < data.len() {
        let Some((tok, next_i)) = next_pdf_token(data, i) else {
            break;
        };
        i = next_i;

        match tok {
            PdfToken::Op(op) => {
                match op.as_str() {
                    "BT" => {
                        in_text = true;
                        tm_scale = 1.0;
                        last_y = None;
                    }
                    "ET" => {
                        if !current_line.trim().is_empty() {
                            lines.push(current_line.trim().to_string());
                            current_line.clear();
                            *line_counter += 1;
                        }
                        in_text = false;
                    }
                    "Tf" if in_text => {
                        if let Some(PdfToken::Num(sz)) = operands.last() {
                            let abs_sz = sz.abs();
                            if abs_sz > 0.0 && abs_sz < 500.0 {
                                font_size = abs_sz;
                            }
                        }
                    }
                    "Tm" if in_text => {
                        let nums: Vec<f32> = operands
                            .iter()
                            .filter_map(|t| match t {
                                PdfToken::Num(n) => Some(*n),
                                _ => None,
                            })
                            .collect();
                        if nums.len() >= 6 {
                            let tail = &nums[nums.len() - 6..];
                            let sx = tail[0].hypot(tail[1]);
                            let sy = tail[2].hypot(tail[3]);
                            let scale = sx.max(sy);
                            if scale > 0.01 && scale < 500.0 {
                                tm_scale = scale;
                            }
                            let y = tail[5];
                            if let Some(py) = last_y {
                                if (y - py).abs() > 1.5 && !current_line.trim().is_empty() {
                                    lines.push(current_line.trim().to_string());
                                    current_line.clear();
                                    *line_counter += 1;
                                }
                            }
                            last_y = Some(y);
                        }
                    }
                    "Td" | "TD" if in_text => {
                        let nums: Vec<f32> = operands
                            .iter()
                            .filter_map(|t| match t {
                                PdfToken::Num(n) => Some(*n),
                                _ => None,
                            })
                            .collect();
                        if nums.len() >= 2 {
                            let ty = nums[nums.len() - 1];
                            if ty.abs() > 1.0 && !current_line.trim().is_empty() {
                                lines.push(current_line.trim().to_string());
                                current_line.clear();
                                *line_counter += 1;
                            }
                        }
                    }
                    "T*" if in_text => {
                        if !current_line.trim().is_empty() {
                            lines.push(current_line.trim().to_string());
                            current_line.clear();
                            *line_counter += 1;
                        }
                    }
                    "Tj" if in_text => {
                        if let Some(PdfToken::Str(bytes)) = operands.last() {
                            let text = decode_pdf_bytes(bytes);
                            let eff = effective_font_size(font_size, tm_scale);
                            push_span_text(
                                &text,
                                eff,
                                *line_counter,
                                &mut spans,
                                &mut current_line,
                            );
                        }
                    }
                    "TJ" if in_text => {
                        if let Some(PdfToken::Array(items)) = operands.last() {
                            let mut combined = String::new();
                            for item in items {
                                match item {
                                    PdfToken::Str(bytes) => {
                                        combined.push_str(&decode_pdf_bytes(bytes));
                                    }
                                    PdfToken::Num(adj)
                                        if *adj <= -120.0
                                            && !combined.is_empty()
                                            && !combined.ends_with(' ') =>
                                    {
                                        combined.push(' ');
                                    }
                                    _ => {}
                                }
                            }
                            let eff = effective_font_size(font_size, tm_scale);
                            push_span_text(
                                &combined,
                                eff,
                                *line_counter,
                                &mut spans,
                                &mut current_line,
                            );
                        }
                    }
                    "'" | "\"" if in_text => {
                        if !current_line.trim().is_empty() {
                            lines.push(current_line.trim().to_string());
                            current_line.clear();
                            *line_counter += 1;
                        }
                        if let Some(PdfToken::Str(bytes)) = operands.last() {
                            let text = decode_pdf_bytes(bytes);
                            let eff = effective_font_size(font_size, tm_scale);
                            push_span_text(
                                &text,
                                eff,
                                *line_counter,
                                &mut spans,
                                &mut current_line,
                            );
                        }
                    }
                    _ => {}
                }
                operands.clear();
            }
            other => {
                if operands.len() < 32 {
                    operands.push(other);
                }
            }
        }
    }

    if !current_line.trim().is_empty() {
        lines.push(current_line.trim().to_string());
    }

    (spans, lines.join("\n"))
}

fn effective_font_size(font_size: f32, tm_scale: f32) -> f32 {
    if font_size > 0.0 {
        font_size * tm_scale
    } else {
        tm_scale
    }
}

fn push_span_text(
    raw: &str,
    font_size: f32,
    line_idx: usize,
    spans: &mut Vec<TextSpan>,
    current_line: &mut String,
) {
    let cleaned: String = raw
        .chars()
        .map(|c| if c.is_control() && c != '\n' { ' ' } else { c })
        .collect();
    if cleaned.trim().is_empty() {
        return;
    }
    if !current_line.is_empty()
        && !current_line.ends_with(' ')
        && !cleaned.starts_with(' ')
        && !contains_cjk(&cleaned)
    {
        current_line.push(' ');
    }
    current_line.push_str(&cleaned);
    spans.push(TextSpan {
        text: cleaned,
        font_size,
        line_idx,
    });
}

fn next_pdf_token(data: &[u8], mut i: usize) -> Option<(PdfToken, usize)> {
    loop {
        while i < data.len() && data[i].is_ascii_whitespace() {
            i += 1;
        }
        if i >= data.len() {
            return None;
        }
        // Skip `%` comment to end of line
        if data[i] == b'%' {
            while i < data.len() && data[i] != b'\n' && data[i] != b'\r' {
                i += 1;
            }
            continue;
        }
        break;
    }

    let b = data[i];
    match b {
        b'(' => {
            if let Some((bytes, next)) = parse_pdf_literal_string(data, i) {
                Some((PdfToken::Str(bytes), next))
            } else {
                Some((PdfToken::Op("(".to_string()), i + 1))
            }
        }
        b'<' => {
            if data.get(i + 1) == Some(&b'<') {
                Some((PdfToken::Op("<<".to_string()), i + 2))
            } else if let Some((bytes, next)) = parse_pdf_hex_string(data, i) {
                Some((PdfToken::Str(bytes), next))
            } else {
                Some((PdfToken::Op("<".to_string()), i + 1))
            }
        }
        b'>' => {
            if data.get(i + 1) == Some(&b'>') {
                Some((PdfToken::Op(">>".to_string()), i + 2))
            } else {
                Some((PdfToken::Op(">".to_string()), i + 1))
            }
        }
        b'[' => {
            let mut items = Vec::new();
            let mut cursor = i + 1;
            while cursor < data.len() {
                while cursor < data.len() && data[cursor].is_ascii_whitespace() {
                    cursor += 1;
                }
                if cursor >= data.len() {
                    break;
                }
                if data[cursor] == b']' {
                    cursor += 1;
                    break;
                }
                if let Some((item, next)) = next_pdf_token(data, cursor) {
                    items.push(item);
                    cursor = next;
                } else {
                    break;
                }
            }
            Some((PdfToken::Array(items), cursor))
        }
        b']' => Some((PdfToken::Op("]".to_string()), i + 1)),
        b'/' => {
            let mut end = i + 1;
            while end < data.len() && !is_pdf_delimiter(data[end]) {
                end += 1;
            }
            Some((PdfToken::Name, end))
        }
        b'\'' | b'"' => Some((PdfToken::Op((b as char).to_string()), i + 1)),
        _ => {
            let start = i;
            let mut end = i;
            while end < data.len() && !is_pdf_delimiter(data[end]) {
                end += 1;
            }
            let word = String::from_utf8_lossy(&data[start..end]);
            if let Ok(num) = word.parse::<f32>() {
                if num.is_finite() {
                    return Some((PdfToken::Num(num), end));
                }
            }
            Some((PdfToken::Op(word.into_owned()), end))
        }
    }
}

fn is_pdf_delimiter(b: u8) -> bool {
    b.is_ascii_whitespace()
        || matches!(
            b,
            b'(' | b')' | b'<' | b'>' | b'[' | b']' | b'{' | b'}' | b'/' | b'%'
        )
}

// ---------------------------------------------------------------------------
// Stage 4: Geometric Largest-Font Title Heuristic
// ---------------------------------------------------------------------------

/// Infers the most likely paper title from opening-page [`TextSpan`]s using
/// largest-font geometric grouping while filtering publisher mastheads and boilerplate.
pub fn infer_largest_font_title(spans: &[TextSpan]) -> Option<String> {
    if spans.is_empty() {
        return None;
    }

    // Aggregate spans by line_idx (weighted average/max font size per line).
    struct LineSummary {
        line_idx: usize,
        text: String,
        font_size: f32,
    }

    let mut lines: Vec<LineSummary> = Vec::new();
    for sp in spans {
        if lines.len() >= 48 && lines.last().is_some_and(|l| l.line_idx != sp.line_idx) {
            break;
        }
        if let Some(last) = lines.last_mut().filter(|l| l.line_idx == sp.line_idx) {
            if !last.text.is_empty()
                && !last.text.ends_with(' ')
                && !sp.text.starts_with(' ')
                && !contains_cjk(&sp.text)
            {
                last.text.push(' ');
            }
            last.text.push_str(sp.text.trim());
            if sp.font_size > last.font_size {
                last.font_size = sp.font_size;
            }
        } else {
            lines.push(LineSummary {
                line_idx: sp.line_idx,
                text: sp.text.trim().to_string(),
                font_size: sp.font_size,
            });
        }
    }

    // Filter out publisher mastheads, section labels, and non-title boilerplate.
    let candidates: Vec<(usize, &LineSummary)> = lines
        .iter()
        .enumerate()
        .filter(|(_, l)| {
            let clean = collapse_ws(&l.text);
            let char_count = clean.chars().count();
            let min_chars = if contains_cjk(&clean) { 4 } else { 8 };
            char_count >= min_chars && char_count <= 260 && !is_masthead_or_boilerplate(&clean)
        })
        .collect();

    if candidates.is_empty() {
        return None;
    }

    let max_font = candidates
        .iter()
        .map(|(_, l)| l.font_size)
        .fold(0.0_f32, f32::max);
    if max_font <= 0.0 {
        return None;
    }

    // Pick the first candidate at or near the largest font size, then merge
    // immediately consecutive title lines of comparable font size.
    let threshold = max_font * 0.88;
    let &(first_pos, first_line) = candidates.iter().find(|(_, l)| l.font_size >= threshold)?;

    let mut parts = vec![collapse_ws(&first_line.text)];
    let mut prev_pos = first_pos;
    for &(pos, line) in &candidates {
        if pos <= first_pos {
            continue;
        }
        if pos == prev_pos + 1 && line.font_size >= threshold && parts.len() < 4 {
            parts.push(collapse_ws(&line.text));
            prev_pos = pos;
        } else if pos > prev_pos + 1 {
            break;
        }
    }

    let joined = if parts.iter().any(|p| contains_cjk(p)) {
        parts.join("")
    } else {
        parts.join(" ")
    };
    let cleaned = clean_title_candidate(&joined);
    if is_plausible_title(&cleaned) {
        Some(cleaned)
    } else {
        None
    }
}

fn is_masthead_or_boilerplate(line: &str) -> bool {
    let lower = line.trim().to_ascii_lowercase();
    if lower.is_empty() {
        return true;
    }
    const EXACT_OR_PREFIX: &[&str] = &[
        "nature",
        "nature medicine",
        "nature materials",
        "nature biotechnology",
        "nature communications",
        "science",
        "cell",
        "the lancet",
        "lancet",
        "new england journal of medicine",
        "nejm",
        "jama",
        "bmj",
        "pnas",
        "plos one",
        "elsevier",
        "springer",
        "wiley",
        "ieee",
        "acm",
        "mdpi",
        "frontiers in",
        "original article",
        "research article",
        "review article",
        "brief communication",
        "short communication",
        "case report",
        "clinical trial",
        "editorial",
        "commentary",
        "perspective",
        "letter to the editor",
        "open access",
        "contents lists available at",
        "journal homepage",
        "check for updates",
        "available online",
        "downloaded from",
        "received ",
        "accepted ",
        "published ",
        "article info",
        "abstract",
        "keywords",
        "doi:",
        "https://doi.org",
        "http://doi.org",
        "arxiv:",
        "copyright",
        "©",
    ];
    for pat in EXACT_OR_PREFIX {
        if lower == *pat || lower.starts_with(pat) {
            return true;
        }
    }
    // CNKI / Wanfang header/boilerplate cues
    if line.starts_with("第") && (line.contains("卷") || line.contains("期")) {
        return true;
    }
    if line.starts_with("摘要")
        || line.starts_with("摘 要")
        || line.starts_with("关键词")
        || line.starts_with("关 键 词")
        || line.starts_with("中图分类号")
        || line.starts_with("收稿日期")
        || line.starts_with("基金项目")
        || line.starts_with("作者简介")
        || line.starts_with("引用格式")
        || line.contains("网络首发")
    {
        return true;
    }
    // Pure journal masthead like "环境科学学报"
    if is_standalone_cn_journal_name(line) {
        return true;
    }
    // Pure numbers/punctuation or URL
    if lower.starts_with("http://") || lower.starts_with("https://") || lower.starts_with("www.") {
        return true;
    }
    !line
        .chars()
        .any(|c| c.is_alphabetic() || contains_cjk(&c.to_string()))
}

// ---------------------------------------------------------------------------
// Stage 5: Identifier Scanners & Chinese CNKI/Wanfang Cues
// ---------------------------------------------------------------------------

/// Scans text for DOI (normalizing full-width punctuation), arXiv, PMID, PMCID, CSTR, and ISBN.
pub fn scan_identifiers_into(text: &str, meta: &mut PdfMetadata) {
    if meta.doi.is_empty() {
        if let Some(doi) = scan_doi(text) {
            meta.doi = doi;
        }
    }
    if meta.arxiv_id.is_empty() {
        if let Some(ax) = scan_arxiv(text) {
            meta.arxiv_id = ax;
        }
    }
    if meta.pmid.is_empty() {
        if let Some(pm) = scan_pmid(text) {
            meta.pmid = pm;
        }
    }
    if meta.pmcid.is_empty() {
        if let Some(pmc) = scan_pmcid(text) {
            meta.pmcid = pmc;
        }
    }
    if meta.cstr.is_empty() {
        if let Some(cstr) = scan_cstr(text) {
            meta.cstr = cstr;
        }
    }
    if meta.isbn.is_empty() {
        if let Some(isbn) = scan_isbn(text) {
            meta.isbn = isbn;
        }
    }
}

/// Normalizes Chinese full-width punctuation (`：／．－—–`) and extracts the first DOI.
pub fn scan_doi(text: &str) -> Option<String> {
    static DOI_RE: OnceLock<Regex> = OnceLock::new();
    let re = DOI_RE.get_or_init(|| Regex::new(r"(?i)\b10\.\d{4,9}/[-._;()/:A-Za-z0-9]+").unwrap());
    let normalized = normalize_fullwidth_punct(text);
    let m = re.find(&normalized)?;
    let cleaned = normalize_doi(m.as_str());
    if cleaned.len() >= 8 && cleaned.starts_with("10.") {
        Some(cleaned)
    } else {
        None
    }
}

/// Extracts the first arXiv identifier from text.
pub fn scan_arxiv(text: &str) -> Option<String> {
    static ARXIV_RE: OnceLock<Regex> = OnceLock::new();
    let re = ARXIV_RE.get_or_init(|| {
        Regex::new(
            r"(?i)(?:arXiv[:\s]+|arxiv\.org/(?:abs|pdf)/)(\d{4}\.\d{4,5}(?:v\d+)?|[a-z-]+(?:\.[A-Z]{2})?/\d{7}(?:v\d+)?)",
        )
        .unwrap()
    });
    let cap = re.captures(text)?;
    let norm = normalize_arxiv_id(&cap[1]);
    if norm.is_empty() {
        None
    } else {
        Some(norm)
    }
}

/// Extracts the first PMID from text.
pub fn scan_pmid(text: &str) -> Option<String> {
    static PMID_RE: OnceLock<Regex> = OnceLock::new();
    let re = PMID_RE.get_or_init(|| {
        Regex::new(r"(?i)(?:\bPMID[:：\s]+|pubmed\.ncbi\.nlm\.nih\.gov/)(\d{6,9})\b").unwrap()
    });
    let cap = re.captures(text)?;
    Some(cap[1].to_string())
}

/// Extracts the first PMCID (`PMC...`) from text.
pub fn scan_pmcid(text: &str) -> Option<String> {
    static PMCID_RE: OnceLock<Regex> = OnceLock::new();
    let re = PMCID_RE.get_or_init(|| Regex::new(r"(?i)\b(PMC\d{6,9})\b").unwrap());
    let cap = re.captures(text)?;
    Some(cap[1].to_ascii_uppercase())
}

/// Normalizes a CSTR string by stripping `CSTR:` / URL prefixes and trailing punctuation.
pub fn normalize_cstr(raw: &str) -> String {
    let norm = normalize_fullwidth_punct(raw);
    let mut cur = norm.trim();
    const PREFIXES: &[&str] = &[
        "https://cstr.cn/",
        "http://cstr.cn/",
        "https://www.cstr.cn/",
        "http://www.cstr.cn/",
        "cstr:",
        "cstr ",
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
    cur.trim_end_matches(['.', ',', ';', ')', ']', '}', '>', '。', '，', '；'])
        .trim()
        .to_string()
}

/// Extracts the first China Science & Technology Resource identifier (`CSTR`).
pub fn scan_cstr(text: &str) -> Option<String> {
    static CSTR_RE: OnceLock<Regex> = OnceLock::new();
    let re = CSTR_RE.get_or_init(|| {
        Regex::new(r"(?i)\bCSTR\s*[:：]\s*(\d{4,6}\.\d{2}\.[A-Za-z0-9._/-]+)").unwrap()
    });
    let normalized = normalize_fullwidth_punct(text);
    let cap = re.captures(&normalized)?;
    let cleaned = normalize_cstr(&cap[1]);
    if cleaned.len() >= 10 {
        Some(cleaned)
    } else {
        None
    }
}

/// Extracts the first ISBN-10 or ISBN-13 from text.
pub fn scan_isbn(text: &str) -> Option<String> {
    static ISBN_RE: OnceLock<Regex> = OnceLock::new();
    let re = ISBN_RE.get_or_init(|| {
        Regex::new(r"(?i)\bISBN(?:-1[03])?[:：\s]+((?:97[89][-\s]?)?\d[-\s\d]{8,14}[\dXx])\b")
            .unwrap()
    });
    let cap = re.captures(text)?;
    let digits: String = cap[1]
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || *c == '-')
        .collect();
    let count = digits.chars().filter(char::is_ascii_alphanumeric).count();
    if count == 10 || count == 13 {
        Some(digits)
    } else {
        None
    }
}

fn normalize_fullwidth_punct(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '：' => out.push(':'),
            '．' => out.push('.'),
            '／' => out.push('/'),
            '－' | '—' | '–' => out.push('-'),
            '　' => out.push(' '),
            other => out.push(other),
        }
    }
    out
}

fn parse_cnki_cues(text: &str, meta: &mut PdfMetadata) -> bool {
    static VOL_ISSUE_RE: OnceLock<Regex> = OnceLock::new();
    static ISSUE_ONLY_RE: OnceLock<Regex> = OnceLock::new();
    static YEAR_CN_RE: OnceLock<Regex> = OnceLock::new();
    static COMPACT_CN_CITE_RE: OnceLock<Regex> = OnceLock::new();
    static ABSTRACT_CN_RE: OnceLock<Regex> = OnceLock::new();
    static KEYWORDS_CN_RE: OnceLock<Regex> = OnceLock::new();

    let vol_issue_re = VOL_ISSUE_RE
        .get_or_init(|| Regex::new(r"第\s*(\d{1,4})\s*卷\s*(?:第\s*(\d{1,3})\s*期)?").unwrap());
    let issue_only_re = ISSUE_ONLY_RE
        .get_or_init(|| Regex::new(r"(?:(\d{4})\s*年\s*)?第\s*(\d{1,3})\s*期").unwrap());
    let year_cn_re = YEAR_CN_RE.get_or_init(|| Regex::new(r"((?:19|20)\d{2})\s*年").unwrap());
    let compact_re = COMPACT_CN_CITE_RE.get_or_init(|| {
        Regex::new(r"((?:19|20)\d{2})\s*[,，]\s*(\d{1,4})\s*[\(（]\s*(\d{1,3})\s*[\)）]\s*(?:[:：]\s*(\d{1,5}\s*[-–—~]\s*\d{1,5}))?").unwrap()
    });
    let abs_re =
        ABSTRACT_CN_RE.get_or_init(|| Regex::new(r"(?:摘\s*要|内容提要)\s*[:：]\s*(.+)").unwrap());
    let kw_re = KEYWORDS_CN_RE
        .get_or_init(|| Regex::new(r"(?:关\s*键\s*词|主题词)\s*[:：]\s*([^\n]+)").unwrap());

    let mut matched_any = false;

    if let Some(cap) = vol_issue_re.captures(text) {
        if meta.volume.is_empty() {
            meta.volume = cap[1].to_string();
            matched_any = true;
        }
        if meta.issue.is_empty() {
            if let Some(iss) = cap.get(2) {
                meta.issue = iss.as_str().to_string();
                matched_any = true;
            }
        }
    } else if let Some(cap) = issue_only_re.captures(text) {
        if meta.year == 0 {
            if let Some(y) = cap.get(1).and_then(|m| m.as_str().parse::<i32>().ok()) {
                meta.year = y;
                matched_any = true;
            }
        }
        if meta.issue.is_empty() {
            meta.issue = cap[2].to_string();
            matched_any = true;
        }
    }

    if let Some(cap) = compact_re.captures(text) {
        if meta.year == 0 {
            if let Ok(y) = cap[1].parse::<i32>() {
                meta.year = y;
                matched_any = true;
            }
        }
        if meta.volume.is_empty() {
            meta.volume = cap[2].to_string();
            matched_any = true;
        }
        if meta.issue.is_empty() {
            meta.issue = cap[3].to_string();
            matched_any = true;
        }
        if meta.pages.is_empty() {
            if let Some(pg) = cap.get(4) {
                meta.pages = pg.as_str().replace(['–', '—', '~'], "-").replace(' ', "");
                matched_any = true;
            }
        }
    }

    if meta.year == 0 {
        if let Some(cap) = year_cn_re.captures(text) {
            if let Ok(y) = cap[1].parse::<i32>() {
                meta.year = y;
                matched_any = true;
            }
        }
    }

    // Extract Chinese abstract (may span multiple lines until 关键词 / Abstract / blank line).
    if meta.abstract_text.is_empty() {
        let lines: Vec<&str> = text.lines().collect();
        for (idx, line) in lines.iter().enumerate() {
            if let Some(cap) = abs_re.captures(line) {
                let mut acc = cap[1].trim().to_string();
                for next in lines.iter().skip(idx + 1).take(12) {
                    let t = next.trim();
                    if t.is_empty()
                        || t.starts_with("关键词")
                        || t.starts_with("关 键 词")
                        || t.starts_with("中图分类号")
                        || t.starts_with("文献标志码")
                        || t.starts_with("Abstract")
                        || t.starts_with("DOI")
                        || t.starts_with("CSTR")
                    {
                        break;
                    }
                    acc.push_str(t);
                }
                if !acc.is_empty() {
                    meta.abstract_text = acc;
                    matched_any = true;
                }
                break;
            }
        }
    }

    // Extract Chinese keywords.
    if meta.keywords.is_empty() {
        if let Some(cap) = kw_re.captures(text) {
            let list = split_keywords(&cap[1]);
            if !list.is_empty() {
                meta.keywords = list;
                matched_any = true;
            }
        }
    }

    // Extract Chinese journal name from opening lines (e.g., 环境科学学报, 地理研究, 科学通报).
    if meta.journal.is_empty() {
        for line in text.lines().take(15) {
            if let Some(jname) = extract_cn_journal_from_line(line) {
                if !jname.eq_ignore_ascii_case(&meta.title) {
                    meta.journal = jname;
                    matched_any = true;
                    break;
                }
            }
        }
    }

    if matched_any && contains_cjk(text) {
        meta.language = "zh".to_string();
    }
    matched_any
}

fn is_standalone_cn_journal_name(line: &str) -> bool {
    let trimmed = line.trim();
    let char_len = trimmed.chars().count();
    if !(3..=18).contains(&char_len) {
        return false;
    }
    if !trimmed
        .chars()
        .all(|c| contains_cjk(&c.to_string()) || c == '(' || c == ')' || c == '（' || c == '）')
    {
        return false;
    }
    if trimmed.contains('的') {
        return false;
    }
    const SUFFIXES: &[&str] = &[
        "学报", "杂志", "通报", "期刊", "评论", "科学", "工程", "医学", "药学", "研究", "进展",
    ];
    SUFFIXES.iter().any(|suf| trimmed.ends_with(suf))
}

fn extract_cn_journal_from_line(line: &str) -> Option<String> {
    static CN_JOURNAL_RE: OnceLock<Regex> = OnceLock::new();
    let re = CN_JOURNAL_RE.get_or_init(|| {
        Regex::new(r"([\p{Han}]{2,14}(?:学报|杂志|通报|期刊|评论|科学|工程|研究|进展))").unwrap()
    });
    for cap in re.captures_iter(line) {
        let cand = cap[1].trim();
        let len = cand.chars().count();
        if !(3..=18).contains(&len) {
            continue;
        }
        // Reject sentence/title phrases that happen to end in `研究` or `进展`
        if cand.contains('的')
            || cand.starts_with("基于")
            || cand.starts_with("关于")
            || cand.starts_with("新型")
            || cand.ends_with("研究进展")
            || cand.ends_with("实验研究")
            || cand.ends_with("临床研究")
            || cand.ends_with("机制研究")
            || cand.ends_with("应用研究")
        {
            continue;
        }
        return Some(cand.to_string());
    }
    None
}

// ---------------------------------------------------------------------------
// Stage 6: Zero-Orphan Filename Fallback
// ---------------------------------------------------------------------------

struct FilenameFallback {
    year: Option<i32>,
    author: Option<String>,
    title: String,
}

fn parse_filename_fallback(filename: &str) -> FilenameFallback {
    let base = Path::new(filename)
        .file_stem()
        .and_then(|s| s.to_str())
        .unwrap_or(filename)
        .trim();

    if base.is_empty() {
        return FilenameFallback {
            year: None,
            author: None,
            title: "Untitled PDF".to_string(),
        };
    }

    // Case 1: Explicit `" - "` delimiter (e.g. `2025 - Zhang - Hydrogel Review`).
    if base.contains(" - ") {
        let segs: Vec<&str> = base
            .split(" - ")
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .collect();
        let mut year: Option<i32> = None;
        let mut rest: Vec<&str> = Vec::new();
        for seg in segs {
            let unbracketed = seg.trim_matches(['[', ']', '(', ')']);
            if year.is_none() {
                if let Some(y) = parse_year_token(unbracketed) {
                    year = Some(y);
                    continue;
                }
            }
            rest.push(seg);
        }
        if rest.len() >= 2 && looks_like_author_segment(rest[0]) {
            let author = rest[0].to_string();
            let title = clean_filename_title(&rest[1..].join(" - "));
            return FilenameFallback {
                year,
                author: Some(author),
                title,
            };
        }
        let title = clean_filename_title(&rest.join(" - "));
        return FilenameFallback {
            year,
            author: None,
            title: if title.is_empty() {
                clean_filename_title(base)
            } else {
                title
            },
        };
    }

    // Case 2: Underscore / whitespace tokenized filename (e.g. `2025_Zhang_Hydrogel_Review`).
    let normalized = base.replace(['[', ']', '(', ')'], " ");
    let raw_tokens: Vec<&str> = normalized
        .split(|c: char| c == '_' || c.is_whitespace())
        .filter(|t| !t.is_empty())
        .collect();

    if raw_tokens.is_empty() {
        return FilenameFallback {
            year: None,
            author: None,
            title: clean_filename_title(base),
        };
    }

    let mut year: Option<i32> = None;
    let mut author: Option<String> = None;
    let mut title_tokens: Vec<&str> = Vec::new();

    // Pattern A: `2025_Zhang_Hydrogel_Review`
    if let Some(y) = parse_year_token(raw_tokens[0]) {
        year = Some(y);
        let tail = &raw_tokens[1..];
        if tail.len() >= 3 && looks_like_surname_token(tail[0]) {
            author = Some(tail[0].to_string());
            title_tokens.extend_from_slice(&tail[1..]);
        } else {
            title_tokens.extend_from_slice(tail);
        }
    }
    // Pattern B: `Zhang_2025_Hydrogel_Review`
    else if raw_tokens.len() >= 3 && parse_year_token(raw_tokens[1]).is_some() {
        year = parse_year_token(raw_tokens[1]);
        if looks_like_surname_token(raw_tokens[0]) {
            author = Some(raw_tokens[0].to_string());
            title_tokens.extend_from_slice(&raw_tokens[2..]);
        } else {
            title_tokens.push(raw_tokens[0]);
            title_tokens.extend_from_slice(&raw_tokens[2..]);
        }
    }
    // Pattern C: `Zhang2025_Hydrogel_Review`
    else if let Some((auth_part, y)) = split_author_year_token(raw_tokens[0]) {
        year = Some(y);
        if !auth_part.is_empty() && raw_tokens.len() >= 2 {
            author = Some(auth_part.to_string());
            title_tokens.extend_from_slice(&raw_tokens[1..]);
        } else {
            title_tokens.extend_from_slice(&raw_tokens);
        }
    } else {
        // Extract trailing year if present (`Hydrogel_Review_2025`)
        if raw_tokens.len() >= 2 {
            if let Some(y) = parse_year_token(raw_tokens[raw_tokens.len() - 1]) {
                year = Some(y);
                title_tokens.extend_from_slice(&raw_tokens[..raw_tokens.len() - 1]);
            } else {
                title_tokens.extend_from_slice(&raw_tokens);
            }
        } else {
            title_tokens.extend_from_slice(&raw_tokens);
        }
    }

    let title = clean_filename_title(&title_tokens.join(" "));
    FilenameFallback {
        year,
        author,
        title: if title.is_empty() {
            clean_filename_title(base)
        } else {
            title
        },
    }
}

fn parse_year_token(tok: &str) -> Option<i32> {
    if tok.len() == 4 && tok.bytes().all(|b| b.is_ascii_digit()) {
        if let Ok(y) = tok.parse::<i32>() {
            if (1900..=2100).contains(&y) {
                return Some(y);
            }
        }
    }
    None
}

fn split_author_year_token(tok: &str) -> Option<(&str, i32)> {
    if tok.len() < 6 {
        return None;
    }
    let split_at = tok.len() - 4;
    if !tok.is_char_boundary(split_at) {
        return None;
    }
    let y = parse_year_token(&tok[split_at..])?;
    let prefix = &tok[..split_at];
    if looks_like_surname_token(prefix) {
        Some((prefix, y))
    } else {
        None
    }
}

fn looks_like_author_segment(seg: &str) -> bool {
    let words: Vec<&str> = seg.split_whitespace().collect();
    !words.is_empty() && words.len() <= 4 && looks_like_surname_token(words[0])
}

fn looks_like_surname_token(tok: &str) -> bool {
    let trimmed = tok.trim();
    if trimmed.is_empty() || trimmed.len() > 24 {
        return false;
    }
    if contains_cjk(trimmed) {
        let count = trimmed.chars().count();
        return (2..=4).contains(&count);
    }
    let mut chars = trimmed.chars();
    let first = match chars.next() {
        Some(c) if c.is_ascii_uppercase() => c,
        _ => return false,
    };
    let _ = first;
    if !chars.all(|c| c.is_ascii_lowercase() || c == '-') {
        return false;
    }
    const NON_SURNAME_WORDS: &[&str] = &[
        "the",
        "and",
        "for",
        "from",
        "with",
        "into",
        "over",
        "under",
        "toward",
        "towards",
        "using",
        "via",
        "novel",
        "new",
        "deep",
        "smart",
        "high",
        "low",
        "multi",
        "self",
        "review",
        "survey",
        "study",
        "analysis",
        "design",
        "model",
        "method",
        "clinical",
        "global",
        "local",
        "rapid",
        "direct",
        "single",
        "double",
        "tunable",
        "dynamic",
        "machine",
        "neural",
        "large",
        "small",
        "open",
        "fast",
        "robust",
        "scalable",
        "efficient",
        "automated",
        "autonomous",
        "unified",
        "integrated",
        "enhanced",
    ];
    !NON_SURNAME_WORDS.contains(&trimmed.to_ascii_lowercase().as_str())
}

fn clean_filename_title(raw: &str) -> String {
    let spaced = raw.replace('_', " ");
    collapse_ws(&spaced)
}

// ---------------------------------------------------------------------------
// Shared String / XML / Date Helpers
// ---------------------------------------------------------------------------

fn count_meaningful_chars(s: &str) -> usize {
    s.chars()
        .filter(|c| c.is_alphanumeric() || contains_cjk(&c.to_string()))
        .count()
}

fn clean_title_candidate(raw: &str) -> String {
    collapse_ws(raw)
        .trim_matches(|c| matches!(c, '"' | '\'' | ' ' | '\t' | '\n' | '\r'))
        .to_string()
}

fn is_plausible_title(s: &str) -> bool {
    let trimmed = s.trim();
    let char_count = trimmed.chars().count();
    let min_len = if contains_cjk(trimmed) { 3 } else { 4 };
    if char_count < min_len || char_count > 350 {
        return false;
    }
    let lower = trimmed.to_ascii_lowercase();
    if lower == "untitled"
        || lower == "document"
        || lower.starts_with("microsoft word -")
        || lower.starts_with("microsoft powerpoint -")
        || lower.starts_with("doi:")
        || lower.ends_with(".doc")
        || lower.ends_with(".docx")
        || lower.ends_with(".tex")
        || lower.ends_with(".indd")
        || lower.ends_with(".pdf")
    {
        return false;
    }
    // Reject Elsevier/Wiley PII strings like `S0140673624001234`
    if !trimmed.contains(' ')
        && trimmed.len() >= 10
        && trimmed.starts_with('S')
        && trimmed[1..].bytes().all(|b| b.is_ascii_alphanumeric())
    {
        return false;
    }
    true
}

fn split_author_field(raw: &str) -> Vec<String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Vec::new();
    }
    let parts: Vec<&str> = if trimmed.contains(';') || trimmed.contains('；') {
        trimmed.split([';', '；']).collect()
    } else if trimmed.contains('、') {
        trimmed.split('、').collect()
    } else if trimmed.contains(" and ") || trimmed.contains(" AND ") {
        trimmed
            .split(" and ")
            .flat_map(|s| s.split(" AND "))
            .collect()
    } else if trimmed.matches(',').count() >= 2 {
        // Multiple commas: treat as comma-separated full names unless alternating `Last, First`
        let segs: Vec<&str> = trimmed.split(',').map(str::trim).collect();
        if segs.iter().all(|s| s.contains(' ') || contains_cjk(s)) {
            segs
        } else {
            vec![trimmed]
        }
    } else if trimmed.contains('，') {
        trimmed.split('，').collect()
    } else {
        vec![trimmed]
    };

    parts
        .into_iter()
        .map(collapse_ws)
        .filter(|s| !s.is_empty() && !s.eq_ignore_ascii_case("et al.") && s != "等")
        .collect()
}

fn split_keywords(raw: &str) -> Vec<String> {
    let cleaned = raw.trim().trim_end_matches(['.', '。', ';', '；']);
    let has_delims = cleaned.contains([';', '；', ',', '，', '、']);
    let parts: Vec<&str> = if has_delims {
        cleaned.split([';', '；', ',', '，', '、']).collect()
    } else {
        cleaned.split("  ").collect()
    };
    let mut out = Vec::new();
    for p in parts {
        let item = collapse_ws(p);
        if !item.is_empty() && !out.iter().any(|e: &String| e.eq_ignore_ascii_case(&item)) {
            out.push(item);
        }
    }
    out
}

pub(crate) fn parse_date_string(raw: &str) -> (i32, String) {
    let s = raw.trim().trim_start_matches("D:").trim_start_matches("d:");
    if s.len() >= 4 && s.as_bytes()[..4].iter().all(u8::is_ascii_digit) {
        if let Ok(year) = s[..4].parse::<i32>() {
            if (1500..=2200).contains(&year) {
                // ISO `YYYY-MM-DD` or `YYYY/MM/DD`
                if s.len() >= 10
                    && matches!(s.as_bytes()[4], b'-' | b'/')
                    && matches!(s.as_bytes()[7], b'-' | b'/')
                    && s.as_bytes()[5..7].iter().all(u8::is_ascii_digit)
                    && s.as_bytes()[8..10].iter().all(u8::is_ascii_digit)
                {
                    return (year, format!("{}-{}-{}", &s[..4], &s[5..7], &s[8..10]));
                }
                // PDF compact `YYYYMMDD...`
                if s.len() >= 8 && s.as_bytes()[4..8].iter().all(u8::is_ascii_digit) {
                    let month = &s[4..6];
                    let day = &s[6..8];
                    if (1..=12).contains(&month.parse::<u32>().unwrap_or(0))
                        && (1..=31).contains(&day.parse::<u32>().unwrap_or(0))
                    {
                        return (year, format!("{}-{month}-{day}", &s[..4]));
                    }
                }
                // `YYYY-MM`
                if s.len() >= 7
                    && matches!(s.as_bytes()[4], b'-' | b'/')
                    && s.as_bytes()[5..7].iter().all(u8::is_ascii_digit)
                {
                    return (year, format!("{}-{}", &s[..4], &s[5..7]));
                }
                return (year, year.to_string());
            }
        }
    }
    // Fallback: locate any 4-digit year `19xx` / `20xx`
    static YEAR_RE: OnceLock<Regex> = OnceLock::new();
    let re = YEAR_RE.get_or_init(|| Regex::new(r"\b((?:19|20)\d{2})\b").unwrap());
    if let Some(cap) = re.captures(s) {
        if let Ok(year) = cap[1].parse::<i32>() {
            return (year, year.to_string());
        }
    }
    (0, String::new())
}

pub(crate) fn xml_unescape(s: &str) -> String {
    if !s.contains('&') {
        return s.to_string();
    }
    let mut out = String::with_capacity(s.len());
    let bytes = s.as_bytes();
    let mut i = 0usize;
    while i < bytes.len() {
        if bytes[i] == b'&' {
            if let Some(semi) = s[i..].find(';') {
                if semi <= 12 {
                    let entity = &s[i + 1..i + semi];
                    if let Some(decoded) = decode_xml_entity(entity) {
                        out.push_str(&decoded);
                        i += semi + 1;
                        continue;
                    }
                }
            }
        }
        let ch = s[i..].chars().next().unwrap();
        out.push(ch);
        i += ch.len_utf8();
    }
    out
}

fn decode_xml_entity(entity: &str) -> Option<String> {
    match entity {
        "amp" => Some("&".to_string()),
        "lt" => Some("<".to_string()),
        "gt" => Some(">".to_string()),
        "quot" => Some("\"".to_string()),
        "apos" => Some("'".to_string()),
        "nbsp" => Some(" ".to_string()),
        "ndash" => Some("\u{2013}".to_string()),
        "mdash" => Some("\u{2014}".to_string()),
        "lsquo" => Some("\u{2018}".to_string()),
        "rsquo" => Some("\u{2019}".to_string()),
        "ldquo" => Some("\u{201C}".to_string()),
        "rdquo" => Some("\u{201D}".to_string()),
        _ if entity.starts_with("#x") || entity.starts_with("#X") => {
            u32::from_str_radix(&entity[2..], 16)
                .ok()
                .and_then(char::from_u32)
                .map(|c| c.to_string())
        }
        _ if entity.starts_with('#') => entity[1..]
            .parse::<u32>()
            .ok()
            .and_then(char::from_u32)
            .map(|c| c.to_string()),
        _ => None,
    }
}

pub(crate) fn strip_xml_tags(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut in_tag = false;
    for ch in s.chars() {
        match ch {
            '<' => in_tag = true,
            '>' => {
                in_tag = false;
                out.push(' ');
            }
            _ if !in_tag => out.push(ch),
            _ => {}
        }
    }
    out
}

pub(crate) fn collapse_ws(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut prev_space = true;
    for ch in s.chars() {
        if ch.is_whitespace() {
            if !prev_space {
                out.push(' ');
                prev_space = true;
            }
        } else {
            out.push(ch);
            prev_space = false;
        }
    }
    out.trim_end().to_string()
}

fn truncate_utf8(s: &str, max_bytes: usize) -> String {
    if s.len() <= max_bytes {
        return s.to_string();
    }
    let mut end = max_bytes;
    while end > 0 && !s.is_char_boundary(end) {
        end -= 1;
    }
    s[..end].to_string()
}

fn push_source(sources: &mut Vec<String>, src: &str) {
    if !sources.iter().any(|s| s == src) {
        sources.push(src.to_string());
    }
}

fn find_subslice(haystack: &[u8], needle: &[u8]) -> Option<usize> {
    if needle.is_empty() || needle.len() > haystack.len() {
        return None;
    }
    haystack.windows(needle.len()).position(|w| w == needle)
}

fn rfind_subslice(haystack: &[u8], needle: &[u8]) -> Option<usize> {
    if needle.is_empty() || needle.len() > haystack.len() {
        return None;
    }
    haystack.windows(needle.len()).rposition(|w| w == needle)
}

fn contains_subslice(haystack: &[u8], needle: &[u8]) -> bool {
    find_subslice(haystack, needle).is_some()
}
