//! Standalone SQLite WAL Schema v9 Native Library store with seamless v7/v8 migration,
//! FTS5 + CJK search, unified Organizer (dual-source local/Zotero folders) + atomic
//! `org-snapshot.json`, structured PDF annotations, human-sovereign Markdown notes,
//! automatic `.bib` export synchronization, and EasyScholar journal metrics cache.

use crate::citekey::{archive_file, generate_cite_key};
use crate::dedup::find_duplicates_with_conn;
use crate::model::{
    contains_cjk, detect_language, iso_after_days, new_paper_id, next_scoped_id,
    normalize_arxiv_id, normalize_doi, normalize_issn, normalize_journal_key, now_iso,
    strip_arxiv_version, unix_secs_to_iso, Annotation, ArchiveMode, Attachment, BibExportTarget,
    Creator, EvidenceHit, Folder, ItemType, JournalMetric, ListOptions, OrgCounts, OrgTree, Paper,
    PaperNote, SearchBundle,
};
use crate::LibraryError;
use rusqlite::types::Value as SqlValue;
use rusqlite::{params, params_from_iter, Connection, OptionalExtension, Row};
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, HashSet};
use std::fs::{self, File};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, MutexGuard, RwLock};
use std::time::UNIX_EPOCH;

pub const LIBRARY_SCHEMA_VERSION: u32 = 9;

/// Optional custom BibTeX formatter hook (e.g. plugged in by `paperforge-citefmt`).
pub type BibFormatter = Arc<dyn Fn(&[Paper]) -> String + Send + Sync>;

