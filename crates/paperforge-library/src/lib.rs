//! PaperForge Desktop standalone Native Library engine.
//!
//! Provides a zero-Zotero SQLite WAL Schema v8 library store (backward compatible with
//! `paperforge-daemon` Schema v7), Better-BibTeX-grade CiteKey pinning, Windows-safe
//! human-readable PDF archiving, 4-level deduplication & ACID lossless merging, unified
//! Organizer with atomic `org-snapshot.json` mirroring, automatic `.bib` export sync,
//! EasyScholar journal metrics caching, and a PaperForge SDK Protocol 0.1.0 [`ToolAdapter`].

pub mod adapter;
pub mod citekey;
pub mod dedup;
pub mod model;
pub mod store;

pub use adapter::{LibraryAdapter, LIBRARY_OPERATIONS};
pub use citekey::{archive_file, compute_file_sha256, format_archive_rel_path, generate_cite_key};
pub use dedup::title_similarity;
pub use model::{
    contains_cjk, detect_language, iso_after_days, new_paper_id, normalize_arxiv_id, normalize_doi,
    normalize_journal_key, now_iso, parse_creator_string, strip_arxiv_version, unix_secs_to_iso,
    ArchiveMode, Attachment, BibExportTarget, Creator, DedupCandidate, Folder, ItemType,
    JournalMetric, ListOptions, MergeOptions, OrgCounts, OrgTree, Paper,
};
pub use store::{BibFormatter, LibraryStore, LIBRARY_SCHEMA_VERSION};

use paperforge_sdk::SdkError;
use thiserror::Error;

