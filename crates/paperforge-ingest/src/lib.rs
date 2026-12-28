//! Zero-orphan PDF/HTML/batch ingest engine for PaperForge Desktop.
//!
//! Combines:
//! - Pure-Rust bounded-memory PDF metadata & opening-page stream parser ([`pdfmeta`])
//! - 7-layer HTML Clipper metadata & PDF link extractor ([`htmlmeta`])
//! - Multi-format bibliographic batch parser ([`formats`]: BibTeX, RIS, CSL-JSON, EndNote, IDs, GB/T 7714 & APA)
//! - Concurrent federated scholarly resolver ([`resolver`]: OpenAlex, Crossref, arXiv, Europe PMC + EasyScholar `.cc` 4-layer anti-ban)
//! - Zero-orphan ingest pipeline ([`pipeline`]: [`IngestPipeline`])
//! - PaperForge SDK Protocol 0.1.0 [`ToolAdapter`](paperforge_sdk::ToolAdapter) ([`adapter`]: [`IngestAdapter`])

pub mod adapter;
pub mod formats;
pub mod htmlmeta;
pub mod pdfmeta;
pub mod pipeline;
pub mod resolver;

pub use adapter::{IngestAdapter, INGEST_OPERATIONS};
pub use formats::{
    detect_format, parse_batch_input, parse_bibtex, parse_csl_json, parse_endnote,
    parse_identifier_lines, parse_reference_list, parse_ris, InputFormat,
};
pub use htmlmeta::{extract_html_metadata, html_unescape, resolve_url, HtmlExtractResult};
pub use pdfmeta::{
    infer_largest_font_title, normalize_cstr, parse_pdf_bytes, parse_pdf_file, parse_pdf_slice,
    scan_arxiv, scan_cstr, scan_doi, scan_isbn, scan_pmcid, scan_pmid, PdfMetadata, TextSpan,
    MAX_DECOMPRESSED_BYTES, MAX_HEAD_BYTES, MAX_STREAMS, MAX_TAIL_BYTES,
};
pub use pipeline::{
    BatchIngestResult, ClipperPreview, ClipperRequest, IngestOptions, IngestPipeline, IngestResult,
};
pub use resolver::{
    merge_paper_enrichment, reconstruct_openalex_abstract, ResolvedPaper, Resolver, ResolverConfig,
};

use paperforge_library::LibraryError;
use paperforge_sdk::SdkError;
use thiserror::Error;