const SCHEMA_V9_DDL: &str = r#"
CREATE TABLE IF NOT EXISTS papers (
    zotero_key           TEXT PRIMARY KEY,
    citation_key         TEXT NOT NULL DEFAULT '',
    cite_key_pinned      INTEGER NOT NULL DEFAULT 0,
    item_type            TEXT NOT NULL DEFAULT 'journal_article',
    language             TEXT NOT NULL DEFAULT '',
    title                TEXT NOT NULL DEFAULT '',
    creators_json        TEXT NOT NULL DEFAULT '[]',
    first_author         TEXT NOT NULL DEFAULT '',
    authors_json         TEXT NOT NULL DEFAULT '[]',
    year                 INTEGER NOT NULL DEFAULT 0,
    published_date       TEXT NOT NULL DEFAULT '',
    journal              TEXT NOT NULL DEFAULT '',
    journal_abbrev       TEXT NOT NULL DEFAULT '',
    volume               TEXT NOT NULL DEFAULT '',
    issue                TEXT NOT NULL DEFAULT '',
    pages                TEXT NOT NULL DEFAULT '',
    issn                 TEXT NOT NULL DEFAULT '',
    isbn                 TEXT NOT NULL DEFAULT '',
    publisher            TEXT NOT NULL DEFAULT '',
    doi                  TEXT NOT NULL DEFAULT '',
    pmid                 TEXT NOT NULL DEFAULT '',
    pmcid                TEXT NOT NULL DEFAULT '',
    arxiv_id             TEXT NOT NULL DEFAULT '',
    cstr                 TEXT NOT NULL DEFAULT '',
    url                  TEXT NOT NULL DEFAULT '',
    abstract             TEXT NOT NULL DEFAULT '',
    domain               TEXT NOT NULL DEFAULT '',
    tags_json            TEXT NOT NULL DEFAULT '[]',
    collections_json     TEXT NOT NULL DEFAULT '[]',
    extra_json           TEXT NOT NULL DEFAULT '{}',
    impact_factor        REAL NOT NULL DEFAULT 0,
    impact_factor_source TEXT NOT NULL DEFAULT '',
    journal_partition    TEXT NOT NULL DEFAULT '',
    citation_count       INTEGER NOT NULL DEFAULT 0,
    has_pdf              INTEGER NOT NULL DEFAULT 0,
    pdf_path             TEXT NOT NULL DEFAULT '',
    pdf_sha256           TEXT NOT NULL DEFAULT '',
    ocr_status           TEXT NOT NULL DEFAULT '',
    deep_reading_status  TEXT NOT NULL DEFAULT '',
    source_kind          TEXT NOT NULL DEFAULT '',
    source_external_id   TEXT NOT NULL DEFAULT '',
    created_at           TEXT NOT NULL DEFAULT '',
    updated_at           TEXT NOT NULL DEFAULT '',
    unread               INTEGER NOT NULL DEFAULT 1,
    starred              INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS paper_attachments (
    id         TEXT PRIMARY KEY,
    paper_id   TEXT NOT NULL,
    role       TEXT NOT NULL DEFAULT 'main_pdf',
    rel_path   TEXT NOT NULL DEFAULT '',
    abs_path   TEXT NOT NULL DEFAULT '',
    mime       TEXT NOT NULL DEFAULT 'application/pdf',
    bytes      INTEGER NOT NULL DEFAULT 0,
    sha256     TEXT NOT NULL DEFAULT '',
    label      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (paper_id) REFERENCES papers(zotero_key) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS paper_aliases (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    paper_id   TEXT NOT NULL,
    alias      TEXT NOT NULL,
    alias_norm TEXT NOT NULL,
    alias_type TEXT NOT NULL DEFAULT 'cite_key',
    created_at TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (paper_id) REFERENCES papers(zotero_key) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS paper_annotations (
    id          TEXT PRIMARY KEY,
    paper_id    TEXT NOT NULL,
    page        INTEGER NOT NULL DEFAULT 1,
    kind        TEXT NOT NULL DEFAULT 'highlight',
    color       TEXT NOT NULL DEFAULT 'amber',
    rect_json   TEXT NOT NULL DEFAULT '{}',
    quote       TEXT NOT NULL DEFAULT '',
    translation TEXT NOT NULL DEFAULT '',
    comment     TEXT NOT NULL DEFAULT '',
    area_image  TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (paper_id) REFERENCES papers(zotero_key) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS org_folders (
    id           TEXT PRIMARY KEY,
    parent_id    TEXT,
    name         TEXT NOT NULL,
    color        TEXT NOT NULL DEFAULT '',
    sort_order   INTEGER NOT NULL DEFAULT 0,
    source       TEXT NOT NULL DEFAULT 'local',
    external_key TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL DEFAULT '',
    updated_at   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS org_memberships (
    folder_id  TEXT NOT NULL,
    paper_key  TEXT NOT NULL,
    added_at   TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (folder_id, paper_key),
    FOREIGN KEY (folder_id) REFERENCES org_folders(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS dedup_ignored (
    paper_a    TEXT NOT NULL,
    paper_b    TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (paper_a, paper_b)
);

CREATE TABLE IF NOT EXISTS bib_exports (
    id          TEXT PRIMARY KEY,
    folder_id   TEXT NOT NULL DEFAULT '',
    output_path TEXT NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 1,
    updated_at  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS vault_kv (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL DEFAULT ''
);
"#;

const PAPERS_MIGRATION_COLUMNS: &[(&str, &str)] = &[
    ("citation_key", "TEXT NOT NULL DEFAULT ''"),
    ("cite_key_pinned", "INTEGER NOT NULL DEFAULT 0"),
    ("item_type", "TEXT NOT NULL DEFAULT 'journal_article'"),
    ("language", "TEXT NOT NULL DEFAULT ''"),
    ("title", "TEXT NOT NULL DEFAULT ''"),
    ("creators_json", "TEXT NOT NULL DEFAULT '[]'"),
    ("first_author", "TEXT NOT NULL DEFAULT ''"),
    ("authors_json", "TEXT NOT NULL DEFAULT '[]'"),
    ("year", "INTEGER NOT NULL DEFAULT 0"),
    ("published_date", "TEXT NOT NULL DEFAULT ''"),
    ("journal", "TEXT NOT NULL DEFAULT ''"),
    ("journal_abbrev", "TEXT NOT NULL DEFAULT ''"),
    ("volume", "TEXT NOT NULL DEFAULT ''"),
    ("issue", "TEXT NOT NULL DEFAULT ''"),
    ("pages", "TEXT NOT NULL DEFAULT ''"),
    ("issn", "TEXT NOT NULL DEFAULT ''"),
    ("isbn", "TEXT NOT NULL DEFAULT ''"),
    ("publisher", "TEXT NOT NULL DEFAULT ''"),
    ("doi", "TEXT NOT NULL DEFAULT ''"),
    ("pmid", "TEXT NOT NULL DEFAULT ''"),
    ("pmcid", "TEXT NOT NULL DEFAULT ''"),
    ("arxiv_id", "TEXT NOT NULL DEFAULT ''"),
    ("cstr", "TEXT NOT NULL DEFAULT ''"),
    ("url", "TEXT NOT NULL DEFAULT ''"),
    ("abstract", "TEXT NOT NULL DEFAULT ''"),
    ("domain", "TEXT NOT NULL DEFAULT ''"),
    ("tags_json", "TEXT NOT NULL DEFAULT '[]'"),
    ("collections_json", "TEXT NOT NULL DEFAULT '[]'"),
    ("extra_json", "TEXT NOT NULL DEFAULT '{}'"),
    ("impact_factor", "REAL NOT NULL DEFAULT 0"),
    ("impact_factor_source", "TEXT NOT NULL DEFAULT ''"),
    ("journal_partition", "TEXT NOT NULL DEFAULT ''"),
    ("citation_count", "INTEGER NOT NULL DEFAULT 0"),
    ("has_pdf", "INTEGER NOT NULL DEFAULT 0"),
    ("pdf_path", "TEXT NOT NULL DEFAULT ''"),
    ("pdf_sha256", "TEXT NOT NULL DEFAULT ''"),
    ("ocr_status", "TEXT NOT NULL DEFAULT ''"),
    ("deep_reading_status", "TEXT NOT NULL DEFAULT ''"),
    ("source_kind", "TEXT NOT NULL DEFAULT ''"),
    ("source_external_id", "TEXT NOT NULL DEFAULT ''"),
    ("created_at", "TEXT NOT NULL DEFAULT ''"),
    ("updated_at", "TEXT NOT NULL DEFAULT ''"),
    ("unread", "INTEGER NOT NULL DEFAULT 1"),
    ("starred", "INTEGER NOT NULL DEFAULT 0"),
];

const POST_MIGRATE_INDEXES_DDL: &str = r#"
CREATE INDEX IF NOT EXISTS idx_papers_citekey ON papers(citation_key);
CREATE INDEX IF NOT EXISTS idx_papers_doi ON papers(doi);
CREATE INDEX IF NOT EXISTS idx_papers_pmid ON papers(pmid);
CREATE INDEX IF NOT EXISTS idx_papers_arxiv ON papers(arxiv_id);
CREATE INDEX IF NOT EXISTS idx_papers_sha256 ON papers(pdf_sha256);
CREATE INDEX IF NOT EXISTS idx_papers_year ON papers(year);
CREATE INDEX IF NOT EXISTS idx_papers_lang ON papers(language);
CREATE INDEX IF NOT EXISTS idx_papers_unread ON papers(unread);
CREATE INDEX IF NOT EXISTS idx_papers_starred ON papers(starred);
CREATE INDEX IF NOT EXISTS idx_attachments_paper ON paper_attachments(paper_id);
CREATE INDEX IF NOT EXISTS idx_attachments_sha256 ON paper_attachments(sha256);
CREATE INDEX IF NOT EXISTS idx_aliases_paper ON paper_aliases(paper_id);
CREATE INDEX IF NOT EXISTS idx_aliases_norm ON paper_aliases(alias_norm);
CREATE INDEX IF NOT EXISTS idx_annotations_paper ON paper_annotations(paper_id, page);
CREATE INDEX IF NOT EXISTS idx_org_folders_parent ON org_folders(parent_id, sort_order);
CREATE INDEX IF NOT EXISTS idx_org_folders_source_ext ON org_folders(source, external_key);
CREATE INDEX IF NOT EXISTS idx_org_memberships_paper ON org_memberships(paper_key);
"#;

const JOURNAL_METRICS_V8_DDL: &str = r#"
CREATE TABLE IF NOT EXISTS journal_metrics (
    norm_name     TEXT PRIMARY KEY,
    journal       TEXT NOT NULL DEFAULT '',
    issn          TEXT NOT NULL DEFAULT '',
    impact_factor REAL NOT NULL DEFAULT 0,
    partition     TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL DEFAULT '',
    is_miss       INTEGER NOT NULL DEFAULT 0,
    fetched_at    TEXT NOT NULL DEFAULT '',
    expires_at    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_journal_metrics_issn ON journal_metrics(issn);
"#;

const PAPER_FTS_V8_DDL: &str = r#"
CREATE VIRTUAL TABLE IF NOT EXISTS paper_fts USING fts5(
    paper_id UNINDEXED,
    cite_key,
    title,
    authors,
    journal,
    abstract,
    tags,
    doi
);
"#;

const PAPER_SELECT_COLS: &str = r#"
    p.zotero_key,
    COALESCE(p.citation_key, ''),
    COALESCE(p.cite_key_pinned, 0),
    COALESCE(p.item_type, 'journal_article'),
    COALESCE(p.language, ''),
    COALESCE(p.title, ''),
    COALESCE(p.creators_json, '[]'),
    COALESCE(p.first_author, ''),
    COALESCE(p.authors_json, '[]'),
    CAST(COALESCE(NULLIF(TRIM(CAST(p.year AS TEXT)), ''), '0') AS INTEGER),
    COALESCE(p.published_date, ''),
    COALESCE(p.journal, ''),
    COALESCE(p.journal_abbrev, ''),
    COALESCE(p.volume, ''),
    COALESCE(p.issue, ''),
    COALESCE(p.pages, ''),
    COALESCE(p.issn, ''),
    COALESCE(p.isbn, ''),
    COALESCE(p.publisher, ''),
    COALESCE(p.doi, ''),
    COALESCE(p.pmid, ''),
    COALESCE(p.pmcid, ''),
    COALESCE(p.arxiv_id, ''),
    COALESCE(p.cstr, ''),
    COALESCE(p.url, ''),
    COALESCE(p.abstract, ''),
    COALESCE(p.domain, ''),
    COALESCE(p.tags_json, '[]'),
    COALESCE(p.collections_json, '[]'),
    COALESCE(p.extra_json, '{}'),
    COALESCE(p.impact_factor, 0.0),
    COALESCE(p.impact_factor_source, ''),
    COALESCE(p.journal_partition, ''),
    COALESCE(p.citation_count, 0),
    COALESCE(p.has_pdf, 0),
    COALESCE(p.pdf_path, ''),
    COALESCE(p.pdf_sha256, ''),
    COALESCE(p.ocr_status, ''),
    COALESCE(p.deep_reading_status, ''),
    COALESCE(p.source_kind, ''),
    COALESCE(p.source_external_id, ''),
    COALESCE(p.created_at, ''),
    COALESCE(p.updated_at, ''),
    COALESCE(p.unread, 1),
    COALESCE(p.starred, 0)
"#;

fn default_snapshot_source() -> String {
    "local".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct OrgSnapshotFolderRow {
    id: String,
    parent_id: Option<String>,
    name: String,
    color: String,
    sort_order: i32,
    #[serde(default = "default_snapshot_source")]
    source: String,
    #[serde(default)]
    external_key: String,
    created_at: String,
    updated_at: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct OrgSnapshotMembershipRow {
    folder_id: String,
    paper_key: String,
    added_at: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct OrgSnapshotFile {
    version: u32,
    updated_at: String,
    folders: Vec<OrgSnapshotFolderRow>,
    memberships: Vec<OrgSnapshotMembershipRow>,
}

/// Thread-safe, standalone SQLite WAL Native Library store (Schema v8, v7-compatible).
pub struct LibraryStore {
    pub(crate) conn: Mutex<Connection>,
    root_dir: PathBuf,
    engine_dir: PathBuf,
    db_path: PathBuf,
    bib_formatter: RwLock<Option<BibFormatter>>,
}

impl std::fmt::Debug for LibraryStore {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("LibraryStore")
            .field("root_dir", &self.root_dir)
            .field("engine_dir", &self.engine_dir)
            .field("db_path", &self.db_path)
            .finish()
    }
}

impl LibraryStore {
    /// Opens (or initializes) a PaperForge library workspace at `root_dir`.
    ///
    /// - Creates `<root>/paperforge.json` (if missing) and `<engine_dir>/{indexes,ocr,config}/`.
    /// - Opens `<engine_dir>/indexes/paperforge.db` in WAL mode.
    /// - Applies Schema v8 DDL and seamlessly upgrades legacy Schema v7 databases in place.
    pub fn open(root_dir: &Path) -> Result<Self, LibraryError> {
        fs::create_dir_all(root_dir)?;
        let engine_dir = ensure_workspace_layout(root_dir)?;
        let db_path = engine_dir.join("indexes").join("paperforge.db");

        let conn = Connection::open(&db_path)?;
        conn.execute_batch(
            "PRAGMA journal_mode=WAL;
             PRAGMA busy_timeout=5000;
             PRAGMA foreign_keys=ON;
             PRAGMA synchronous=NORMAL;",
        )?;

        init_and_migrate_schema(&conn)?;

        Ok(Self {
            conn: Mutex::new(conn),
            root_dir: root_dir.to_path_buf(),
            engine_dir,
            db_path,
            bib_formatter: RwLock::new(None),
        })
    }

    pub fn root_dir(&self) -> &Path {
        &self.root_dir
    }

    pub fn engine_dir(&self) -> &Path {
        &self.engine_dir
    }

    pub fn db_path(&self) -> &Path {
        &self.db_path
    }

    /// Installs a custom BibTeX formatter used whenever automatic `.bib` exports sync.
    pub fn set_bib_formatter(&self, f: BibFormatter) {
        let mut guard = self
            .bib_formatter
            .write()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        *guard = Some(f);
    }

    pub(crate) fn lock_conn(&self) -> MutexGuard<'_, Connection> {
        self.conn
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    pub(crate) fn format_bibtex(&self, papers: &[Paper]) -> String {
        let guard = self
            .bib_formatter
            .read()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        if let Some(formatter) = guard.as_ref() {
            formatter(papers)
        } else {
            format_bibtex_fallback(papers)
        }
    }

    /// Inserts or updates a paper record.
    ///
    /// - Preserves any pinned CiteKey on existing records.
    /// - Auto-generates a collision-free CiteKey when empty.
    /// - Keeps `paper_fts` and `paper_aliases` synchronized.
    /// - Refreshes enabled automatic `.bib` export targets.
    pub fn upsert_paper(&self, mut p: Paper) -> Result<Paper, LibraryError> {
        p.normalize();
        let mut conn = self.lock_conn();

        if p.id.is_empty() {
            let mut candidate = new_paper_id();
            while paper_exists_with_conn(&conn, &candidate)? {
                candidate = new_paper_id();
            }
            p.id = candidate;
        }

        let existing = load_paper_row_with_conn(&conn, &p.id)?;
        let now = now_iso();
        let mut previous_cite_key: Option<String> = None;

        if let Some(prev) = existing {
            if p.created_at.is_empty() {
                p.created_at = if prev.created_at.is_empty() {
                    now.clone()
                } else {
                    prev.created_at.clone()
                };
            }
            if prev.cite_key_pinned && !prev.cite_key.is_empty() {
                p.cite_key = prev.cite_key;
                p.cite_key_pinned = true;
            } else if p.cite_key.is_empty() && !prev.cite_key.is_empty() {
                p.cite_key = prev.cite_key;
            } else if !prev.cite_key.is_empty() && !p.cite_key.eq_ignore_ascii_case(&prev.cite_key)
            {
                previous_cite_key = Some(prev.cite_key);
            }
        } else if p.created_at.is_empty() {
            p.created_at = now.clone();
        }

        if p.cite_key.is_empty() {
            let existing_keys = collect_existing_cite_keys(&conn, &p.id)?;
            p.cite_key = generate_cite_key(&p, &existing_keys);
        }

        p.updated_at = now;

        {
            let tx = conn.transaction()?;
            upsert_paper_row_with_conn(&tx, &p)?;
            sync_paper_fts_with_conn(&tx, &p)?;

            if let Some(old_ck) = previous_cite_key.as_deref() {
                record_alias_with_conn(&tx, &p.id, old_ck, "cite_key")?;
            }
            sync_paper_standard_aliases(&tx, &p)?;

            if !p.attachments.is_empty() {
                for mut att in p.attachments.clone() {
                    if att.id.is_empty() {
                        att.id = next_scoped_id("att");
                    }
                    att.paper_id = p.id.clone();
                    if att.created_at.is_empty() {
                        att.created_at = p.updated_at.clone();
                    }
                    upsert_attachment_with_conn(&tx, &att)?;
                }
            }

            if !p.folder_ids.is_empty() {
                for fid in &p.folder_ids {
                    let exists: bool = tx
                        .query_row(
                            "SELECT 1 FROM org_folders WHERE id = ?1",
                            params![fid],
                            |_| Ok(true),
                        )
                        .optional()?
                        .unwrap_or(false);
                    if exists {
                        tx.execute(
                            "INSERT OR IGNORE INTO org_memberships (folder_id, paper_key, added_at)
                             VALUES (?1, ?2, ?3)",
                            params![fid, &p.id, &p.updated_at],
                        )?;
                    }
                }
            }

            tx.commit()?;
        }

        let hydrated = get_paper_with_conn(&conn, &p.id)?
            .ok_or_else(|| LibraryError::Other(format!("failed to reload paper {}", p.id)))?;

        if !hydrated.folder_ids.is_empty() {
            let _ = self.write_org_snapshot_with_conn(&conn);
        }
        let _ = self.sync_bib_exports_with_conn(&conn);

        Ok(hydrated)
    }

    /// Pins (or unpins) a paper's CiteKey, rejecting collisions with other papers and
    /// preserving the previous CiteKey as a resolvable alias.
    pub fn pin_cite_key(
        &self,
        paper_id: &str,
        cite_key: &str,
        pinned: bool,
    ) -> Result<Paper, LibraryError> {
        let trimmed_id = paper_id.trim();
        let trimmed_key = cite_key.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }
        if pinned && trimmed_key.is_empty() {
            return Err(LibraryError::InvalidInput(
                "cite_key cannot be empty when pinning".to_string(),
            ));
        }

        let mut conn = self.lock_conn();
        let mut paper = get_paper_with_conn(&conn, trimmed_id)?
            .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?;

        let new_key = if trimmed_key.is_empty() {
            let existing_keys = collect_existing_cite_keys(&conn, trimmed_id)?;
            generate_cite_key(&paper, &existing_keys)
        } else {
            let conflict: Option<String> = conn
                .query_row(
                    "SELECT zotero_key FROM papers
                     WHERE LOWER(citation_key) = LOWER(?1) AND zotero_key <> ?2
                     LIMIT 1",
                    params![trimmed_key, trimmed_id],
                    |row| row.get(0),
                )
                .optional()?;
            if let Some(other_id) = conflict {
                return Err(LibraryError::Conflict(format!(
                    "cite_key `{trimmed_key}` is already used by paper `{other_id}`"
                )));
            }
            trimmed_key.to_string()
        };

        let old_key = paper.cite_key.clone();
        paper.cite_key = new_key;
        paper.cite_key_pinned = pinned;
        paper.updated_at = now_iso();

        {
            let tx = conn.transaction()?;
            tx.execute(
                "UPDATE papers
                 SET citation_key = ?1, cite_key_pinned = ?2, updated_at = ?3
                 WHERE zotero_key = ?4",
                params![
                    &paper.cite_key,
                    i64::from(paper.cite_key_pinned),
                    &paper.updated_at,
                    &paper.id
                ],
            )?;
            if !old_key.is_empty() && !old_key.eq_ignore_ascii_case(&paper.cite_key) {
                record_alias_with_conn(&tx, &paper.id, &old_key, "cite_key")?;
            }
            record_alias_with_conn(&tx, &paper.id, &paper.cite_key, "cite_key")?;
            sync_paper_fts_with_conn(&tx, &paper)?;
            tx.commit()?;
        }

        let hydrated = get_paper_with_conn(&conn, trimmed_id)?
            .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?;
        let _ = self.sync_bib_exports_with_conn(&conn);
        Ok(hydrated)
    }

    /// Archives a file into `<root>/papers/` (Copy mode) or links it in place (Link mode),
    /// persists the attachment row, and updates `has_pdf`/`pdf_path`/`pdf_sha256` for main PDFs.
    pub fn add_attachment(
        &self,
        paper_id: &str,
        src_path: &Path,
        role: &str,
        mode: ArchiveMode,
    ) -> Result<Attachment, LibraryError> {
        let trimmed_id = paper_id.trim();
        let mut conn = self.lock_conn();
        let paper = get_paper_with_conn(&conn, trimmed_id)?
            .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?;

        let attachment = archive_file(&self.root_dir, src_path, &paper, role, mode)?;
        let now = now_iso();

        {
            let tx = conn.transaction()?;
            upsert_attachment_with_conn(&tx, &attachment)?;

            let is_main_pdf = attachment.role == "main_pdf"
                || (paper.pdf_path.is_empty() && attachment.mime == "application/pdf");
            if is_main_pdf {
                tx.execute(
                    "UPDATE papers
                     SET has_pdf = 1, pdf_path = ?1, pdf_sha256 = ?2, updated_at = ?3
                     WHERE zotero_key = ?4",
                    params![&attachment.abs_path, &attachment.sha256, &now, trimmed_id],
                )?;
            }
            if !attachment.sha256.is_empty() {
                record_alias_with_conn(&tx, trimmed_id, &attachment.sha256, "sha256")?;
            }
            tx.commit()?;
        }

        Ok(attachment)
    }

    /// Loads a single paper by its primary ID (`zotero_key`) with hydrated attachments,
    /// folder memberships, and aliases.
    pub fn get_paper(&self, id: &str) -> Result<Option<Paper>, LibraryError> {
        let trimmed = id.trim();
        if trimmed.is_empty() {
            return Ok(None);
        }
        let conn = self.lock_conn();
        get_paper_with_conn(&conn, trimmed)
    }

    /// Resolves a paper by primary ID, CiteKey, merged alias, DOI, PMID, arXiv ID, or SHA-256.
    pub fn resolve_paper(&self, key_or_alias: &str) -> Result<Option<Paper>, LibraryError> {
        let raw = key_or_alias.trim();
        if raw.is_empty() {
            return Ok(None);
        }
        let conn = self.lock_conn();

        // 1. Direct primary ID
        if let Some(p) = get_paper_with_conn(&conn, raw)? {
            return Ok(Some(p));
        }

        // 2. Direct CiteKey (case-insensitive)
        if let Some(pid) = conn
            .query_row(
                "SELECT zotero_key FROM papers WHERE LOWER(citation_key) = LOWER(?1) LIMIT 1",
                params![raw],
                |row| row.get::<_, String>(0),
            )
            .optional()?
        {
            return get_paper_with_conn(&conn, &pid);
        }

        // Build candidate normalized identifiers for alias & column lookups
        let lower_raw = raw.to_ascii_lowercase();
        let norm_doi = normalize_doi(raw).to_ascii_lowercase();
        let norm_arxiv = normalize_arxiv_id(raw).to_ascii_lowercase();
        let base_arxiv = strip_arxiv_version(raw).to_ascii_lowercase();

        // 3. paper_aliases lookup (preserves merged IDs, old CiteKeys, old DOIs/arXiv/SHA256)
        let mut alias_candidates: Vec<String> = vec![lower_raw.clone()];
        for cand in [&norm_doi, &norm_arxiv, &base_arxiv] {
            if !cand.is_empty() && !alias_candidates.contains(cand) {
                alias_candidates.push(cand.clone());
            }
        }
        for cand in &alias_candidates {
            if let Some(pid) = conn
                .query_row(
                    "SELECT paper_id FROM paper_aliases WHERE alias_norm = ?1 LIMIT 1",
                    params![cand],
                    |row| row.get::<_, String>(0),
                )
                .optional()?
            {
                if let Some(paper) = get_paper_with_conn(&conn, &pid)? {
                    return Ok(Some(paper));
                }
            }
        }

        // 4. Direct identifier columns on `papers`
        if !norm_doi.is_empty() {
            if let Some(pid) = conn
                .query_row(
                    "SELECT zotero_key FROM papers WHERE LOWER(doi) = ?1 LIMIT 1",
                    params![&norm_doi],
                    |row| row.get::<_, String>(0),
                )
                .optional()?
            {
                return get_paper_with_conn(&conn, &pid);
            }
        }

        if let Some(pid) = conn
            .query_row(
                "SELECT zotero_key FROM papers WHERE pmid = ?1 AND pmid <> '' LIMIT 1",
                params![raw],
                |row| row.get::<_, String>(0),
            )
            .optional()?
        {
            return get_paper_with_conn(&conn, &pid);
        }

        if !norm_arxiv.is_empty() {
            if let Some(pid) = conn
                .query_row(
                    "SELECT zotero_key FROM papers
                     WHERE LOWER(arxiv_id) = ?1
                        OR LOWER(arxiv_id) = ?2
                        OR (arxiv_id <> '' AND LOWER(arxiv_id) LIKE ?3)
                     LIMIT 1",
                    params![&norm_arxiv, &base_arxiv, format!("{base_arxiv}v%")],
                    |row| row.get::<_, String>(0),
                )
                .optional()?
            {
                return get_paper_with_conn(&conn, &pid);
            }
        }

        if let Some(pid) = conn
            .query_row(
                "SELECT zotero_key FROM papers WHERE LOWER(pdf_sha256) = ?1 AND pdf_sha256 <> '' LIMIT 1",
                params![&lower_raw],
                |row| row.get::<_, String>(0),
            )
            .optional()?
        {
            return get_paper_with_conn(&conn, &pid);
        }

        // 5. Attachment SHA-256 fallback
        if let Some(pid) = conn
            .query_row(
                "SELECT paper_id FROM paper_attachments WHERE LOWER(sha256) = ?1 AND sha256 <> '' LIMIT 1",
                params![&lower_raw],
                |row| row.get::<_, String>(0),
            )
            .optional()?
        {
            return get_paper_with_conn(&conn, &pid);
        }

        Ok(None)
    }

    /// Permanently deletes a paper and cleans up its FTS5 index, attachments, aliases,
    /// annotations, organizer memberships, and ignore pairs.
    pub fn delete_paper(&self, id: &str) -> Result<(), LibraryError> {
        let trimmed = id.trim();
        if trimmed.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper id is required".to_string(),
            ));
        }
        let mut conn = self.lock_conn();
        let memberships_removed: usize;
        {
            let tx = conn.transaction()?;
            tx.execute(
                "DELETE FROM paper_fts WHERE paper_id = ?1",
                params![trimmed],
            )?;
            tx.execute(
                "DELETE FROM paper_aliases WHERE paper_id = ?1",
                params![trimmed],
            )?;
            tx.execute(
                "DELETE FROM paper_annotations WHERE paper_id = ?1",
                params![trimmed],
            )?;
            tx.execute(
                "DELETE FROM paper_attachments WHERE paper_id = ?1",
                params![trimmed],
            )?;
            memberships_removed = tx.execute(
                "DELETE FROM org_memberships WHERE paper_key = ?1",
                params![trimmed],
            )?;
            tx.execute(
                "DELETE FROM dedup_ignored WHERE paper_a = ?1 OR paper_b = ?1",
                params![trimmed],
            )?;
            tx.execute("DELETE FROM papers WHERE zotero_key = ?1", params![trimmed])?;
            tx.commit()?;
        }
        if memberships_removed > 0 {
            let _ = self.write_org_snapshot_with_conn(&conn);
        }
        let _ = self.sync_bib_exports_with_conn(&conn);
        Ok(())
    }

    /// Updates local reading flags (`unread`, `starred`) on a paper without touching
    /// bibliographic metadata, attachments, or external sync state.
    pub fn set_paper_flags(
        &self,
        paper_id: &str,
        unread: Option<bool>,
        starred: Option<bool>,
    ) -> Result<Paper, LibraryError> {
        let trimmed_id = paper_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }
        let conn = self.lock_conn();
        let existing = load_paper_row_with_conn(&conn, trimmed_id)?
            .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?;

        let new_unread = unread.unwrap_or(existing.unread);
        let new_starred = starred.unwrap_or(existing.starred);
        let now = now_iso();
        conn.execute(
            "UPDATE papers SET unread = ?1, starred = ?2, updated_at = ?3 WHERE zotero_key = ?4",
            params![
                i64::from(new_unread),
                i64::from(new_starred),
                &now,
                trimmed_id
            ],
        )?;

        get_paper_with_conn(&conn, trimmed_id)?
            .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))
    }

    /// Queries and filters papers using FTS5 (Latin) + substring LIKE (CJK), folder
    /// membership (including recursive subfolders and dual-source filters), smart views,
    /// reading flags, language, year bounds, sorting, and pagination.
    pub fn list_papers(&self, opts: &ListOptions) -> Result<Vec<Paper>, LibraryError> {
        let conn = self.lock_conn();
        let query = opts.query.trim();
        let use_fts =
            !query.is_empty() && !contains_cjk(query) && build_fts_match_expr(query).is_some();

        let folder_id_trimmed = opts.folder_id.trim();
        let folder_source_trimmed = opts.folder_source.trim();

        let mut sql = String::new();
        let mut where_clauses: Vec<String> = Vec::new();
        let mut bind_values: Vec<SqlValue> = Vec::new();

        if !folder_id_trimmed.is_empty() && opts.include_subfolders {
            sql.push_str(
                "WITH RECURSIVE folder_subtree(id) AS ( \
                    SELECT ? \
                    UNION \
                    SELECT f.id FROM org_folders f JOIN folder_subtree s ON f.parent_id = s.id \
                 ) ",
            );
            bind_values.push(SqlValue::Text(folder_id_trimmed.to_string()));
        }

        sql.push_str("SELECT ");
        sql.push_str(PAPER_SELECT_COLS);
        sql.push_str(" FROM papers p ");

        if use_fts {
            let fts_expr = build_fts_match_expr(query).unwrap_or_default();
            sql.push_str(" JOIN paper_fts fts ON fts.paper_id = p.zotero_key ");
            where_clauses.push("paper_fts MATCH ?".to_string());
            bind_values.push(SqlValue::Text(fts_expr));
        } else if !query.is_empty() {
            for term in query.split_whitespace() {
                let pattern = format!("%{term}%");
                where_clauses.push(
                    "(LOWER(COALESCE(p.title, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.abstract, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.journal, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.first_author, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.authors_json, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.creators_json, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.tags_json, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.citation_key, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.doi, '')) LIKE LOWER(?) \
                     OR LOWER(COALESCE(p.cstr, '')) LIKE LOWER(?))"
                        .to_string(),
                );
                for _ in 0..10 {
                    bind_values.push(SqlValue::Text(pattern.clone()));
                }
            }
        }

        if !folder_id_trimmed.is_empty() {
            if opts.include_subfolders {
                if !folder_source_trimmed.is_empty() {
                    where_clauses.push(
                        "EXISTS (SELECT 1 FROM org_memberships m \
                         JOIN org_folders f ON f.id = m.folder_id \
                         JOIN folder_subtree s ON s.id = m.folder_id \
                         WHERE m.paper_key = p.zotero_key \
                           AND LOWER(COALESCE(NULLIF(TRIM(f.source), ''), 'local')) = LOWER(?))"
                            .to_string(),
                    );
                    bind_values.push(SqlValue::Text(folder_source_trimmed.to_string()));
                } else {
                    where_clauses.push(
                        "EXISTS (SELECT 1 FROM org_memberships m \
                         JOIN folder_subtree s ON s.id = m.folder_id \
                         WHERE m.paper_key = p.zotero_key)"
                            .to_string(),
                    );
                }
            } else if !folder_source_trimmed.is_empty() {
                where_clauses.push(
                    "EXISTS (SELECT 1 FROM org_memberships m \
                     JOIN org_folders f ON f.id = m.folder_id \
                     WHERE m.paper_key = p.zotero_key AND m.folder_id = ? \
                       AND LOWER(COALESCE(NULLIF(TRIM(f.source), ''), 'local')) = LOWER(?))"
                        .to_string(),
                );
                bind_values.push(SqlValue::Text(folder_id_trimmed.to_string()));
                bind_values.push(SqlValue::Text(folder_source_trimmed.to_string()));
            } else {
                where_clauses.push(
                    "EXISTS (SELECT 1 FROM org_memberships m WHERE m.paper_key = p.zotero_key AND m.folder_id = ?)"
                        .to_string(),
                );
                bind_values.push(SqlValue::Text(folder_id_trimmed.to_string()));
            }
        } else if !folder_source_trimmed.is_empty() {
            where_clauses.push(
                "EXISTS (SELECT 1 FROM org_memberships m \
                 JOIN org_folders f ON f.id = m.folder_id \
                 WHERE m.paper_key = p.zotero_key \
                   AND LOWER(COALESCE(NULLIF(TRIM(f.source), ''), 'local')) = LOWER(?))"
                    .to_string(),
            );
            bind_values.push(SqlValue::Text(folder_source_trimmed.to_string()));
        }

        match opts.smart_view.trim().to_ascii_lowercase().as_str() {
            "uncategorized" => {
                where_clauses.push(
                    "NOT EXISTS (SELECT 1 FROM org_memberships m WHERE m.paper_key = p.zotero_key)"
                        .to_string(),
                );
            }
            "missing_pdf" => {
                where_clauses.push(
                    "(COALESCE(p.has_pdf, 0) = 0 OR TRIM(COALESCE(p.pdf_path, '')) = '')"
                        .to_string(),
                );
            }
            "unread" => {
                where_clauses.push("COALESCE(p.unread, 1) = 1".to_string());
            }
            "starred" => {
                where_clauses.push("COALESCE(p.starred, 0) = 1".to_string());
            }
            _ => {}
        }

        if opts.has_pdf_only {
            where_clauses.push("COALESCE(p.has_pdf, 0) = 1".to_string());
        }

        if opts.unread_only {
            where_clauses.push("COALESCE(p.unread, 1) = 1".to_string());
        }

        if opts.starred_only {
            where_clauses.push("COALESCE(p.starred, 0) = 1".to_string());
        }

        if opts.missing_pdf_only {
            where_clauses.push(
                "(COALESCE(p.has_pdf, 0) = 0 OR TRIM(COALESCE(p.pdf_path, '')) = '')".to_string(),
            );
        }

        if !opts.language.trim().is_empty() {
            where_clauses.push("LOWER(COALESCE(p.language, '')) = LOWER(?)".to_string());
            bind_values.push(SqlValue::Text(opts.language.trim().to_string()));
        }

        if opts.min_year > 0 {
            where_clauses.push(
                "CAST(COALESCE(NULLIF(TRIM(CAST(p.year AS TEXT)), ''), '0') AS INTEGER) >= ?"
                    .to_string(),
            );
            bind_values.push(SqlValue::Integer(i64::from(opts.min_year)));
        }

        if opts.max_year > 0 {
            where_clauses.push(
                "CAST(COALESCE(NULLIF(TRIM(CAST(p.year AS TEXT)), ''), '0') AS INTEGER) <= ?"
                    .to_string(),
            );
            bind_values.push(SqlValue::Integer(i64::from(opts.max_year)));
        }

        if !where_clauses.is_empty() {
            sql.push_str(" WHERE ");
            sql.push_str(&where_clauses.join(" AND "));
        }

        let sort_key = opts.sort_by.trim().to_ascii_lowercase();
        match sort_key.as_str() {
            "year" => {
                sql.push_str(
                    " ORDER BY CAST(COALESCE(NULLIF(TRIM(CAST(p.year AS TEXT)), ''), '0') AS INTEGER) DESC, COALESCE(p.updated_at, '') DESC, p.zotero_key ASC",
                );
            }
            "impact_factor" => {
                sql.push_str(
                    " ORDER BY COALESCE(p.impact_factor, 0.0) DESC, CAST(COALESCE(NULLIF(TRIM(CAST(p.year AS TEXT)), ''), '0') AS INTEGER) DESC, p.zotero_key ASC",
                );
            }
            "updated" => {
                sql.push_str(" ORDER BY COALESCE(p.updated_at, '') DESC, p.zotero_key ASC");
            }
            _ if use_fts => {
                sql.push_str(
                    " ORDER BY bm25(paper_fts) ASC, COALESCE(p.updated_at, '') DESC, p.zotero_key ASC",
                );
            }
            _ if opts.smart_view.trim().eq_ignore_ascii_case("recent") => {
                sql.push_str(
                    " ORDER BY COALESCE(NULLIF(p.created_at, ''), p.updated_at, '') DESC, p.zotero_key ASC",
                );
            }
            _ => {
                sql.push_str(" ORDER BY COALESCE(p.updated_at, '') DESC, p.zotero_key ASC");
            }
        }

        if opts.limit > 0 {
            sql.push_str(" LIMIT ? OFFSET ?");
            bind_values.push(SqlValue::Integer(opts.limit as i64));
            bind_values.push(SqlValue::Integer(opts.offset as i64));
        } else if opts.offset > 0 {
            sql.push_str(" LIMIT -1 OFFSET ?");
            bind_values.push(SqlValue::Integer(opts.offset as i64));
        }

        let mut stmt = conn.prepare(&sql)?;
        let rows = stmt.query_map(params_from_iter(bind_values.iter()), read_paper_row)?;
        let mut papers = Vec::new();
        for row in rows {
            papers.push(row?);
        }
        drop(stmt);

        hydrate_papers_with_conn(&conn, &mut papers)?;
        Ok(papers)
    }

    // -----------------------------------------------------------------------
    // Unified Organizer + Atomic org-snapshot.json Mirror
    // -----------------------------------------------------------------------

    /// Creates a new local Organizer folder (`source = "local"`, `external_key = ""`)
    /// and atomically mirrors `.paperforge/config/org-snapshot.json`.
    pub fn create_folder(
        &self,
        name: &str,
        parent_id: Option<&str>,
        color: Option<&str>,
    ) -> Result<Folder, LibraryError> {
        self.create_folder_with_meta(name, parent_id, color, "local", "")
    }

    /// Creates a new Organizer folder with explicit `source` (`"local"` | `"zotero"`) and
    /// `external_key`, and atomically mirrors `.paperforge/config/org-snapshot.json`.
    pub fn create_folder_with_meta(
        &self,
        name: &str,
        parent_id: Option<&str>,
        color: Option<&str>,
        source: &str,
        external_key: &str,
    ) -> Result<Folder, LibraryError> {
        let trimmed_name = name.trim();
        if trimmed_name.is_empty() {
            return Err(LibraryError::InvalidInput(
                "folder name cannot be empty".to_string(),
            ));
        }
        let clean_source = match source.trim().to_ascii_lowercase().as_str() {
            "" | "local" => "local".to_string(),
            "zotero" => "zotero".to_string(),
            other => {
                return Err(LibraryError::InvalidInput(format!(
                    "invalid folder source `{other}` (expected `local` or `zotero`)"
                )));
            }
        };
        let clean_external_key = external_key.trim().to_string();
        let clean_parent = parent_id
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(ToString::to_string);
        let clean_color = color.unwrap_or("").trim().to_string();

        let conn = self.lock_conn();
        if let Some(pid) = clean_parent.as_deref() {
            let exists: bool = conn
                .query_row(
                    "SELECT 1 FROM org_folders WHERE id = ?1",
                    params![pid],
                    |_| Ok(true),
                )
                .optional()?
                .unwrap_or(false);
            if !exists {
                return Err(LibraryError::NotFound(format!(
                    "parent folder not found: {pid}"
                )));
            }
        }

        let next_order: i32 = conn.query_row(
            "SELECT COALESCE(MAX(sort_order), -1) + 1 FROM org_folders WHERE COALESCE(parent_id, '') = COALESCE(?1, '')",
            params![clean_parent.as_deref()],
            |row| row.get(0),
        )?;

        let id = next_scoped_id("fld");
        let now = now_iso();
        conn.execute(
            "INSERT INTO org_folders (id, parent_id, name, color, sort_order, source, external_key, created_at, updated_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)",
            params![
                &id,
                clean_parent.as_deref(),
                trimmed_name,
                &clean_color,
                next_order,
                &clean_source,
                &clean_external_key,
                &now,
                &now
            ],
        )?;

        self.write_org_snapshot_with_conn(&conn)?;

        Ok(Folder {
            id,
            parent_id: clean_parent.unwrap_or_default(),
            name: trimmed_name.to_string(),
            color: clean_color,
            sort_order: next_order,
            source: clean_source,
            external_key: clean_external_key,
            count: 0,
        })
    }

    /// Updates a folder's `name` and `parent_id` in place without changing its ID or source,
    /// validating against missing parents and hierarchy cycles.
    pub fn update_folder_hierarchy(
        &self,
        id: &str,
        name: &str,
        parent_id: Option<&str>,
    ) -> Result<Folder, LibraryError> {
        let trimmed_id = id.trim();
        let trimmed_name = name.trim();
        if trimmed_id.is_empty() || trimmed_name.is_empty() {
            return Err(LibraryError::InvalidInput(
                "folder id and name are required".to_string(),
            ));
        }
        let clean_parent = parent_id
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(ToString::to_string);
        if clean_parent.as_deref() == Some(trimmed_id) {
            return Err(LibraryError::InvalidInput(
                "folder cannot be its own parent".to_string(),
            ));
        }

        let conn = self.lock_conn();
        if let Some(pid) = clean_parent.as_deref() {
            let exists: bool = conn
                .query_row(
                    "SELECT 1 FROM org_folders WHERE id = ?1",
                    params![pid],
                    |_| Ok(true),
                )
                .optional()?
                .unwrap_or(false);
            if !exists {
                return Err(LibraryError::NotFound(format!(
                    "parent folder not found: {pid}"
                )));
            }
            // Cycle guard: ensure `trimmed_id` is not an ancestor of `pid`.
            let mut cursor = Some(pid.to_string());
            let mut visited = HashSet::new();
            while let Some(cur) = cursor {
                if cur == trimmed_id {
                    return Err(LibraryError::InvalidInput(
                        "folder hierarchy cycle detected".to_string(),
                    ));
                }
                if !visited.insert(cur.clone()) {
                    break;
                }
                cursor = conn
                    .query_row(
                        "SELECT parent_id FROM org_folders WHERE id = ?1",
                        params![&cur],
                        |row| row.get::<_, Option<String>>(0),
                    )
                    .optional()?
                    .flatten()
                    .map(|s| s.trim().to_string())
                    .filter(|s| !s.is_empty());
            }
        }

        let now = now_iso();
        let changed = conn.execute(
            "UPDATE org_folders SET name = ?1, parent_id = ?2, updated_at = ?3 WHERE id = ?4",
            params![trimmed_name, clean_parent.as_deref(), &now, trimmed_id],
        )?;
        if changed == 0 {
            return Err(LibraryError::NotFound(format!(
                "folder not found: {trimmed_id}"
            )));
        }

        self.write_org_snapshot_with_conn(&conn)?;
        load_folder_by_id_with_conn(&conn, trimmed_id)
    }

    /// Renames a folder (and optionally updates its accent color) and mirrors `org-snapshot.json`.
    pub fn rename_folder(
        &self,
        folder_id: &str,
        name: &str,
        color: Option<&str>,
    ) -> Result<Folder, LibraryError> {
        let trimmed_id = folder_id.trim();
        let trimmed_name = name.trim();
        if trimmed_id.is_empty() || trimmed_name.is_empty() {
            return Err(LibraryError::InvalidInput(
                "folder_id and name are required".to_string(),
            ));
        }

        let conn = self.lock_conn();
        let now = now_iso();
        let changed = if let Some(col) = color {
            conn.execute(
                "UPDATE org_folders SET name = ?1, color = ?2, updated_at = ?3 WHERE id = ?4",
                params![trimmed_name, col.trim(), &now, trimmed_id],
            )?
        } else {
            conn.execute(
                "UPDATE org_folders SET name = ?1, updated_at = ?2 WHERE id = ?3",
                params![trimmed_name, &now, trimmed_id],
            )?
        };
        if changed == 0 {
            return Err(LibraryError::NotFound(format!(
                "folder not found: {trimmed_id}"
            )));
        }

        self.write_org_snapshot_with_conn(&conn)?;
        load_folder_by_id_with_conn(&conn, trimmed_id)
    }

    /// Deletes a folder, re-parenting direct child folders to the deleted folder's parent,
    /// removing its memberships, and mirroring `org-snapshot.json`.
    pub fn delete_folder(&self, folder_id: &str) -> Result<(), LibraryError> {
        let trimmed_id = folder_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "folder_id is required".to_string(),
            ));
        }

        let mut conn = self.lock_conn();
        let parent_id: Option<String> = conn
            .query_row(
                "SELECT parent_id FROM org_folders WHERE id = ?1",
                params![trimmed_id],
                |row| row.get(0),
            )
            .optional()?
            .ok_or_else(|| LibraryError::NotFound(format!("folder not found: {trimmed_id}")))?;

        let now = now_iso();
        {
            let tx = conn.transaction()?;
            tx.execute(
                "UPDATE org_folders SET parent_id = ?1, updated_at = ?2 WHERE parent_id = ?3",
                params![parent_id.as_deref(), &now, trimmed_id],
            )?;
            tx.execute(
                "DELETE FROM org_memberships WHERE folder_id = ?1",
                params![trimmed_id],
            )?;
            tx.execute("DELETE FROM org_folders WHERE id = ?1", params![trimmed_id])?;
            tx.commit()?;
        }

        self.write_org_snapshot_with_conn(&conn)?;
        let _ = self.sync_bib_exports_with_conn(&conn);
        Ok(())
    }

    /// Adds (`remove == false`) or removes (`remove == true`) papers in `folder_id`,
    /// mirrors `org-snapshot.json`, and refreshes any automatic `.bib` exports.
    pub fn assign_papers(
        &self,
        folder_id: &str,
        paper_ids: &[String],
        remove: bool,
    ) -> Result<usize, LibraryError> {
        let trimmed_folder = folder_id.trim();
        if trimmed_folder.is_empty() {
            return Err(LibraryError::InvalidInput(
                "folder_id is required".to_string(),
            ));
        }

        let mut conn = self.lock_conn();
        let folder_exists: bool = conn
            .query_row(
                "SELECT 1 FROM org_folders WHERE id = ?1",
                params![trimmed_folder],
                |_| Ok(true),
            )
            .optional()?
            .unwrap_or(false);
        if !folder_exists {
            return Err(LibraryError::NotFound(format!(
                "folder not found: {trimmed_folder}"
            )));
        }

        let now = now_iso();
        let mut changed = 0usize;
        {
            let tx = conn.transaction()?;
            for pid in paper_ids {
                let trimmed_pid = pid.trim();
                if trimmed_pid.is_empty() {
                    continue;
                }
                if remove {
                    changed += tx.execute(
                        "DELETE FROM org_memberships WHERE folder_id = ?1 AND paper_key = ?2",
                        params![trimmed_folder, trimmed_pid],
                    )?;
                } else {
                    changed += tx.execute(
                        "INSERT OR IGNORE INTO org_memberships (folder_id, paper_key, added_at)
                         VALUES (?1, ?2, ?3)",
                        params![trimmed_folder, trimmed_pid, &now],
                    )?;
                }
            }
            tx.commit()?;
        }

        self.write_org_snapshot_with_conn(&conn)?;
        let _ = self.sync_bib_exports_with_conn(&conn);
        Ok(changed)
    }

    /// Safely removes `org_memberships` rows linking `paper_ids` to `folder_id`
    /// without deleting papers or touching external Zotero data.
    pub fn unassign_papers(
        &self,
        folder_id: &str,
        paper_ids: &[String],
    ) -> Result<usize, LibraryError> {
        self.assign_papers(folder_id, paper_ids, true)
    }

    /// Returns the full Organizer folder hierarchy, paper memberships, and smart-view counts
    /// (including active non-ignored duplicate candidate count).
    pub fn org_tree(&self) -> Result<OrgTree, LibraryError> {
        let conn = self.lock_conn();

        let mut memberships: HashMap<String, Vec<String>> = HashMap::new();
        let mut folder_counts: HashMap<String, usize> = HashMap::new();
        {
            let mut stmt = conn.prepare(
                "SELECT m.folder_id, m.paper_key
                 FROM org_memberships m
                 JOIN papers p ON p.zotero_key = m.paper_key
                 ORDER BY m.paper_key ASC, m.folder_id ASC",
            )?;
            let rows = stmt.query_map([], |row| {
                Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))
            })?;
            for row in rows {
                let (fid, pid) = row?;
                *folder_counts.entry(fid.clone()).or_insert(0) += 1;
                memberships.entry(pid).or_default().push(fid);
            }
        }

        let mut folders = Vec::new();
        {
            let mut stmt = conn.prepare(
                "SELECT id, COALESCE(parent_id, ''), name, COALESCE(color, ''), COALESCE(sort_order, 0),
                        COALESCE(NULLIF(TRIM(source), ''), 'local'), COALESCE(external_key, '')
                 FROM org_folders
                 ORDER BY sort_order ASC, LOWER(name) ASC, id ASC",
            )?;
            let rows = stmt.query_map([], |row| {
                let id: String = row.get(0)?;
                Ok(Folder {
                    id,
                    parent_id: row.get(1)?,
                    name: row.get(2)?,
                    color: row.get(3)?,
                    sort_order: row.get(4)?,
                    source: row.get(5)?,
                    external_key: row.get(6)?,
                    count: 0,
                })
            })?;
            for row in rows {
                let mut folder = row?;
                folder.count = folder_counts.get(&folder.id).copied().unwrap_or(0);
                folders.push(folder);
            }
        }

        let total: usize = conn
            .query_row("SELECT COUNT(*) FROM papers", [], |row| {
                row.get::<_, i64>(0)
            })?
            .max(0) as usize;
        let uncategorized: usize = conn
            .query_row(
                "SELECT COUNT(*) FROM papers p
                 WHERE NOT EXISTS (SELECT 1 FROM org_memberships m WHERE m.paper_key = p.zotero_key)",
                [],
                |row| row.get::<_, i64>(0),
            )?
            .max(0) as usize;
        let missing_pdf: usize = conn
            .query_row(
                "SELECT COUNT(*) FROM papers
                 WHERE COALESCE(has_pdf, 0) = 0 OR TRIM(COALESCE(pdf_path, '')) = ''",
                [],
                |row| row.get::<_, i64>(0),
            )?
            .max(0) as usize;
        let unread: usize = conn
            .query_row(
                "SELECT COUNT(*) FROM papers WHERE COALESCE(unread, 1) = 1",
                [],
                |row| row.get::<_, i64>(0),
            )?
            .max(0) as usize;
        let starred: usize = conn
            .query_row(
                "SELECT COUNT(*) FROM papers WHERE COALESCE(starred, 0) = 1",
                [],
                |row| row.get::<_, i64>(0),
            )?
            .max(0) as usize;
        let duplicates = find_duplicates_with_conn(&conn)?.len();

        Ok(OrgTree {
            folders,
            memberships,
            counts: OrgCounts {
                total,
                uncategorized,
                missing_pdf,
                duplicates,
                unread,
                starred,
            },
        })
    }

    pub(crate) fn write_org_snapshot_with_conn(
        &self,
        conn: &Connection,
    ) -> Result<(), LibraryError> {
        let mut folders = Vec::new();
        {
            let mut stmt = conn.prepare(
                "SELECT id, parent_id, name, COALESCE(color, ''), COALESCE(sort_order, 0),
                        COALESCE(NULLIF(TRIM(source), ''), 'local'), COALESCE(external_key, ''),
                        COALESCE(created_at, ''), COALESCE(updated_at, '')
                 FROM org_folders
                 ORDER BY sort_order ASC, LOWER(name) ASC, id ASC",
            )?;
            let rows = stmt.query_map([], |row| {
                let pid = row
                    .get::<_, Option<String>>(1)?
                    .map(|s| s.trim().to_string())
                    .filter(|s| !s.is_empty());
                Ok(OrgSnapshotFolderRow {
                    id: row.get(0)?,
                    parent_id: pid,
                    name: row.get(2)?,
                    color: row.get(3)?,
                    sort_order: row.get(4)?,
                    source: row.get(5)?,
                    external_key: row.get(6)?,
                    created_at: row.get(7)?,
                    updated_at: row.get(8)?,
                })
            })?;
            for row in rows {
                folders.push(row?);
            }
        }

        let mut memberships = Vec::new();
        {
            let mut stmt = conn.prepare(
                "SELECT folder_id, paper_key, COALESCE(added_at, '')
                 FROM org_memberships
                 ORDER BY paper_key ASC, folder_id ASC",
            )?;
            let rows = stmt.query_map([], |row| {
                Ok(OrgSnapshotMembershipRow {
                    folder_id: row.get(0)?,
                    paper_key: row.get(1)?,
                    added_at: row.get(2)?,
                })
            })?;
            for row in rows {
                memberships.push(row?);
            }
        }

        let snapshot = OrgSnapshotFile {
            version: 1,
            updated_at: now_iso(),
            folders,
            memberships,
        };
        let mut payload = serde_json::to_vec_pretty(&snapshot)?;
        payload.push(b'\n');
        let snap_path = self.engine_dir.join("config").join("org-snapshot.json");
        atomic_write_bytes(&snap_path, &payload)
    }

    // -----------------------------------------------------------------------
    // Automatic .bib Export Synchronization
    // -----------------------------------------------------------------------

    /// Registers (or re-enables) an automatic `.bib` export target for `folder_id`
    /// (or the entire library when `folder_id` is `None`/empty) and immediately syncs it.
    pub fn register_bib_export(
        &self,
        folder_id: Option<&str>,
        output_path: &Path,
    ) -> Result<BibExportTarget, LibraryError> {
        let out_str = output_path.to_string_lossy().trim().to_string();
        if out_str.is_empty() {
            return Err(LibraryError::InvalidInput(
                "output_path cannot be empty".to_string(),
            ));
        }
        let clean_folder = folder_id.unwrap_or("").trim().to_string();

        let conn = self.lock_conn();
        if !clean_folder.is_empty() {
            let exists: bool = conn
                .query_row(
                    "SELECT 1 FROM org_folders WHERE id = ?1",
                    params![&clean_folder],
                    |_| Ok(true),
                )
                .optional()?
                .unwrap_or(false);
            if !exists {
                return Err(LibraryError::NotFound(format!(
                    "folder not found: {clean_folder}"
                )));
            }
        }

        let now = now_iso();
        let existing_id: Option<String> = conn
            .query_row(
                "SELECT id FROM bib_exports WHERE folder_id = ?1 AND output_path = ?2 LIMIT 1",
                params![&clean_folder, &out_str],
                |row| row.get(0),
            )
            .optional()?;

        let id = if let Some(eid) = existing_id {
            conn.execute(
                "UPDATE bib_exports SET enabled = 1, updated_at = ?1 WHERE id = ?2",
                params![&now, &eid],
            )?;
            eid
        } else {
            let new_id = next_scoped_id("bib");
            conn.execute(
                "INSERT INTO bib_exports (id, folder_id, output_path, enabled, updated_at)
                 VALUES (?1, ?2, ?3, 1, ?4)",
                params![&new_id, &clean_folder, &out_str, &now],
            )?;
            new_id
        };

        self.sync_bib_exports_with_conn(&conn)?;

        Ok(BibExportTarget {
            id,
            folder_id: clean_folder,
            output_path: out_str,
            enabled: true,
            updated_at: now,
        })
    }

    /// Lists all configured `.bib` export targets.
    pub fn list_bib_exports(&self) -> Result<Vec<BibExportTarget>, LibraryError> {
        let conn = self.lock_conn();
        list_bib_exports_with_conn(&conn)
    }

    /// Deletes a configured `.bib` export target by ID.
    pub fn delete_bib_export(&self, id: &str) -> Result<(), LibraryError> {
        let trimmed = id.trim();
        if trimmed.is_empty() {
            return Err(LibraryError::InvalidInput(
                "bib export id is required".to_string(),
            ));
        }
        let conn = self.lock_conn();
        conn.execute("DELETE FROM bib_exports WHERE id = ?1", params![trimmed])?;
        Ok(())
    }

    /// Synchronizes all enabled `.bib` export targets atomically to disk.
    pub fn sync_bib_exports(&self) -> Result<usize, LibraryError> {
        let conn = self.lock_conn();
        self.sync_bib_exports_with_conn(&conn)
    }

    pub(crate) fn sync_bib_exports_with_conn(
        &self,
        conn: &Connection,
    ) -> Result<usize, LibraryError> {
        let targets = list_bib_exports_with_conn(conn)?;
        let mut written = 0usize;
        for target in targets {
            if !target.enabled || target.output_path.trim().is_empty() {
                continue;
            }
            let papers = load_papers_for_bib_export(conn, &target.folder_id)?;
            let content = self.format_bibtex(&papers);
            atomic_write_bytes(Path::new(&target.output_path), content.as_bytes())?;
            written += 1;
        }
        Ok(written)
    }

    // -----------------------------------------------------------------------
    // Journal Metrics Cache (90-day hit / 7-day miss TTL)
    // -----------------------------------------------------------------------

    /// Retrieves a fresh (non-expired) journal metric entry by normalized journal name or ISSN.
    /// Returns `Ok(None)` when missing or expired.
    pub fn get_journal_metric(
        &self,
        journal: &str,
        issn: &str,
    ) -> Result<Option<JournalMetric>, LibraryError> {
        let norm_key = normalize_journal_key(journal, issn);
        let norm_issn = normalize_issn(issn);
        if norm_key.is_empty() && norm_issn.is_empty() {
            return Ok(None);
        }

        let conn = self.lock_conn();
        let mut found: Option<JournalMetric> = None;

        if !norm_key.is_empty() {
            found = conn
                .query_row(
                    "SELECT norm_name, journal, issn, impact_factor, partition, source, is_miss, fetched_at, expires_at
                     FROM journal_metrics
                     WHERE norm_name = ?1
                     LIMIT 1",
                    params![&norm_key],
                    read_journal_metric_row,
                )
                .optional()?;
        }

        if found.is_none() && !norm_issn.is_empty() {
            found = conn
                .query_row(
                    "SELECT norm_name, journal, issn, impact_factor, partition, source, is_miss, fetched_at, expires_at
                     FROM journal_metrics
                     WHERE REPLACE(UPPER(issn), '-', '') = ?1
                        OR norm_name = ?2
                     LIMIT 1",
                    params![&norm_issn, format!("issn:{norm_issn}")],
                    read_journal_metric_row,
                )
                .optional()?;
        }

        if let Some(metric) = found {
            if !metric.expires_at.is_empty() && metric.expires_at <= now_iso() {
                return Ok(None);
            }
            return Ok(Some(metric));
        }

        Ok(None)
    }

    /// Stores (or refreshes) a journal metric entry in the SQLite cache.
    /// Defaults `expires_at` to 90 days for hits and 7 days for misses when unset.
    pub fn put_journal_metric(&self, m: &JournalMetric) -> Result<(), LibraryError> {
        let norm_name = if !m.norm_name.trim().is_empty() {
            m.norm_name.trim().to_string()
        } else {
            normalize_journal_key(&m.journal, &m.issn)
        };
        if norm_name.is_empty() {
            return Err(LibraryError::InvalidInput(
                "journal metric requires a non-empty journal name, norm_name, or issn".to_string(),
            ));
        }

        let fetched_at = if m.fetched_at.trim().is_empty() {
            now_iso()
        } else {
            m.fetched_at.trim().to_string()
        };
        let expires_at = if m.expires_at.trim().is_empty() {
            if m.is_miss {
                iso_after_days(7)
            } else {
                iso_after_days(90)
            }
        } else {
            m.expires_at.trim().to_string()
        };

        let conn = self.lock_conn();
        conn.execute(
            "INSERT INTO journal_metrics
                (norm_name, journal, issn, impact_factor, partition, source, is_miss, fetched_at, expires_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)
             ON CONFLICT(norm_name) DO UPDATE SET
                journal = excluded.journal,
                issn = excluded.issn,
                impact_factor = excluded.impact_factor,
                partition = excluded.partition,
                source = excluded.source,
                is_miss = excluded.is_miss,
                fetched_at = excluded.fetched_at,
                expires_at = excluded.expires_at",
            params![
                &norm_name,
                m.journal.trim(),
                m.issn.trim(),
                m.impact_factor,
                m.partition.trim(),
                m.source.trim(),
                i64::from(m.is_miss),
                &fetched_at,
                &expires_at
            ],
        )?;
        Ok(())
    }

    // -----------------------------------------------------------------------
    // Structured PDF Annotations (Schema v9 `paper_annotations`)
    // -----------------------------------------------------------------------

    /// Lists all structured PDF annotations for `paper_id` ordered by page and creation time.
    pub fn list_annotations(&self, paper_id: &str) -> Result<Vec<Annotation>, LibraryError> {
        let trimmed_id = paper_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }
        let conn = self.lock_conn();
        let resolved_id = resolve_paper_id_for_note_or_annot(&conn, trimmed_id)?;
        let mut stmt = conn.prepare(
            "SELECT id, paper_id, COALESCE(page, 1), COALESCE(NULLIF(TRIM(kind), ''), 'highlight'),
                    COALESCE(NULLIF(TRIM(color), ''), 'amber'), COALESCE(NULLIF(TRIM(rect_json), ''), '{}'),
                    COALESCE(quote, ''), COALESCE(translation, ''), COALESCE(comment, ''),
                    COALESCE(area_image, ''), COALESCE(created_at, ''), COALESCE(updated_at, '')
             FROM paper_annotations
             WHERE paper_id = ?1
             ORDER BY page ASC, created_at ASC, id ASC",
        )?;
        let rows = stmt.query_map(params![&resolved_id], read_annotation_row)?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row?);
        }
        Ok(out)
    }

    /// Inserts or updates a structured PDF annotation on `paper_id`.
    ///
    /// When `sync_to_note == true` and this is a newly created annotation, atomically appends
    /// a clean Markdown blockquote with a clickable `paper://<cite_key>?p=<page>&annot=<id>`
    /// back-anchor into `<root_dir>/notes/<safe_citekey>.md`.
    pub fn upsert_annotation(
        &self,
        paper_id: &str,
        mut ann: Annotation,
        sync_to_note: bool,
    ) -> Result<Annotation, LibraryError> {
        let trimmed_id = paper_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }

        let (paper, is_new) = {
            let conn = self.lock_conn();
            let resolved_id = resolve_paper_id_for_note_or_annot(&conn, trimmed_id)?;
            let paper = load_paper_row_with_conn(&conn, &resolved_id)?
                .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?;

            ann.paper_id = paper.id.clone();
            ann.id = ann.id.trim().to_string();
            if ann.id.is_empty() {
                ann.id = next_scoped_id("ann");
            }
            if ann.page <= 0 {
                ann.page = 1;
            }
            if ann.kind.trim().is_empty() {
                ann.kind = "highlight".to_string();
            } else {
                ann.kind = ann.kind.trim().to_string();
            }
            if ann.color.trim().is_empty() {
                ann.color = "amber".to_string();
            } else {
                ann.color = ann.color.trim().to_string();
            }
            if ann.rect_json.trim().is_empty() {
                ann.rect_json = "{}".to_string();
            }

            let existing_created: Option<String> = conn
                .query_row(
                    "SELECT created_at FROM paper_annotations WHERE id = ?1 LIMIT 1",
                    params![&ann.id],
                    |row| row.get(0),
                )
                .optional()?;

            let now = now_iso();
            let is_new = existing_created.is_none();
            if let Some(prev_created) = existing_created {
                if !prev_created.trim().is_empty() {
                    ann.created_at = prev_created;
                }
            }
            if ann.created_at.trim().is_empty() {
                ann.created_at = now.clone();
            }
            ann.updated_at = now;

            conn.execute(
                "INSERT INTO paper_annotations
                    (id, paper_id, page, kind, color, rect_json, quote, translation, comment, area_image, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)
                 ON CONFLICT(id) DO UPDATE SET
                    paper_id = excluded.paper_id,
                    page = excluded.page,
                    kind = excluded.kind,
                    color = excluded.color,
                    rect_json = excluded.rect_json,
                    quote = excluded.quote,
                    translation = excluded.translation,
                    comment = excluded.comment,
                    area_image = excluded.area_image,
                    updated_at = excluded.updated_at",
                params![
                    &ann.id,
                    &ann.paper_id,
                    ann.page,
                    &ann.kind,
                    &ann.color,
                    &ann.rect_json,
                    &ann.quote,
                    &ann.translation,
                    &ann.comment,
                    &ann.area_image,
                    &ann.created_at,
                    &ann.updated_at
                ],
            )?;

            (paper, is_new)
        };

        if sync_to_note && is_new {
            self.append_annotation_to_note(&paper, &ann)?;
        }

        Ok(ann)
    }

    /// Deletes a single annotation by `(paper_id, annotation_id)`. Returns `true` if a row was removed.
    pub fn delete_annotation(
        &self,
        paper_id: &str,
        annotation_id: &str,
    ) -> Result<bool, LibraryError> {
        let trimmed_pid = paper_id.trim();
        let trimmed_aid = annotation_id.trim();
        if trimmed_pid.is_empty() || trimmed_aid.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id and annotation_id are required".to_string(),
            ));
        }
        let conn = self.lock_conn();
        let resolved_id = resolve_paper_id_for_note_or_annot(&conn, trimmed_pid)
            .unwrap_or_else(|_| trimmed_pid.to_string());
        let deleted = conn.execute(
            "DELETE FROM paper_annotations WHERE paper_id = ?1 AND id = ?2",
            params![&resolved_id, trimmed_aid],
        )?;
        Ok(deleted > 0)
    }

    // -----------------------------------------------------------------------
    // Human-Sovereign Pure Markdown Notes (`<root_dir>/notes/<safe_citekey>.md`)
    // -----------------------------------------------------------------------

    /// Loads the human-sovereign pure Markdown reading note for `paper_id`.
    /// Returns `exists = false` and empty `content` when the `.md` file has not been created yet.
    pub fn get_note(&self, paper_id: &str) -> Result<PaperNote, LibraryError> {
        let trimmed_id = paper_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }
        let paper = {
            let conn = self.lock_conn();
            let resolved_id = resolve_paper_id_for_note_or_annot(&conn, trimmed_id)?;
            load_paper_row_with_conn(&conn, &resolved_id)?
                .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?
        };

        let note_path = self.note_path_for_paper(&paper);
        let path_str = note_path.to_string_lossy().into_owned();
        if note_path.is_file() {
            let content = fs::read_to_string(&note_path)?;
            let updated_at = fs::metadata(&note_path)
                .ok()
                .and_then(|m| m.modified().ok())
                .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
                .map(|d| unix_secs_to_iso(d.as_secs() as i64))
                .unwrap_or_default();
            Ok(PaperNote {
                paper_id: paper.id,
                cite_key: paper.cite_key,
                path: path_str,
                content,
                exists: true,
                updated_at,
            })
        } else {
            Ok(PaperNote {
                paper_id: paper.id,
                cite_key: paper.cite_key,
                path: path_str,
                content: String::new(),
                exists: false,
                updated_at: String::new(),
            })
        }
    }

    /// Atomically saves the human-sovereign pure Markdown note for `paper_id` under
    /// `<root_dir>/notes/<safe_citekey>.md` via temp-file + fsync + rename.
    pub fn save_note(&self, paper_id: &str, content: &str) -> Result<PaperNote, LibraryError> {
        let trimmed_id = paper_id.trim();
        if trimmed_id.is_empty() {
            return Err(LibraryError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }
        let paper = {
            let conn = self.lock_conn();
            let resolved_id = resolve_paper_id_for_note_or_annot(&conn, trimmed_id)?;
            load_paper_row_with_conn(&conn, &resolved_id)?
                .ok_or_else(|| LibraryError::NotFound(format!("paper not found: {trimmed_id}")))?
        };

        let note_path = self.note_path_for_paper(&paper);
        atomic_write_bytes(&note_path, content.as_bytes())?;
        Ok(PaperNote {
            paper_id: paper.id,
            cite_key: paper.cite_key,
            path: note_path.to_string_lossy().into_owned(),
            content: content.to_string(),
            exists: true,
            updated_at: now_iso(),
        })
    }

    fn note_path_for_paper(&self, paper: &Paper) -> PathBuf {
        let stem = safe_note_stem(paper);
        self.root_dir.join("notes").join(format!("{stem}.md"))
    }

    fn append_annotation_to_note(
        &self,
        paper: &Paper,
        ann: &Annotation,
    ) -> Result<(), LibraryError> {
        let note_path = self.note_path_for_paper(paper);
        let existing = if note_path.is_file() {
            fs::read_to_string(&note_path)?
        } else if !paper.title.trim().is_empty() {
            format!("# {}\n", paper.title.trim())
        } else {
            String::new()
        };

        let block = format_annotation_markdown(paper, ann);
        let mut combined = existing;
        if !combined.is_empty() {
            if !combined.ends_with('\n') {
                combined.push('\n');
            }
            if !combined.ends_with("\n\n") {
                combined.push('\n');
            }
        }
        combined.push_str(&block);
        if !combined.ends_with('\n') {
            combined.push('\n');
        }
        atomic_write_bytes(&note_path, combined.as_bytes())
    }

    // -----------------------------------------------------------------------
    // Unified Zero-Syntax Search (`papers` + `paper_annotations` + `notes/*.md`)
    // -----------------------------------------------------------------------

    /// Searches papers (FTS5 + CJK fallback), structured PDF annotations (`quote`,
    /// `translation`, `comment`), and `<root_dir>/notes/*.md` files in a single call.
    pub fn search_library(
        &self,
        query: &str,
        limit: usize,
        evidence_limit: usize,
    ) -> Result<SearchBundle, LibraryError> {
        let trimmed = query.trim();
        if trimmed.is_empty() {
            return Ok(SearchBundle::default());
        }

        let eff_limit = if limit == 0 { 50 } else { limit };
        let eff_ev_limit = if evidence_limit == 0 {
            50
        } else {
            evidence_limit
        };

        // 1. Papers via existing FTS5 + CJK substring search
        let papers = self.list_papers(&ListOptions {
            query: trimmed.to_string(),
            limit: eff_limit,
            ..ListOptions::default()
        })?;

        let terms: Vec<String> = trimmed
            .split_whitespace()
            .map(|t| t.to_lowercase())
            .filter(|t| !t.is_empty())
            .collect();
        if terms.is_empty() {
            return Ok(SearchBundle {
                papers,
                evidence: Vec::new(),
            });
        }

        let mut evidence: Vec<EvidenceHit> = Vec::new();
        let mut paper_by_stem: HashMap<String, (String, String, String)> = HashMap::new();

        {
            let conn = self.lock_conn();

            // 2. Structured PDF annotations (`paper_annotations`)
            let mut where_parts: Vec<&str> = Vec::with_capacity(terms.len());
            let mut bind_values: Vec<SqlValue> = Vec::with_capacity(terms.len() * 3 + 1);
            for term in &terms {
                where_parts.push(
                    "(LOWER(COALESCE(a.quote, '')) LIKE LOWER(?) \
                      OR LOWER(COALESCE(a.translation, '')) LIKE LOWER(?) \
                      OR LOWER(COALESCE(a.comment, '')) LIKE LOWER(?))",
                );
                let pattern = format!("%{term}%");
                bind_values.push(SqlValue::Text(pattern.clone()));
                bind_values.push(SqlValue::Text(pattern.clone()));
                bind_values.push(SqlValue::Text(pattern));
            }
            bind_values.push(SqlValue::Integer(eff_ev_limit as i64));

            let sql = format!(
                "SELECT a.id, a.paper_id, COALESCE(a.page, 1),
                        COALESCE(a.quote, ''), COALESCE(a.translation, ''), COALESCE(a.comment, ''),
                        COALESCE(p.citation_key, ''), COALESCE(p.title, '')
                 FROM paper_annotations a
                 JOIN papers p ON p.zotero_key = a.paper_id
                 WHERE {}
                 ORDER BY COALESCE(a.updated_at, '') DESC, a.page ASC, a.id ASC
                 LIMIT ?",
                where_parts.join(" AND ")
            );

            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(params_from_iter(bind_values.iter()), |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, i32>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, String>(4)?,
                    row.get::<_, String>(5)?,
                    row.get::<_, String>(6)?,
                    row.get::<_, String>(7)?,
                ))
            })?;
            for row in rows {
                let (annot_id, paper_id, page, quote, translation, comment, cite_key, title) = row?;
                let snippet = choose_annotation_snippet(&quote, &translation, &comment, &terms);
                evidence.push(EvidenceHit {
                    paper_id,
                    cite_key,
                    title,
                    page,
                    annot_id,
                    kind: "annotation".to_string(),
                    snippet,
                    heading: String::new(),
                });
            }

            // Build stem -> (paper_id, cite_key, title) map for Markdown notes scan.
            if evidence.len() < eff_ev_limit {
                let mut map_stmt = conn.prepare(
                    "SELECT zotero_key, COALESCE(citation_key, ''), COALESCE(title, '') FROM papers",
                )?;
                let map_rows = map_stmt.query_map([], |row| {
                    Ok((
                        row.get::<_, String>(0)?,
                        row.get::<_, String>(1)?,
                        row.get::<_, String>(2)?,
                    ))
                })?;
                for row in map_rows {
                    let (pid, ck, title) = row?;
                    let stem = sanitize_note_stem(if ck.trim().is_empty() { &pid } else { &ck });
                    paper_by_stem.insert(
                        stem.to_lowercase(),
                        (pid.clone(), ck.clone(), title.clone()),
                    );
                    if !ck.trim().is_empty() {
                        paper_by_stem
                            .entry(ck.trim().to_lowercase())
                            .or_insert_with(|| (pid.clone(), ck.clone(), title.clone()));
                    }
                    paper_by_stem
                        .entry(pid.to_lowercase())
                        .or_insert_with(|| (pid, ck, title));
                }
            }
        }

        // 3. Human-sovereign Markdown notes (`<root_dir>/notes/*.md`)
        let notes_dir = self.root_dir.join("notes");
        if evidence.len() < eff_ev_limit && notes_dir.is_dir() {
            let mut note_files: Vec<PathBuf> = fs::read_dir(&notes_dir)?
                .filter_map(Result::ok)
                .map(|e| e.path())
                .filter(|p| {
                    p.is_file()
                        && p.extension()
                            .and_then(|e| e.to_str())
                            .is_some_and(|e| e.eq_ignore_ascii_case("md"))
                        && !p
                            .file_name()
                            .and_then(|n| n.to_str())
                            .is_some_and(|n| n.starts_with('.'))
                })
                .collect();
            note_files.sort();

            for path in note_files {
                if evidence.len() >= eff_ev_limit {
                    break;
                }
                let Ok(content) = fs::read_to_string(&path) else {
                    continue;
                };
                let stem = path
                    .file_stem()
                    .and_then(|s| s.to_str())
                    .unwrap_or_default()
                    .to_string();
                let (paper_id, cite_key, title) = paper_by_stem
                    .get(&stem.to_lowercase())
                    .cloned()
                    .unwrap_or_else(|| (String::new(), stem.clone(), stem.clone()));

                scan_markdown_note_for_hits(
                    &content,
                    &terms,
                    &paper_id,
                    &cite_key,
                    &title,
                    eff_ev_limit,
                    &mut evidence,
                );
            }
        }

        Ok(SearchBundle { papers, evidence })
    }
}

