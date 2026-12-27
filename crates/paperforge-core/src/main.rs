//! `paperforge-core` — unified Rust SDK backend binary for PaperForge Desktop.
//!
//! Composes native Rust Protocol 0.1.0 adapters (`library`, `cite`, `ingest`,
//! `zotero`, `pdf`) alongside external SDK tool adapters (`ocr`, `trans`, `fetch`, `embed`)
//! over both a persistent stdio NDJSON server (`serve --stdio`) and direct CLI
//! commands (`capabilities`, `run`, `--version`).

mod hub;
mod pdf;
mod server;
mod zotero;

use hub::CoreHub;
use paperforge_sdk::{Event, RunOptions, ToolRequest};
use paperforge_zotero::discover::{expand_tilde, home_dir};
use serde_json::{Map, Value};
use std::env;
use std::io::{self, Write};
use std::path::PathBuf;
use std::process::ExitCode;
use std::sync::Arc;

const VERSION: &str = env!("CARGO_PKG_VERSION");

#[derive(Debug, PartialEq)]
enum Command {
    Version,
    Help,
    Serve {
        vault: PathBuf,
    },
    Capabilities {
        vault: PathBuf,
        json: bool,
    },
    Run {
        operation: String,
        vault: PathBuf,
        input: Map<String, Value>,
        options: Map<String, Value>,
        output_dir: Option<PathBuf>,
        job_id: Option<String>,
        events: bool,
        json: bool,
    },
}

fn main() -> ExitCode {
    let args: Vec<String> = env::args().skip(1).collect();
    let cmd = match parse_args(&args) {
        Ok(c) => c,
        Err(msg) => {
            eprintln!("paperforge-core: {msg}");
            return ExitCode::from(2);
        }
    };

    match execute(cmd) {
        Ok(code) => code,
        Err(err) => {
            eprintln!("paperforge-core: {err}");
            ExitCode::FAILURE
        }
    }
}

fn execute(cmd: Command) -> Result<ExitCode, Box<dyn std::error::Error>> {
    match cmd {
        Command::Version => {
            println!("paperforge-core {VERSION}");
            Ok(ExitCode::SUCCESS)
        }
        Command::Help => {
            print_usage();
            Ok(ExitCode::SUCCESS)
        }
        Command::Serve { vault } => {
            let hub = Arc::new(CoreHub::open(&vault)?);
            server::serve_stdio(hub)?;
            Ok(ExitCode::SUCCESS)
        }
        Command::Capabilities { vault, json: _ } => {
            let hub = CoreHub::open(&vault)?;
            let caps = hub.capabilities();
            let encoded = serde_json::to_string_pretty(&caps)?;
            println!("{encoded}");
            Ok(ExitCode::SUCCESS)
        }
        Command::Run {
            operation,
            vault,
            input,
            options,
            output_dir,
            job_id,
            events,
            json: _,
        } => {
            let hub = CoreHub::open(&vault)?;
            let mut req = ToolRequest::new(operation);
            req.input = input;
            req.options = options;
            req.output_dir = output_dir;
            req.job_id = job_id;

            let stdout = io::stdout();
            let result = if events {
                let mut emit = |ev: &Event| {
                    if let Ok(line) = serde_json::to_string(ev) {
                        let mut lock = stdout.lock();
                        let _ = writeln!(lock, "{line}");
                        let _ = lock.flush();
                    }
                };
                hub.run(&req, RunOptions::new().on_event(&mut emit))
            } else {
                hub.run(&req, RunOptions::new())
            };

            let encoded = if events {
                serde_json::to_string(&result)?
            } else {
                serde_json::to_string_pretty(&result)?
            };
            {
                let mut lock = stdout.lock();
                writeln!(lock, "{encoded}")?;
                lock.flush()?;
            }

            if result.is_ok() {
                Ok(ExitCode::SUCCESS)
            } else {
                Ok(ExitCode::FAILURE)
            }
        }
    }
}

fn default_vault_dir() -> PathBuf {
    home_dir()
        .map(|h| h.join("PaperForgeLibrary"))
        .unwrap_or_else(|| PathBuf::from("PaperForgeLibrary"))
}

fn resolve_vault(raw: Option<String>) -> PathBuf {
    match raw {
        Some(v) if !v.trim().is_empty() => expand_tilde(&v),
        _ => default_vault_dir(),
    }
}

fn parse_args(args: &[String]) -> Result<Command, String> {
    let Some(first) = args.first().map(String::as_str) else {
        return Ok(Command::Help);
    };

    match first {
        "--version" | "-V" | "version" => Ok(Command::Version),
        "--help" | "-h" | "help" => Ok(Command::Help),
        "serve" => parse_serve_args(&args[1..]),
        "capabilities" => parse_capabilities_args(&args[1..]),
        "run" => parse_run_args(&args[1..]),
        other => Err(format!(
            "unknown subcommand `{other}` (expected `serve`, `capabilities`, `run`, or `--version`)"
        )),
    }
}

fn parse_serve_args(args: &[String]) -> Result<Command, String> {
    let mut stdio = false;
    let mut vault: Option<String> = None;
    let mut i = 0usize;

    while i < args.len() {
        let arg = args[i].as_str();
        if arg == "--help" || arg == "-h" {
            return Ok(Command::Help);
        } else if arg == "--stdio" {
            stdio = true;
            i += 1;
        } else if arg == "--vault" {
            vault = Some(next_value(args, &mut i, "--vault")?);
        } else if let Some(val) = arg.strip_prefix("--vault=") {
            vault = Some(val.to_string());
            i += 1;
        } else {
            return Err(format!("unknown flag for `serve`: `{arg}`"));
        }
    }

    if !stdio {
        return Err("`serve` requires `--stdio`".to_string());
    }

    Ok(Command::Serve {
        vault: resolve_vault(vault),
    })
}

fn parse_capabilities_args(args: &[String]) -> Result<Command, String> {
    let mut vault: Option<String> = None;
    let mut json = true;
    let mut i = 0usize;

    while i < args.len() {
        let arg = args[i].as_str();
        if arg == "--help" || arg == "-h" {
            return Ok(Command::Help);
        } else if arg == "--json" {
            json = true;
            i += 1;
        } else if arg == "--vault" {
            vault = Some(next_value(args, &mut i, "--vault")?);
        } else if let Some(val) = arg.strip_prefix("--vault=") {
            vault = Some(val.to_string());
            i += 1;
        } else {
            return Err(format!("unknown flag for `capabilities`: `{arg}`"));
        }
    }

    Ok(Command::Capabilities {
        vault: resolve_vault(vault),
        json,
    })
}

