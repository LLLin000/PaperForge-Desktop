//! PaperForge CSL 1.0.2 scholarly citation engine.
//!
//! Provides CSL-JSON 1.0.2 conversion, 10 built-in scholarly styles including official
//! bilingual GB/T 7714-2025 (with CSTR & DOI), runtime custom `.csl` XML registration,
//! Word/WPS-safe RTF Unicode & XSS-safe HTML/Markdown/Plain rendering, BibTeX/RIS/EndNote
//! interchange exporters, and a PaperForge SDK Protocol 0.1.0 [`CiteAdapter`].

pub mod adapter;
pub mod csljson;
pub mod export;
pub mod rtf;
pub mod styles;

pub use adapter::{CiteAdapter, CITE_OPERATIONS};
pub use csljson::{csl_item_type, to_csl_item, to_csl_json, CslDate, CslItem, CslName};
pub use export::{export_bibtex, export_csl_json, export_endnote, export_ris};
pub use rtf::{
    escape_html, escape_rtf_unicode, render_bibliography, render_spans, StyledSpan, RTF_HEADER,
};
pub use styles::{parse_csl_xml, CustomCslStyle, OutputFormat, StyleMeta, StyleRegistry};

use paperforge_sdk::SdkError;
use thiserror::Error;

/// Unified error type returned by `paperforge-citefmt` operations.
#[derive(Debug, Error)]
pub enum CiteFmtError {
    #[error("unknown citation style: {0}")]
    UnknownStyle(String),
    #[error("invalid citation format: {0}")]
    InvalidFormat(String),
    #[error("invalid CSL XML: {0}")]
    InvalidCsl(String),
    #[error("invalid input: {0}")]
    InvalidInput(String),
    #[error("not found: {0}")]
    NotFound(String),
    #[error("io error: {0}")]
    Io(#[from] std::io::Error),
    #[error("json error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("library error: {0}")]
    Library(#[from] paperforge_library::LibraryError),
}

impl From<CiteFmtError> for SdkError {
    fn from(err: CiteFmtError) -> Self {
        match err {
            CiteFmtError::UnknownStyle(msg) => {
                SdkError::InvalidInput(format!("unknown citation style: {msg}"))
            }
            CiteFmtError::InvalidFormat(msg) => {
                SdkError::InvalidInput(format!("invalid citation format: {msg}"))
            }
            CiteFmtError::InvalidCsl(msg) => {
                SdkError::InvalidInput(format!("invalid CSL XML: {msg}"))
            }
            CiteFmtError::InvalidInput(msg) => SdkError::InvalidInput(msg),
            CiteFmtError::NotFound(msg) => SdkError::NotFound(msg),
            CiteFmtError::Io(e) => SdkError::Io(e),
            CiteFmtError::Json(e) => SdkError::Json(e),
            CiteFmtError::Library(e) => SdkError::from(e),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use paperforge_library::{Creator, ItemType, LibraryStore, Paper};
    use paperforge_sdk::{
        ClientConfig, Event, PaperForgeClient, RunOptions, ToolRequest, EVENT_STATE_DONE,
        PROTOCOL_VERSION, STATUS_SUCCEEDED,
    };
    use std::fs;
    use std::path::PathBuf;
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::sync::Arc;

    static TEST_DIR_SEQ: AtomicU64 = AtomicU64::new(1);

    struct TempDir {
        path: PathBuf,
    }

    impl TempDir {
        fn new(label: &str) -> Self {
            let seq = TEST_DIR_SEQ.fetch_add(1, Ordering::Relaxed);
            let path = std::env::temp_dir().join(format!(
                "paperforge-citefmt-test-{label}-{}-{seq}",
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

    fn make_en_paper() -> Paper {
        let mut p = Paper {
            id: "PFEN0001".to_string(),
            cite_key: "smith2025hydrogel".to_string(),
            item_type: ItemType::JournalArticle,
            language: "en".to_string(),
            title: "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation"
                .to_string(),
            creators: vec![
                Creator {
                    role: "author".to_string(),
                    family: "Smith".to_string(),
                    given: "Alice".to_string(),
                    ..Creator::default()
                },
                Creator {
                    role: "author".to_string(),
                    family: "Zhang".to_string(),
                    given: "Wei".to_string(),
                    ..Creator::default()
                },
            ],
            year: 2025,
            published_date: "2025-03-14".to_string(),
            journal: "Nature Materials".to_string(),
            journal_abbrev: "Nat Mater".to_string(),
            volume: "24".to_string(),
            issue: "3".to_string(),
            pages: "412-424".to_string(),
            issn: "1476-1122".to_string(),
            publisher: "Nature Portfolio".to_string(),
            doi: "https://doi.org/10.1038/s41563-025-02104-x".to_string(),
            pmid: "39812041".to_string(),
            pmcid: "PMC11982041".to_string(),
            arxiv_id: "2408.09123".to_string(),
            cstr: "32001.14.natmat.2025.001".to_string(),
            url: "https://www.nature.com/articles/s41563-025-02104-x".to_string(),
            abstract_text: "Matrix viscoelasticity governs osteogenesis.".to_string(),
            tags: vec!["hydrogel".to_string(), "osteogenesis".to_string()],
            ..Paper::default()
        };
        p.normalize();
        p
    }

    fn make_zh_four_authors_paper() -> Paper {
        let mut p = Paper {
            id: "PFZH0001".to_string(),
            cite_key: "zhang2026ferro".to_string(),
            item_type: ItemType::JournalArticle,
            language: "zh".to_string(),
            title: "仿生黏弹性水凝胶调控骨再生的分子机制研究".to_string(),
            creators: vec![
                Creator::parse_creator_string("张明"),
                Creator::parse_creator_string("李华"),
                Creator::parse_creator_string("王强"),
                Creator::parse_creator_string("赵敏"),
            ],
            year: 2026,
            journal: "科学通报".to_string(),
            volume: "42".to_string(),
            issue: "3".to_string(),
            pages: "112-120".to_string(),
            doi: "10.1360/TB-2026-0042".to_string(),
            cstr: "32001.14.csb.2026.0042".to_string(),
            ..Paper::default()
        };
        p.normalize();
        p
    }

    fn make_en_four_authors_paper() -> Paper {
        let mut p = make_en_paper();
        p.creators.push(Creator {
            role: "author".to_string(),
            family: "Doe".to_string(),
            given: "John".to_string(),
            ..Creator::default()
        });
        p.creators.push(Creator {
            role: "author".to_string(),
            family: "Roe".to_string(),
            given: "Jane".to_string(),
            ..Creator::default()
        });
        p
    }

    #[test]
    fn gbt7714_2025_bilingual_authors_doc_codes_and_cstr_vs_2015() {
        let reg = StyleRegistry::new();
        let zh = make_zh_four_authors_paper();
        let en4 = make_en_four_authors_paper();

        // Chinese 4-author article -> lists 3 + `等`, includes `[J]`, DOI, and CSTR
        let zh_bib = reg
            .format_bibliography(
                std::slice::from_ref(&zh),
                "gbt7714-2025",
                OutputFormat::Plain,
            )
            .unwrap();
        assert_eq!(
            zh_bib,
            "[1] 张明, 李华, 王强, 等. 仿生黏弹性水凝胶调控骨再生的分子机制研究[J]. 科学通报, 2026, 42(3): 112-120. DOI: 10.1360/TB-2026-0042. CSTR: 32001.14.csb.2026.0042."
        );

        // English 4-author article -> UPPERCASE surnames + initials without dots + `et al.`
        let en_bib = reg
            .format_bibliography(
                std::slice::from_ref(&en4),
                "gbt7714-2025",
                OutputFormat::Plain,
            )
            .unwrap();
        assert!(en_bib.starts_with("[1] SMITH A, ZHANG W, DOE J, et al. "));
        assert!(en_bib.contains("[J]. Nature Materials, 2025, 24(3): 412-424."));
        assert!(en_bib.contains("DOI: 10.1038/s41563-025-02104-x."));
        assert!(en_bib.contains("CSTR: 32001.14.natmat.2025.001."));

        // GB/T 7714-2015 omits CSTR while preserving DOI
        let gbt2015 = reg
            .format_bibliography(
                std::slice::from_ref(&zh),
                "gbt7714-2015",
                OutputFormat::Plain,
            )
            .unwrap();
        assert!(gbt2015.contains("DOI: 10.1360/TB-2026-0042."));
        assert!(!gbt2015.contains("CSTR:"));

        // GB/T 7714-2025 author-date bilingual inline
        let zh_inline = reg
            .format_inline(
                std::slice::from_ref(&zh),
                "gbt7714-2025-author-date",
                &[],
                OutputFormat::Plain,
            )
            .unwrap();
        assert_eq!(zh_inline, "(张明 等, 2026)");

        let en_inline = reg
            .format_inline(
                std::slice::from_ref(&en4),
                "gbt7714-2025-author-date",
                &[],
                OutputFormat::Plain,
            )
            .unwrap();
        assert_eq!(en_inline, "(Smith et al., 2025)");

        // Document type codes: [M], [D], [C], [P], [R], [EB/OL], [J/OL]
        let cases = [
            (ItemType::Book, "[M]"),
            (ItemType::Thesis, "[D]"),
            (ItemType::ConferencePaper, "[C]"),
            (ItemType::Patent, "[P]"),
            (ItemType::Report, "[R]"),
            (ItemType::Webpage, "[EB/OL]"),
            (ItemType::Preprint, "[J/OL]"),
        ];
        for (item_type, expected_code) in cases {
            let mut doc = make_en_paper();
            doc.item_type = item_type;
            let rendered = reg
                .format_bibliography(
                    std::slice::from_ref(&doc),
                    "gbt7714-2025",
                    OutputFormat::Plain,
                )
                .unwrap();
            assert!(
                rendered.contains(expected_code),
                "expected {expected_code} in `{rendered}`"
            );
        }
    }

    #[test]
    fn all_ten_builtin_styles_and_rich_span_rendering() {
        let reg = StyleRegistry::new();
        let styles = reg.list_styles();
        assert_eq!(styles.len(), 10);

        let en = make_en_paper();
        let en_slice = std::slice::from_ref(&en);
        let expected_ids = [
            "gbt7714-2025",
            "gbt7714-2025-author-date",
            "gbt7714-2015",
            "nature",
            "science",
            "cell",
            "ieee",
            "apa7",
            "vancouver",
            "chicago18",
        ];
        for id in expected_ids {
            assert!(
                styles.iter().any(|m| m.id == id),
                "missing built-in style {id}"
            );
            let plain = reg
                .format_bibliography(en_slice, id, OutputFormat::Plain)
                .unwrap();
            assert!(!plain.is_empty(), "style {id} produced empty bibliography");
            let inline = reg
                .format_inline(en_slice, id, &[1], OutputFormat::Plain)
                .unwrap();
            assert!(!inline.is_empty(), "style {id} produced empty inline");
        }

        // Nature: italic journal, bold volume, superscript inline
        let nature_md = reg
            .format_bibliography(en_slice, "nature", OutputFormat::Markdown)
            .unwrap();
        assert!(nature_md.contains("*Nature Materials* **24**, 412-424 (2025)."));
        assert!(nature_md.contains("https://doi.org/10.1038/s41563-025-02104-x"));

        let nature_html = reg
            .format_bibliography(en_slice, "nature", OutputFormat::Html)
            .unwrap();
        assert!(nature_html.contains("<div class=\"csl-bib-body\">"));
        assert!(nature_html.contains("<i>Nature Materials</i> <b>24</b>"));

        let nature_rtf = reg
            .format_bibliography(en_slice, "nature", OutputFormat::Rtf)
            .unwrap();
        assert!(nature_rtf.starts_with(r"{\rtf1\ansi\ansicpg65001\deff0"));
        assert!(nature_rtf.contains(r"{\i Nature Materials} {\b 24}"));

        let nature_inline_html = reg
            .format_inline(en_slice, "nature", &[1, 2, 3], OutputFormat::Html)
            .unwrap();
        assert_eq!(nature_inline_html, "<sup>1-3</sup>");

        // Science: G. Family, italic journal, bold volume, (1) inline
        let science_md = reg
            .format_bibliography(en_slice, "science", OutputFormat::Markdown)
            .unwrap();
        assert!(science_md.contains("A. Smith, W. Zhang, "));
        assert!(science_md.contains("*Nature Materials* **24**, 412-424 (2025)."));
        assert_eq!(
            reg.format_inline(en_slice, "science", &[1], OutputFormat::Plain)
                .unwrap(),
            "(1)"
        );

        // Cell: italic journal AND italic volume
        let cell_md = reg
            .format_bibliography(en_slice, "cell", OutputFormat::Markdown)
            .unwrap();
        assert!(cell_md.contains("Smith, A., and Zhang, W. (2025)."));
        assert!(cell_md.contains("*Nature Materials* *24*, 412-424."));

        // IEEE: [1], "Title," *Journal*, vol. 24, no. 3, pp. 412-424, 2025, doi: ...
        let ieee_md = reg
            .format_bibliography(en_slice, "ieee", OutputFormat::Markdown)
            .unwrap();
        assert!(ieee_md.starts_with("[1] A. Smith and W. Zhang, \""));
        assert!(ieee_md.contains("*Nature Materials*, vol. 24, no. 3, pp. 412-424, 2025, doi: 10.1038/s41563-025-02104-x."));

        // APA 7: hanging indent in HTML/RTF, italic journal & volume, plain issue
        let apa_md = reg
            .format_bibliography(en_slice, "apa7", OutputFormat::Markdown)
            .unwrap();
        assert!(apa_md.contains("Smith, A., & Zhang, W. (2025)."));
        assert!(apa_md.contains("*Nature Materials*, *24*(3), 412-424."));
        let apa_html = reg
            .format_bibliography(en_slice, "apa7", OutputFormat::Html)
            .unwrap();
        assert!(apa_html.contains("padding-left:2em;text-indent:-2em;"));
        let apa_rtf = reg
            .format_bibliography(en_slice, "apa7", OutputFormat::Rtf)
            .unwrap();
        assert!(apa_rtf.contains(r"\pard\li420\fi-420"));

        // Vancouver: abbreviated journal, no dots on initials
        let vanc_plain = reg
            .format_bibliography(en_slice, "vancouver", OutputFormat::Plain)
            .unwrap();
        assert!(vanc_plain.contains("Smith A, Zhang W."));
        assert!(
            vanc_plain.contains("Nat Mater. 2025;24(3):412-424. doi:10.1038/s41563-025-02104-x")
        );

        // Chicago 18: inverted first author + normal second author, author-date without comma
        let chicago_md = reg
            .format_bibliography(en_slice, "chicago18", OutputFormat::Markdown)
            .unwrap();
        assert!(chicago_md.contains("Smith, Alice, and Wei Zhang. 2025."));
        assert!(chicago_md.contains("*Nature Materials* 24 (3): 412-424."));
        assert_eq!(
            reg.format_inline(en_slice, "chicago18", &[], OutputFormat::Plain)
                .unwrap(),
            "(Smith and Zhang 2025)"
        );
    }

    #[test]
    fn rtf_unicode_cjk_surrogates_and_html_xss_escaping() {
        // RTF escaping: control chars + CJK BMP <=32767 (`张` U+5F20=24352) + BMP >32767 (`铁` U+94C1=38081 -> -27455) + surrogate pair (`😀` U+1F600)
        let escaped = escape_rtf_unicode(r"A\B{C} 张铁é😀");
        assert!(escaped.contains(r"A\\B\{C\}"));
        assert!(escaped.contains(r"\u24352?"));
        assert!(escaped.contains(r"\u-27455?"));
        assert!(escaped.contains(r"\u233?"));
        // U+1F600 -> UTF-16 [0xD83D (-10179), 0xDE00 (-8704)]
        assert!(escaped.contains(r"\u-10179?\u-8704?"));

        // HTML XSS neutralization across full bibliography rendering
        let mut xss_paper = make_en_paper();
        xss_paper.title = "<script>alert('xss' & \"boom\")</script>".to_string();
        let reg = StyleRegistry::new();
        let html = reg
            .format_bibliography(std::slice::from_ref(&xss_paper), "apa7", OutputFormat::Html)
            .unwrap();
        assert!(!html.contains("<script>"));
        assert!(html
            .contains("&lt;script&gt;alert(&#39;xss&#39; &amp; &quot;boom&quot;)&lt;/script&gt;"));
    }

    #[test]
    fn custom_csl_xml_registration_respects_et_al_min_and_citation_format() {
        let csl_xml = r#"<?xml version="1.0" encoding="utf-8"?>
<style xmlns="http://purl.org/net/xbiblio/csl" class="in-text" version="1.0" default-locale="zh-CN">
  <info>
    <title>Tsinghua University Thesis (GB/T 7714)</title>
    <title-short>THU-Thesis</title-short>
    <id>http://www.zotero.org/styles/tsinghua-thesis-2026</id>
    <category citation-format="numeric"/>
    <category field="engineering"/>
  </info>
  <locale xml:lang="zh-CN">
    <terms>
      <term name="et-al">等</term>
    </terms>
  </locale>
  <bibliography et-al-min="3" et-al-use-first="2" hanging-indent="true">
    <layout/>
  </bibliography>
</style>"#;

        let parsed = parse_csl_xml(csl_xml).unwrap();
        assert_eq!(parsed.id, "tsinghua-thesis-2026");
        assert_eq!(parsed.citation_format, "numeric");
        assert_eq!(parsed.et_al_min, 3);
        assert_eq!(parsed.et_al_use_first, 2);
        assert!(parsed.hanging_indent);
        assert!(parsed.bilingual);

        let reg = StyleRegistry::new();
        let meta = reg.register_csl(csl_xml).unwrap();
        assert!(meta.custom);
        assert!(meta.numeric);
        assert_eq!(reg.list_styles().len(), 11);

        // With et-al-min=3, et-al-use-first=2, a 4-author paper truncates to 2 authors + 等!
        let zh = make_zh_four_authors_paper();
        let zh_slice = std::slice::from_ref(&zh);
        let bib = reg
            .format_bibliography(zh_slice, "tsinghua-thesis-2026", OutputFormat::Plain)
            .unwrap();
        assert!(bib.starts_with("[1] 张明, 李华, 等. "));
        assert!(!bib.contains("王强"));

        let bib_html = reg
            .format_bibliography(zh_slice, "tsinghua-thesis-2026", OutputFormat::Html)
            .unwrap();
        assert!(bib_html.contains("padding-left:2em;text-indent:-2em;"));

        let inline = reg
            .format_inline(zh_slice, "tsinghua-thesis-2026", &[2], OutputFormat::Html)
            .unwrap();
        assert_eq!(inline, "<sup>[2]</sup>");

        // Author-date custom Western CSL
        let ad_xml = r#"<style class="in-text" version="1.0" default-locale="en-US">
            <info>
                <title>Custom Ecology Author-Date</title>
                <id>custom-ecology-ad</id>
                <category citation-format="author-date"/>
            </info>
            <bibliography et-al-min="3" et-al-use-first="1" hanging-indent="false"/>
        </style>"#;
        reg.register_csl(ad_xml).unwrap();
        let en4 = make_en_four_authors_paper();
        let en4_slice = std::slice::from_ref(&en4);
        let ad_bib = reg
            .format_bibliography(en4_slice, "custom-ecology-ad", OutputFormat::Plain)
            .unwrap();
        assert!(ad_bib.starts_with("Smith, A., et al. (2025)."));
        let ad_inline = reg
            .format_inline(en4_slice, "custom-ecology-ad", &[], OutputFormat::Plain)
            .unwrap();
        assert_eq!(ad_inline, "(Smith et al., 2025)");

        // Invalid CSL fails cleanly
        assert!(matches!(
            parse_csl_xml("<not-csl/>"),
            Err(CiteFmtError::InvalidCsl(_))
        ));
    }

    #[test]
    fn bibtex_ris_csl_json_and_endnote_exporters() {
        let p = make_en_paper();

        // BibTeX
        let bib = export_bibtex(std::slice::from_ref(&p));
        assert!(bib.contains("@article{smith2025hydrogel,"));
        assert!(bib.contains("author = {Smith, Alice and Zhang, Wei},"));
        assert!(bib.contains("journal = {Nature Materials},"));
        assert!(bib.contains("year = {2025},"));
        assert!(bib.contains("volume = {24},"));
        assert!(bib.contains("number = {3},"));
        assert!(bib.contains("pages = {412--424},"));
        assert!(bib.contains("doi = {10.1038/s41563-025-02104-x},"));
        assert!(bib.contains("pmid = {39812041},"));
        assert!(bib.contains("eprint = {2408.09123},"));
        assert!(bib.contains("cstr = {32001.14.natmat.2025.001},"));
        assert!(bib.contains("issn = {1476-1122},"));
        assert!(bib.contains("url = {https://www.nature.com/articles/s41563-025-02104-x},"));
        assert!(bib.contains("abstract = {Matrix viscoelasticity governs osteogenesis.},"));
        assert!(bib.contains("keywords = {hydrogel, osteogenesis},"));

        // RIS
        let ris = export_ris(std::slice::from_ref(&p));
        assert!(ris.contains("TY  - JOUR\n"));
        assert!(ris.contains("AU  - Smith, Alice\n"));
        assert!(ris.contains("AU  - Zhang, Wei\n"));
        assert!(ris.contains("SP  - 412\n"));
        assert!(ris.contains("EP  - 424\n"));
        assert!(ris.contains("DO  - 10.1038/s41563-025-02104-x\n"));
        assert!(ris.contains("N1  - CSTR: 32001.14.natmat.2025.001\n"));
        assert!(ris.trim_end().ends_with("ER  -"));

        // EndNote Refer
        let enw = export_endnote(std::slice::from_ref(&p));
        assert!(enw.contains("%0 Journal Article\n"));
        assert!(enw
            .contains("%T Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation\n"));
        assert!(enw.contains("%A Smith, Alice\n"));
        assert!(enw.contains("%J Nature Materials\n"));
        assert!(enw.contains("%D 2025\n"));
        assert!(enw.contains("%V 24\n"));
        assert!(enw.contains("%N 3\n"));
        assert!(enw.contains("%P 412-424\n"));
        assert!(enw.contains("%R 10.1038/s41563-025-02104-x\n"));
        assert!(enw.contains("%@ 1476-1122\n"));
        assert!(enw.contains("%X Matrix viscoelasticity governs osteogenesis.\n"));
        assert!(enw.contains("%K hydrogel\n"));
        assert!(enw.contains("%U https://www.nature.com/articles/s41563-025-02104-x\n"));

        // CSL-JSON 1.0.2
        let csl_str = export_csl_json(std::slice::from_ref(&p)).unwrap();
        let csl_val: serde_json::Value = serde_json::from_str(&csl_str).unwrap();
        let item = &csl_val[0];
        assert_eq!(item["id"], "smith2025hydrogel");
        assert_eq!(item["type"], "article-journal");
        assert_eq!(item["container-title"], "Nature Materials");
        assert_eq!(item["container-title-short"], "Nat Mater");
        assert_eq!(
            item["issued"]["date-parts"][0],
            serde_json::json!([2025, 3, 14])
        );
        assert_eq!(item["DOI"], "10.1038/s41563-025-02104-x");
        assert_eq!(item["PMID"], "39812041");
        assert_eq!(item["PMCID"], "PMC11982041");
        assert_eq!(item["ISSN"], "1476-1122");
        assert_eq!(
            item["URL"],
            "https://www.nature.com/articles/s41563-025-02104-x"
        );
        let note = item["note"].as_str().unwrap();
        assert!(note.contains("CSTR: 32001.14.natmat.2025.001"));
        assert!(note.contains("arXiv: 2408.09123"));
    }

    #[test]
    fn sdk_client_end_to_end_cite_adapter() {
        let tmp = TempDir::new("sdk-e2e");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let saved_en = store.upsert_paper(make_en_paper()).unwrap();
        let saved_zh = store.upsert_paper(make_zh_four_authors_paper()).unwrap();

        let registry = Arc::new(StyleRegistry::new());
        let adapter = Arc::new(CiteAdapter::new(Arc::clone(&store), Arc::clone(&registry)));

        let client = PaperForgeClient::with_config(
            ClientConfig::new()
                .with_enabled_tools::<[&str; 0], &str>([])
                .with_adapter(adapter),
        );

        let cap = client.capability("cite").expect("cite adapter registered");
        assert_eq!(cap.protocol_version, PROTOCOL_VERSION);
        assert!(cap.available);
        assert_eq!(cap.operations.len(), CITE_OPERATIONS.len());

        // 1. cite.styles
        let styles_res = client.run(&ToolRequest::new("cite.styles"), RunOptions::new());
        assert_eq!(styles_res.status, STATUS_SUCCEEDED);
        assert_eq!(styles_res.metadata["count"].as_u64(), Some(10));

        // 2. cite.format with all_formats: true (matches internal/sdk/core_client.go FormatCitation)
        let mut events: Vec<Event> = Vec::new();
        let fmt_req = ToolRequest::new("cite.format")
            .input_value("paper_ids", vec![saved_zh.id.clone(), saved_en.id.clone()])
            .option("style", "gbt7714-2025")
            .option("all_formats", true);
        let fmt_res = client.run(
            &fmt_req,
            RunOptions::new().on_event(&mut |ev| events.push(ev.clone())),
        );
        assert_eq!(fmt_res.status, STATUS_SUCCEEDED);
        assert!(events
            .iter()
            .any(|e| e.stage == "cite.format" && e.state == EVENT_STATE_DONE));
        let plain = fmt_res.metadata["plain"].as_str().unwrap();
        let markdown = fmt_res.metadata["markdown"].as_str().unwrap();
        let html = fmt_res.metadata["html"].as_str().unwrap();
        let rtf = fmt_res.metadata["rtf"].as_str().unwrap();
        assert!(plain.contains("[1] 张明, 李华, 王强, 等."));
        assert!(plain.contains("[2] SMITH A, ZHANG W."));
        assert!(markdown.contains("科学通报"));
        assert!(html.contains("<div class=\"csl-bib-body\">"));
        assert!(rtf.starts_with(r"{\rtf1\ansi\ansicpg65001\deff0"));
        assert!(rtf.contains(r"\u24352?"));

        // 3. cite.inline with explicit numbers
        let inline_req = ToolRequest::new("cite.inline")
            .input_value("paper_ids", vec![saved_en.id.clone()])
            .option("style", "ieee")
            .option("numbers", vec![4usize])
            .option("format", "plain");
        let inline_res = client.run(&inline_req, RunOptions::new());
        assert_eq!(inline_res.status, STATUS_SUCCEEDED);
        assert_eq!(inline_res.metadata["content"].as_str(), Some("[4]"));

        // 4. cite.export with output_dir -> writes citations.bib and attaches SHA-256 artifact
        let export_dir = tmp.path.join("exports");
        let exp_req = ToolRequest::new("cite.export")
            .input_value("paper_ids", vec![saved_en.id.clone()])
            .option("format", "bibtex")
            .output_dir(&export_dir);
        let exp_res = client.run(&exp_req, RunOptions::new());
        assert_eq!(exp_res.status, STATUS_SUCCEEDED);
        assert!(exp_res.metadata["content"]
            .as_str()
            .unwrap()
            .contains("pages = {412--424}"));
        let art = exp_res
            .artifact("citations")
            .expect("citations artifact emitted");
        assert_eq!(art.media_type, "application/x-bibtex");
        let sha = art.sha256.as_deref().expect("artifact sha256 computed");
        assert_eq!(sha.len(), 64);
        assert!(export_dir.join("citations.bib").is_file());

        // 5. cite.register_csl + immediate formatting with inline `papers`
        let custom_csl = r#"<style class="in-text" version="1.0" default-locale="en-US">
            <info>
                <title>Lab Short Style</title>
                <id>lab-short</id>
                <category citation-format="numeric"/>
            </info>
            <bibliography et-al-min="2" et-al-use-first="1" hanging-indent="false"/>
        </style>"#;
        let reg_res = client.run(
            &ToolRequest::new("cite.register_csl").input_string("xml", custom_csl),
            RunOptions::new(),
        );
        assert_eq!(reg_res.status, STATUS_SUCCEEDED);
        assert_eq!(reg_res.metadata["style"]["id"].as_str(), Some("lab-short"));

        let custom_fmt = client.run(
            &ToolRequest::new("cite.format")
                .input_value("papers", vec![make_en_paper()])
                .option("style", "lab-short"),
            RunOptions::new(),
        );
        assert_eq!(custom_fmt.status, STATUS_SUCCEEDED);
        assert!(custom_fmt.metadata["content"]
            .as_str()
            .unwrap()
            .starts_with("[1] Smith A, et al. "));

        // 6. cite.register_csl via file path + RIS/CSL-JSON/EndNote exports with artifacts
        let csl_file = tmp.path.join("pku-thesis.csl");
        fs::write(
            &csl_file,
            r#"<style class="in-text" version="1.0" default-locale="zh-CN">
                <info>
                    <title>PKU Thesis Style</title>
                    <id>pku-thesis</id>
                    <category citation-format="numeric"/>
                </info>
                <bibliography et-al-min="4" et-al-use-first="3"/>
            </style>"#,
        )
        .unwrap();
        let reg_file_res = client.run(
            &ToolRequest::new("cite.register_csl")
                .input_string("path", csl_file.to_string_lossy().as_ref()),
            RunOptions::new(),
        );
        assert_eq!(reg_file_res.status, STATUS_SUCCEEDED);
        assert_eq!(
            reg_file_res.metadata["style"]["id"].as_str(),
            Some("pku-thesis")
        );

        for (fmt, expected_file, expected_mime) in [
            (
                "ris",
                "citations.ris",
                "application/x-research-info-systems",
            ),
            (
                "csl-json",
                "citations.json",
                "application/vnd.citationstyles.csl+json",
            ),
            ("enw", "citations.enw", "application/x-endnote-refer"),
        ] {
            let res = client.run(
                &ToolRequest::new("cite.export")
                    .input_value("paper_ids", vec![saved_en.id.clone()])
                    .option("format", fmt)
                    .output_dir(&export_dir),
                RunOptions::new(),
            );
            assert_eq!(res.status, STATUS_SUCCEEDED);
            let art = res.artifact("citations").unwrap();
            assert_eq!(art.media_type, expected_mime);
            assert!(art.sha256.as_deref().is_some_and(|s| s.len() == 64));
            assert!(export_dir.join(expected_file).is_file());
        }

        // 7. Unknown style and missing paper fail cleanly with structured SDK errors
        let bad_style = client.run(
            &ToolRequest::new("cite.format")
                .input_value("paper_ids", vec![saved_en.id.clone()])
                .option("style", "does-not-exist"),
            RunOptions::new(),
        );
        assert_ne!(bad_style.status, STATUS_SUCCEEDED);
        assert!(bad_style.error.is_some());

        let missing_paper = client.run(
            &ToolRequest::new("cite.format")
                .input_value("paper_ids", vec!["PF_MISSING".to_string()])
                .option("style", "apa7"),
            RunOptions::new(),
        );
        assert_ne!(missing_paper.status, STATUS_SUCCEEDED);
        assert!(missing_paper.error.is_some());

        // 8. export_bibtex plugs directly into LibraryStore::set_bib_formatter
        store.set_bib_formatter(Arc::new(export_bibtex));
        let auto_bib = tmp.path.join("auto_refs.bib");
        store.register_bib_export(None, &auto_bib).unwrap();
        let synced = fs::read_to_string(&auto_bib).unwrap();
        assert!(synced.contains("pages = {412--424},"));
        assert!(synced.contains("cstr = {32001.14.csb.2026.0042},"));
    }

    #[test]
    fn output_format_case_insensitive_parsing() {
        assert_eq!(OutputFormat::parse("PLAIN").unwrap(), OutputFormat::Plain);
        assert_eq!(OutputFormat::parse("Md").unwrap(), OutputFormat::Markdown);
        assert_eq!(OutputFormat::parse("HTML").unwrap(), OutputFormat::Html);
        assert_eq!(OutputFormat::parse("Rtf").unwrap(), OutputFormat::Rtf);
        assert!(matches!(
            OutputFormat::parse("docx"),
            Err(CiteFmtError::InvalidFormat(_))
        ));
    }
}