// ---------------------------------------------------------------------------
// Workspace Initialization & Schema v7 / v8 -> v9 Migration
// ---------------------------------------------------------------------------

fn ensure_workspace_layout(root_dir: &Path) -> Result<PathBuf, LibraryError> {
    let cfg_path = root_dir.join("paperforge.json");
    let mut system_dir = ".paperforge".to_string();

    if cfg_path.is_file() {
        if let Ok(raw) = fs::read(&cfg_path) {
            if let Ok(parsed) = serde_json::from_slice::<serde_json::Value>(&raw) {
                if let Some(sd) = parsed
                    .get("vault_config")
                    .and_then(|v| v.get("system_dir"))
                    .and_then(|v| v.as_str())
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                {
                    system_dir = sd.to_string();
                }
            }
        }
    } else {
        let cfg = serde_json::json!({
            "schema_version": 2,
            "workspace_mode": "standalone",
            "vault_config": {
                "system_dir": ".paperforge"
            }
        });
        let mut bytes = serde_json::to_vec_pretty(&cfg)?;
        bytes.push(b'\n');
        atomic_write_bytes(&cfg_path, &bytes)?;
    }

    let engine_dir = {
        let p = Path::new(&system_dir);
        if p.file_name().and_then(|n| n.to_str()) == Some(".paperforge") {
            root_dir.join(p)
        } else {
            root_dir.join(p).join("PaperForge")
        }
    };

    fs::create_dir_all(engine_dir.join("indexes"))?;
    fs::create_dir_all(engine_dir.join("ocr"))?;
    fs::create_dir_all(engine_dir.join("config"))?;
    Ok(engine_dir)
}