fn parse_run_args(args: &[String]) -> Result<Command, String> {
    let mut operation: Option<String> = None;
    let mut vault: Option<String> = None;
    let mut input_raw: Option<String> = None;
    let mut options_raw: Option<String> = None;
    let mut output_dir: Option<PathBuf> = None;
    let mut job_id: Option<String> = None;
    let mut events = false;
    let mut json = true;
    let mut i = 0usize;

    while i < args.len() {
        let arg = args[i].as_str();
        if arg == "--help" || arg == "-h" {
            return Ok(Command::Help);
        } else if arg == "--operation" || arg == "-o" {
            operation = Some(next_value(args, &mut i, "--operation")?);
        } else if let Some(val) = arg.strip_prefix("--operation=") {
            operation = Some(val.to_string());
            i += 1;
        } else if arg == "--vault" {
            vault = Some(next_value(args, &mut i, "--vault")?);
        } else if let Some(val) = arg.strip_prefix("--vault=") {
            vault = Some(val.to_string());
            i += 1;
        } else if arg == "--input" {
            input_raw = Some(next_value(args, &mut i, "--input")?);
        } else if let Some(val) = arg.strip_prefix("--input=") {
            input_raw = Some(val.to_string());
            i += 1;
        } else if arg == "--options" {
            options_raw = Some(next_value(args, &mut i, "--options")?);
        } else if let Some(val) = arg.strip_prefix("--options=") {
            options_raw = Some(val.to_string());
            i += 1;
        } else if arg == "--output-dir" {
            let val = next_value(args, &mut i, "--output-dir")?;
            output_dir = Some(expand_tilde(&val));
        } else if let Some(val) = arg.strip_prefix("--output-dir=") {
            output_dir = Some(expand_tilde(val));
            i += 1;
        } else if arg == "--job-id" {
            job_id = Some(next_value(args, &mut i, "--job-id")?);
        } else if let Some(val) = arg.strip_prefix("--job-id=") {
            job_id = Some(val.to_string());
            i += 1;
        } else if arg == "--events" {
            events = true;
            i += 1;
        } else if arg == "--json" {
            json = true;
            i += 1;
        } else {
            return Err(format!("unknown flag for `run`: `{arg}`"));
        }
    }

    let op = operation
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "`run` requires `--operation <op>`".to_string())?;

    let input = parse_json_object(input_raw.as_deref(), "--input")?;
    let options = parse_json_object(options_raw.as_deref(), "--options")?;

    Ok(Command::Run {
        operation: op,
        vault: resolve_vault(vault),
        input,
        options,
        output_dir,
        job_id,
        events,
        json,
    })
}

fn next_value(args: &[String], idx: &mut usize, flag: &str) -> Result<String, String> {
    if *idx + 1 >= args.len() {
        return Err(format!("flag `{flag}` requires a value"));
    }
    *idx += 2;
    Ok(args[*idx - 1].clone())
}

fn parse_json_object(raw: Option<&str>, flag: &str) -> Result<Map<String, Value>, String> {
    let Some(text) = raw.map(str::trim).filter(|s| !s.is_empty()) else {
        return Ok(Map::new());
    };
    let val: Value =
        serde_json::from_str(text).map_err(|e| format!("invalid JSON for `{flag}`: {e}"))?;
    match val {
        Value::Object(map) => Ok(map),
        _ => Err(format!("`{flag}` must be a JSON object")),
    }
}