/// Unified error type returned by `paperforge-ingest` operations.
#[derive(Debug, Error)]
pub enum IngestError {
    #[error("invalid input: {0}")]
    InvalidInput(String),
    #[error("not found: {0}")]
    NotFound(String),
    #[error("io error: {0}")]
    Io(#[from] std::io::Error),
    #[error("json error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("library error: {0}")]
    Library(#[from] LibraryError),
    #[error("http error: {0}")]
    Http(String),
    #[error("{0}")]
    Other(String),
}

impl From<IngestError> for SdkError {
    fn from(err: IngestError) -> Self {
        match err {
            IngestError::InvalidInput(msg) => SdkError::InvalidInput(msg),
            IngestError::NotFound(msg) => SdkError::NotFound(msg),
            IngestError::Io(e) => SdkError::Io(e),
            IngestError::Json(e) => SdkError::Json(e),
            IngestError::Library(e) => e.into(),
            IngestError::Http(msg) => SdkError::Internal(msg),
            IngestError::Other(msg) => SdkError::Internal(msg),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use flate2::write::ZlibEncoder;
    use flate2::Compression;
    use paperforge_library::{ArchiveMode, ItemType, LibraryStore, Paper};
    use paperforge_sdk::{
        ClientConfig, Event, PaperForgeClient, RunOptions, ToolRequest, EVENT_STATE_DONE,
        PROTOCOL_VERSION, STATUS_SUCCEEDED,
    };
    use std::fs;
    use std::io::{Read, Write};
    use std::net::{SocketAddr, TcpListener, TcpStream};
    use std::path::PathBuf;
    use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering};
    use std::sync::Arc;
    use std::thread::JoinHandle;
    use std::time::Duration;

    static TEST_DIR_SEQ: AtomicU64 = AtomicU64::new(1);

    struct TempDir {
        path: PathBuf,
    }

    impl TempDir {
        fn new(label: &str) -> Self {
            let seq = TEST_DIR_SEQ.fetch_add(1, Ordering::Relaxed);
            let path = std::env::temp_dir().join(format!(
                "paperforge-ingest-test-{label}-{}-{seq}",
                std::process::id()
            ));
            let _ = fs::remove_dir_all(&path);
            fs::create_dir_all(&path).unwrap();
            Self { path }
        }
    }

    impl Drop for TempDir {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.path);
        }
    }

    type MockHandler = dyn Fn(&str) -> (u16, &'static str, String) + Send + Sync;

    /// Lightweight stdlib `TcpListener` mock HTTP server for 100% offline tests.
    struct MockHttpServer {
        addr: SocketAddr,
        stop: Arc<AtomicBool>,
        hits: Arc<AtomicUsize>,
        handle: Option<JoinHandle<()>>,
    }

    impl MockHttpServer {
        fn start<F>(handler: F) -> Self
        where
            F: Fn(&str) -> (u16, &'static str, String) + Send + Sync + 'static,
        {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let addr = listener.local_addr().unwrap();
            let stop = Arc::new(AtomicBool::new(false));
            let hits = Arc::new(AtomicUsize::new(0));
            let handler: Arc<MockHandler> = Arc::new(handler);

            let stop_bg = Arc::clone(&stop);
            let hits_bg = Arc::clone(&hits);
            let handle = std::thread::spawn(move || {
                for incoming in listener.incoming() {
                    if stop_bg.load(Ordering::Relaxed) {
                        break;
                    }
                    let Ok(mut stream) = incoming else {
                        continue;
                    };
                    let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
                    let mut req_buf = [0u8; 8192];
                    let Ok(n) = stream.read(&mut req_buf) else {
                        continue;
                    };
                    if n == 0 {
                        continue;
                    }
                    let req_str = String::from_utf8_lossy(&req_buf[..n]);
                    let first_line = req_str.lines().next().unwrap_or("");
                    let path = first_line.split_whitespace().nth(1).unwrap_or("/");
                    if path == "/__shutdown__" {
                        break;
                    }
                    hits_bg.fetch_add(1, Ordering::SeqCst);
                    let (status, content_type, body) = handler(path);
                    let reason = match status {
                        200 => "OK",
                        403 => "Forbidden",
                        404 => "Not Found",
                        429 => "Too Many Requests",
                        500 => "Internal Server Error",
                        _ => "Status",
                    };
                    let resp = format!(
                        "HTTP/1.1 {status} {reason}\r\nContent-Type: {content_type}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    let _ = stream.flush();
                }
            });

            Self {
                addr,
                stop,
                hits,
                handle: Some(handle),
            }
        }

        fn base_url(&self) -> String {
            format!("http://{}", self.addr)
        }

        fn hit_count(&self) -> usize {
            self.hits.load(Ordering::SeqCst)
        }
    }

    impl Drop for MockHttpServer {
        fn drop(&mut self) {
            self.stop.store(true, Ordering::SeqCst);
            if let Ok(mut s) = TcpStream::connect(self.addr) {
                let _ = s.write_all(b"GET /__shutdown__ HTTP/1.1\r\nHost: localhost\r\n\r\n");
            }
            if let Some(h) = self.handle.take() {
                let _ = h.join();
            }
        }
    }

    fn zlib_compress(input: &[u8]) -> Vec<u8> {
        let mut enc = ZlibEncoder::new(Vec::new(), Compression::default());
        enc.write_all(input).unwrap();
        enc.finish().unwrap()
    }

    fn build_synthetic_pdf(
        xmp: Option<&str>,
        info_dict: Option<&str>,
        flate_content_stream: Option<&[u8]>,
        include_image_xobject: bool,
    ) -> Vec<u8> {
        let mut pdf = Vec::new();
        pdf.extend_from_slice(b"%PDF-1.7\n%\xE2\xE3\xCF\xD3\n");

        if let Some(xmp_xml) = xmp {
            pdf.extend_from_slice(
                format!(
                    "1 0 obj\n<< /Type /Metadata /Subtype /XML /Length {} >>\nstream\n{xmp_xml}\nendstream\nendobj\n",
                    xmp_xml.len()
                )
                .as_bytes(),
            );
        }

        if let Some(content) = flate_content_stream {
            let compressed = zlib_compress(content);
            pdf.extend_from_slice(
                format!(
                    "2 0 obj\n<< /Filter /FlateDecode /Length {} >>\nstream\n",
                    compressed.len()
                )
                .as_bytes(),
            );
            pdf.extend_from_slice(&compressed);
            pdf.extend_from_slice(b"\nendstream\nendobj\n");
        }

        if include_image_xobject {
            let fake_jpeg = b"\xFF\xD8\xFF\xE0FAKE_SCANNED_IMAGE_BYTES\xFF\xD9";
            pdf.extend_from_slice(
                format!(
                    "3 0 obj\n<< /Type /XObject /Subtype /Image /Width 1654 /Height 2339 /Filter /DCTDecode /Length {} >>\nstream\n",
                    fake_jpeg.len()
                )
                .as_bytes(),
            );
            pdf.extend_from_slice(fake_jpeg);
            pdf.extend_from_slice(b"\nendstream\nendobj\n");
        }

        if let Some(info) = info_dict {
            pdf.extend_from_slice(format!("4 0 obj\n<< {info} >>\nendobj\n").as_bytes());
        }

        pdf.extend_from_slice(b"%%EOF\n");
        pdf
    }

    fn mock_scholarly_resolver_config(base: &str) -> ResolverConfig {
        ResolverConfig {
            openalex_base_url: format!("{base}/openalex"),
            crossref_base_url: format!("{base}/crossref"),
            europepmc_base_url: format!("{base}/europepmc"),
            arxiv_base_url: format!("{base}/arxiv"),
            unpaywall_base_url: format!("{base}/unpaywall"),
            unpaywall_email: String::new(),
            easyscholar_base_url: format!("{base}/easyscholar"),
            easyscholar_secret_key: "test-secret".to_string(),
            timeout: Duration::from_secs(5),
            easyscholar_min_interval: Duration::ZERO,
            user_agent: "PaperForge-Test/0.1".to_string(),
        }
    }

    fn start_full_mock_scholarly_server() -> (MockHttpServer, Arc<AtomicUsize>) {
        let es_hits = Arc::new(AtomicUsize::new(0));
        let es_hits_bg = Arc::clone(&es_hits);

        let server = MockHttpServer::start(move |path| {
            if path.starts_with("/openalex/works/https://doi.org/10.1038/s41563-025-02104-x") {
                let body = r#"{
                    "title": "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair",
                    "publication_year": 2025,
                    "publication_date": "2025-03-14",
                    "doi": "https://doi.org/10.1038/s41563-025-02104-x",
                    "type": "article",
                    "cited_by_count": 48,
                    "ids": {
                        "doi": "https://doi.org/10.1038/s41563-025-02104-x",
                        "pmid": "https://pubmed.ncbi.nlm.nih.gov/39812041",
                        "pmcid": "https://www.ncbi.nlm.nih.gov/pmc/articles/PMC11982011"
                    },
                    "authorships": [
                        { "author": { "display_name": "Alice Smith", "orcid": "https://orcid.org/0000-0002-1825-0097" } },
                        { "author": { "display_name": "Wei Chen", "orcid": "https://orcid.org/0000-0001-5109-3700" } }
                    ],
                    "primary_location": {
                        "pdf_url": "https://example.org/oa/hydrogel-2025.pdf",
                        "source": {
                            "display_name": "Nature Materials",
                            "issn_l": "1476-1122",
                            "host_organization_name": "Springer Nature"
                        }
                    },
                    "biblio": { "volume": "24", "issue": "3", "first_page": "412", "last_page": "424" },
                    "abstract_inverted_index": {
                        "Matrix": [0],
                        "viscoelasticity": [1],
                        "accelerates": [2],
                        "bone": [3],
                        "repair": [4],
                        "via": [5],
                        "YAP/TAZ": [6],
                        "signaling.": [7]
                    }
                }"#;
                return (200, "application/json", body.to_string());
            }

            if path.starts_with("/crossref/works/10.1038/s41563-025-02104-x") {
                let body = r#"{
                    "status": "ok",
                    "message": {
                        "DOI": "10.1038/s41563-025-02104-x",
                        "type": "journal-article",
                        "title": ["Tunable Viscoelastic Hydrogels for Accelerated Bone Repair"],
                        "container-title": ["Nature Materials"],
                        "short-container-title": ["Nat. Mater."],
                        "volume": "24",
                        "issue": "3",
                        "page": "412-424",
                        "ISSN": ["1476-1122"],
                        "publisher": "Springer Science and Business Media LLC",
                        "is-referenced-by-count": 45,
                        "published-print": { "date-parts": [[2025, 3, 14]] },
                        "author": [
                            { "family": "Smith", "given": "Alice", "ORCID": "https://orcid.org/0000-0002-1825-0097" },
                            { "family": "Chen", "given": "Wei" }
                        ]
                    }
                }"#;
                return (200, "application/json", body.to_string());
            }

            if path.starts_with("/openalex/works?search=") {
                // Includes an Erratum (must be skipped!) and the true work
                let body = r#"{
                    "results": [
                        {
                            "title": "Author Correction: Tunable Viscoelastic Hydrogels for Accelerated Bone Repair",
                            "publication_year": 2025,
                            "doi": "https://doi.org/10.1038/erratum-9999",
                            "authorships": [{ "author": { "display_name": "Alice Smith" } }]
                        },
                        {
                            "title": "Unrelated Quantum Superconductor Lattice Dynamics",
                            "publication_year": 2025,
                            "doi": "https://doi.org/10.1000/unrelated",
                            "authorships": [{ "author": { "display_name": "John Doe" } }]
                        },
                        {
                            "title": "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair",
                            "publication_year": 2025,
                            "doi": "https://doi.org/10.1038/s41563-025-02104-x",
                            "primary_location": { "source": { "display_name": "Nature Materials", "issn_l": "1476-1122" } },
                            "authorships": [{ "author": { "display_name": "Alice Smith" } }]
                        }
                    ]
                }"#;
                return (200, "application/json", body.to_string());
            }

            if path.starts_with("/arxiv/api/query") {
                let xml = r#"<?xml version="1.0" encoding="UTF-8"?>
                <feed xmlns="http://www.w3.org/2005/Atom" xmlns:arxiv="http://arxiv.org/schemas/atom">
                  <entry>
                    <id>http://arxiv.org/abs/2408.09123v2</id>
                    <published>2024-08-18T12:00:00Z</published>
                    <title>Self-Supervised Layout Understanding for Scientific PDFs</title>
                    <summary>We introduce a zero-cloud layout graph model for scientific document parsing.</summary>
                    <author><name>Lin Zhang</name></author>
                    <author><name>Maya Patel</name></author>
                    <arxiv:doi>10.48550/arXiv.2408.09123</arxiv:doi>
                    <link title="pdf" href="https://arxiv.org/pdf/2408.09123v2.pdf" rel="related" type="application/pdf"/>
                  </entry>
                </feed>"#;
                return (200, "application/atom+xml", xml.to_string());
            }

            if path.starts_with("/europepmc/webservices/rest/search") {
                let body = r#"{
                    "resultList": {
                        "result": [{
                            "pmid": "39812041",
                            "pmcid": "PMC11982011",
                            "doi": "10.1038/s41563-025-02104-x",
                            "title": "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair.",
                            "pubYear": "2025",
                            "pageInfo": "412-424",
                            "citedByCount": 52,
                            "abstractText": "Biocompatible viscoelastic hydrogels regulate osteogenesis.",
                            "journalInfo": {
                                "volume": "24",
                                "issue": "3",
                                "yearOfPublication": 2025,
                                "journal": {
                                    "title": "Nature Materials",
                                    "medlineAbbreviation": "Nat Mater",
                                    "issn": "1476-1122"
                                }
                            },
                            "authorList": {
                                "author": [
                                    { "lastName": "Smith", "firstName": "Alice", "authorId": { "type": "ORCID", "value": "0000-0002-1825-0097" } }
                                ]
                            },
                            "fullTextUrlList": {
                                "fullTextUrl": [
                                    { "documentStyle": "pdf", "url": "https://europepmc.org/articles/PMC11982011?pdf=render" }
                                ]
                            }
                        }]
                    }
                }"#;
                return (200, "application/json", body.to_string());
            }

            if path.starts_with("/easyscholar/open/getPublicationRank") {
                es_hits_bg.fetch_add(1, Ordering::SeqCst);
                if path.contains("Nature") {
                    let body = r#"{
                        "code": 200,
                        "data": {
                            "officialRank": {
                                "all": {
                                    "sciif": "41.2",
                                    "sci": "Q1",
                                    "sciUp": "中科院一区"
                                }
                            }
                        }
                    }"#;
                    return (200, "application/json", body.to_string());
                }
                return (
                    200,
                    "application/json",
                    r#"{"code":200,"data":{"officialRank":{"all":{}}}}"#.to_string(),
                );
            }

            (
                404,
                "application/json",
                r#"{"error":"not found"}"#.to_string(),
            )
        });