fn table_columns(conn: &Connection, table: &str) -> Result<HashSet<String>, LibraryError> {
    let mut stmt = conn.prepare(&format!("PRAGMA table_info({table})"))?;
    let rows = stmt.query_map([], |row| row.get::<_, String>(1))?;
    let mut cols = HashSet::new();
    for row in rows {
        cols.insert(row?.to_ascii_lowercase());
    }
    Ok(cols)
}

fn init_and_migrate_schema(conn: &Connection) -> Result<(), LibraryError> {
    conn.execute_batch(SCHEMA_V9_DDL)?;

    // 1. Migrate legacy v7/v8 `papers` table by adding any missing v9 columns BEFORE creating indexes.
    let existing_paper_cols = table_columns(conn, "papers")?;
    for (col_name, col_def) in PAPERS_MIGRATION_COLUMNS {
        if !existing_paper_cols.contains(*col_name) {
            conn.execute_batch(&format!(
                "ALTER TABLE papers ADD COLUMN {col_name} {col_def};"
            ))?;
        }
    }

    // 2. Migrate legacy v7 `paper_aliases` table (`created_at` column).
    let existing_alias_cols = table_columns(conn, "paper_aliases")?;
    if !existing_alias_cols.contains("created_at") {
        conn.execute_batch(
            "ALTER TABLE paper_aliases ADD COLUMN created_at TEXT NOT NULL DEFAULT '';",
        )?;
    }

    // 3. Migrate legacy v8 `org_folders` table (`source`, `external_key` columns).
    let existing_folder_cols = table_columns(conn, "org_folders")?;
    for (col_name, col_def) in [
        ("source", "TEXT NOT NULL DEFAULT 'local'"),
        ("external_key", "TEXT NOT NULL DEFAULT ''"),
    ] {
        if !existing_folder_cols.contains(col_name) {
            conn.execute_batch(&format!(
                "ALTER TABLE org_folders ADD COLUMN {col_name} {col_def};"
            ))?;
        }
    }

    // 4. Post-migration indexes.
    conn.execute_batch(POST_MIGRATE_INDEXES_DDL)?;

    // 5. Create or upgrade `journal_metrics`.
    migrate_journal_metrics_table(conn)?;

    // 6. Create or upgrade `paper_fts` and backfill legacy rows.
    migrate_and_backfill_fts(conn)?;

    // 7. Stamp schema version in `vault_kv`.
    let version_json = serde_json::json!({ "version": LIBRARY_SCHEMA_VERSION }).to_string();
    conn.execute(
        "INSERT INTO vault_kv (key, value_json, updated_at)
         VALUES ('library_schema_version', ?1, ?2)
         ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at",
        params![version_json, now_iso()],
    )?;

    Ok(())
}