fn print_usage() {
    println!(
        "paperforge-core {VERSION}\n\
         \n\
         USAGE:\n\
         \tpaperforge-core --version | -V\n\
         \tpaperforge-core serve --stdio [--vault <dir>]\n\
         \tpaperforge-core capabilities [--vault <dir>] [--json]\n\
         \tpaperforge-core run --operation <op> [--vault <dir>] [--input <json>] [--options <json>] [--output-dir <dir>] [--events] [--json]\n\
         \n\
         Defaults `--vault` to ~/PaperForgeLibrary when omitted."
    );
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::pdf::{
        apply_paper_theme, compute_target_dimensions, crc32_ieee, encode_base64,
        encode_rgba_to_png, PaperTheme, PdfDoctorReport,
    };
    use crate::server::{serve_stream, WireResponse};
    use crate::zotero::{ZoteroMigrateReport, ZoteroPreview, ZoteroSyncReport};
    use flate2::read::ZlibDecoder;
    use paperforge_ingest::{Resolver, ResolverConfig};
    use paperforge_library::{Annotation, ItemType, Paper};
    use paperforge_sdk::{
        EVENT_STATE_DONE, EVENT_STATE_PROGRESS, PROTOCOL_VERSION, STATUS_FAILED, STATUS_SUCCEEDED,
    };
    use rusqlite::Connection;
    use std::fs;
    use std::io::{Cursor, Read};
    use std::path::Path;
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::sync::Mutex;

    static TEST_DIR_SEQ: AtomicU64 = AtomicU64::new(1);

    struct TempDir {
        path: PathBuf,
    }

    impl TempDir {
        fn new(label: &str) -> Self {
            let seq = TEST_DIR_SEQ.fetch_add(1, Ordering::Relaxed);
            let path = std::env::temp_dir().join(format!(
                "paperforge-core-test-{label}-{}-{seq}",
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

    fn set_zot_field(conn: &Connection, item_id: i64, field_id: i64, val_id: &mut i64, val: &str) {
        *val_id += 1;
        let vid = *val_id;
        conn.execute(
            "INSERT INTO itemDataValues (valueID, value) VALUES (?1, ?2)",
            (vid, val),
        )
        .unwrap();
        conn.execute(
            "INSERT INTO itemData (itemID, fieldID, valueID) VALUES (?1, ?2, ?3)",
            (item_id, field_id, vid),
        )
        .unwrap();
    }

    /// Creates a realistic Zotero data directory with `zotero.sqlite` (nested collections,
    /// multiple item types, personal & institutional creators, tags, attachments, deleted items),
    /// `better-bibtex.sqlite`, and `storage/<ATTKEY>/*.pdf`.
    fn create_synthetic_zotero_dir(dir: &Path) {
        fs::create_dir_all(dir.join("storage").join("ATTKEY01")).unwrap();
        fs::create_dir_all(dir.join("storage").join("ATTKEY02")).unwrap();

        fs::write(
            dir.join("storage").join("ATTKEY01").join("paper.pdf"),
            b"%PDF-1.7\nMain viscoelastic hydrogel paper bytes for realistic Zotero migration test.\n",
        )
        .unwrap();
        fs::write(
            dir.join("storage")
                .join("ATTKEY02")
                .join("supplement_SI.pdf"),
            b"%PDF-1.7\nSupplementary information figures.\n",
        )
        .unwrap();

        let zot_db = dir.join("zotero.sqlite");
        let conn = Connection::open(&zot_db).unwrap();
        conn.execute_batch(
            r#"
            CREATE TABLE libraries (libraryID INTEGER PRIMARY KEY, type TEXT NOT NULL);
            CREATE TABLE itemTypes (itemTypeID INTEGER PRIMARY KEY, typeName TEXT NOT NULL);
            CREATE TABLE fields (fieldID INTEGER PRIMARY KEY, fieldName TEXT NOT NULL);
            CREATE TABLE creatorTypes (creatorTypeID INTEGER PRIMARY KEY, creatorType TEXT NOT NULL);
            CREATE TABLE items (
                itemID INTEGER PRIMARY KEY,
                itemTypeID INTEGER NOT NULL,
                libraryID INTEGER NOT NULL DEFAULT 1,
                key TEXT NOT NULL
            );
            CREATE TABLE deletedItems (itemID INTEGER PRIMARY KEY);
            CREATE TABLE itemDataValues (valueID INTEGER PRIMARY KEY, value TEXT);
            CREATE TABLE itemData (itemID INTEGER NOT NULL, fieldID INTEGER NOT NULL, valueID INTEGER NOT NULL);
            CREATE TABLE creators (
                creatorID INTEGER PRIMARY KEY,
                firstName TEXT,
                lastName TEXT,
                fieldMode INTEGER DEFAULT 0
            );
            CREATE TABLE itemCreators (
                itemID INTEGER NOT NULL,
                creatorID INTEGER NOT NULL,
                creatorTypeID INTEGER NOT NULL,
                orderIndex INTEGER NOT NULL
            );
            CREATE TABLE collections (
                collectionID INTEGER PRIMARY KEY,
                collectionName TEXT NOT NULL,
                parentCollectionID INTEGER,
                libraryID INTEGER NOT NULL DEFAULT 1,
                key TEXT NOT NULL
            );
            CREATE TABLE deletedCollections (collectionID INTEGER PRIMARY KEY);
            CREATE TABLE collectionItems (collectionID INTEGER NOT NULL, itemID INTEGER NOT NULL);
            CREATE TABLE itemAttachments (
                itemID INTEGER PRIMARY KEY,
                parentItemID INTEGER,
                linkMode INTEGER,
                contentType TEXT,
                path TEXT
            );
            CREATE TABLE tags (tagID INTEGER PRIMARY KEY, name TEXT NOT NULL);
            CREATE TABLE itemTags (itemID INTEGER NOT NULL, tagID INTEGER NOT NULL);

            INSERT INTO libraries VALUES (1, 'user'), (2, 'group');
            INSERT INTO itemTypes VALUES
                (1, 'journalArticle'),
                (2, 'conferencePaper'),
                (3, 'bookSection'),
                (4, 'attachment'),
                (5, 'note');
            INSERT INTO creatorTypes VALUES (1, 'author'), (2, 'editor');
            INSERT INTO fields VALUES
                (1, 'title'),
                (2, 'abstractNote'),
                (3, 'publicationTitle'),
                (4, 'journalAbbreviation'),
                (5, 'ISSN'),
                (6, 'volume'),
                (7, 'issue'),
                (8, 'pages'),
                (9, 'url'),
                (10, 'date'),
                (11, 'DOI'),
                (12, 'extra'),
                (13, 'citationKey');

            -- Nested collections: Biomaterials -> Hydrogels (+ 1 deleted collection)
            INSERT INTO collections VALUES
                (10, 'Biomaterials', NULL, 1, 'COLROOT1'),
                (11, 'Hydrogels', 10, 1, 'COLSUB01'),
                (12, 'Obsolete Trash', NULL, 1, 'COLDEL01');
            INSERT INTO deletedCollections VALUES (12);

            -- Items: 3 active docs, 1 deleted doc, 2 PDF attachments
            INSERT INTO items VALUES
                (101, 1, 1, 'ZOTITEM1'),
                (102, 2, 1, 'ZOTITEM2'),
                (103, 3, 1, 'ZOTITEM3'),
                (104, 1, 1, 'ZOTDEL01'),
                (201, 4, 1, 'ATTKEY01'),
                (202, 4, 1, 'ATTKEY02');
            INSERT INTO deletedItems VALUES (104);

            -- Creators: 2 personal authors, 1 institutional author (fieldMode=1), 1 Chinese author
            INSERT INTO creators VALUES
                (1, 'Alice', 'Smith', 0),
                (2, 'Wei', 'Chen', 0),
                (3, '', 'World Health Organization', 1),
                (4, '明', '张', 0);
            INSERT INTO itemCreators VALUES
                (101, 1, 1, 0),
                (101, 2, 1, 1),
                (102, 3, 1, 0),
                (103, 4, 1, 0);

            -- Collection memberships
            INSERT INTO collectionItems VALUES
                (11, 101),
                (10, 102),
                (10, 103);

            -- Tags
            INSERT INTO tags VALUES (1, 'hydrogel'), (2, 'osteogenesis'), (3, 'policy');
            INSERT INTO itemTags VALUES (101, 1), (101, 2), (102, 3);

            -- Attachments for item 101 (main PDF + supplementary PDF)
            INSERT INTO itemAttachments VALUES
                (201, 101, 0, 'application/pdf', 'storage:paper.pdf'),
                (202, 101, 0, 'application/pdf', 'storage:supplement_SI.pdf');
            "#,
        )
        .unwrap();

        let mut vid = 0i64;
        // Item 101: journalArticle with full fields + CSTR/PMID/PMCID/arXiv in extra
        set_zot_field(
            &conn,
            101,
            1,
            &mut vid,
            "Tunable Viscoelastic Hydrogels for Bone Repair",
        );
        set_zot_field(
            &conn,
            101,
            2,
            &mut vid,
            "Viscoelasticity accelerates osteogenic differentiation.",
        );
        set_zot_field(&conn, 101, 3, &mut vid, "Nature Materials");
        set_zot_field(&conn, 101, 4, &mut vid, "Nat Mater");
        set_zot_field(&conn, 101, 5, &mut vid, "1476-1122");
        set_zot_field(&conn, 101, 6, &mut vid, "24");
        set_zot_field(&conn, 101, 7, &mut vid, "3");
        set_zot_field(&conn, 101, 8, &mut vid, "412-424");
        set_zot_field(&conn, 101, 10, &mut vid, "2025-03-14");
        set_zot_field(&conn, 101, 11, &mut vid, "10.1038/s41563-025-02104-x");
        set_zot_field(
            &conn,
            101,
            12,
            &mut vid,
            "PMID: 39812041\nPMCID: PMC11982041\narXiv: 2408.09123\nCSTR: 32001.14.natmat.2025.001",
        );

        // Item 102: conferencePaper with institutional author
        set_zot_field(
            &conn,
            102,
            1,
            &mut vid,
            "Global Biomaterials Clinical Safety Standards",
        );
        set_zot_field(
            &conn,
            102,
            3,
            &mut vid,
            "Proceedings of World Health Summit",
        );
        set_zot_field(&conn, 102, 10, &mut vid, "2024");

        // Item 103: bookSection in Chinese
        set_zot_field(&conn, 103, 1, &mut vid, "骨组织工程仿生水凝胶支架设计原理");
        set_zot_field(&conn, 103, 3, &mut vid, "生物医用材料前沿进展");
        set_zot_field(&conn, 103, 10, &mut vid, "2026");

        // Item 104: deleted item (must be excluded!)
        set_zot_field(&conn, 104, 1, &mut vid, "Deleted Draft Paper");

        // Attachment titles
        set_zot_field(&conn, 201, 1, &mut vid, "Full Text PDF");
        set_zot_field(&conn, 202, 1, &mut vid, "Supplementary Information");

        // Better BibTeX SQLite database with pinned citation keys
        let bbt_db = dir.join("better-bibtex.sqlite");
        let bbt_conn = Connection::open(&bbt_db).unwrap();
        bbt_conn
            .execute_batch(
                r#"
                CREATE TABLE citationkey (itemKey TEXT PRIMARY KEY, citationKey TEXT NOT NULL);
                INSERT INTO citationkey VALUES
                    ('ZOTITEM1', 'smith2025hydrogel_bbt'),
                    ('ZOTITEM2', 'who2024safety');
                "#,
            )
            .unwrap();
    }

    #[test]
    fn zotero_preview_migrate_nested_folders_bbt_pin_pdf_archive_and_idempotency() {
        let zot_dir = TempDir::new("zot-src");
        create_synthetic_zotero_dir(&zot_dir.path);

        let vault_dir = TempDir::new("zot-vault");
        let hub =
            CoreHub::open_with_resolver(&vault_dir.path, Resolver::new(ResolverConfig::default()))
                .unwrap();

        // 1. zotero.preview (lock-free)
        let preview_res = hub.run(
            &ToolRequest::new("zotero.preview")
                .input_string("data_dir", zot_dir.path.to_string_lossy().as_ref()),
            RunOptions::new(),
        );
        assert_eq!(preview_res.status, STATUS_SUCCEEDED);
        let preview: ZoteroPreview =
            serde_json::from_value(preview_res.metadata["preview"].clone()).unwrap();
        assert_eq!(preview.total_items, 3);
        assert_eq!(preview.total_collections, 2);
        assert_eq!(preview.total_attachments, 2);
        assert!(preview.has_bbt);
        assert!(preview.estimated_seconds >= 0.5);

        // 2. zotero.migrate (copy mode + preserve_bbt_cite_keys = true)
        let mut events: Vec<Event> = Vec::new();
        let migrate_req = ToolRequest::new("zotero.migrate")
            .input_string("data_dir", zot_dir.path.to_string_lossy().as_ref())
            .option("archive_mode", "copy")
            .option("preserve_bbt_cite_keys", true);
        let migrate_res = hub.run(
            &migrate_req,
            RunOptions::new().on_event(&mut |ev| events.push(ev.clone())),
        );
        assert_eq!(migrate_res.status, STATUS_SUCCEEDED);
        assert!(events
            .iter()
            .any(|e| e.stage == "migrate" && e.state == EVENT_STATE_PROGRESS));
        assert!(events
            .iter()
            .any(|e| e.stage == "zotero.migrate" && e.state == EVENT_STATE_DONE));

        let report: ZoteroMigrateReport =
            serde_json::from_value(migrate_res.metadata["report"].clone()).unwrap();
        assert_eq!(report.imported, 3);
        assert_eq!(report.skipped_existing, 0);
        assert_eq!(report.folders_created, 2);
        assert_eq!(report.attachments_linked, 2);
        assert_eq!(report.cite_keys_pinned, 3);
        assert!(report.warnings.is_empty());

        // Verify nested folder hierarchy in LibraryStore
        let tree = hub.store().org_tree().unwrap();
        assert_eq!(tree.folders.len(), 2);
        let root_folder = tree
            .folders
            .iter()
            .find(|f| f.name == "Biomaterials")
            .expect("Biomaterials folder created");
        assert!(root_folder.parent_id.is_empty());
        let sub_folder = tree
            .folders
            .iter()
            .find(|f| f.name == "Hydrogels")
            .expect("Hydrogels child folder created");
        assert_eq!(sub_folder.parent_id, root_folder.id);

        // Verify Item 1: pinned BBT citekey, CSTR/PMID/PMCID/arXiv, folder, archived PDF + SI
        let p1 = hub.store().get_paper("ZOTITEM1").unwrap().unwrap();
        assert_eq!(p1.cite_key, "smith2025hydrogel_bbt");
        assert!(p1.cite_key_pinned);
        assert_eq!(p1.source_kind, "zotero_import");
        assert_eq!(p1.source_external_id, "ZOTITEM1");
        assert_eq!(p1.item_type, ItemType::JournalArticle);
        assert_eq!(p1.doi, "10.1038/s41563-025-02104-x");
        assert_eq!(p1.pmid, "39812041");
        assert_eq!(p1.pmcid, "PMC11982041");
        assert_eq!(p1.arxiv_id, "2408.09123");
        assert_eq!(p1.cstr, "32001.14.natmat.2025.001");
        assert_eq!(p1.folder_ids, vec![sub_folder.id.clone()]);
        assert_eq!(p1.tags, vec!["hydrogel", "osteogenesis"]);
        assert!(p1.has_pdf);
        assert!(PathBuf::from(&p1.pdf_path).is_file());
        assert!(p1.pdf_path.contains("papers"));
        assert!(p1.pdf_path.contains("Smith_2025_"));
        assert_eq!(p1.attachments.len(), 2);
        assert!(p1.attachments.iter().any(|a| a.role == "main_pdf"));
        assert!(p1
            .attachments
            .iter()
            .any(|a| a.role == "supplementary" && a.rel_path.ends_with("_SI.pdf")));

        // Verify Item 2: conferencePaper + institutional author -> Creator.literal + pinned BBT key
        let p2 = hub.store().get_paper("ZOTITEM2").unwrap().unwrap();
        assert_eq!(p2.item_type, ItemType::ConferencePaper);
        assert_eq!(p2.cite_key, "who2024safety");
        assert!(p2.cite_key_pinned);
        assert_eq!(p2.creators.len(), 1);
        assert_eq!(p2.creators[0].literal, "World Health Organization");
        assert!(p2.creators[0].family.is_empty());
        assert!(p2.creators[0].given.is_empty());
        assert_eq!(p2.folder_ids, vec![root_folder.id.clone()]);

        // Verify Item 3: bookSection -> ItemType::Book + Chinese language detection
        let p3 = hub.store().get_paper("ZOTITEM3").unwrap().unwrap();
        assert_eq!(p3.item_type, ItemType::Book);
        assert_eq!(p3.language, "zh");
        assert_eq!(p3.creators[0].display_name(), "张明");

        // Deleted item must NOT have been imported
        assert!(hub.store().get_paper("ZOTDEL01").unwrap().is_none());

        // 3. Second run must be 100% idempotent (0 imported, 3 skipped, 0 duplicate folders)
        let second_res = hub.run(&migrate_req, RunOptions::new());
        assert_eq!(second_res.status, STATUS_SUCCEEDED);
        let second_report: ZoteroMigrateReport =
            serde_json::from_value(second_res.metadata["report"].clone()).unwrap();
        assert_eq!(second_report.imported, 0);
        assert_eq!(second_report.skipped_existing, 3);
        assert_eq!(second_report.folders_created, 0);
        assert_eq!(second_report.attachments_linked, 0);
        assert_eq!(second_report.cite_keys_pinned, 0);
        assert_eq!(hub.store().org_tree().unwrap().folders.len(), 2);

        // 4. Link mode test on a separate vault (does not copy PDF into vault/papers/)
        let link_vault = TempDir::new("zot-link-vault");
        let link_hub =
            CoreHub::open_with_resolver(&link_vault.path, Resolver::new(ResolverConfig::default()))
                .unwrap();
        let link_res = link_hub.run(
            &ToolRequest::new("zotero.migrate")
                .input_string("data_dir", zot_dir.path.to_string_lossy().as_ref())
                .option("archive_mode", "link")
                .option("preserve_bbt_cite_keys", false),
            RunOptions::new(),
        );
        assert_eq!(link_res.status, STATUS_SUCCEEDED);
        let link_report: ZoteroMigrateReport =
            serde_json::from_value(link_res.metadata["report"].clone()).unwrap();
        assert_eq!(link_report.imported, 3);
        assert_eq!(link_report.attachments_linked, 2);
        assert_eq!(link_report.cite_keys_pinned, 0);
        assert!(!link_vault.path.join("papers").exists());
        let linked_p1 = link_hub.store().get_paper("ZOTITEM1").unwrap().unwrap();
        assert!(!linked_p1.cite_key_pinned);
        assert_eq!(linked_p1.cite_key, "smith2025hydrogel_bbt");
        assert!(linked_p1.pdf_path.ends_with("paper.pdf"));

        // 5. zotero.discover executes cleanly without panicking
        let disc_res = hub.run(&ToolRequest::new("zotero.discover"), RunOptions::new());
        assert_eq!(disc_res.status, STATUS_SUCCEEDED);
        assert!(disc_res.metadata["profiles"].is_array());
        assert!(disc_res.metadata["recommended_dir"].is_string());
    }

    #[test]
    fn core_hub_full_multi_adapter_composition() {
        let vault = TempDir::new("hub-compose");
        let hub =
            CoreHub::open_with_resolver(&vault.path, Resolver::new(ResolverConfig::default()))
                .unwrap();

        // All 9 adapters registered; 4 always-on native adapters available immediately, plus `pdf`
        let caps = hub.capabilities();
        assert_eq!(caps.len(), 9);
        for tool in [
            "cite", "embed", "fetch", "ingest", "library", "ocr", "pdf", "trans", "zotero",
        ] {
            assert!(caps.contains_key(tool), "missing capability for `{tool}`");
        }
        for native in ["library", "cite", "ingest", "zotero"] {
            let cap = &caps[native];
            assert_eq!(cap.protocol_version, PROTOCOL_VERSION);
            assert!(cap.available, "native tool `{native}` must be available");
        }
        assert_eq!(caps["pdf"].protocol_version, PROTOCOL_VERSION);
        assert!(hub.registry().list_styles().len() >= 10);

        // 1. ingest.batch: BibTeX with Chinese (4 authors + CSTR) and English (4 authors + DOI)
        let bibtex_input = r#"
@article{zhang2026hydrogel,
  author = {张明 and 李华 and 王强 and 赵敏},
  title = {仿生黏弹性水凝胶调控骨再生的分子机制研究},
  journal = {科学通报},
  year = {2026},
  volume = {42},
  number = {3},
  pages = {112-120},
  doi = {10.1360/TB-2026-0042},
  cstr = {32001.14.csb.2026.0042}
}

@article{smith2025visco,
  author = {Smith, Alice and Chen, Wei and Doe, John and Roe, Jane},
  title = {Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation},
  journal = {Nature Materials},
  year = {2025},
  volume = {24},
  number = {3},
  pages = {412-424},
  doi = {10.1038/s41563-025-02104-x}
}
"#;
        let batch_res = hub.run(
            &ToolRequest::new("ingest.batch")
                .input_string("text", bibtex_input)
                .option("skip_remote", true),
            RunOptions::new(),
        );
        assert_eq!(batch_res.status, STATUS_SUCCEEDED);
        assert_eq!(batch_res.metadata["imported"].as_u64(), Some(2));

        // 2. library.list
        let list_res = hub.run(&ToolRequest::new("library.list"), RunOptions::new());
        assert_eq!(list_res.status, STATUS_SUCCEEDED);
        let listed: Vec<Paper> =
            serde_json::from_value(list_res.metadata["papers"].clone()).unwrap();
        assert_eq!(listed.len(), 2);
        let zh_paper = listed.iter().find(|p| p.language == "zh").unwrap().clone();
        let en_paper = listed.iter().find(|p| p.language == "en").unwrap().clone();

        // 3. cite.format (`gbt7714-2025`, `all_formats: true` -> `等`, `et al.`, and RTF `\u`)
        let cite_res = hub.run(
            &ToolRequest::new("cite.format")
                .input_value("paper_ids", vec![zh_paper.id.clone(), en_paper.id.clone()])
                .option("style", "gbt7714-2025")
                .option("all_formats", true),
            RunOptions::new(),
        );
        assert_eq!(cite_res.status, STATUS_SUCCEEDED);
        let plain = cite_res.metadata["plain"].as_str().unwrap();
        let markdown = cite_res.metadata["markdown"].as_str().unwrap();
        let html = cite_res.metadata["html"].as_str().unwrap();
        let rtf = cite_res.metadata["rtf"].as_str().unwrap();
        assert!(plain.contains("[1] 张明, 李华, 王强, 等."));
        assert!(plain.contains("CSTR: 32001.14.csb.2026.0042."));
        assert!(plain.contains("[2] SMITH A, CHEN W, DOE J, et al."));
        assert!(markdown.contains("Nature Materials"));
        assert!(html.contains("<div class=\"csl-bib-body\">"));
        assert!(rtf.starts_with(r"{\rtf1"));
        assert!(rtf.contains(r"\u"));

        // 4. library.register_bib_export -> verifies wired paperforge-citefmt::export_bibtex
        let bib_out = vault.path.join("manuscript").join("refs.bib");
        let reg_bib_res = hub.run(
            &ToolRequest::new("library.register_bib_export")
                .input_string("output_path", bib_out.to_string_lossy().as_ref()),
            RunOptions::new(),
        );
        assert_eq!(reg_bib_res.status, STATUS_SUCCEEDED);
        assert!(bib_out.is_file());
        let bib_content = fs::read_to_string(&bib_out).unwrap();
        assert!(bib_content.contains("pages = {412--424},"));
        assert!(bib_content.contains("pages = {112--120},"));
        assert!(bib_content.contains("cstr = {32001.14.csb.2026.0042},"));
        assert!(bib_content
            .contains("author = {Smith, Alice and Chen, Wei and Doe, John and Roe, Jane},"));
        assert!(reg_bib_res.artifact("citations").is_some());

        // 5. Add a matching preprint duplicate -> library.find_duplicates
        let preprint_res = hub.run(
            &ToolRequest::new("library.upsert").input_value(
                "paper",
                serde_json::json!({
                    "cite_key": "smith2024preprint",
                    "item_type": "preprint",
                    "title": "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation",
                    "creators": [{ "role": "author", "family": "Smith", "given": "Alice" }],
                    "year": 2024,
                    "journal": "bioRxiv",
                    "arxiv_id": "2408.09123v1",
                    "tags": ["preprint-tag"]
                }),
            ),
            RunOptions::new(),
        );
        assert_eq!(preprint_res.status, STATUS_SUCCEEDED);
        let preprint: Paper =
            serde_json::from_value(preprint_res.metadata["paper"].clone()).unwrap();

        let dup_res = hub.run(
            &ToolRequest::new("library.find_duplicates"),
            RunOptions::new(),
        );
        assert_eq!(dup_res.status, STATUS_SUCCEEDED);
        let dups = dup_res.metadata["duplicates"].as_array().unwrap();
        assert_eq!(dups.len(), 1);
        assert_eq!(dups[0]["level"].as_u64(), Some(3));
        assert_eq!(dups[0]["primary_id"].as_str(), Some(en_paper.id.as_str()));
        assert_eq!(dups[0]["secondary_id"].as_str(), Some(preprint.id.as_str()));

        // 6. library.merge (ACID lossless merge)
        let merge_res = hub.run(
            &ToolRequest::new("library.merge")
                .input_string("primary_id", &en_paper.id)
                .input_string("secondary_id", &preprint.id),
            RunOptions::new(),
        );
        assert_eq!(merge_res.status, STATUS_SUCCEEDED);
        let merged: Paper = serde_json::from_value(merge_res.metadata["paper"].clone()).unwrap();
        assert_eq!(merged.id, en_paper.id);
        assert_eq!(merged.journal, "Nature Materials");
        assert_eq!(merged.arxiv_id, "2408.09123v1");
        assert!(merged.tags.iter().any(|t| t == "preprint-tag"));

        // 7. library.resolve using old secondary CiteKey & old ID -> resolves to merged primary!
        let resolved_by_ck = hub.run(
            &ToolRequest::new("library.resolve").input_string("key", "smith2024preprint"),
            RunOptions::new(),
        );
        assert_eq!(resolved_by_ck.status, STATUS_SUCCEEDED);
        assert_eq!(resolved_by_ck.metadata["found"].as_bool(), Some(true));
        assert_eq!(
            resolved_by_ck.metadata["paper"]["id"].as_str(),
            Some(en_paper.id.as_str())
        );

        let resolved_by_old_id = hub.run(
            &ToolRequest::new("library.resolve").input_string("key", &preprint.id),
            RunOptions::new(),
        );
        assert_eq!(resolved_by_old_id.status, STATUS_SUCCEEDED);
        assert_eq!(
            resolved_by_old_id.metadata["paper"]["id"].as_str(),
            Some(en_paper.id.as_str())
        );
    }

    #[test]
    fn stdio_ndjson_wire_protocol_roundtrip() {
        let vault = TempDir::new("ndjson-wire");
        let hub = Arc::new(
            CoreHub::open_with_resolver(&vault.path, Resolver::new(ResolverConfig::default()))
                .unwrap(),
        );

        let bib = "@article{lin2025core,\n  author = {Lin, Wei},\n  title = {Protocol Zero Python Core},\n  journal = {SoftwareX},\n  year = {2025}\n}";
        let run_req = serde_json::json!({
            "id": "r-3",
            "method": "run",
            "request": {
                "protocol_version": "0.1.0",
                "operation": "ingest.batch",
                "input": { "text": bib },
                "options": { "skip_remote": true },
                "job_id": "job-wire-1"
            }
        });
        let input_lines = format!(
            "{}\n{}\n{}\n{}\n{}\n{}\n",
            r#"{"id":"r-1","method":"ping"}"#,
            r#"{"id":"r-2","method":"capabilities"}"#,
            run_req,
            r#"{"id":"r-4","method":"cancel","job_id":"job-cancel-check"}"#,
            r#"{"id":"r-5","method":"bogus"}"#,
            "not-valid-json",
        );

        let out_buf: Arc<Mutex<Vec<u8>>> = Arc::new(Mutex::new(Vec::new()));
        serve_stream(
            hub,
            Cursor::new(input_lines.into_bytes()),
            Arc::clone(&out_buf),
        )
        .unwrap();

        let raw_output = String::from_utf8(out_buf.lock().unwrap().clone()).unwrap();
        let responses: Vec<WireResponse> = raw_output
            .lines()
            .filter(|l| !l.trim().is_empty())
            .map(|line| {
                serde_json::from_str::<WireResponse>(line)
                    .unwrap_or_else(|e| panic!("non-JSON line on wire stdout: `{line}` ({e})"))
            })
            .collect();

        // 1. ping
        let ping = responses
            .iter()
            .find(|r| r.id == "r-1" && r.kind == "result")
            .expect("ping response");
        assert_eq!(ping.ok, Some(true));
        assert_eq!(ping.version.as_deref(), Some(VERSION));

        // 2. capabilities
        let caps_resp = responses
            .iter()
            .find(|r| r.id == "r-2" && r.kind == "result")
            .expect("capabilities response");
        assert_eq!(caps_resp.ok, Some(true));
        let caps = caps_resp.capabilities.as_ref().expect("capabilities map");
        assert_eq!(caps.len(), 9);
        assert!(caps["library"].available);
        assert!(caps["cite"].available);
        assert!(caps["ingest"].available);
        assert!(caps["zotero"].available);
        assert!(caps.contains_key("pdf"));

        // 3. run with streaming events
        let r3_events: Vec<&WireResponse> = responses
            .iter()
            .filter(|r| r.id == "r-3" && r.kind == "event")
            .collect();
        assert!(
            !r3_events.is_empty(),
            "expected streaming NDJSON events for r-3"
        );
        assert!(r3_events.iter().all(|e| e.event.is_some()));

        let r3_res = responses
            .iter()
            .find(|r| r.id == "r-3" && r.kind == "result")
            .expect("r-3 result");
        assert_eq!(r3_res.ok, Some(true));
        let run_result = r3_res.result.as_ref().expect("RunResult payload");
        assert_eq!(run_result.status, STATUS_SUCCEEDED);
        assert_eq!(run_result.metadata["imported"].as_u64(), Some(1));

        // 4. cancel ack
        let r4 = responses
            .iter()
            .find(|r| r.id == "r-4" && r.kind == "result")
            .expect("cancel response");
        assert_eq!(r4.ok, Some(true));

        // 5. unknown method error
        let r5 = responses
            .iter()
            .find(|r| r.id == "r-5" && r.kind == "result")
            .expect("unknown method error response");
        assert_eq!(r5.ok, Some(false));
        assert!(r5.error.as_deref().unwrap_or("").contains("unknown method"));

        // 6. malformed json error
        let bad = responses
            .iter()
            .find(|r| r.id.is_empty() && r.kind == "result")
            .expect("invalid json error response");
        assert_eq!(bad.ok, Some(false));
        assert!(bad
            .error
            .as_deref()
            .unwrap_or("")
            .contains("invalid request json"));
    }

    #[test]
    fn zotero_sync_incremental_preserves_local_folders_flags_annotations_and_notes() {
        let zot_dir = TempDir::new("zot-sync-src");
        create_synthetic_zotero_dir(&zot_dir.path);

        let vault_dir = TempDir::new("zot-sync-vault");
        let hub =
            CoreHub::open_with_resolver(&vault_dir.path, Resolver::new(ResolverConfig::default()))
                .unwrap();

        // 1. Initial `zotero.sync` defaults to Link mode (zero duplicate PDF copies under papers/)
        let sync_req = ToolRequest::new("zotero.sync")
            .input_string("data_dir", zot_dir.path.to_string_lossy().as_ref());
        let first_res = hub.run(&sync_req, RunOptions::new());
        assert_eq!(first_res.status, STATUS_SUCCEEDED);
        let r1: ZoteroSyncReport =
            serde_json::from_value(first_res.metadata["report"].clone()).unwrap();
        assert_eq!(r1.added, 3);
        assert_eq!(r1.updated, 0);
        assert_eq!(r1.folders_synced, 2);
        assert_eq!(r1.attachments_linked, 2);
        assert!(r1.warnings.is_empty());
        assert!(!vault_dir.path.join("papers").exists());

        // Verify synced collections have `source == "zotero"` and `external_key` set
        let tree1 = hub.store().org_tree().unwrap();
        let zot_root = tree1
            .folders
            .iter()
            .find(|f| f.external_key == "COLROOT1")
            .expect("COLROOT1 zotero folder")
            .clone();
        let zot_sub = tree1
            .folders
            .iter()
            .find(|f| f.external_key == "COLSUB01")
            .expect("COLSUB01 zotero folder")
            .clone();
        assert_eq!(zot_root.source, "zotero");
        assert_eq!(zot_sub.source, "zotero");
        assert_eq!(zot_sub.parent_id, zot_root.id);

        // 2. Second immediate `zotero.sync` with no Zotero changes is 0 added, 0 updated
        let second_res = hub.run(&sync_req, RunOptions::new());
        assert_eq!(second_res.status, STATUS_SUCCEEDED);
        let r2: ZoteroSyncReport =
            serde_json::from_value(second_res.metadata["report"].clone()).unwrap();
        assert_eq!(r2.added, 0);
        assert_eq!(r2.updated, 0);
        assert_eq!(r2.folders_synced, 2);
        assert_eq!(r2.attachments_linked, 0);

        // 3. Create rich local user state: local 合集 (even with same name as Zotero folder!),
        //    local unread/starred flags, OCR/deep-reading status, structured annotation, and Markdown note.
        let local_col = hub
            .store()
            .create_folder("Biomaterials", None, Some("#c27803"))
            .unwrap();
        assert_eq!(local_col.source, "local");
        hub.store()
            .assign_papers(&local_col.id, &["ZOTITEM1".to_string()], false)
            .unwrap();
        hub.store()
            .set_paper_flags("ZOTITEM1", Some(false), Some(true))
            .unwrap();
        let mut p1_local = hub.store().get_paper("ZOTITEM1").unwrap().unwrap();
        p1_local.ocr_status = "done".to_string();
        p1_local.deep_reading_status = "done".to_string();
        hub.store().upsert_paper(p1_local).unwrap();

        let ann = hub
            .store()
            .upsert_annotation(
                "ZOTITEM1",
                Annotation {
                    page: 3,
                    quote: "Local user highlight preserved across Zotero sync.".to_string(),
                    comment: "关键结论".to_string(),
                    ..Annotation::default()
                },
                true,
            )
            .unwrap();
        let custom_note_text = "# My Sovereign Note\n\nDo NOT overwrite during Zotero sync!\n";
        let saved_note = hub.store().save_note("ZOTITEM1", custom_note_text).unwrap();
        assert!(PathBuf::from(&saved_note.path).is_file());

        // 4. Mutate Zotero SQLite + BBT: rename & re-parent COLSUB01, edit ZOTITEM1 title & collection,
        //    update ZOTITEM1 BBT citekey, and add a new item ZOTITEM4.
        {
            let zot_conn = Connection::open(zot_dir.path.join("zotero.sqlite")).unwrap();
            zot_conn
                .execute_batch(
                    r#"
                    UPDATE collections
                    SET collectionName = 'Viscoelastic Hydrogels', parentCollectionID = NULL
                    WHERE key = 'COLSUB01';

                    UPDATE itemDataValues
                    SET value = 'Tunable Viscoelastic Hydrogels for Bone Repair (Revised Edition)'
                    WHERE value = 'Tunable Viscoelastic Hydrogels for Bone Repair';

                    DELETE FROM collectionItems WHERE itemID = 101 AND collectionID = 11;
                    INSERT INTO collectionItems (collectionID, itemID) VALUES (10, 101);

                    INSERT INTO items (itemID, itemTypeID, libraryID, key)
                    VALUES (105, 1, 1, 'ZOTITEM4');
                    INSERT INTO collectionItems (collectionID, itemID) VALUES (11, 105);
                    "#,
                )
                .unwrap();
            let mut vid = 900i64;
            set_zot_field(
                &zot_conn,
                105,
                1,
                &mut vid,
                "Newly Synced Zotero Hydrogel Paper",
            );
            set_zot_field(&zot_conn, 105, 10, &mut vid, "2026");

            let bbt_conn = Connection::open(zot_dir.path.join("better-bibtex.sqlite")).unwrap();
            bbt_conn
                .execute(
                    "UPDATE citationkey SET citationKey = 'smith2025hydrogel_v2' WHERE itemKey = 'ZOTITEM1'",
                    [],
                )
                .unwrap();
        }

        // 5. Run incremental `zotero.sync` again
        let third_res = hub.run(&sync_req, RunOptions::new());
        assert_eq!(third_res.status, STATUS_SUCCEEDED);
        let r3: ZoteroSyncReport =
            serde_json::from_value(third_res.metadata["report"].clone()).unwrap();
        assert_eq!(r3.added, 1);
        assert_eq!(r3.updated, 1);
        assert_eq!(r3.folders_synced, 2);

        // Verify Zotero folder updated IN PLACE (same ID, renamed, moved to root) & local folder untouched!
        let tree3 = hub.store().org_tree().unwrap();
        assert_eq!(tree3.folders.len(), 3); // 2 Zotero + 1 local (zero duplicates!)
        let zot_sub_after = tree3
            .folders
            .iter()
            .find(|f| f.id == zot_sub.id)
            .expect("COLSUB01 updated in place with same ID");
        assert_eq!(zot_sub_after.name, "Viscoelastic Hydrogels");
        assert_eq!(zot_sub_after.parent_id, "");
        assert_eq!(zot_sub_after.source, "zotero");
        assert_eq!(zot_sub_after.external_key, "COLSUB01");

        let local_after = tree3
            .folders
            .iter()
            .find(|f| f.id == local_col.id)
            .expect("local folder untouched");
        assert_eq!(local_after.source, "local");
        assert_eq!(local_after.name, "Biomaterials");

        // Verify ZOTITEM1 updated Zotero metadata/collections/BBT key while preserving ALL local state!
        let p1_after = hub.store().get_paper("ZOTITEM1").unwrap().unwrap();
        assert_eq!(
            p1_after.title,
            "Tunable Viscoelastic Hydrogels for Bone Repair (Revised Edition)"
        );
        assert_eq!(p1_after.cite_key, "smith2025hydrogel_v2");
        assert!(p1_after.cite_key_pinned);
        // Old BBT citekey still resolves via alias
        assert_eq!(
            hub.store()
                .resolve_paper("smith2025hydrogel_bbt")
                .unwrap()
                .unwrap()
                .id,
            "ZOTITEM1"
        );
        // Local flags & OCR/deep-reading state preserved
        assert!(!p1_after.unread);
        assert!(p1_after.starred);
        assert_eq!(p1_after.ocr_status, "done");
        assert_eq!(p1_after.deep_reading_status, "done");
        // Zotero folder moved to COLROOT1, removed from COLSUB01, AND local 合集 membership preserved!
        assert!(p1_after.folder_ids.contains(&zot_root.id));
        assert!(!p1_after.folder_ids.contains(&zot_sub.id));
        assert!(p1_after.folder_ids.contains(&local_col.id));
        // Annotations & sovereign .md note untouched
        assert_eq!(p1_after.annotation_count, 1);
        let anns = hub.store().list_annotations("ZOTITEM1").unwrap();
        assert_eq!(anns.len(), 1);
        assert_eq!(anns[0].id, ann.id);
        assert_eq!(
            fs::read_to_string(&saved_note.path).unwrap(),
            custom_note_text
        );

        // Verify new item ZOTITEM4 added & assigned to updated COLSUB01
        let p4 = hub.store().get_paper("ZOTITEM4").unwrap().unwrap();
        assert_eq!(p4.title, "Newly Synced Zotero Hydrogel Paper");
        assert!(p4.folder_ids.contains(&zot_sub.id));
    }

    #[test]
    fn pdf_dark_paper_color_preservation_sepia_png_encoder_and_honest_doctor() {
        // 1. True Dark Pages pixel transform: white paper -> #1b1d22, black ink -> #e4e5ea,
        //    colorful chart pixels (red, blue, green) preserved intact!
        let mut dark_pixels: Vec<u8> = vec![
            255, 255, 255, 255, // pure white paper
            0, 0, 0, 255, // pure black ink
            250, 246, 238, 255, // low-saturation off-white scanned paper
            220, 40, 40, 255, // vivid chart red
            30, 110, 230, 255, // vivid chart blue
            35, 175, 75, 255, // vivid chart green
        ];
        apply_paper_theme(&mut dark_pixels, PaperTheme::Dark);

        // White paper -> exact #1b1d22 = (27, 29, 34)
        assert_eq!(&dark_pixels[0..4], &[27, 29, 34, 255]);
        // Black ink -> exact #e4e5ea = (228, 229, 234)
        assert_eq!(&dark_pixels[4..8], &[228, 229, 234, 255]);
        // Low-saturation off-white paper -> dark paper near #1b1d22
        assert!(dark_pixels[8] < 45 && dark_pixels[9] < 45 && dark_pixels[10] < 50);
        // Vivid red, blue, green figure/chart pixels preserved intact!
        assert_eq!(&dark_pixels[12..16], &[220, 40, 40, 255]);
        assert_eq!(&dark_pixels[16..20], &[30, 110, 230, 255]);
        assert_eq!(&dark_pixels[20..24], &[35, 175, 75, 255]);

        // 2. Sepia pixel transform warms white paper while preserving vivid color
        let mut sepia_pixels: Vec<u8> = vec![
            255, 255, 255, 255, // white paper
            30, 110, 230, 255, // vivid chart blue
        ];
        apply_paper_theme(&mut sepia_pixels, PaperTheme::Sepia);
        assert_eq!(&sepia_pixels[0..4], &[245, 239, 225, 255]);
        assert_eq!(&sepia_pixels[4..8], &[30, 110, 230, 255]);

        // 3. Light theme is an exact no-op
        let orig = vec![123, 45, 67, 255];
        let mut light_pixels = orig.clone();
        apply_paper_theme(&mut light_pixels, PaperTheme::Light);
        assert_eq!(light_pixels, orig);

        // 4. Dimension calculator respects aspect ratio & max_edge_px clamp
        assert_eq!(
            compute_target_dimensions(600.0, 800.0, Some(1200), None),
            (1200, 1600)
        );
        assert_eq!(
            compute_target_dimensions(600.0, 800.0, Some(1200), Some(1000)),
            (750, 1000)
        );
        assert_eq!(
            compute_target_dimensions(600.0, 800.0, None, Some(800)),
            (600, 800)
        );

        // 5. Pure-Rust IEEE CRC32 + RFC 4648 Base64 + In-Memory PNG encoder verification
        assert_eq!(crc32_ieee(b"IEND"), 0xAE42_6082);
        assert_eq!(encode_base64(b""), "");
        assert_eq!(encode_base64(b"f"), "Zg==");
        assert_eq!(encode_base64(b"fo"), "Zm8=");
        assert_eq!(encode_base64(b"foo"), "Zm9v");
        assert_eq!(encode_base64(b"foob"), "Zm9vYg==");
        assert_eq!(encode_base64(b"fooba"), "Zm9vYmE=");
        assert_eq!(encode_base64(b"foobar"), "Zm9vYmFy");

        let png = encode_rgba_to_png(&dark_pixels, 3, 2).unwrap();
        assert_eq!(&png[0..8], &[137, 80, 78, 71, 13, 10, 26, 10]);

        // Parse chunks from encoded PNG and verify CRC32 + IHDR + decompressed IDAT scanlines + IEND
        let mut pos = 8usize;
        let mut saw_ihdr = false;
        let mut saw_iend = false;
        let mut idat_bytes = Vec::new();
        while pos + 12 <= png.len() {
            let chunk_len = u32::from_be_bytes(png[pos..pos + 4].try_into().unwrap()) as usize;
            let chunk_type = &png[pos + 4..pos + 8];
            let data_start = pos + 8;
            let data_end = data_start + chunk_len;
            let crc_stored = u32::from_be_bytes(png[data_end..data_end + 4].try_into().unwrap());
            assert_eq!(crc_stored, crc32_ieee(&png[pos + 4..data_end]));

            match chunk_type {
                b"IHDR" => {
                    saw_ihdr = true;
                    assert_eq!(chunk_len, 13);
                    assert_eq!(
                        u32::from_be_bytes(png[data_start..data_start + 4].try_into().unwrap()),
                        3
                    );
                    assert_eq!(
                        u32::from_be_bytes(png[data_start + 4..data_start + 8].try_into().unwrap()),
                        2
                    );
                    assert_eq!(png[data_start + 8], 8); // 8-bit depth
                    assert_eq!(png[data_start + 9], 2); // RGB color type
                }
                b"IDAT" => idat_bytes.extend_from_slice(&png[data_start..data_end]),
                b"IEND" => {
                    saw_iend = true;
                    assert_eq!(chunk_len, 0);
                }
                _ => {}
            }
            pos = data_end + 4;
        }
        assert!(saw_ihdr && saw_iend && pos == png.len());

        let mut decoded_scanlines = Vec::new();
        ZlibDecoder::new(idat_bytes.as_slice())
            .read_to_end(&mut decoded_scanlines)
            .unwrap();
        // 2 rows * (1 filter byte + 3 pixels * 3 RGB bytes) = 20 bytes
        assert_eq!(decoded_scanlines.len(), 20);
        assert_eq!(decoded_scanlines[0], 0); // row 0 filter None
        assert_eq!(&decoded_scanlines[1..4], &[27, 29, 34]); // pixel (0,0) #1b1d22
        assert_eq!(&decoded_scanlines[4..7], &[228, 229, 234]); // pixel (1,0) #e4e5ea
        assert_eq!(decoded_scanlines[10], 0); // row 1 filter None
        assert_eq!(&decoded_scanlines[11..14], &[220, 40, 40]); // pixel (0,1) vivid red preserved

        // 6. Honest `pdf.doctor` and clean structured errors on `pdf.info`/`pdf.render_page`
        let vault = TempDir::new("pdf-adapter-test");
        let hub =
            CoreHub::open_with_resolver(&vault.path, Resolver::new(ResolverConfig::default()))
                .unwrap();

        let doctor_res = hub.run(&ToolRequest::new("pdf.doctor"), RunOptions::new());
        assert_eq!(doctor_res.status, STATUS_SUCCEEDED);
        let doctor: PdfDoctorReport =
            serde_json::from_value(doctor_res.metadata["doctor"].clone()).unwrap();
        assert!(!doctor.searched_paths.is_empty());
        assert_eq!(
            doctor_res.metadata["available"].as_bool(),
            Some(doctor.available)
        );
        if !doctor.available {
            assert!(doctor.library_path.is_none());
            assert!(doctor.error.is_some());

            // Missing libpdfium must return a clean structured error (never panic!)
            let dummy_pdf = vault.path.join("sample.pdf");
            fs::write(&dummy_pdf, b"%PDF-1.7\n%%EOF\n").unwrap();

            let info_res = hub.run(
                &ToolRequest::new("pdf.info")
                    .input_string("path", dummy_pdf.to_string_lossy().as_ref()),
                RunOptions::new(),
            );
            assert_eq!(info_res.status, STATUS_FAILED);

            let render_res = hub.run(
                &ToolRequest::new("pdf.render_page")
                    .input_string("path", dummy_pdf.to_string_lossy().as_ref())
                    .input_value("page", 1)
                    .input_string("paper_theme", "dark"),
                RunOptions::new(),
            );
            assert_eq!(render_res.status, STATUS_FAILED);
        }

        // Invalid theme returns clean structured error regardless of libpdfium presence
        let bad_theme_res = hub.run(
            &ToolRequest::new("pdf.render_page")
                .input_string(
                    "path",
                    vault.path.join("missing.pdf").to_string_lossy().as_ref(),
                )
                .input_string("paper_theme", "neon"),
            RunOptions::new(),
        );
        assert_eq!(bad_theme_res.status, STATUS_FAILED);
    }

    #[test]
    fn cli_argument_parsing_covers_all_subcommands_and_flags() {
        let s = |items: &[&str]| items.iter().map(|v| (*v).to_string()).collect::<Vec<_>>();

        assert_eq!(parse_args(&s(&["--version"])).unwrap(), Command::Version);
        assert_eq!(parse_args(&s(&["-V"])).unwrap(), Command::Version);

        let serve_cmd = parse_args(&s(&["serve", "--stdio", "--vault", "/tmp/pf-lib"])).unwrap();
        assert_eq!(
            serve_cmd,
            Command::Serve {
                vault: PathBuf::from("/tmp/pf-lib"),
            }
        );

        let caps_cmd = parse_args(&s(&["capabilities", "--vault=/tmp/pf-lib", "--json"])).unwrap();
        assert_eq!(
            caps_cmd,
            Command::Capabilities {
                vault: PathBuf::from("/tmp/pf-lib"),
                json: true,
            }
        );

        let run_cmd = parse_args(&s(&[
            "run",
            "--operation",
            "library.list",
            "--vault",
            "/tmp/pf-lib",
            "--input",
            r#"{"query":"hydrogel"}"#,
            "--options",
            r#"{"limit":10}"#,
            "--output-dir",
            "/tmp/out",
            "--events",
            "--json",
        ]))
        .unwrap();
        match run_cmd {
            Command::Run {
                operation,
                vault,
                input,
                options,
                output_dir,
                events,
                json,
                ..
            } => {
                assert_eq!(operation, "library.list");
                assert_eq!(vault, PathBuf::from("/tmp/pf-lib"));
                assert_eq!(input["query"].as_str(), Some("hydrogel"));
                assert_eq!(options["limit"].as_u64(), Some(10));
                assert_eq!(output_dir, Some(PathBuf::from("/tmp/out")));
                assert!(events);
                assert!(json);
            }
            other => panic!("unexpected parsed command: {other:?}"),
        }

        // Missing required flags error cleanly
        assert!(parse_args(&s(&["serve"])).is_err());
        assert!(parse_args(&s(&["run"])).is_err());
        assert!(parse_args(&s(&["run", "--operation", "library.list", "--input", "[]"])).is_err());
    }
}