        (server, es_hits)
    }

    #[test]
    fn synthetic_flatedecode_english_pdf_enrichment_archive_and_storage() {
        let tmp = TempDir::new("english-pdf");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let (server, es_hits) = start_full_mock_scholarly_server();
        let resolver = Arc::new(Resolver::new(mock_scholarly_resolver_config(
            &server.base_url(),
        )));
        let pipeline = IngestPipeline::new(Arc::clone(&store), Arc::clone(&resolver));

        let xmp = r#"<x:xmpmeta xmlns:x="adobe:ns:meta/">
            <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"
                     xmlns:dc="http://purl.org/dc/elements/1.1/"
                     xmlns:prism="http://prismstandard.org/namespaces/basic/2.0/">
                <rdf:Description>
                    <dc:creator><rdf:Seq><rdf:li>Alice Smith</rdf:li></rdf:Seq></dc:creator>
                    <prism:doi>10.1038/s41563-025-02104-x</prism:doi>
                    <prism:publicationName>Nature Materials</prism:publicationName>
                    <prism:volume>24</prism:volume>
                    <prism:number>3</prism:number>
                    <prism:startingPage>412</prism:startingPage>
                    <prism:endingPage>424</prism:endingPage>
                    <prism:issn>1476-1122</prism:issn>
                    <prism:coverDate>2025-03-14</prism:coverDate>
                </rdf:Description>
            </rdf:RDF>
        </x:xmpmeta>"#;

        // Deliberately omit `dc:title` from XMP so Stage 4 (`18 Tf` largest-font heuristic,
        // skipping the 24 Tf `Nature Materials` masthead!) infers the exact title.
        let content_stream = concat!(
            "BT\n",
            "/F1 24 Tf 72 770 Td (Nature Materials) Tj\n",
            "/F1 18 Tf 0 -40 Td (Tunable Viscoelastic Hydrogels for Accelerated Bone Repair) Tj\n",
            "/F1 10 Tf 0 -24 Td (Alice Smith and Wei Chen, Department of Bioengineering. DOI: 10.1038/s41563-025-02104-x) Tj\n",
            "ET\n"
        );

        let pdf_bytes = build_synthetic_pdf(
            Some(xmp),
            Some("/CreationDate (D:20250314090000Z)"),
            Some(content_stream.as_bytes()),
            false,
        );
        let pdf_file = tmp.path.join("raw_drop.pdf");
        fs::write(&pdf_file, &pdf_bytes).unwrap();

        let res = pipeline
            .ingest_pdf(
                &pdf_file,
                &IngestOptions {
                    archive_mode: ArchiveMode::Copy,
                    skip_remote: false,
                    ..IngestOptions::default()
                },
            )
            .unwrap();

        assert!(!res.was_duplicate);
        assert!(!res.needs_first_page_ocr);
        assert!(res.remote_enriched);
        assert_eq!(
            res.paper.title,
            "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair"
        );
        assert_eq!(res.paper.doi, "10.1038/s41563-025-02104-x");
        assert_eq!(res.paper.journal, "Nature Materials");
        assert_eq!(res.paper.journal_abbrev, "Nat. Mater.");
        assert_eq!(res.paper.volume, "24");
        assert_eq!(res.paper.issue, "3");
        assert_eq!(res.paper.pages, "412-424");
        assert_eq!(res.paper.year, 2025);
        assert_eq!(
            res.paper.abstract_text,
            "Matrix viscoelasticity accelerates bone repair via YAP/TAZ signaling."
        );
        assert_eq!(res.paper.citation_count, 48);
        assert!((res.paper.impact_factor - 41.2).abs() < 1e-6);
        assert_eq!(res.paper.journal_partition, "中科院一区");
        assert_eq!(res.paper.impact_factor_source, "easyscholar");
        assert_eq!(res.paper.creators.len(), 2);
        assert_eq!(res.paper.creators[0].orcid, "0000-0002-1825-0097");
        assert!(res.paper.has_pdf);
        assert!(PathBuf::from(&res.paper.pdf_path).is_file());
        assert!(res.paper.pdf_path.contains("papers"));
        assert!(res
            .pdf_urls
            .iter()
            .any(|u| u == "https://example.org/oa/hydrogel-2025.pdf"));
        assert_eq!(es_hits.load(Ordering::SeqCst), 1);

        // Verify SQLite cache prevents a second EasyScholar HTTP call
        let cached = resolver
            .lookup_journal_metric(&store, "Nature Materials", "1476-1122")
            .unwrap()
            .unwrap();
        assert!((cached.impact_factor - 41.2).abs() < 1e-6);
        assert_eq!(es_hits.load(Ordering::SeqCst), 1);

        // Re-ingesting exact same PDF triggers L1 SHA-256 dedup
        let dup_res = pipeline
            .ingest_pdf(&pdf_file, &IngestOptions::default())
            .unwrap();
        assert!(dup_res.was_duplicate);
        assert_eq!(dup_res.duplicate.as_ref().unwrap().level, 1);
        assert_eq!(dup_res.paper.id, res.paper.id);
    }

    #[test]
    fn synthetic_chinese_cnki_pdf_local_cues_zero_orphan() {
        let tmp = TempDir::new("cnki-pdf");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let pipeline = IngestPipeline::with_default_resolver(Arc::clone(&store));

        let cnki_stream = concat!(
            "BT\n",
            "/F1 12 Tf 72 780 Td (环境科学学报) Tj\n",
            "/F1 10 Tf 0 -16 Td (第42卷 第3期 2025年3月) Tj\n",
            "/F1 18 Tf 0 -30 Td (新型水凝胶吸附水中重金属离子的机制研究) Tj\n",
            "/F1 10 Tf 0 -24 Td (摘要：本研究合成了高比表面积复合水凝胶材料，并系统评估了其对铅离子的高效吸附性能。) Tj\n",
            "/F1 10 Tf 0 -18 Td (关键词：水凝胶；重金属吸附；环境修复) Tj\n",
            "/F1 9 Tf 0 -18 Td (DOI：10．13671／j．hjkxxb．2025．0012  CSTR：32001.14.hjkxxb.2025.0012) Tj\n",
            "ET\n"
        );
        // UTF-16BE BOM hex string in Info dict `/Author <FEFF5F20660E>` = "张明"
        let pdf_bytes = build_synthetic_pdf(
            None,
            Some("/Author <FEFF5F20660E> /CreationDate (D:20250301)"),
            Some(cnki_stream.as_bytes()),
            false,
        );
        let pdf_file = tmp.path.join("cnki_sample.pdf");
        fs::write(&pdf_file, &pdf_bytes).unwrap();

        let res = pipeline
            .ingest_pdf(
                &pdf_file,
                &IngestOptions {
                    skip_remote: true,
                    ..IngestOptions::default()
                },
            )
            .unwrap();

        assert!(!res.needs_first_page_ocr);
        assert_eq!(res.paper.title, "新型水凝胶吸附水中重金属离子的机制研究");
        assert_eq!(res.paper.journal, "环境科学学报");
        assert_eq!(res.paper.volume, "42");
        assert_eq!(res.paper.issue, "3");
        assert_eq!(res.paper.year, 2025);
        assert_eq!(res.paper.language, "zh");
        assert_eq!(res.paper.doi, "10.13671/j.hjkxxb.2025.0012");
        assert_eq!(res.paper.cstr, "32001.14.hjkxxb.2025.0012");
        assert!(res.paper.abstract_text.contains("高比表面积复合水凝胶材料"));
        assert_eq!(res.paper.tags, vec!["水凝胶", "重金属吸附", "环境修复"]);
        assert_eq!(res.paper.creators[0].display_name(), "张明");
    }

    #[test]
    fn synthetic_scanned_pdf_triggers_ocr_flag_and_filename_fallback() {
        let tmp = TempDir::new("scanned-pdf");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let pipeline = IngestPipeline::with_default_resolver(Arc::clone(&store));

        // Scanned PDF: image XObject only, zero text layer
        let pdf_bytes = build_synthetic_pdf(None, None, None, true);
        let pdf_file = tmp.path.join("2025_Zhang_Hydrogel_Review.pdf");
        fs::write(&pdf_file, &pdf_bytes).unwrap();

        let meta = parse_pdf_file(&pdf_file).unwrap();
        assert!(!meta.has_text_layer);
        assert!(meta.needs_first_page_ocr);
        assert!(meta.has_image_xobject);

        let res = pipeline
            .ingest_pdf(
                &pdf_file,
                &IngestOptions {
                    skip_remote: true,
                    ..IngestOptions::default()
                },
            )
            .unwrap();

        assert!(res.needs_first_page_ocr);
        assert_eq!(res.paper.year, 2025);
        assert_eq!(res.paper.title, "Hydrogel Review");
        assert_eq!(res.paper.creators.len(), 1);
        assert_eq!(res.paper.creators[0].surname(), "Zhang");
        assert!(res.paper.has_pdf);
    }

    #[test]
    fn html_clipper_extractors_and_live_duplicate_preview_and_save() {
        let tmp = TempDir::new("clipper");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let pipeline = IngestPipeline::with_default_resolver(Arc::clone(&store));

        // 1. Highwire fixture with single/double quotes, HTML entities, and relative PDF URL
        let highwire_html = r#"<!doctype html><html><head>
            <meta name='citation_title' content="Tunable Hydrogels &amp; Bone Repair">
            <meta name="citation_author" content="Smith, Alice">
            <meta name="citation_author_orcid" content="https://orcid.org/0000-0002-1825-0097">
            <meta name="citation_author" content="Chen, Wei">
            <meta name="citation_journal_title" content="Nature Materials">
            <meta name="citation_volume" content="24">
            <meta name="citation_issue" content="3">
            <meta name="citation_firstpage" content="412">
            <meta name="citation_lastpage" content="424">
            <meta name="citation_doi" content="10.1038/s41563-025-02104-x">
            <meta name="citation_publication_date" content="2025/03/14">
            <meta name="citation_pdf_url" content="/articles/s41563-025-02104-x.pdf">
            <meta name="citation_keywords" content="hydrogel; bone repair">
        </head><body></body></html>"#;

        let hw = extract_html_metadata(
            "https://www.nature.com/articles/s41563-025-02104-x",
            highwire_html,
        );
        assert_eq!(hw.paper.title, "Tunable Hydrogels & Bone Repair");
        assert_eq!(hw.paper.doi, "10.1038/s41563-025-02104-x");
        assert_eq!(hw.paper.pages, "412-424");
        assert_eq!(hw.paper.year, 2025);
        assert_eq!(hw.paper.creators.len(), 2);
        assert_eq!(hw.paper.creators[0].orcid, "0000-0002-1825-0097");
        assert_eq!(
            hw.pdf_urls,
            vec!["https://www.nature.com/articles/s41563-025-02104-x.pdf"]
        );
        assert!(hw.confidence >= 0.8);

        // 2. JSON-LD `@graph` fixture
        let jsonld_html = r#"<html><head><script type="application/ld+json">
        {
          "@context": "https://schema.org",
          "@graph": [
            { "@type": "WebSite", "name": "SciencePortal" },
            {
              "@type": "ScholarlyArticle",
              "headline": "Graph-Based Protein Folding with Diffusion Priors",
              "author": [
                { "@type": "Person", "givenName": "Elena", "familyName": "Rostova" }
              ],
              "datePublished": "2025-01-20",
              "isPartOf": {
                "@type": "PublicationIssue",
                "issueNumber": "2",
                "isPartOf": {
                  "@type": "PublicationVolume",
                  "volumeNumber": "18",
                  "isPartOf": { "@type": "Periodical", "name": "Cell Systems", "issn": "2405-4712" }
                }
              },
              "pageStart": "101",
              "pageEnd": "115",
              "identifier": { "@type": "PropertyValue", "propertyID": "DOI", "value": "10.1016/j.cels.2025.01.005" }
            }
          ]
        }
        </script></head></html>"#;
        let jl = extract_html_metadata("https://example.org/cels/2025", jsonld_html);
        assert_eq!(
            jl.paper.title,
            "Graph-Based Protein Folding with Diffusion Priors"
        );
        assert_eq!(jl.paper.journal, "Cell Systems");
        assert_eq!(jl.paper.volume, "18");
        assert_eq!(jl.paper.issue, "2");
        assert_eq!(jl.paper.pages, "101-115");
        assert_eq!(jl.paper.doi, "10.1016/j.cels.2025.01.005");
        assert_eq!(jl.paper.creators[0].display_name(), "Elena Rostova");

        // 3. COinS fixture
        let coins_html = r#"<html><body>
            <span class="Z3988" title="ctx_ver=Z39.88-2004&amp;rft.atitle=Ferroptosis+in+Liver+Fibrosis&amp;rft.jtitle=Hepatology&amp;rft.aulast=Wong&amp;rft.aufirst=Alice&amp;rft.date=2024&amp;rft.volume=79&amp;rft.issue=4&amp;rft.spage=800&amp;rft.epage=815&amp;rft_id=info%3Adoi%2F10.1097%2FHEP.00000001"></span>
        </body></html>"#;
        let coins = extract_html_metadata("https://example.org/coins", coins_html);
        assert_eq!(coins.paper.title, "Ferroptosis in Liver Fibrosis");
        assert_eq!(coins.paper.journal, "Hepatology");
        assert_eq!(coins.paper.doi, "10.1097/HEP.00000001");
        assert_eq!(coins.paper.pages, "800-815");
        assert_eq!(coins.paper.creators[0].display_name(), "Alice Wong");

        // 4. arXiv booster fixture
        let arxiv_html = r#"<html><body>
            <h1 class="title mathjax"><span class="descriptor">Title:</span>Fast PDF Layout Reconstruction</h1>
            <div class="authors"><a href="/a/1">Lin Zhang</a>, <a href="/a/2">Wei Li</a></div>
            <blockquote class="abstract mathjax"><span class="descriptor">Abstract:</span>Pure Rust document engine.</blockquote>
        </body></html>"#;
        let ax = extract_html_metadata("https://arxiv.org/abs/2408.09123v2", arxiv_html);
        assert_eq!(ax.paper.arxiv_id, "2408.09123v2");
        assert_eq!(ax.paper.title, "Fast PDF Layout Reconstruction");
        assert_eq!(ax.paper.item_type, ItemType::Preprint);
        assert!(ax
            .pdf_urls
            .contains(&"https://arxiv.org/pdf/2408.09123v2.pdf".to_string()));

        // 5. CNKI booster fixture
        let cnki_html = r#"<html><body>
            <div class="wx-tit"><h1>基于图神经网络的医学影像分割方法</h1></div>
            <h3 class="author"><span><a>张明</a><sup>1</sup></span><span><a>李华</a><sup>2</sup></span></h3>
            <span id="ChDivSummary">提出一种面向临床影像的高效图神经网络分割框架。</span>
            <p>CSTR:32001.14.jsjxb.2025.0088</p>
        </body></html>"#;
        let cnki = extract_html_metadata("https://kns.cnki.net/kcms2/article/abstract", cnki_html);
        assert_eq!(cnki.paper.title, "基于图神经网络的医学影像分割方法");
        assert_eq!(cnki.paper.language, "zh");
        assert_eq!(cnki.paper.cstr, "32001.14.jsjxb.2025.0088");
        assert_eq!(cnki.paper.creators.len(), 2);
        assert_eq!(cnki.paper.creators[0].display_name(), "张明");
        assert!(cnki.paper.abstract_text.contains("高效图神经网络分割框架"));

        // 6. Live Clipper preview -> save -> duplicate preview
        let clip_req = ClipperRequest {
            url: "https://www.nature.com/articles/s41563-025-02104-x".to_string(),
            html: highwire_html.to_string(),
            tags: vec!["biomaterials".to_string()],
            skip_remote: true,
            ..ClipperRequest::default()
        };
        let prev1 = pipeline.preview_clipper_page(&clip_req).unwrap();
        assert!(prev1.duplicate.is_none());

        let saved = pipeline.ingest_clipper_page(&clip_req).unwrap();
        assert!(!saved.was_duplicate);
        assert!(saved.paper.tags.contains(&"biomaterials".to_string()));

        // Second preview detects live L2 DOI duplicate without mutating DB
        let prev2 = pipeline.preview_clipper_page(&clip_req).unwrap();
        assert_eq!(prev2.duplicate.as_ref().unwrap().level, 2);
        assert_eq!(prev2.duplicate.as_ref().unwrap().primary_id, saved.paper.id);

        // Second save without force_duplicate returns existing paper
        let saved_dup = pipeline.ingest_clipper_page(&clip_req).unwrap();
        assert!(saved_dup.was_duplicate);
        assert_eq!(saved_dup.paper.id, saved.paper.id);
    }

    #[test]
    fn multi_format_batch_parsing_and_one_click_enrich() {
        // 1. BibTeX (nested braces + `@string`)
        let bib = r#"
        @string{natmat = "Nature Materials"}
        @article{smith2025hydrogel,
          title = {Synthesis of {YAP/TAZ}-Targeted Hydrogels for Bone Repair},
          author = {Smith, Alice and Chen, Wei},
          journal = natmat,
          year = 2025,
          volume = {24},
          number = {3},
          pages = {412--424},
          doi = {10.1038/s41563-025-02104-x}
        }
        "#;
        let (bib_papers, bib_fmt) = parse_batch_input(bib).unwrap();
        assert_eq!(bib_fmt, InputFormat::Bibtex);
        assert_eq!(bib_papers.len(), 1);
        assert_eq!(
            bib_papers[0].title,
            "Synthesis of YAP/TAZ-Targeted Hydrogels for Bone Repair"
        );
        assert_eq!(bib_papers[0].journal, "Nature Materials");
        assert_eq!(bib_papers[0].pages, "412-424");

        // 2. RIS
        let ris = "TY  - JOUR\nTI  - Viscoelastic Biomaterials\nAU  - Smith, Alice\nJO  - Nature\nPY  - 2024\nVL  - 630\nSP  - 12\nEP  - 25\nDO  - 10.1038/s41586-024-0001\nER  - \n";
        let (ris_papers, ris_fmt) = parse_batch_input(ris).unwrap();
        assert_eq!(ris_fmt, InputFormat::Ris);
        assert_eq!(ris_papers[0].pages, "12-25");
        assert_eq!(ris_papers[0].year, 2024);

        // 3. CSL-JSON (single object & array)
        let csl_single = r#"{"id":"wong2024","type":"article-journal","title":"Ferroptosis Networks","author":[{"family":"Wong","given":"Alice"}],"issued":{"date-parts":[[2024,5,1]]},"container-title":"Hepatology","DOI":"10.1097/hep.1"}"#;
        let (csl_p, csl_fmt) = parse_batch_input(csl_single).unwrap();
        assert_eq!(csl_fmt, InputFormat::CslJson);
        assert_eq!(csl_p.len(), 1);
        assert_eq!(csl_p[0].published_date, "2024-05-01");

        // 4. EndNote `.enw`
        let enw = "%0 Journal Article\n%T Smart Nanocarriers\n%A Lin, Mei\n%J ACS Nano\n%D 2025\n%V 19\n%N 1\n%P 88-99\n%R 10.1021/acsnano.5b0001\n";
        let (enw_p, enw_fmt) = parse_batch_input(enw).unwrap();
        assert_eq!(enw_fmt, InputFormat::Endnote);
        assert_eq!(enw_p[0].journal, "ACS Nano");
        assert_eq!(enw_p[0].pages, "88-99");

        // 5. Identifier lines
        let ids = "10.1038/s41563-025-02104-x\narXiv:2408.09123v2\nPMID: 39812041\nCSTR:32001.14.TB.2025.00412\n";
        let (id_p, id_fmt) = parse_batch_input(ids).unwrap();
        assert_eq!(id_fmt, InputFormat::Identifiers);
        assert_eq!(id_p.len(), 4);
        assert_eq!(id_p[0].doi, "10.1038/s41563-025-02104-x");
        assert_eq!(id_p[1].arxiv_id, "2408.09123v2");
        assert_eq!(id_p[2].pmid, "39812041");
        assert_eq!(id_p[3].cstr, "32001.14.TB.2025.00412");

        // 6. GB/T 7714 `[J]` + APA reference list
        let refs = concat!(
            "[1] 张明, 李华. 水凝胶促进骨再生的机制研究[J]. 环境科学学报, 2025, 42(3): 112-120. CSTR:32001.14.hjkxxb.2025.0012.\n",
            "2. Smith, A., & Chen, W. (2025). Tunable viscoelastic hydrogels for bone repair. Nature Materials, 24(3), 412-424. https://doi.org/10.1038/s41563-025-02104-x\n"
        );
        let (ref_p, ref_fmt) = parse_batch_input(refs).unwrap();
        assert_eq!(ref_fmt, InputFormat::ReferenceList);
        assert_eq!(ref_p.len(), 2);
        assert_eq!(ref_p[0].journal, "环境科学学报");
        assert_eq!(ref_p[0].volume, "42");
        assert_eq!(ref_p[0].issue, "3");
        assert_eq!(ref_p[0].pages, "112-120");
        assert_eq!(ref_p[0].cstr, "32001.14.hjkxxb.2025.0012");
        assert_eq!(ref_p[1].year, 2025);
        assert_eq!(ref_p[1].journal, "Nature Materials");
        assert_eq!(ref_p[1].doi, "10.1038/s41563-025-02104-x");
        assert_eq!(ref_p[1].creators.len(), 2);

        // 7. 1-click `enrich_paper` + title-search anti-false-match Erratum filter + arXiv & PMID resolvers
        let tmp = TempDir::new("enrich");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let (server, _) = start_full_mock_scholarly_server();
        let resolver = Arc::new(Resolver::new(mock_scholarly_resolver_config(
            &server.base_url(),
        )));
        let pipeline = IngestPipeline::new(Arc::clone(&store), Arc::clone(&resolver));

        // Seed minimal DOI-only stub, then enrich via 1-click `enrich_paper`
        let stub = store
            .upsert_paper(Paper {
                title: "DOI 10.1038/s41563-025-02104-x".to_string(),
                doi: "10.1038/s41563-025-02104-x".to_string(),
                ..Paper::default()
            })
            .unwrap();
        let enriched = pipeline.enrich_paper(&stub.id).unwrap();
        assert!(enriched.remote_enriched);
        assert_eq!(
            enriched.paper.title,
            "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair"
        );
        assert!((enriched.paper.impact_factor - 41.2).abs() < 1e-6);
        assert_eq!(enriched.paper.journal_partition, "中科院一区");

        // Verify arXiv & PMID direct resolvers
        let ax_resolved = resolver.resolve_arxiv("2408.09123v2").unwrap().unwrap();
        assert_eq!(
            ax_resolved.paper.title,
            "Self-Supervised Layout Understanding for Scientific PDFs"
        );
        assert_eq!(ax_resolved.paper.creators.len(), 2);

        let pm_resolved = resolver.resolve_pmid("39812041").unwrap().unwrap();
        assert_eq!(pm_resolved.paper.pmcid, "PMC11982011");
        assert_eq!(pm_resolved.paper.citation_count, 52);

        // Verify title search skips Erratum and accepts exact/high-similarity match
        let title_hit = resolver
            .search_by_title(
                "Tunable Viscoelastic Hydrogels for Accelerated Bone Repair",
                "Smith",
                2025,
            )
            .unwrap()
            .unwrap();
        assert_eq!(title_hit.paper.doi, "10.1038/s41563-025-02104-x");

        // Unrelated title must be rejected by strict anti-false-match gate
        let rejected = resolver
            .search_by_title(
                "Completely Different Marine Ecology Study on Coral Reefs",
                "Nobody",
                2020,
            )
            .unwrap();
        assert!(rejected.is_none());
    }

    #[test]
    fn easyscholar_429_circuit_breaker_and_cn_guard() {
        let tmp = TempDir::new("es-breaker");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());

        // 1. Strict `.cn` endpoint rejection
        let bad_resolver = Resolver::new(ResolverConfig {
            easyscholar_base_url: "https://www.easyscholar.cn".to_string(),
            easyscholar_secret_key: "key".to_string(),
            easyscholar_min_interval: Duration::ZERO,
            ..ResolverConfig::default()
        });
        assert!(bad_resolver
            .lookup_journal_metric(&store, "Nature", "")
            .is_err());

        // 2. HTTP 429 opens 15m circuit breaker and skips subsequent HTTP requests!
        let server = MockHttpServer::start(|_path| {
            (
                429,
                "application/json",
                r#"{"code":429,"msg":"rate limited"}"#.to_string(),
            )
        });
        let resolver = Resolver::new(ResolverConfig {
            easyscholar_base_url: server.base_url(),
            easyscholar_secret_key: "test".to_string(),
            easyscholar_min_interval: Duration::ZERO,
            ..ResolverConfig::default()
        });

        assert!(!resolver.is_easyscholar_circuit_open());
        let first = resolver
            .lookup_journal_metric(&store, "Nature", "0028-0836")
            .unwrap();
        assert!(first.is_none());
        assert_eq!(server.hit_count(), 1);
        assert!(resolver.is_easyscholar_circuit_open());

        // Subsequent call for a completely different journal MUST skip HTTP completely
        let second = resolver
            .lookup_journal_metric(&store, "Science", "0036-8075")
            .unwrap();
        assert!(second.is_none());
        assert_eq!(server.hit_count(), 1);
    }

    #[test]
    fn sdk_client_integration_ingest_pdf_clipper_batch_and_enrich() {
        let tmp = TempDir::new("sdk-ingest");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let (server, _) = start_full_mock_scholarly_server();
        let resolver = Arc::new(Resolver::new(mock_scholarly_resolver_config(
            &server.base_url(),
        )));
        let adapter = Arc::new(IngestAdapter::with_store_and_resolver(
            Arc::clone(&store),
            Arc::clone(&resolver),
        ));

        let client = PaperForgeClient::with_config(
            ClientConfig::new()
                .with_enabled_tools::<[&str; 0], &str>([])
                .with_adapter(adapter),
        );

        let cap = client
            .capability("ingest")
            .expect("ingest adapter registered");
        assert_eq!(cap.protocol_version, PROTOCOL_VERSION);
        assert!(cap.available);
        assert_eq!(cap.operations.len(), INGEST_OPERATIONS.len());

        // 1. `ingest.pdf` with streaming events (`parse`, `resolve`, `archive`) + `source_pdf` SHA-256 artifact
        let content = "BT /F1 18 Tf 72 720 Td (Tunable Viscoelastic Hydrogels for Accelerated Bone Repair) Tj /F1 10 Tf 0 -24 Td (DOI: 10.1038/s41563-025-02104-x) Tj ET";
        let pdf_bytes = build_synthetic_pdf(None, None, Some(content.as_bytes()), false);
        let pdf_path = tmp.path.join("sdk_hydrogel.pdf");
        fs::write(&pdf_path, &pdf_bytes).unwrap();

        let mut events: Vec<Event> = Vec::new();
        let pdf_req = ToolRequest::new("ingest.pdf")
            .input_string("path", pdf_path.to_string_lossy().as_ref())
            .option("archive_mode", "copy")
            .option("skip_remote", false);
        let pdf_res = client.run(
            &pdf_req,
            RunOptions::new().on_event(&mut |ev| events.push(ev.clone())),
        );
        assert_eq!(pdf_res.status, STATUS_SUCCEEDED);
        assert_eq!(pdf_res.metadata["remote_enriched"].as_bool(), Some(true));
        assert_eq!(pdf_res.metadata["was_duplicate"].as_bool(), Some(false));
        let art = pdf_res
            .artifact("source_pdf")
            .expect("source_pdf artifact attached");
        assert_eq!(art.media_type, "application/pdf");
        assert!(art.sha256.as_ref().is_some_and(|h| h.len() == 64));

        assert!(events
            .iter()
            .any(|e| e.stage == "parse" && e.state == EVENT_STATE_DONE));
        assert!(events
            .iter()
            .any(|e| e.stage == "resolve" && e.state == EVENT_STATE_DONE));
        assert!(events
            .iter()
            .any(|e| e.stage == "archive" && e.state == EVENT_STATE_DONE));

        // 2. `ingest.clipper_preview` detects live L2 duplicate against the just-ingested PDF
        let clip_html = r#"<html><head>
            <meta name="citation_title" content="Tunable Viscoelastic Hydrogels for Accelerated Bone Repair">
            <meta name="citation_doi" content="10.1038/s41563-025-02104-x">
        </head></html>"#;
        let prev_req = ToolRequest::new("ingest.clipper_preview")
            .input_string("url", "https://www.nature.com/articles/s41563-025-02104-x")
            .input_string("html", clip_html);
        let prev_res = client.run(&prev_req, RunOptions::new());
        assert_eq!(prev_res.status, STATUS_SUCCEEDED);
        assert_eq!(prev_res.metadata["duplicate"]["level"].as_u64(), Some(2));

        // 3. `ingest.batch` imports arXiv + GB/T 7714 reference via SDK
        let batch_req = ToolRequest::new("ingest.batch")
            .input_string("text", "arXiv:2408.09123v2\n")
            .option("skip_remote", false);
        let batch_res = client.run(&batch_req, RunOptions::new());
        assert_eq!(batch_res.status, STATUS_SUCCEEDED);
        assert_eq!(batch_res.metadata["format"].as_str(), Some("identifiers"));
        assert_eq!(batch_res.metadata["imported"].as_u64(), Some(1));
        assert_eq!(
            batch_res.metadata["papers"][0]["title"].as_str(),
            Some("Self-Supervised Layout Understanding for Scientific PDFs")
        );

        // 4. `ingest.enrich` backfills a stub record via SDK
        let stub = store
            .upsert_paper(Paper {
                title: "PMID 39812041".to_string(),
                pmid: "39812041".to_string(),
                ..Paper::default()
            })
            .unwrap();
        let enrich_res = client.run(
            &ToolRequest::new("ingest.enrich").input_string("paper_id", &stub.id),
            RunOptions::new(),
        );
        assert_eq!(enrich_res.status, STATUS_SUCCEEDED);
        assert_eq!(
            enrich_res.metadata["paper"]["pmcid"].as_str(),
            Some("PMC11982011")
        );

        // 5. `ingest.clipper_save` persists a new page via SDK
        let save_html = r#"<html><head>
            <meta name="prism.title" content="Spatial Transcriptomics of Regenerating Bone">
            <meta name="prism.publicationName" content="Science Translational Medicine">
            <meta name="prism.volume" content="17">
            <meta name="prism.number" content="780">
            <meta name="prism.startingPage" content="10">
            <meta name="prism.endingPage" content="24">
            <meta name="prism.doi" content="10.1126/scitranslmed.abc1234">
            <meta name="DC.Creator" content="Patel, Maya">
            <meta name="DC.Date" content="2025-02-01">
            <link rel="alternate" type="application/pdf" href="../pdf/stm-2025.pdf">
        </head></html>"#;
        let save_req = ToolRequest::new("ingest.clipper_save")
            .input_string(
                "url",
                "https://www.science.org/doi/full/10.1126/scitranslmed.abc1234",
            )
            .input_string("html", save_html)
            .option("skip_remote", true)
            .option("tags", vec!["spatial"]);
        let save_res = client.run(&save_req, RunOptions::new());
        assert_eq!(save_res.status, STATUS_SUCCEEDED);
        assert_eq!(save_res.metadata["was_duplicate"].as_bool(), Some(false));
        assert_eq!(
            save_res.metadata["paper"]["journal"].as_str(),
            Some("Science Translational Medicine")
        );
        assert_eq!(
            save_res.metadata["pdf_urls"][0].as_str(),
            Some("https://www.science.org/doi/full/pdf/stm-2025.pdf")
        );
    }

    #[test]
    fn pdf_info_escapes_tj_tm_tail_and_easyscholar_miss_and_3err_breaker() {
        // 1. PDF Info dict in tail with nested parens + octal escapes, plus TJ kerning & Tm scaling in stream
        let content = concat!(
            "BT\n",
            "/F1 1 Tf 18 0 0 18 72 720 Tm [(Viscoelastic) -220 (Hydrogels) -200 (in) -200 (Tissue) -200 (Engineering)] TJ\n",
            "/F1 1 Tf 10 0 0 10 72 680 Tm (PMID: 39812041  PMCID: PMC11982011  ISBN: 978-0-12-345678-9) '\n",
            "ET\n"
        );
        let head = build_synthetic_pdf(None, None, Some(content.as_bytes()), false);
        let tail = b"9 0 obj\n<< /Title (Hydrogels (Part \\061)) /Author (Alice Smith; Wei Chen) /Keywords (bone, matrix) /CreationDate (D:20250410) >>\nendobj\n";
        let meta = parse_pdf_bytes(&head, tail);
        assert_eq!(meta.title, "Hydrogels (Part 1)");
        assert_eq!(meta.authors, vec!["Alice Smith", "Wei Chen"]);
        assert_eq!(meta.keywords, vec!["bone", "matrix"]);
        assert_eq!(meta.pmid, "39812041");
        assert_eq!(meta.pmcid, "PMC11982011");
        assert_eq!(meta.isbn, "978-0-12-345678-9");
        assert!(meta
            .opening_text
            .contains("Viscoelastic Hydrogels in Tissue Engineering"));

        // 2. PubMed booster URL + HTML extraction
        let pm_html = r#"<html><body>
            <h1 class="heading-title">Single-Cell Atlas of Human Cartilage</h1>
            <a class="full-name">Jane Doe</a>
            <div class="abstract-content"><p>Cartilage chondrocytes exhibit distinct lineage trajectories.</p></div>
        </body></html>"#;
        let pm = extract_html_metadata("https://pubmed.ncbi.nlm.nih.gov/39123456/", pm_html);
        assert_eq!(pm.paper.pmid, "39123456");
        assert_eq!(pm.paper.title, "Single-Cell Atlas of Human Cartilage");
        assert_eq!(pm.paper.creators[0].display_name(), "Jane Doe");

        // 3. EasyScholar 7-day miss cache prevents duplicate HTTP call on unknown journal
        let tmp = TempDir::new("es-miss-and-3err");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let miss_server = MockHttpServer::start(|_| {
            (
                200,
                "application/json",
                r#"{"code":200,"data":{"officialRank":{"all":{}}}}"#.to_string(),
            )
        });
        let miss_resolver = Resolver::new(ResolverConfig {
            easyscholar_base_url: miss_server.base_url(),
            easyscholar_secret_key: "test".to_string(),
            easyscholar_min_interval: Duration::ZERO,
            ..ResolverConfig::default()
        });
        assert!(miss_resolver
            .lookup_journal_metric(&store, "Obscure Local Bulletin", "")
            .unwrap()
            .is_none());
        assert_eq!(miss_server.hit_count(), 1);
        // Second call hits 7-day SQLite negative cache -> ZERO additional HTTP calls
        assert!(miss_resolver
            .lookup_journal_metric(&store, "Obscure Local Bulletin", "")
            .unwrap()
            .is_none());
        assert_eq!(miss_server.hit_count(), 1);

        // 4. EasyScholar 3 consecutive 500 errors trip circuit breaker
        let err_server =
            MockHttpServer::start(|_| (500, "text/plain", "internal error".to_string()));
        let err_resolver = Resolver::new(ResolverConfig {
            easyscholar_base_url: err_server.base_url(),
            easyscholar_secret_key: "test".to_string(),
            easyscholar_min_interval: Duration::ZERO,
            ..ResolverConfig::default()
        });
        for idx in 1..=3 {
            let _ = err_resolver
                .lookup_journal_metric(&store, &format!("Failing Journal {idx}"), "")
                .unwrap();
        }
        assert_eq!(err_server.hit_count(), 3);
        assert!(err_resolver.is_easyscholar_circuit_open());
        // 4th call skips HTTP completely
        let _ = err_resolver
            .lookup_journal_metric(&store, "Failing Journal 4", "")
            .unwrap();
        assert_eq!(err_server.hit_count(), 3);
    }

    #[test]
    fn unpaywall_email_enrichment_and_online_search_adapter() {
        let mock = MockHttpServer::start(|path| {
            if path.starts_with("/v2/") && path.contains("email=lab%40univ.edu") {
                return (
                    200,
                    "application/json",
                    r#"{
                        "doi": "10.1038/s41563-025-02104-x",
                        "title": "Tunable Viscoelastic Hydrogels",
                        "journal_name": "Nature Materials",
                        "year": 2025,
                        "best_oa_location": {
                            "url_for_pdf": "https://oa.example.org/viscoelastic.pdf",
                            "url_for_landing_page": "https://oa.example.org/landing"
                        }
                    }"#
                    .to_string(),
                );
            }
            if path.starts_with("/works?search=") {
                return (
                    200,
                    "application/json",
                    r#"{
                        "results": [
                            {
                                "title": "Viscoelastic Hydrogels for Bone Repair",
                                "doi": "https://doi.org/10.1038/s41563-025-02104-x",
                                "publication_year": 2025,
                                "primary_location": {
                                    "source": {"display_name": "Nature Materials"},
                                    "pdf_url": "https://oa.example.org/openalex.pdf"
                                },
                                "authorships": [{"author": {"display_name": "Alice Smith"}}]
                            },
                            {
                                "title": "Injectable Hydrazone Scaffolds",
                                "doi": "https://doi.org/10.1002/adma.202401189",
                                "publication_year": 2024,
                                "primary_location": {
                                    "source": {"display_name": "Advanced Materials"}
                                },
                                "authorships": [{"author": {"display_name": "Lin Chen"}}]
                            }
                        ]
                    }"#
                    .to_string(),
                );
            }
            if path.starts_with("/works?query.bibliographic=") {
                return (
                    200,
                    "application/json",
                    r#"{
                        "message": {
                            "items": [
                                {
                                    "title": ["Viscoelastic Hydrogels for Bone Repair"],
                                    "DOI": "10.1038/s41563-025-02104-x",
                                    "container-title": ["Nature Materials"],
                                    "issued": {"date-parts": [[2025]]},
                                    "link": [{"content-type": "application/pdf", "URL": "https://cr.example.org/crossref.pdf"}]
                                },
                                {
                                    "title": ["Mechanotransduction via YAP/TAZ"],
                                    "DOI": "10.1126/sciadv.adr4021",
                                    "container-title": ["Science Advances"],
                                    "issued": {"date-parts": [[2025]]}
                                }
                            ]
                        }
                    }"#
                    .to_string(),
                );
            }
            (404, "application/json", "{}".to_string())
        });

        let resolver = Arc::new(Resolver::new(ResolverConfig {
            openalex_base_url: mock.base_url(),
            crossref_base_url: mock.base_url(),
            unpaywall_base_url: mock.base_url(),
            unpaywall_email: "lab@univ.edu".to_string(),
            easyscholar_min_interval: Duration::ZERO,
            ..ResolverConfig::default()
        }));
        assert!(resolver.config().user_agent.contains("mailto:lab@univ.edu"));

        // 1. resolve_doi pulls OA PDF link via Unpaywall when unpaywall_email is set
        let resolved = resolver
            .resolve_doi("10.1038/s41563-025-02104-x")
            .unwrap()
            .expect("expected Unpaywall resolution");
        assert!(resolved.sources.contains(&"unpaywall".to_string()));
        assert!(resolved
            .pdf_urls
            .contains(&"https://oa.example.org/viscoelastic.pdf".to_string()));

        // 2. IngestAdapter advertises unpaywall_configured and runs ingest.search_online
        use paperforge_sdk::ToolAdapter;
        let tmp = TempDir::new("search-online");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let adapter = Arc::new(IngestAdapter::with_store_and_resolver(store, resolver));
        let cap = adapter.capability();
        assert_eq!(
            cap.details.get("unpaywall_configured"),
            Some(&serde_json::Value::Bool(true))
        );
        assert!(cap.operations.iter().any(|op| op == "ingest.search_online"));

        let client = PaperForgeClient::with_config(ClientConfig::new().with_adapter(adapter));
        let req = ToolRequest::new("ingest.search_online")
            .input_string("query", "viscoelastic hydrogel")
            .option("limit", 5);
        let res = client.run(&req, RunOptions::new());
        assert_eq!(res.status, STATUS_SUCCEEDED);
        // 2 OpenAlex + 2 Crossref with 1 overlapping DOI merged => 3 unique candidates
        assert_eq!(res.metadata["count"].as_u64(), Some(3));
        let first_pdfs = res.metadata["results"][0]["pdf_urls"]
            .as_array()
            .expect("pdf_urls array");
        assert_eq!(first_pdfs.len(), 2);
    }
}