fn migrate_journal_metrics_table(conn: &Connection) -> Result<(), LibraryError> {
    let cols = table_columns(conn, "journal_metrics")?;
    if cols.is_empty() {
        conn.execute_batch(JOURNAL_METRICS_V8_DDL)?;
        return Ok(());
    }

    if !cols.contains("norm_name") && cols.contains("journal_key") {
        // Legacy v7 `journal_metrics` table: preserve cached rows into v8 schema.
        conn.execute_batch("ALTER TABLE journal_metrics RENAME TO journal_metrics_v7_legacy;")?;
        conn.execute_batch(JOURNAL_METRICS_V8_DDL)?;
        let fetched = now_iso();
        let expires = iso_after_days(90);
        let _ = conn.execute(
            "INSERT OR IGNORE INTO journal_metrics
                (norm_name, journal, issn, impact_factor, partition, source, is_miss, fetched_at, expires_at)
             SELECT
                LOWER(TRIM(journal_key)),
                COALESCE(journal_name, ''),
                COALESCE(issn, ''),
                CAST(COALESCE(NULLIF(TRIM(CAST(impact_factor AS TEXT)), ''), '0') AS REAL),
                COALESCE(journal_partition, ''),
                COALESCE(impact_factor_source, ''),
                0,
                ?1,
                ?2
             FROM journal_metrics_v7_legacy
             WHERE TRIM(COALESCE(journal_key, '')) <> ''",
            params![&fetched, &expires],
        );
        conn.execute_batch("DROP TABLE IF EXISTS journal_metrics_v7_legacy;")?;
        return Ok(());
    }

    for (col_name, col_def) in [
        ("journal", "TEXT NOT NULL DEFAULT ''"),
        ("issn", "TEXT NOT NULL DEFAULT ''"),
        ("impact_factor", "REAL NOT NULL DEFAULT 0"),
        ("partition", "TEXT NOT NULL DEFAULT ''"),
        ("source", "TEXT NOT NULL DEFAULT ''"),
        ("is_miss", "INTEGER NOT NULL DEFAULT 0"),
        ("fetched_at", "TEXT NOT NULL DEFAULT ''"),
        ("expires_at", "TEXT NOT NULL DEFAULT ''"),
    ] {
        if !cols.contains(col_name) {
            conn.execute_batch(&format!(
                "ALTER TABLE journal_metrics ADD COLUMN {col_name} {col_def};"
            ))?;
        }
    }
    conn.execute_batch(
        "CREATE INDEX IF NOT EXISTS idx_journal_metrics_issn ON journal_metrics(issn);",
    )?;
    Ok(())
}