/// Unified error type returned by `paperforge-library` operations.
#[derive(Debug, Error)]
pub enum LibraryError {
    #[error("invalid input: {0}")]
    InvalidInput(String),
    #[error("not found: {0}")]
    NotFound(String),
    #[error("conflict: {0}")]
    Conflict(String),
    #[error("io error: {0}")]
    Io(#[from] std::io::Error),
    #[error("sqlite error: {0}")]
    Sqlite(#[from] rusqlite::Error),
    #[error("json error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("{0}")]
    Other(String),
}

impl From<LibraryError> for SdkError {
    fn from(err: LibraryError) -> Self {
        match err {
            LibraryError::InvalidInput(msg) => SdkError::InvalidInput(msg),
            LibraryError::NotFound(msg) => SdkError::NotFound(msg),
            LibraryError::Conflict(msg) => SdkError::InvalidInput(msg),
            LibraryError::Io(e) => SdkError::Io(e),
            LibraryError::Json(e) => SdkError::Json(e),
            LibraryError::Sqlite(e) => SdkError::Internal(e.to_string()),
            LibraryError::Other(msg) => SdkError::Internal(msg),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use paperforge_sdk::{
        ClientConfig, Event, PaperForgeClient, RunOptions, ToolRequest, EVENT_STATE_DONE,
        PROTOCOL_VERSION, STATUS_SUCCEEDED,
    };
    use rusqlite::Connection;
    use std::collections::HashSet;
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
                "paperforge-library-test-{label}-{}-{seq}",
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

    fn make_smith_paper() -> Paper {
        Paper {
            title: "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling".to_string(),
            creators: vec![
                Creator {
                    role: "author".to_string(),
                    family: "Smith".to_string(),
                    given: "Alice".to_string(),
                    ..Creator::default()
                },
                Creator {
                    role: "author".to_string(),
                    family: "Chen".to_string(),
                    given: "Wei".to_string(),
                    ..Creator::default()
                },
            ],
            year: 2025,
            journal: "Nature Materials".to_string(),
            volume: "24".to_string(),
            issue: "3".to_string(),
            pages: "412-424".to_string(),
            doi: "https://doi.org/10.1038/s41563-025-02104-x".to_string(),
            pmid: "39812041".to_string(),
            abstract_text: "Matrix viscoelasticity regulates stem cell osteogenesis independently of elastic modulus.".to_string(),
            tags: vec!["hydrogel".to_string(), "bone".to_string()],
            ..Paper::default()
        }
    }

    #[test]
    fn model_normalization_wire_schema_and_bibitem_roundtrip() {
        // Full-width Chinese punctuation in DOI + arXiv URL normalization
        assert_eq!(
            normalize_doi("DOI：https://doi.org/10．1038／s41563－025—02104-x."),
            "10.1038/s41563-025-02104-x"
        );
        assert_eq!(
            normalize_arxiv_id("https://arxiv.org/pdf/2408.09123v2.pdf"),
            "2408.09123v2"
        );
        assert_eq!(strip_arxiv_version("arXiv:2408.09123v2"), "2408.09123");
        assert_eq!(unix_secs_to_iso(0), "1970-01-01T00:00:00Z");

        // Creator parsing for Western, inverted, and CJK names
        let c1 = Creator::parse_creator_string("Smith, Alice");
        assert_eq!(c1.display_name(), "Alice Smith");
        assert_eq!(c1.inverted_name(), "Smith, Alice");
        assert_eq!(c1.surname(), "Smith");

        let c2 = Creator::parse_creator_string("张明");
        assert_eq!(c2.family, "张");
        assert_eq!(c2.given, "明");
        assert_eq!(c2.display_name(), "张明");
        assert_eq!(c2.inverted_name(), "张明");

        // Go wire schema compatibility: empty item_type & null slices deserialize safely
        let go_json = r#"{
            "id": "PF123456",
            "cite_key": "smith2025tunable",
            "cite_key_pinned": true,
            "item_type": "",
            "title": "Sample",
            "abstract": "Concise summary",
            "tags": null,
            "extra": null
        }"#;
        let mut decoded: Paper = serde_json::from_str(go_json).unwrap();
        assert_eq!(decoded.item_type, ItemType::JournalArticle);
        assert_eq!(decoded.abstract_text, "Concise summary");
        decoded.normalize();
        let encoded = serde_json::to_value(&decoded).unwrap();
        assert_eq!(encoded["abstract"], "Concise summary");
        assert_eq!(encoded["item_type"], "journal_article");

        // Paper::to_bib_item preserves all key fields
        let mut p = make_smith_paper();
        p.id = "PF0001".to_string();
        p.cite_key = "smith2025tunable".to_string();
        p.normalize();
        assert_eq!(p.authors_short(), "Smith et al.");
        let bib = p.to_bib_item();
        assert_eq!(bib.item_key, "PF0001");
        assert_eq!(bib.cite_key.as_deref(), Some("smith2025tunable"));
        assert_eq!(bib.year, Some(2025));
        assert_eq!(bib.doi.as_deref(), Some("10.1038/s41563-025-02104-x"));
        assert_eq!(bib.venue.as_deref(), Some("Nature Materials"));
        assert_eq!(
            bib.abstract_text.as_deref(),
            Some("Matrix viscoelasticity regulates stem cell osteogenesis independently of elastic modulus.")
        );

        // Unique paper IDs
        let ids: HashSet<String> = (0..64).map(|_| new_paper_id()).collect();
        assert_eq!(ids.len(), 64);
        assert!(ids.iter().all(|id| id.starts_with("PF") && id.len() == 8));
    }

    #[test]
    fn v7_to_v8_migration_with_null_legacy_columns_and_fts_backfill() {
        let tmp = TempDir::new("v7-migrate");
        let indexes_dir = tmp.path.join(".paperforge").join("indexes");
        fs::create_dir_all(&indexes_dir).unwrap();
        let db_path = indexes_dir.join("paperforge.db");

        // Seed a synthetic legacy Schema v7 database (with NULL columns, text `year`,
        // legacy content='papers' FTS5 table, and legacy `journal_metrics`).
        {
            let conn = Connection::open(&db_path).unwrap();
            conn.execute_batch(
                r#"
                CREATE TABLE papers (
                    zotero_key TEXT PRIMARY KEY,
                    citation_key TEXT,
                    title TEXT NOT NULL,
                    year TEXT,
                    doi TEXT,
                    pmid TEXT,
                    journal TEXT,
                    first_author TEXT,
                    authors_json TEXT,
                    abstract TEXT,
                    domain TEXT,
                    has_pdf INTEGER DEFAULT 0,
                    pdf_path TEXT,
                    updated_at TEXT
                );
                CREATE VIRTUAL TABLE paper_fts USING fts5(title, abstract, domain, content='papers', content_rowid='rowid');
                CREATE TABLE paper_aliases (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    paper_id TEXT NOT NULL,
                    alias TEXT NOT NULL,
                    alias_norm TEXT NOT NULL,
                    alias_type TEXT NOT NULL
                );
                CREATE TABLE journal_metrics (
                    journal_key TEXT PRIMARY KEY,
                    journal_name TEXT NOT NULL DEFAULT '',
                    issn TEXT NOT NULL DEFAULT '',
                    impact_factor TEXT NOT NULL DEFAULT '',
                    impact_factor_source TEXT NOT NULL DEFAULT '',
                    journal_partition TEXT NOT NULL DEFAULT '',
                    fetched_at REAL NOT NULL DEFAULT 0
                );
                INSERT INTO papers (zotero_key, citation_key, title, year, doi, journal, first_author, authors_json, abstract, has_pdf)
                VALUES
                    ('ZOT001', 'legacy2023ferro', 'Ferroptosis Mechanisms in Hepatocellular Carcinoma', '2023', NULL, 'Hepatology', 'Alice Wong', '["Alice Wong", "Bob Li"]', NULL, 0),
                    ('ZOT002', NULL, '铁死亡调控肿瘤免疫微环境的最新进展', '2024', NULL, '科学通报', '张明', NULL, NULL, 0);
                INSERT INTO journal_metrics (journal_key, journal_name, issn, impact_factor, impact_factor_source, journal_partition, fetched_at)
                VALUES ('hepatology', 'Hepatology', '0270-9139', '12.9', 'easyscholar', '中科院一区', 1700000000.0);
                "#,
            )
            .unwrap();
        }

        // Open via LibraryStore -> should migrate seamlessly to v8 and backfill FTS5
        let store = LibraryStore::open(&tmp.path).unwrap();
        assert!(tmp.path.join("paperforge.json").is_file());

        let p1 = store.get_paper("ZOT001").unwrap().unwrap();
        assert_eq!(p1.year, 2023);
        assert_eq!(p1.cite_key, "legacy2023ferro");
        assert_eq!(p1.creators.len(), 2);
        assert_eq!(p1.language, "en");

        let p2 = store.get_paper("ZOT002").unwrap().unwrap();
        assert_eq!(p2.year, 2024);
        assert_eq!(p2.language, "zh");
        assert_eq!(p2.first_author, "张明");

        // Backfilled English FTS5 search works immediately on legacy v7 rows
        let en_hits = store
            .list_papers(&ListOptions {
                query: "Ferroptosis Hepatocellular".to_string(),
                ..ListOptions::default()
            })
            .unwrap();
        assert_eq!(en_hits.len(), 1);
        assert_eq!(en_hits[0].id, "ZOT001");

        // CJK substring search works immediately on legacy v7 rows
        let zh_hits = store
            .list_papers(&ListOptions {
                query: "铁死亡".to_string(),
                ..ListOptions::default()
            })
            .unwrap();
        assert_eq!(zh_hits.len(), 1);
        assert_eq!(zh_hits[0].id, "ZOT002");

        // Legacy journal_metrics rows survived migration
        let jm = store
            .get_journal_metric("Hepatology", "0270-9139")
            .unwrap()
            .unwrap();
        assert!((jm.impact_factor - 12.9).abs() < 1e-6);
        assert_eq!(jm.partition, "中科院一区");
    }

    #[test]
    fn citekey_generation_diacritics_stopwords_collisions_cjk_and_pinning() {
        let mut existing = HashSet::new();

        // Diacritics + stopwords
        let p_muller = Paper {
            title: "The Role of Matrix Stiffness in Angiogenesis".to_string(),
            creators: vec![Creator {
                family: "Müller".to_string(),
                given: "Lukas".to_string(),
                ..Creator::default()
            }],
            year: 2025,
            ..Paper::default()
        };
        let k1 = generate_cite_key(&p_muller, &existing);
        assert_eq!(k1, "muller2025role");
        existing.insert(k1.clone());

        // Collision -> `a`, then `b`
        let k2 = generate_cite_key(&p_muller, &existing);
        assert_eq!(k2, "muller2025rolea");
        existing.insert(k2);
        let k3 = generate_cite_key(&p_muller, &existing);
        assert_eq!(k3, "muller2025roleb");

        // Special Latin ligature `Sørensen`
        let p_soren = Paper {
            title: "A Comprehensive Atlas of Bone".to_string(),
            creators: vec![Creator {
                family: "Sørensen".to_string(),
                given: "Freja".to_string(),
                ..Creator::default()
            }],
            year: 2024,
            ..Paper::default()
        };
        assert_eq!(
            generate_cite_key(&p_soren, &existing),
            "sorensen2024comprehensive"
        );

        // CJK surname mapped + pure CJK title fallback
        let p_zh = Paper {
            title: "面向颅颌面缺损修复的水凝胶研究".to_string(),
            creators: vec![Creator::parse_creator_string("张明")],
            year: 2025,
            ..Paper::default()
        };
        let kz = generate_cite_key(&p_zh, &existing);
        assert_eq!(kz, "zhang2025");

        // Unmapped CJK surname fallback
        let p_rare_zh = Paper {
            title: "罕见姓氏文献测试".to_string(),
            creators: vec![Creator {
                family: "龘".to_string(),
                given: "明".to_string(),
                ..Creator::default()
            }],
            year: 2026,
            ..Paper::default()
        };
        assert_eq!(generate_cite_key(&p_rare_zh, &existing), "zh2026");

        // Pinning immutability in store
        let tmp = TempDir::new("citekey-pin");
        let store = LibraryStore::open(&tmp.path).unwrap();
        let saved = store.upsert_paper(p_muller).unwrap();
        assert_eq!(saved.cite_key, "muller2025role");

        let pinned = store
            .pin_cite_key(&saved.id, "custom_pinned_key", true)
            .unwrap();
        assert_eq!(pinned.cite_key, "custom_pinned_key");
        assert!(pinned.cite_key_pinned);

        // Old CiteKey still resolves via alias!
        let by_old = store.resolve_paper("muller2025role").unwrap().unwrap();
        assert_eq!(by_old.id, saved.id);

        // Subsequent upsert trying to change cite_key MUST preserve the pinned key
        let mut modified = pinned.clone();
        modified.cite_key = "attempted_overwrite".to_string();
        modified.title = "Updated Title".to_string();
        let after = store.upsert_paper(modified).unwrap();
        assert_eq!(after.cite_key, "custom_pinned_key");
        assert!(after.cite_key_pinned);
        assert_eq!(after.title, "Updated Title");

        // Another paper cannot steal the pinned CiteKey
        let other = store.upsert_paper(p_soren).unwrap();
        let conflict = store.pin_cite_key(&other.id, "custom_pinned_key", true);
        assert!(matches!(conflict, Err(LibraryError::Conflict(_))));
    }

    #[test]
    fn cjk_substring_and_fts5_english_search() {
        let tmp = TempDir::new("search");
        let store = LibraryStore::open(&tmp.path).unwrap();

        let p_en = store.upsert_paper(make_smith_paper()).unwrap();
        let p_zh = store
            .upsert_paper(Paper {
                title: "细胞铁死亡与肿瘤免疫治疗协同增效机制研究".to_string(),
                creators: vec![Creator::parse_creator_string("张明")],
                year: 2025,
                journal: "中华医学杂志".to_string(),
                abstract_text: "本研究系统探讨铁死亡在实体瘤中的作用。".to_string(),
                ..Paper::default()
            })
            .unwrap();

        let zh_res = store
            .list_papers(&ListOptions {
                query: "铁死亡".to_string(),
                ..ListOptions::default()
            })
            .unwrap();
        assert_eq!(zh_res.len(), 1);
        assert_eq!(zh_res[0].id, p_zh.id);

        let en_res = store
            .list_papers(&ListOptions {
                query: "Viscoelastic YAP/TAZ".to_string(),
                ..ListOptions::default()
            })
            .unwrap();
        assert_eq!(en_res.len(), 1);
        assert_eq!(en_res[0].id, p_en.id);

        let lang_zh = store
            .list_papers(&ListOptions {
                language: "zh".to_string(),
                ..ListOptions::default()
            })
            .unwrap();
        assert_eq!(lang_zh.len(), 1);
        assert_eq!(lang_zh[0].id, p_zh.id);
    }

    #[test]
    fn pdf_archiving_human_readable_sha256_reuse_collision_si_and_link_mode() {
        let tmp = TempDir::new("archive");
        let store = LibraryStore::open(&tmp.path).unwrap();
        let staging = tmp.path.join("incoming");
        fs::create_dir_all(&staging).unwrap();

        let pdf_v1 = staging.join("raw_download_001.pdf");
        let pdf_v1_dup = staging.join("same_bytes.pdf");
        let pdf_v2 = staging.join("different_bytes.pdf");
        let si_pdf = staging.join("supplement.pdf");
        let linked_pdf = staging.join("external_linked.pdf");

        fs::write(&pdf_v1, b"%PDF-1.7\nMain paper version 1").unwrap();
        fs::write(&pdf_v1_dup, b"%PDF-1.7\nMain paper version 1").unwrap();
        fs::write(&pdf_v2, b"%PDF-1.7\nMain paper revised version 2").unwrap();
        fs::write(&si_pdf, b"%PDF-1.7\nSupplementary figures").unwrap();
        fs::write(&linked_pdf, b"%PDF-1.7\nExternal link only").unwrap();

        let mut paper = make_smith_paper();
        paper.title = "Tunable: Viscoelastic* Hydrogels? <2025>".to_string();
        let saved = store.upsert_paper(paper).unwrap();

        // 1. Copy mode: Windows-safe human-readable path
        let att1 = store
            .add_attachment(&saved.id, &pdf_v1, "main_pdf", ArchiveMode::Copy)
            .unwrap();
        assert_eq!(
            att1.rel_path,
            "papers/2025/Smith_2025_Tunable_Viscoelastic_Hydrogels_2025.pdf"
        );
        assert!(tmp.path.join(&att1.rel_path).is_file());

        // 2. Identical SHA-256 reuses existing archived path without creating `_2`
        let att1_reuse = store
            .add_attachment(&saved.id, &pdf_v1_dup, "main_pdf", ArchiveMode::Copy)
            .unwrap();
        assert_eq!(att1_reuse.rel_path, att1.rel_path);
        assert_eq!(att1_reuse.sha256, att1.sha256);

        // 3. Different bytes at same base name creates `_2` collision suffix
        let att2 = store
            .add_attachment(&saved.id, &pdf_v2, "main_pdf", ArchiveMode::Copy)
            .unwrap();
        assert_eq!(
            att2.rel_path,
            "papers/2025/Smith_2025_Tunable_Viscoelastic_Hydrogels_2025_2.pdf"
        );
        assert!(tmp.path.join(&att2.rel_path).is_file());

        // 4. Supplementary role gets `_SI` suffix
        let att_si = store
            .add_attachment(&saved.id, &si_pdf, "supplementary", ArchiveMode::Copy)
            .unwrap();
        assert_eq!(
            att_si.rel_path,
            "papers/2025/Smith_2025_Tunable_Viscoelastic_Hydrogels_2025_SI.pdf"
        );

        // 5. Link mode does NOT copy file into papers/
        let p2 = store
            .upsert_paper(Paper {
                title: "Linked Reference Paper".to_string(),
                creators: vec![Creator::parse_creator_string("Lin Chen")],
                year: 2024,
                ..Paper::default()
            })
            .unwrap();
        let att_link = store
            .add_attachment(&p2.id, &linked_pdf, "main_pdf", ArchiveMode::Link)
            .unwrap();
        assert_eq!(PathBuf::from(&att_link.abs_path), linked_pdf);
        assert!(!tmp.path.join("papers/2024").exists());

        // SHA-256 resolves the paper
        let resolved = store.resolve_paper(&att1.sha256).unwrap().unwrap();
        assert_eq!(resolved.id, saved.id);
    }

    #[test]
    fn organizer_org_snapshot_and_auto_bib_sync() {
        let tmp = TempDir::new("org-bib");
        let store = LibraryStore::open(&tmp.path).unwrap();

        let p1 = store.upsert_paper(make_smith_paper()).unwrap();
        let p2 = store
            .upsert_paper(Paper {
                title: "Injectable Biomedical Scaffolds".to_string(),
                creators: vec![Creator::parse_creator_string("Lin Chen")],
                year: 2024,
                journal: "Advanced Materials".to_string(),
                ..Paper::default()
            })
            .unwrap();

        let folder = store
            .create_folder("Bone Hydrogels", None, Some("#d97706"))
            .unwrap();
        let sub = store
            .create_folder("Viscoelasticity", Some(&folder.id), None)
            .unwrap();
        let renamed = store
            .rename_folder(&sub.id, "Stress Relaxation", Some("#2563eb"))
            .unwrap();
        assert_eq!(renamed.name, "Stress Relaxation");

        // Register automatic project refs.bib BEFORE assigning papers
        let bib_path = tmp.path.join("manuscript").join("refs.bib");
        let target = store
            .register_bib_export(Some(&folder.id), &bib_path)
            .unwrap();
        assert_eq!(target.folder_id, folder.id);
        assert!(bib_path.is_file());

        // Assign p1 -> refs.bib auto-syncs!
        store
            .assign_papers(&folder.id, std::slice::from_ref(&p1.id), false)
            .unwrap();
        let bib_text = fs::read_to_string(&bib_path).unwrap();
        assert!(bib_text.contains(&p1.cite_key));
        assert!(!bib_text.contains(&p2.cite_key));

        // Verify atomic org-snapshot.json mirror
        let snap_path = store.engine_dir().join("config").join("org-snapshot.json");
        assert!(snap_path.is_file());
        let snap_val: serde_json::Value =
            serde_json::from_slice(&fs::read(&snap_path).unwrap()).unwrap();
        assert_eq!(snap_val["folders"].as_array().unwrap().len(), 2);
        assert_eq!(snap_val["memberships"].as_array().unwrap().len(), 1);

        // Verify OrgTree counts
        let tree = store.org_tree().unwrap();
        assert_eq!(tree.counts.total, 2);
        assert_eq!(tree.counts.uncategorized, 1);
        assert_eq!(tree.counts.missing_pdf, 2);
        assert_eq!(
            tree.folders
                .iter()
                .find(|f| f.id == folder.id)
                .unwrap()
                .count,
            1
        );

        // Plug in a custom BibFormatter (simulating paperforge-citefmt hook)
        store.set_bib_formatter(Arc::new(|papers| {
            papers
                .iter()
                .map(|p| format!("% CUSTOM: {}", p.cite_key))
                .collect::<Vec<_>>()
                .join("\n")
        }));
        store.sync_bib_exports().unwrap();
        let custom_bib = fs::read_to_string(&bib_path).unwrap();
        assert!(custom_bib.contains(&format!("% CUSTOM: {}", p1.cite_key)));

        // Delete parent folder re-parents subfolder to root
        store.delete_folder(&folder.id).unwrap();
        let tree_after = store.org_tree().unwrap();
        assert_eq!(tree_after.folders.len(), 1);
        assert_eq!(tree_after.folders[0].id, sub.id);
        assert_eq!(tree_after.folders[0].parent_id, "");
    }

    #[test]
    fn four_level_dedup_ignore_lossless_merge_and_zero_broken_links() {
        let tmp = TempDir::new("dedup-merge");
        let store = LibraryStore::open(&tmp.path).unwrap();
        let staging = tmp.path.join("pdfs");
        fs::create_dir_all(&staging).unwrap();

        let pub_pdf = staging.join("published.pdf");
        let pre_pdf = staging.join("preprint.pdf");
        fs::write(&pub_pdf, b"%PDF-1.7\nPublished Nature Materials PDF").unwrap();
        fs::write(&pre_pdf, b"%PDF-1.7\nEarly bioRxiv Preprint PDF").unwrap();

        // Published paper + matching Preprint (Level 3: Preprint -> Published)
        let published = store.upsert_paper(make_smith_paper()).unwrap();
        store
            .add_attachment(&published.id, &pub_pdf, "main_pdf", ArchiveMode::Copy)
            .unwrap();

        let preprint = store
            .upsert_paper(Paper {
                cite_key: "smith2024preprint".to_string(),
                item_type: ItemType::Preprint,
                title: "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling".to_string(),
                creators: vec![Creator::parse_creator_string("Alice Smith")],
                year: 2024,
                journal: "bioRxiv".to_string(),
                arxiv_id: "2408.09123v1".to_string(),
                tags: vec!["preprint-tag".to_string()],
                ..Paper::default()
            })
            .unwrap();
        store
            .add_attachment(&preprint.id, &pre_pdf, "main_pdf", ArchiveMode::Copy)
            .unwrap();

        // Incoming check catches Level 2 arXiv version-stripped duplicate (`v2` vs `v1`)
        let incoming_v2 = Paper {
            title: "Different Working Title".to_string(),
            arxiv_id: "2408.09123v2".to_string(),
            ..Paper::default()
        };
        let dup_l2 = store
            .check_incoming_duplicate(&incoming_v2)
            .unwrap()
            .unwrap();
        assert_eq!(dup_l2.level, 2);
        assert_eq!(dup_l2.primary_id, preprint.id);

        // Incoming check catches Level 1 SHA-256 match
        let (pub_sha, _) = compute_file_sha256(&pub_pdf).unwrap();
        let incoming_sha = Paper {
            title: "Completely Unrelated Filename".to_string(),
            pdf_sha256: pub_sha,
            ..Paper::default()
        };
        let dup_l1 = store
            .check_incoming_duplicate(&incoming_sha)
            .unwrap()
            .unwrap();
        assert_eq!(dup_l1.level, 1);
        assert_eq!(dup_l1.primary_id, published.id);

        // Fuzzy title pair (Level 4, CJK)
        let zh_a = store
            .upsert_paper(Paper {
                title: "面向颅颌面缺损修复的仿生黏弹性水凝胶支架研究进展".to_string(),
                year: 2025,
                journal: "科学通报".to_string(),
                ..Paper::default()
            })
            .unwrap();
        let zh_b = store
            .upsert_paper(Paper {
                title: "面向颅颌面缺损修复的仿生黏弹性水凝胶支架研究".to_string(),
                year: 2025,
                journal: "科学通报".to_string(),
                ..Paper::default()
            })
            .unwrap();
        assert!(title_similarity(&zh_a.title, &zh_b.title) >= 0.90);

        let dups = store.find_duplicates().unwrap();
        assert_eq!(dups.len(), 2);
        let l3 = dups.iter().find(|d| d.level == 3).unwrap();
        assert_eq!(l3.primary_id, published.id);
        assert_eq!(l3.secondary_id, preprint.id);
        assert!(l3.is_preprint_upgrade);

        let l4 = dups.iter().find(|d| d.level == 4).unwrap();
        assert!(
            (l4.primary_id == zh_a.id && l4.secondary_id == zh_b.id)
                || (l4.primary_id == zh_b.id && l4.secondary_id == zh_a.id)
        );

        // Ignore the L4 pair -> disappears from find_duplicates
        store
            .ignore_duplicate(&zh_a.id, &zh_b.id, "distinct review editions")
            .unwrap();
        let dups_after_ignore = store.find_duplicates().unwrap();
        assert_eq!(dups_after_ignore.len(), 1);
        assert_eq!(dups_after_ignore[0].level, 3);

        // Place preprint in its own folder before merging
        let f_pre = store.create_folder("Preprints Inbox", None, None).unwrap();
        store
            .assign_papers(&f_pre.id, std::slice::from_ref(&preprint.id), false)
            .unwrap();

        // Lossless merge of preprint into published
        let merged = store
            .merge_papers(&published.id, &preprint.id, MergeOptions::default())
            .unwrap();

        // Secondary deleted; primary keeps richer published metadata + arXiv ID + unioned tags + folders
        assert!(store.get_paper(&preprint.id).unwrap().is_none());
        assert_eq!(merged.id, published.id);
        assert_eq!(merged.journal, "Nature Materials");
        assert_eq!(merged.arxiv_id, "2408.09123v1");
        assert!(merged.tags.iter().any(|t| t == "preprint-tag"));
        assert!(merged.tags.iter().any(|t| t == "hydrogel"));
        assert!(merged.folder_ids.contains(&f_pre.id));

        // Conflicting secondary main_pdf was demoted to `preprint` (not dropped!)
        assert_eq!(merged.attachments.len(), 2);
        assert!(merged.attachments.iter().any(|a| a.role == "main_pdf"));
        assert!(merged.attachments.iter().any(|a| a.role == "preprint"));

        // Zero broken links: old preprint CiteKey, ID, and arXiv ID all resolve to merged primary!
        assert_eq!(
            store
                .resolve_paper("smith2024preprint")
                .unwrap()
                .unwrap()
                .id,
            published.id
        );
        assert_eq!(
            store.resolve_paper(&preprint.id).unwrap().unwrap().id,
            published.id
        );
        assert_eq!(
            store.resolve_paper("2408.09123").unwrap().unwrap().id,
            published.id
        );
    }

    #[test]
    fn journal_metrics_cache_hit_miss_and_expiration() {
        let tmp = TempDir::new("journal-metrics");
        let store = LibraryStore::open(&tmp.path).unwrap();

        // Cache hit (90-day default TTL)
        store
            .put_journal_metric(&JournalMetric {
                journal: "Nature Materials".to_string(),
                issn: "1476-1122".to_string(),
                impact_factor: 37.2,
                partition: "中科院一区 Top".to_string(),
                source: "easyscholar".to_string(),
                is_miss: false,
                ..JournalMetric::default()
            })
            .unwrap();

        let by_name = store
            .get_journal_metric("Nature Materials", "")
            .unwrap()
            .unwrap();
        assert!((by_name.impact_factor - 37.2).abs() < 1e-6);
        assert!(!by_name.is_miss);

        // ISSN fallback lookup works even with empty journal name
        let by_issn = store.get_journal_metric("", "14761122").unwrap().unwrap();
        assert_eq!(by_issn.partition, "中科院一区 Top");

        // Negative miss entry (7-day default TTL) is returned while fresh
        store
            .put_journal_metric(&JournalMetric {
                journal: "Obscure Workshop Notes".to_string(),
                is_miss: true,
                source: "easyscholar".to_string(),
                ..JournalMetric::default()
            })
            .unwrap();
        let miss = store
            .get_journal_metric("Obscure Workshop Notes", "")
            .unwrap()
            .unwrap();
        assert!(miss.is_miss);

        // Expired entry returns None
        store
            .put_journal_metric(&JournalMetric {
                journal: "Expired Journal".to_string(),
                impact_factor: 4.5,
                fetched_at: iso_after_days(-100),
                expires_at: iso_after_days(-1),
                ..JournalMetric::default()
            })
            .unwrap();
        assert!(store
            .get_journal_metric("Expired Journal", "")
            .unwrap()
            .is_none());
    }

    #[test]
    fn sdk_client_integration_with_library_adapter() {
        let tmp = TempDir::new("sdk-integration");
        let store = Arc::new(LibraryStore::open(&tmp.path).unwrap());
        let adapter = Arc::new(LibraryAdapter::new(Arc::clone(&store)));

        let client = PaperForgeClient::with_config(
            ClientConfig::new()
                .with_enabled_tools::<[&str; 0], &str>([])
                .with_adapter(adapter),
        );

        let cap = client
            .capability("library")
            .expect("library adapter registered");
        assert_eq!(cap.protocol_version, PROTOCOL_VERSION);
        assert!(cap.available);
        assert_eq!(cap.operations.len(), LIBRARY_OPERATIONS.len());

        // 1. library.upsert (published + preprint)
        let mut events: Vec<Event> = Vec::new();
        let upsert_pub =
            ToolRequest::new("library.upsert").input_value("paper", make_smith_paper());
        let res_pub = client.run(
            &upsert_pub,
            RunOptions::new().on_event(&mut |ev| events.push(ev.clone())),
        );
        assert_eq!(res_pub.status, STATUS_SUCCEEDED);
        let pub_id = res_pub.metadata["id"].as_str().unwrap().to_string();
        assert!(events
            .iter()
            .any(|e| e.stage == "library.upsert" && e.state == EVENT_STATE_DONE));
        assert!(events
            .iter()
            .any(|e| e.stage == "run" && e.state == EVENT_STATE_DONE));

        let upsert_pre = ToolRequest::new("library.upsert").input_value(
            "paper",
            Paper {
                cite_key: "smith2024sdkpre".to_string(),
                item_type: ItemType::Preprint,
                title: "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling".to_string(),
                creators: vec![Creator::parse_creator_string("Alice Smith")],
                year: 2024,
                journal: "bioRxiv".to_string(),
                arxiv_id: "2408.09123".to_string(),
                ..Paper::default()
            },
        );
        let res_pre = client.run(&upsert_pre, RunOptions::new());
        assert_eq!(res_pre.status, STATUS_SUCCEEDED);
        let pre_id = res_pre.metadata["id"].as_str().unwrap().to_string();

        // 2. library.list
        let list_req = ToolRequest::new("library.list").input_string("query", "Hydrogels");
        let list_res = client.run(&list_req, RunOptions::new());
        assert_eq!(list_res.status, STATUS_SUCCEEDED);
        assert_eq!(list_res.metadata["count"].as_u64(), Some(2));

        // 3. library.create_folder + library.assign_papers + library.register_bib_export
        let folder_res = client.run(
            &ToolRequest::new("library.create_folder").input_string("name", "SDK Project"),
            RunOptions::new(),
        );
        assert_eq!(folder_res.status, STATUS_SUCCEEDED);
        let folder_id = folder_res.metadata["folder"]["id"]
            .as_str()
            .unwrap()
            .to_string();

        let assign_res = client.run(
            &ToolRequest::new("library.assign_papers")
                .input_string("folder_id", &folder_id)
                .input_value("paper_ids", vec![pub_id.clone()]),
            RunOptions::new(),
        );
        assert_eq!(assign_res.status, STATUS_SUCCEEDED);

        let bib_out = tmp.path.join("sdk_refs.bib");
        let bib_res = client.run(
            &ToolRequest::new("library.register_bib_export")
                .input_string("folder_id", &folder_id)
                .input_string("output_path", bib_out.to_string_lossy().as_ref()),
            RunOptions::new(),
        );
        assert_eq!(bib_res.status, STATUS_SUCCEEDED);
        let bib_art = bib_res
            .artifact("citations")
            .expect("citations artifact emitted");
        assert_eq!(bib_art.media_type, "application/x-bibtex");
        assert!(bib_art.sha256.is_some());

        // 4. library.org_tree sees duplicate count == 1
        let org_res = client.run(&ToolRequest::new("library.org_tree"), RunOptions::new());
        assert_eq!(org_res.status, STATUS_SUCCEEDED);
        assert_eq!(org_res.metadata["counts"]["total"].as_u64(), Some(2));
        assert_eq!(org_res.metadata["counts"]["duplicates"].as_u64(), Some(1));

        // 5. library.merge merges preprint into published via SDK
        let merge_res = client.run(
            &ToolRequest::new("library.merge")
                .input_string("primary_id", &pub_id)
                .input_string("secondary_id", &pre_id),
            RunOptions::new(),
        );
        assert_eq!(merge_res.status, STATUS_SUCCEEDED);
        assert_eq!(
            merge_res.metadata["paper"]["arxiv_id"].as_str(),
            Some("2408.09123")
        );

        // 6. library.resolve resolves merged old preprint CiteKey to primary
        let resolve_res = client.run(
            &ToolRequest::new("library.resolve").input_string("key", "smith2024sdkpre"),
            RunOptions::new(),
        );
        assert_eq!(resolve_res.status, STATUS_SUCCEEDED);
        assert_eq!(resolve_res.metadata["found"].as_bool(), Some(true));
        assert_eq!(
            resolve_res.metadata["paper"]["id"].as_str(),
            Some(pub_id.as_str())
        );
    }
}