fn migrate_and_backfill_fts(conn: &Connection) -> Result<(), LibraryError> {
    let fts_cols = table_columns(conn, "paper_fts")?;
    let expected = [
        "paper_id", "cite_key", "title", "authors", "journal", "abstract", "tags", "doi",
    ];
    let schema_matches = !fts_cols.is_empty() && expected.iter().all(|col| fts_cols.contains(*col));

    if !schema_matches {
        conn.execute_batch("DROP TABLE IF EXISTS paper_fts;")?;
        conn.execute_batch(PAPER_FTS_V8_DDL)?;
    }

    // Backfill any papers not yet indexed in `paper_fts` (including migrated v7 rows).
    let missing_ids: Vec<String> = {
        let mut stmt = conn.prepare(
            "SELECT p.zotero_key FROM papers p
             WHERE NOT EXISTS (SELECT 1 FROM paper_fts f WHERE f.paper_id = p.zotero_key)",
        )?;
        let rows = stmt.query_map([], |row| row.get::<_, String>(0))?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row?);
        }
        out
    };

    for pid in missing_ids {
        if let Some(paper) = load_paper_row_with_conn(conn, &pid)? {
            sync_paper_fts_with_conn(conn, &paper)?;
        }
    }

    Ok(())
}

// ---------------------------------------------------------------------------
// Internal DB Helpers (shared with dedup.rs)
// ---------------------------------------------------------------------------

fn load_folder_by_id_with_conn(conn: &Connection, folder_id: &str) -> Result<Folder, LibraryError> {
    conn.query_row(
        "SELECT f.id, COALESCE(f.parent_id, ''), f.name, COALESCE(f.color, ''), COALESCE(f.sort_order, 0),
                COALESCE(NULLIF(TRIM(f.source), ''), 'local'), COALESCE(f.external_key, ''),
                (SELECT COUNT(*) FROM org_memberships m JOIN papers p ON p.zotero_key = m.paper_key WHERE m.folder_id = f.id)
         FROM org_folders f WHERE f.id = ?1",
        params![folder_id],
        |row| {
            Ok(Folder {
                id: row.get(0)?,
                parent_id: row.get(1)?,
                name: row.get(2)?,
                color: row.get(3)?,
                sort_order: row.get(4)?,
                source: row.get(5)?,
                external_key: row.get(6)?,
                count: row.get::<_, i64>(7)?.max(0) as usize,
            })
        },
    )
    .optional()?
    .ok_or_else(|| LibraryError::NotFound(format!("folder not found: {folder_id}")))
}

fn resolve_paper_id_for_note_or_annot(
    conn: &Connection,
    id_or_key: &str,
) -> Result<String, LibraryError> {
    if paper_exists_with_conn(conn, id_or_key)? {
        return Ok(id_or_key.to_string());
    }
    if let Some(pid) = conn
        .query_row(
            "SELECT zotero_key FROM papers WHERE LOWER(citation_key) = LOWER(?1) LIMIT 1",
            params![id_or_key],
            |row| row.get::<_, String>(0),
        )
        .optional()?
    {
        return Ok(pid);
    }
    Err(LibraryError::NotFound(format!(
        "paper not found: {id_or_key}"
    )))
}

fn read_annotation_row(row: &Row<'_>) -> rusqlite::Result<Annotation> {
    Ok(Annotation {
        id: row.get(0)?,
        paper_id: row.get(1)?,
        page: row.get(2)?,
        kind: row.get(3)?,
        color: row.get(4)?,
        rect_json: row.get(5)?,
        quote: row.get(6)?,
        translation: row.get(7)?,
        comment: row.get(8)?,
        area_image: row.get(9)?,
        created_at: row.get(10)?,
        updated_at: row.get(11)?,
    })
}

fn safe_note_stem(paper: &Paper) -> String {
    let raw = if !paper.cite_key.trim().is_empty() {
        paper.cite_key.trim()
    } else {
        paper.id.trim()
    };
    sanitize_note_stem(raw)
}

fn sanitize_note_stem(raw: &str) -> String {
    const WINDOWS_RESERVED: &[&str] = &[
        "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8",
        "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
    ];
    let mut out = String::with_capacity(raw.len());
    for ch in raw.trim().chars() {
        let forbidden =
            matches!(ch, '/' | '\\' | ':' | '*' | '?' | '"' | '<' | '>' | '|') || ch.is_control();
        if forbidden {
            out.push('_');
        } else {
            out.push(ch);
        }
    }
    while out.contains("..") {
        out = out.replace("..", "_");
    }
    let cleaned = out.trim_matches(['.', ' ', '\t']).to_string();
    let stem = if cleaned.is_empty() {
        "note".to_string()
    } else {
        cleaned
    };
    let upper = stem.to_ascii_uppercase();
    if WINDOWS_RESERVED.contains(&upper.as_str()) {
        format!("_{stem}")
    } else {
        stem
    }
}

fn format_annotation_markdown(paper: &Paper, ann: &Annotation) -> String {
    let cite_key = if !paper.cite_key.trim().is_empty() {
        paper.cite_key.trim()
    } else {
        paper.id.trim()
    };
    let page = ann.page.max(1);
    let anchor = format!("— [p.{page}](paper://{cite_key}?p={page}&annot={})", ann.id);

    let mut lines: Vec<String> = Vec::new();
    let quote = ann.quote.trim();
    if !quote.is_empty() {
        for q_line in quote.lines() {
            let trimmed = q_line.trim();
            if !trimmed.is_empty() {
                lines.push(format!("> {trimmed}"));
            }
        }
    } else if !ann.area_image.trim().is_empty() {
        lines.push(format!("> ![]({})", ann.area_image.trim()));
    }

    let translation = ann.translation.trim();
    if !translation.is_empty() {
        let mut trans_lines = translation.lines().map(str::trim).filter(|l| !l.is_empty());
        if let Some(first) = trans_lines.next() {
            lines.push(format!("> 译：{first}"));
            for rest in trans_lines {
                lines.push(format!("> {rest}"));
            }
        }
    }

    if !lines.is_empty() {
        lines.push(format!("> {anchor}"));
    } else {
        lines.push(anchor);
    }

    let comment = ann.comment.trim();
    if !comment.is_empty() {
        let collapsed = comment
            .lines()
            .map(str::trim)
            .filter(|l| !l.is_empty())
            .collect::<Vec<_>>()
            .join(" ");
        if !collapsed.is_empty() {
            lines.push(format!("- 批注：{collapsed}"));
        }
    }

    lines.join("\n")
}

fn truncate_snippet(text: &str, max_chars: usize) -> String {
    let collapsed = text.split_whitespace().collect::<Vec<_>>().join(" ");
    let chars: Vec<char> = collapsed.chars().collect();
    if chars.len() <= max_chars {
        collapsed
    } else {
        let head: String = chars[..max_chars.saturating_sub(1)].iter().collect();
        format!("{head}…")
    }
}

fn choose_annotation_snippet(
    quote: &str,
    translation: &str,
    comment: &str,
    terms: &[String],
) -> String {
    for candidate in [quote, translation, comment] {
        let trimmed = candidate.trim();
        if trimmed.is_empty() {
            continue;
        }
        let lower = trimmed.to_lowercase();
        if terms.iter().any(|t| lower.contains(t)) {
            return truncate_snippet(trimmed, 240);
        }
    }
    let fallback = [quote, translation, comment]
        .into_iter()
        .map(str::trim)
        .find(|s| !s.is_empty())
        .unwrap_or_default();
    truncate_snippet(fallback, 240)
}

fn extract_page_and_annot_from_line(line: &str) -> (i32, String) {
    // 1. Parse `paper://<key>?p=<page>&annot=<id>`
    if let Some(idx) = line.find("paper://") {
        let tail = &line[idx + "paper://".len()..];
        let uri_end = tail
            .find(|c: char| c.is_whitespace() || matches!(c, ')' | ']' | '>' | '"' | '\''))
            .unwrap_or(tail.len());
        let uri = &tail[..uri_end];
        if let Some(q_idx) = uri.find('?') {
            let query = &uri[q_idx + 1..];
            let mut page = 0i32;
            let mut annot = String::new();
            for pair in query.split('&') {
                if let Some((k, v)) = pair.split_once('=') {
                    if k == "p" || k == "page" {
                        if let Ok(n) = v.parse::<i32>() {
                            if n > 0 {
                                page = n;
                            }
                        }
                    } else if k == "annot" || k == "annotation" {
                        annot = v.trim().to_string();
                    }
                }
            }
            if page > 0 || !annot.is_empty() {
                return (page, annot);
            }
        }
    }

    // 2. Parse `[p.12]` / `p.12` / `P.12` / `第12页`
    let chars: Vec<char> = line.chars().collect();
    for i in 0..chars.len() {
        if (chars[i] == 'p' || chars[i] == 'P')
            && i + 1 < chars.len()
            && chars[i + 1] == '.'
            && (i == 0 || !chars[i - 1].is_alphanumeric())
        {
            let mut j = i + 2;
            while j < chars.len() && chars[j] == ' ' {
                j += 1;
            }
            let start = j;
            while j < chars.len() && chars[j].is_ascii_digit() {
                j += 1;
            }
            if j > start {
                let digits: String = chars[start..j].iter().collect();
                if let Ok(n) = digits.parse::<i32>() {
                    if n > 0 {
                        return (n, String::new());
                    }
                }
            }
        }
        if chars[i] == '第' && i + 1 < chars.len() {
            let mut j = i + 1;
            while j < chars.len() && chars[j] == ' ' {
                j += 1;
            }
            let start = j;
            while j < chars.len() && chars[j].is_ascii_digit() {
                j += 1;
            }
            if j > start && j < chars.len() && chars[j] == '页' {
                let digits: String = chars[start..j].iter().collect();
                if let Ok(n) = digits.parse::<i32>() {
                    if n > 0 {
                        return (n, String::new());
                    }
                }
            }
        }
    }

    (0, String::new())
}

fn scan_markdown_note_for_hits(
    content: &str,
    terms: &[String],
    paper_id: &str,
    cite_key: &str,
    title: &str,
    evidence_limit: usize,
    out: &mut Vec<EvidenceHit>,
) {
    let lines: Vec<&str> = content.lines().collect();
    let mut current_heading = String::new();

    for (idx, raw_line) in lines.iter().enumerate() {
        if out.len() >= evidence_limit {
            break;
        }
        let trimmed = raw_line.trim();
        if trimmed.is_empty() {
            continue;
        }
        if let Some(rest) = trimmed.strip_prefix('#') {
            let heading_text = rest.trim_start_matches('#').trim();
            if !heading_text.is_empty() {
                current_heading = heading_text.to_string();
            }
        }
        let lower = trimmed.to_lowercase();
        if !terms.iter().all(|t| lower.contains(t)) {
            continue;
        }

        let (mut page, mut annot_id) = extract_page_and_annot_from_line(trimmed);
        if page == 0 && annot_id.is_empty() {
            // Check immediately following/preceding lines in the same block for an anchor.
            for offset in [1isize, 2, -1] {
                let neighbor_idx = idx as isize + offset;
                if neighbor_idx < 0 || neighbor_idx >= lines.len() as isize {
                    continue;
                }
                let neighbor = lines[neighbor_idx as usize].trim();
                if neighbor.is_empty() || neighbor.starts_with('#') {
                    continue;
                }
                let (p, a) = extract_page_and_annot_from_line(neighbor);
                if p > 0 || !a.is_empty() {
                    page = p;
                    annot_id = a;
                    break;
                }
            }
        }

        out.push(EvidenceHit {
            paper_id: paper_id.to_string(),
            cite_key: cite_key.to_string(),
            title: title.to_string(),
            page,
            annot_id,
            kind: "note".to_string(),
            snippet: truncate_snippet(trimmed, 240),
            heading: current_heading.clone(),
        });
    }
}

pub(crate) fn paper_exists_with_conn(conn: &Connection, id: &str) -> Result<bool, LibraryError> {
    let exists = conn
        .query_row(
            "SELECT 1 FROM papers WHERE zotero_key = ?1",
            params![id],
            |_| Ok(true),
        )
        .optional()?
        .unwrap_or(false);
    Ok(exists)
}

pub(crate) fn collect_existing_cite_keys(
    conn: &Connection,
    exclude_paper_id: &str,
) -> Result<HashSet<String>, LibraryError> {
    let mut keys = HashSet::new();
    {
        let mut stmt = conn.prepare(
            "SELECT citation_key FROM papers WHERE citation_key <> '' AND zotero_key <> ?1",
        )?;
        let rows = stmt.query_map(params![exclude_paper_id], |row| row.get::<_, String>(0))?;
        for row in rows {
            keys.insert(row?);
        }
    }
    {
        let mut stmt = conn.prepare(
            "SELECT alias FROM paper_aliases
             WHERE alias <> '' AND paper_id <> ?1
               AND alias_type IN ('cite_key', 'merged_cite_key')",
        )?;
        let rows = stmt.query_map(params![exclude_paper_id], |row| row.get::<_, String>(0))?;
        for row in rows {
            keys.insert(row?);
        }
    }
    Ok(keys)
}

pub(crate) fn upsert_paper_row_with_conn(conn: &Connection, p: &Paper) -> Result<(), LibraryError> {
    let creators_json = serde_json::to_string(&p.creators)?;
    let authors_json = serde_json::to_string(&p.authors_list())?;
    let tags_json = serde_json::to_string(&p.tags)?;
    let collections_json = serde_json::to_string(&p.collections)?;
    let extra_json = serde_json::to_string(&p.extra)?;

    conn.execute(
        "INSERT INTO papers (
            zotero_key, citation_key, cite_key_pinned, item_type, language, title,
            creators_json, first_author, authors_json, year, published_date,
            journal, journal_abbrev, volume, issue, pages, issn, isbn, publisher,
            doi, pmid, pmcid, arxiv_id, cstr, url, abstract, domain,
            tags_json, collections_json, extra_json,
            impact_factor, impact_factor_source, journal_partition, citation_count,
            has_pdf, pdf_path, pdf_sha256, ocr_status, deep_reading_status,
            source_kind, source_external_id, created_at, updated_at, unread, starred
        ) VALUES (
            ?1, ?2, ?3, ?4, ?5, ?6,
            ?7, ?8, ?9, ?10, ?11,
            ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19,
            ?20, ?21, ?22, ?23, ?24, ?25, ?26, ?27,
            ?28, ?29, ?30,
            ?31, ?32, ?33, ?34,
            ?35, ?36, ?37, ?38, ?39,
            ?40, ?41, ?42, ?43, ?44, ?45
        )
        ON CONFLICT(zotero_key) DO UPDATE SET
            citation_key = excluded.citation_key,
            cite_key_pinned = excluded.cite_key_pinned,
            item_type = excluded.item_type,
            language = excluded.language,
            title = excluded.title,
            creators_json = excluded.creators_json,
            first_author = excluded.first_author,
            authors_json = excluded.authors_json,
            year = excluded.year,
            published_date = excluded.published_date,
            journal = excluded.journal,
            journal_abbrev = excluded.journal_abbrev,
            volume = excluded.volume,
            issue = excluded.issue,
            pages = excluded.pages,
            issn = excluded.issn,
            isbn = excluded.isbn,
            publisher = excluded.publisher,
            doi = excluded.doi,
            pmid = excluded.pmid,
            pmcid = excluded.pmcid,
            arxiv_id = excluded.arxiv_id,
            cstr = excluded.cstr,
            url = excluded.url,
            abstract = excluded.abstract,
            domain = excluded.domain,
            tags_json = excluded.tags_json,
            collections_json = excluded.collections_json,
            extra_json = excluded.extra_json,
            impact_factor = excluded.impact_factor,
            impact_factor_source = excluded.impact_factor_source,
            journal_partition = excluded.journal_partition,
            citation_count = excluded.citation_count,
            has_pdf = excluded.has_pdf,
            pdf_path = excluded.pdf_path,
            pdf_sha256 = excluded.pdf_sha256,
            ocr_status = excluded.ocr_status,
            deep_reading_status = excluded.deep_reading_status,
            source_kind = excluded.source_kind,
            source_external_id = excluded.source_external_id,
            created_at = CASE WHEN papers.created_at <> '' THEN papers.created_at ELSE excluded.created_at END,
            updated_at = excluded.updated_at,
            unread = excluded.unread,
            starred = excluded.starred",
        params![
            &p.id,
            &p.cite_key,
            i64::from(p.cite_key_pinned),
            p.item_type.as_str(),
            &p.language,
            &p.title,
            &creators_json,
            &p.first_author,
            &authors_json,
            p.year,
            &p.published_date,
            &p.journal,
            &p.journal_abbrev,
            &p.volume,
            &p.issue,
            &p.pages,
            &p.issn,
            &p.isbn,
            &p.publisher,
            &p.doi,
            &p.pmid,
            &p.pmcid,
            &p.arxiv_id,
            &p.cstr,
            &p.url,
            &p.abstract_text,
            &p.domain,
            &tags_json,
            &collections_json,
            &extra_json,
            p.impact_factor,
            &p.impact_factor_source,
            &p.journal_partition,
            p.citation_count,
            i64::from(p.has_pdf),
            &p.pdf_path,
            &p.pdf_sha256,
            &p.ocr_status,
            &p.deep_reading_status,
            &p.source_kind,
            &p.source_external_id,
            &p.created_at,
            &p.updated_at,
            i64::from(p.unread),
            i64::from(p.starred)
        ],
    )?;
    Ok(())
}

pub(crate) fn sync_paper_fts_with_conn(conn: &Connection, p: &Paper) -> Result<(), LibraryError> {
    conn.execute("DELETE FROM paper_fts WHERE paper_id = ?1", params![&p.id])?;
    let authors_text = p.authors_list().join(" ");
    let tags_text = p.tags.join(" ");
    conn.execute(
        "INSERT INTO paper_fts (paper_id, cite_key, title, authors, journal, abstract, tags, doi)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
        params![
            &p.id,
            &p.cite_key,
            &p.title,
            &authors_text,
            &p.journal,
            &p.abstract_text,
            &tags_text,
            &p.doi
        ],
    )?;
    Ok(())
}

pub(crate) fn record_alias_with_conn(
    conn: &Connection,
    paper_id: &str,
    alias: &str,
    alias_type: &str,
) -> Result<(), LibraryError> {
    let trimmed = alias.trim();
    if trimmed.is_empty() {
        return Ok(());
    }
    let norm = match alias_type {
        "doi" | "merged_doi" => normalize_doi(trimmed).to_ascii_lowercase(),
        "arxiv" | "merged_arxiv" => strip_arxiv_version(trimmed).to_ascii_lowercase(),
        _ => trimmed.to_ascii_lowercase(),
    };
    if norm.is_empty() {
        return Ok(());
    }
    let exists: bool = conn
        .query_row(
            "SELECT 1 FROM paper_aliases WHERE paper_id = ?1 AND alias_norm = ?2 AND alias_type = ?3 LIMIT 1",
            params![paper_id, &norm, alias_type],
            |_| Ok(true),
        )
        .optional()?
        .unwrap_or(false);
    if !exists {
        conn.execute(
            "INSERT INTO paper_aliases (paper_id, alias, alias_norm, alias_type, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5)",
            params![paper_id, trimmed, &norm, alias_type, now_iso()],
        )?;
    }
    Ok(())
}

pub(crate) fn sync_paper_standard_aliases(
    conn: &Connection,
    p: &Paper,
) -> Result<(), LibraryError> {
    record_alias_with_conn(conn, &p.id, &p.id, "id")?;
    record_alias_with_conn(conn, &p.id, &p.cite_key, "cite_key")?;
    record_alias_with_conn(conn, &p.id, &p.doi, "doi")?;
    record_alias_with_conn(conn, &p.id, &p.pmid, "pmid")?;
    record_alias_with_conn(conn, &p.id, &p.arxiv_id, "arxiv")?;
    record_alias_with_conn(conn, &p.id, &p.cstr, "cstr")?;
    record_alias_with_conn(conn, &p.id, &p.pdf_sha256, "sha256")?;
    for extra_alias in &p.aliases {
        record_alias_with_conn(conn, &p.id, extra_alias, "alias")?;
    }
    Ok(())
}

pub(crate) fn upsert_attachment_with_conn(
    conn: &Connection,
    att: &Attachment,
) -> Result<(), LibraryError> {
    conn.execute(
        "INSERT INTO paper_attachments (id, paper_id, role, rel_path, abs_path, mime, bytes, sha256, label, created_at)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)
         ON CONFLICT(id) DO UPDATE SET
            paper_id = excluded.paper_id,
            role = excluded.role,
            rel_path = excluded.rel_path,
            abs_path = excluded.abs_path,
            mime = excluded.mime,
            bytes = excluded.bytes,
            sha256 = excluded.sha256,
            label = excluded.label",
        params![
            &att.id,
            &att.paper_id,
            &att.role,
            &att.rel_path,
            &att.abs_path,
            &att.mime,
            att.bytes as i64,
            &att.sha256,
            &att.label,
            &att.created_at
        ],
    )?;
    Ok(())
}

fn read_paper_row(row: &Row<'_>) -> rusqlite::Result<Paper> {
    let creators_raw: String = row.get(6)?;
    let first_author: String = row.get(7)?;
    let authors_raw: String = row.get(8)?;
    let mut creators: Vec<Creator> = serde_json::from_str(&creators_raw).unwrap_or_default();
    if creators.is_empty() {
        let flat_authors: Vec<String> = serde_json::from_str(&authors_raw).unwrap_or_default();
        for author in flat_authors {
            let parsed = Creator::parse_creator_string(&author);
            if !parsed.display_name().is_empty() {
                creators.push(parsed);
            }
        }
    }
    if creators.is_empty() && !first_author.trim().is_empty() {
        let parsed = Creator::parse_creator_string(&first_author);
        if !parsed.display_name().is_empty() {
            creators.push(parsed);
        }
    }

    let title: String = row.get(5)?;
    let journal: String = row.get(11)?;
    let mut language: String = row.get(4)?;
    if language.trim().is_empty() {
        language = detect_language(&title, &journal, &creators);
    }

    let tags: Vec<String> = serde_json::from_str(&row.get::<_, String>(27)?).unwrap_or_default();
    let collections: Vec<String> =
        serde_json::from_str(&row.get::<_, String>(28)?).unwrap_or_default();
    let extra: HashMap<String, String> =
        serde_json::from_str(&row.get::<_, String>(29)?).unwrap_or_default();
    let item_type_raw: String = row.get(3)?;
    let pdf_path: String = row.get(35)?;
    let has_pdf = row.get::<_, i64>(34)? != 0 || !pdf_path.trim().is_empty();

    Ok(Paper {
        id: row.get(0)?,
        cite_key: row.get(1)?,
        cite_key_pinned: row.get::<_, i64>(2)? != 0,
        item_type: ItemType::from_str_lossy(&item_type_raw),
        language,
        title,
        creators,
        first_author,
        year: row.get(9)?,
        published_date: row.get(10)?,
        journal,
        journal_abbrev: row.get(12)?,
        volume: row.get(13)?,
        issue: row.get(14)?,
        pages: row.get(15)?,
        issn: row.get(16)?,
        isbn: row.get(17)?,
        publisher: row.get(18)?,
        doi: row.get(19)?,
        pmid: row.get(20)?,
        pmcid: row.get(21)?,
        arxiv_id: row.get(22)?,
        cstr: row.get(23)?,
        url: row.get(24)?,
        abstract_text: row.get(25)?,
        domain: row.get(26)?,
        tags,
        collections,
        extra,
        impact_factor: row.get(30)?,
        impact_factor_source: row.get(31)?,
        journal_partition: row.get(32)?,
        citation_count: row.get(33)?,
        has_pdf,
        pdf_path,
        pdf_sha256: row.get(36)?,
        ocr_status: row.get(37)?,
        deep_reading_status: row.get(38)?,
        source_kind: row.get(39)?,
        source_external_id: row.get(40)?,
        created_at: row.get(41)?,
        updated_at: row.get(42)?,
        unread: row.get::<_, i64>(43)? != 0,
        starred: row.get::<_, i64>(44)? != 0,
        attachments: Vec::new(),
        folder_ids: Vec::new(),
        aliases: Vec::new(),
        annotation_count: 0,
    })
}

fn load_paper_row_with_conn(conn: &Connection, id: &str) -> Result<Option<Paper>, LibraryError> {
    let sql = format!("SELECT {PAPER_SELECT_COLS} FROM papers p WHERE p.zotero_key = ?1 LIMIT 1");
    let row = conn
        .query_row(&sql, params![id], read_paper_row)
        .optional()?;
    Ok(row)
}

pub(crate) fn get_paper_with_conn(
    conn: &Connection,
    id: &str,
) -> Result<Option<Paper>, LibraryError> {
    let Some(mut paper) = load_paper_row_with_conn(conn, id)? else {
        return Ok(None);
    };
    let mut slice = [paper];
    hydrate_papers_with_conn(conn, &mut slice)?;
    paper = slice.into_iter().next().unwrap();
    Ok(Some(paper))
}

pub(crate) fn load_all_papers_with_conn(conn: &Connection) -> Result<Vec<Paper>, LibraryError> {
    let sql = format!("SELECT {PAPER_SELECT_COLS} FROM papers p ORDER BY p.zotero_key ASC");
    let mut stmt = conn.prepare(&sql)?;
    let rows = stmt.query_map([], read_paper_row)?;
    let mut papers = Vec::new();
    for row in rows {
        papers.push(row?);
    }
    drop(stmt);
    hydrate_papers_with_conn(conn, &mut papers)?;
    Ok(papers)
}

fn hydrate_papers_with_conn(conn: &Connection, papers: &mut [Paper]) -> Result<(), LibraryError> {
    if papers.is_empty() {
        return Ok(());
    }

    let id_set: HashSet<&str> = papers.iter().map(|p| p.id.as_str()).collect();
    let mut attachments_by_paper: HashMap<String, Vec<Attachment>> = HashMap::new();
    let mut folders_by_paper: HashMap<String, Vec<String>> = HashMap::new();
    let mut aliases_by_paper: HashMap<String, Vec<String>> = HashMap::new();
    let mut annotation_counts_by_paper: HashMap<String, usize> = HashMap::new();

    // Hydrate relations in chunks to stay well under SQLite's bind parameter limit.
    for chunk in papers.chunks(400) {
        let placeholders = vec!["?"; chunk.len()].join(",");
        let chunk_params: Vec<SqlValue> =
            chunk.iter().map(|p| SqlValue::Text(p.id.clone())).collect();

        {
            let sql = format!(
                "SELECT id, paper_id, role, rel_path, abs_path, mime, bytes, sha256, label, created_at
                 FROM paper_attachments
                 WHERE paper_id IN ({placeholders})
                 ORDER BY CASE WHEN role = 'main_pdf' THEN 0 ELSE 1 END, created_at ASC, id ASC"
            );
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(params_from_iter(chunk_params.iter()), |row| {
                Ok(Attachment {
                    id: row.get(0)?,
                    paper_id: row.get(1)?,
                    role: row.get(2)?,
                    rel_path: row.get(3)?,
                    abs_path: row.get(4)?,
                    mime: row.get(5)?,
                    bytes: row.get::<_, i64>(6)?.max(0) as u64,
                    sha256: row.get(7)?,
                    label: row.get(8)?,
                    created_at: row.get(9)?,
                })
            })?;
            for row in rows {
                let att = row?;
                if id_set.contains(att.paper_id.as_str()) {
                    attachments_by_paper
                        .entry(att.paper_id.clone())
                        .or_default()
                        .push(att);
                }
            }
        }

        {
            let sql = format!(
                "SELECT paper_key, folder_id
                 FROM org_memberships
                 WHERE paper_key IN ({placeholders})
                 ORDER BY folder_id ASC"
            );
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(params_from_iter(chunk_params.iter()), |row| {
                Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))
            })?;
            for row in rows {
                let (pid, fid) = row?;
                folders_by_paper.entry(pid).or_default().push(fid);
            }
        }

        {
            let sql = format!(
                "SELECT paper_id, alias
                 FROM paper_aliases
                 WHERE paper_id IN ({placeholders})
                 ORDER BY id ASC"
            );
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(params_from_iter(chunk_params.iter()), |row| {
                Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))
            })?;
            for row in rows {
                let (pid, alias) = row?;
                let list = aliases_by_paper.entry(pid).or_default();
                if !list
                    .iter()
                    .any(|existing| existing.eq_ignore_ascii_case(&alias))
                {
                    list.push(alias);
                }
            }
        }

        {
            let sql = format!(
                "SELECT paper_id, COUNT(*)
                 FROM paper_annotations
                 WHERE paper_id IN ({placeholders})
                 GROUP BY paper_id"
            );
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(params_from_iter(chunk_params.iter()), |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, i64>(1)?.max(0) as usize,
                ))
            })?;
            for row in rows {
                let (pid, count) = row?;
                annotation_counts_by_paper.insert(pid, count);
            }
        }
    }

    for paper in papers.iter_mut() {
        paper.attachments = attachments_by_paper.remove(&paper.id).unwrap_or_default();
        paper.folder_ids = folders_by_paper.remove(&paper.id).unwrap_or_default();
        paper.aliases = aliases_by_paper.remove(&paper.id).unwrap_or_default();
        paper.annotation_count = annotation_counts_by_paper.remove(&paper.id).unwrap_or(0);
    }
    Ok(())
}

fn list_bib_exports_with_conn(conn: &Connection) -> Result<Vec<BibExportTarget>, LibraryError> {
    let mut stmt = conn.prepare(
        "SELECT id, COALESCE(folder_id, ''), output_path, COALESCE(enabled, 1), COALESCE(updated_at, '')
         FROM bib_exports
         ORDER BY id ASC",
    )?;
    let rows = stmt.query_map([], |row| {
        Ok(BibExportTarget {
            id: row.get(0)?,
            folder_id: row.get(1)?,
            output_path: row.get(2)?,
            enabled: row.get::<_, i64>(3)? != 0,
            updated_at: row.get(4)?,
        })
    })?;
    let mut out = Vec::new();
    for row in rows {
        out.push(row?);
    }
    Ok(out)
}

fn load_papers_for_bib_export(
    conn: &Connection,
    folder_id: &str,
) -> Result<Vec<Paper>, LibraryError> {
    let mut papers = Vec::new();
    if folder_id.trim().is_empty() {
        let sql = format!(
            "SELECT {PAPER_SELECT_COLS} FROM papers p
             ORDER BY LOWER(COALESCE(p.citation_key, '')) ASC, p.zotero_key ASC"
        );
        let mut stmt = conn.prepare(&sql)?;
        let rows = stmt.query_map([], read_paper_row)?;
        for row in rows {
            papers.push(row?);
        }
    } else {
        let sql = format!(
            "SELECT {PAPER_SELECT_COLS} FROM papers p
             JOIN org_memberships m ON m.paper_key = p.zotero_key
             WHERE m.folder_id = ?1
             ORDER BY LOWER(COALESCE(p.citation_key, '')) ASC, p.zotero_key ASC"
        );
        let mut stmt = conn.prepare(&sql)?;
        let rows = stmt.query_map(params![folder_id.trim()], read_paper_row)?;
        for row in rows {
            papers.push(row?);
        }
    }
    hydrate_papers_with_conn(conn, &mut papers)?;
    Ok(papers)
}

fn read_journal_metric_row(row: &Row<'_>) -> rusqlite::Result<JournalMetric> {
    Ok(JournalMetric {
        norm_name: row.get(0)?,
        journal: row.get(1)?,
        issn: row.get(2)?,
        impact_factor: row.get(3)?,
        partition: row.get(4)?,
        source: row.get(5)?,
        is_miss: row.get::<_, i64>(6)? != 0,
        fetched_at: row.get(7)?,
        expires_at: row.get(8)?,
    })
}

fn build_fts_match_expr(query: &str) -> Option<String> {
    let mut terms = Vec::new();
    for raw_tok in query.split_whitespace() {
        let cleaned: String = raw_tok
            .chars()
            .filter(|c| *c != '"' && *c != '*' && !c.is_control())
            .collect();
        if cleaned.chars().any(|c| c.is_alphanumeric()) {
            terms.push(format!("\"{cleaned}\"*"));
        }
    }
    if terms.is_empty() {
        None
    } else {
        Some(terms.join(" AND "))
    }
}

fn format_bibtex_fallback(papers: &[Paper]) -> String {
    let mut out = String::from("% Generated by PaperForge Native Library\n");
    for paper in papers {
        let entry_type = match paper.item_type {
            ItemType::JournalArticle => "article",
            ItemType::ConferencePaper => "inproceedings",
            ItemType::Book => "book",
            ItemType::Thesis => "phdthesis",
            ItemType::Report => "techreport",
            ItemType::Preprint | ItemType::Patent | ItemType::Webpage => "misc",
        };
        let key = if !paper.cite_key.trim().is_empty() {
            paper.cite_key.trim()
        } else {
            paper.id.trim()
        };
        out.push('\n');
        out.push_str(&format!("@{entry_type}{{{key},\n"));
        let mut fields: Vec<(&str, String)> = Vec::new();
        if !paper.title.is_empty() {
            fields.push(("title", escape_bibtex_value(&paper.title)));
        }
        if !paper.creators.is_empty() {
            let authors = paper
                .creators
                .iter()
                .map(Creator::inverted_name)
                .filter(|s| !s.is_empty())
                .collect::<Vec<_>>()
                .join(" and ");
            if !authors.is_empty() {
                fields.push(("author", escape_bibtex_value(&authors)));
            }
        } else if !paper.first_author.is_empty() {
            fields.push(("author", escape_bibtex_value(&paper.first_author)));
        }
        if paper.year > 0 {
            fields.push(("year", paper.year.to_string()));
        }
        if !paper.journal.is_empty() {
            let venue_field = match paper.item_type {
                ItemType::ConferencePaper => "booktitle",
                _ => "journal",
            };
            fields.push((venue_field, escape_bibtex_value(&paper.journal)));
        }
        if !paper.volume.is_empty() {
            fields.push(("volume", escape_bibtex_value(&paper.volume)));
        }
        if !paper.issue.is_empty() {
            fields.push(("number", escape_bibtex_value(&paper.issue)));
        }
        if !paper.pages.is_empty() {
            fields.push(("pages", escape_bibtex_value(&paper.pages)));
        }
        if !paper.publisher.is_empty() {
            fields.push(("publisher", escape_bibtex_value(&paper.publisher)));
        }
        if !paper.doi.is_empty() {
            fields.push(("doi", escape_bibtex_value(&paper.doi)));
        }
        if !paper.issn.is_empty() {
            fields.push(("issn", escape_bibtex_value(&paper.issn)));
        }
        if !paper.isbn.is_empty() {
            fields.push(("isbn", escape_bibtex_value(&paper.isbn)));
        }
        if !paper.arxiv_id.is_empty() {
            fields.push(("eprint", escape_bibtex_value(&paper.arxiv_id)));
        }
        if !paper.url.is_empty() {
            fields.push(("url", escape_bibtex_value(&paper.url)));
        }

        for (idx, (field, value)) in fields.iter().enumerate() {
            let comma = if idx + 1 < fields.len() { "," } else { "" };
            out.push_str(&format!("  {field} = {{{value}}}{comma}\n"));
        }
        out.push_str("}\n");
    }
    out
}

fn escape_bibtex_value(raw: &str) -> String {
    raw.replace(['\r', '\n'], " ").trim().to_string()
}

pub(crate) fn atomic_write_bytes(path: &Path, bytes: &[u8]) -> Result<(), LibraryError> {
    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent)?;
        }
    }
    let tmp_name = format!(
        ".{}.tmp.{}.{}",
        path.file_name().and_then(|n| n.to_str()).unwrap_or("file"),
        std::process::id(),
        next_scoped_id("wr")
    );
    let tmp_path = path
        .parent()
        .map(|p| p.join(&tmp_name))
        .unwrap_or_else(|| PathBuf::from(&tmp_name));

    let write_res = (|| -> Result<(), LibraryError> {
        let mut f = File::create(&tmp_path)?;
        f.write_all(bytes)?;
        f.sync_all()?;
        Ok(())
    })();

    if let Err(err) = write_res {
        let _ = fs::remove_file(&tmp_path);
        return Err(err);
    }

    if let Err(err) = fs::rename(&tmp_path, path) {
        let _ = fs::remove_file(&tmp_path);
        return Err(LibraryError::Io(err));
    }
    Ok(())
}
