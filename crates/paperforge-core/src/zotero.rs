//! PaperForge SDK Protocol 0.1.0 [`ToolAdapter`] for lock-free Zotero discovery,
//! read-only library preview, and lossless idempotent migration into [`LibraryStore`].

use paperforge_ingest::{normalize_cstr, scan_cstr};
use paperforge_library::{ArchiveMode, Creator, ItemType, LibraryStore, Paper};
use paperforge_sdk::{
    Artifact, RunContext, RunResult, SdkError, ToolAdapter, ToolCapability, ToolRequest,
    EVENT_STATE_DONE, EVENT_STATE_PROGRESS, EVENT_STATE_STARTED, PROTOCOL_VERSION,
};
use paperforge_zotero::discover::{
    auto_detect_zotero_data_dir, default_zotero_data_dirs, expand_tilde, parse_prefs_js,
    read_zotero_base_attachment_path, zotero_profile_dirs,
};
use paperforge_zotero::sqlite::read_library;
use paperforge_zotero::{
    AttachmentRole, LibraryOptions, ZoteroAttachment, ZoteroCollection, ZoteroCreator, ZoteroError,
    ZoteroItem,
};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Instant;

/// Protocol 0.1.0 operations exposed by [`ZoteroAdapter`].
pub const ZOTERO_OPERATIONS: &[&str] = &[
    "zotero.discover",
    "zotero.preview",
    "zotero.migrate",
    "zotero.sync",
];

/// Discovered Zotero data directory profile metadata returned by `zotero.discover`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ZoteroProfile {
    pub data_dir: String,
    pub sqlite_path: String,
    pub has_bbt: bool,
    pub has_storage: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub base_attachment_path: Option<String>,
    pub recommended: bool,
}

/// Lock-free scan summary returned by `zotero.preview` under `metadata.preview`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ZoteroPreview {
    pub data_dir: String,
    pub total_items: usize,
    pub total_collections: usize,
    pub total_attachments: usize,
    pub has_bbt: bool,
    pub estimated_seconds: f64,
}

/// Lossless migration summary returned by `zotero.migrate` under `metadata.report`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ZoteroMigrateReport {
    pub imported: usize,
    pub skipped_existing: usize,
    pub folders_created: usize,
    pub attachments_linked: usize,
    pub cite_keys_pinned: usize,
    pub warnings: Vec<String>,
    pub duration_ms: u64,
}

/// Incremental lock-free sync summary returned by `zotero.sync` under `metadata.report`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ZoteroSyncReport {
    pub added: usize,
    pub updated: usize,
    pub folders_synced: usize,
    pub attachments_linked: usize,
    pub duration_ms: u64,
    pub warnings: Vec<String>,
}

/// In-process PaperForge SDK [`ToolAdapter`] exposing lock-free Zotero discovery,
/// preview, lossless migration, and incremental sync into [`LibraryStore`].
#[derive(Debug, Clone)]
pub struct ZoteroAdapter {
    store: Arc<LibraryStore>,
}

impl ZoteroAdapter {
    pub fn new(store: Arc<LibraryStore>) -> Self {
        Self { store }
    }

    fn run_discover(&self) -> (String, Vec<ZoteroProfile>) {
        let recommended_opt = auto_detect_zotero_data_dir();
        let mut candidates: Vec<PathBuf> = Vec::new();
        if let Some(rec) = &recommended_opt {
            candidates.push(rec.clone());
        }
        for prof in zotero_profile_dirs() {
            let prefs = parse_prefs_js(&prof.join("prefs.js"));
            if let Some(dir) = prefs.data_dir {
                candidates.push(dir);
            }
        }
        candidates.extend(default_zotero_data_dirs());

        let mut seen: HashSet<PathBuf> = HashSet::new();
        let mut profiles: Vec<ZoteroProfile> = Vec::new();
        for dir in candidates {
            let sqlite_path = dir.join("zotero.sqlite");
            if !sqlite_path.is_file() {
                continue;
            }
            let dedup_key = fs::canonicalize(&dir).unwrap_or_else(|_| dir.clone());
            if !seen.insert(dedup_key) {
                continue;
            }
            let has_bbt = dir.join("better-bibtex.sqlite").is_file();
            let has_storage = dir.join("storage").is_dir();
            let base_attachment_path = read_zotero_base_attachment_path(Some(&dir))
                .map(|p| p.to_string_lossy().into_owned());
            let is_recommended = profiles.is_empty();
            profiles.push(ZoteroProfile {
                data_dir: dir.to_string_lossy().into_owned(),
                sqlite_path: sqlite_path.to_string_lossy().into_owned(),
                has_bbt,
                has_storage,
                base_attachment_path,
                recommended: is_recommended,
            });
        }

        let recommended_dir = profiles
            .first()
            .map(|p| p.data_dir.clone())
            .unwrap_or_default();
        (recommended_dir, profiles)
    }

    fn run_preview(&self, req: &ToolRequest) -> Result<ZoteroPreview, SdkError> {
        let dir = resolve_data_dir(req)?;
        let lib = read_library(&dir, &LibraryOptions::allow_all()).map_err(map_zotero_error)?;
        let total_items = lib.items.len();
        let total_collections = lib.collections.len();
        let total_attachments: usize = lib.items.iter().map(|it| it.attachments.len()).sum();
        let has_bbt = dir.join("better-bibtex.sqlite").is_file();
        let estimated_seconds = (total_items as f64 / 65.0).max(0.5);

        Ok(ZoteroPreview {
            data_dir: dir.to_string_lossy().into_owned(),
            total_items,
            total_collections,
            total_attachments,
            has_bbt,
            estimated_seconds,
        })
    }

    fn run_migrate(
        &self,
        req: &ToolRequest,
        ctx: &mut RunContext<'_>,
    ) -> Result<ZoteroMigrateReport, SdkError> {
        let started = Instant::now();
        let dir = resolve_data_dir(req)?;
        let archive_mode = optional_string(req, &["archive_mode", "mode"])
            .map(|s| ArchiveMode::from_str_lossy(&s))
            .unwrap_or(ArchiveMode::Copy);
        let preserve_bbt_cite_keys =
            optional_bool(req, &["preserve_bbt_cite_keys"]).unwrap_or(true);

        ctx.check_cancelled()?;
        emit_progress(ctx, "snapshot", 0, 0, 0, 0, 0);

        let lib = read_library(&dir, &LibraryOptions::allow_all()).map_err(map_zotero_error)?;
        ctx.check_cancelled()?;

        // 1. Replicate nested Zotero collections into `org_folders` (`source = "zotero"`,
        //    `external_key = col.key`) in parent-before-child topological order.
        let (zot_key_to_folder_id, folders_created, _) =
            self.sync_collection_folders(&lib.collections)?;

        // 2. Migrate bibliographic items idempotently.
        let total = lib.items.len();
        let mut imported = 0usize;
        let mut skipped_existing = 0usize;
        let mut attachments_linked = 0usize;
        let mut cite_keys_pinned = 0usize;
        let mut warnings: Vec<String> = Vec::new();

        let progress_step = if total <= 20 { 1 } else { (total / 20).max(1) };

        for (idx, item) in lib.items.iter().enumerate() {
            ctx.check_cancelled()?;

            if self.store.get_paper(&item.key)?.is_some() {
                skipped_existing += 1;
            } else {
                let (paper, pinned_this) =
                    convert_zotero_item(item, &zot_key_to_folder_id, preserve_bbt_cite_keys);
                let saved = self.store.upsert_paper(paper)?;
                imported += 1;
                if pinned_this {
                    cite_keys_pinned += 1;
                }

                attachments_linked += self.attach_zotero_files(
                    &saved.id,
                    &item.attachments,
                    &HashSet::new(),
                    archive_mode,
                    &mut warnings,
                );
            }

            let processed = idx + 1;
            if processed == 1 || processed == total || processed % progress_step == 0 {
                emit_progress(
                    ctx,
                    "items",
                    processed,
                    total,
                    imported,
                    skipped_existing,
                    attachments_linked,
                );
            }
        }

        Ok(ZoteroMigrateReport {
            imported,
            skipped_existing,
            folders_created,
            attachments_linked,
            cite_keys_pinned,
            warnings,
            duration_ms: started.elapsed().as_millis() as u64,
        })
    }

    fn run_sync(
        &self,
        req: &ToolRequest,
        ctx: &mut RunContext<'_>,
    ) -> Result<ZoteroSyncReport, SdkError> {
        let started = Instant::now();
        let dir = resolve_data_dir(req)?;
        // Default to Link mode so incremental sync creates zero duplicate disk copies.
        let archive_mode = optional_string(req, &["archive_mode", "mode"])
            .map(|s| ArchiveMode::from_str_lossy(&s))
            .unwrap_or(ArchiveMode::Link);
        let preserve_bbt_cite_keys =
            optional_bool(req, &["preserve_bbt_cite_keys"]).unwrap_or(true);

        ctx.check_cancelled()?;
        emit_sync_progress(ctx, "snapshot", 0, 0, 0, 0, 0);

        let lib = read_library(&dir, &LibraryOptions::allow_all()).map_err(map_zotero_error)?;
        ctx.check_cancelled()?;

        // 1. Sync Zotero collection hierarchy in place (`source = "zotero"`, `external_key = col.key`),
        //    never creating duplicates or modifying `source = "local"` folders.
        let (zot_key_to_folder_id, _folders_created, folders_synced) =
            self.sync_collection_folders(&lib.collections)?;

        // Collect all Zotero-sourced folder IDs so membership updates strictly scope to Zotero folders.
        let zotero_folder_ids: HashSet<String> = self
            .store
            .org_tree()?
            .folders
            .into_iter()
            .filter(|f| f.source.eq_ignore_ascii_case("zotero"))
            .map(|f| f.id)
            .collect();

        // 2. Incrementally insert new items and update Zotero-owned fields on existing items
        //    without ever overwriting local reading flags, OCR/deep-reading state, local folders,
        //    structured annotations, or Markdown notes.
        let total = lib.items.len();
        let mut added = 0usize;
        let mut updated = 0usize;
        let mut attachments_linked = 0usize;
        let mut warnings: Vec<String> = Vec::new();

        let progress_step = if total <= 20 { 1 } else { (total / 20).max(1) };

        for (idx, item) in lib.items.iter().enumerate() {
            ctx.check_cancelled()?;

            let (mut incoming, _pinned_this) =
                convert_zotero_item(item, &zot_key_to_folder_id, preserve_bbt_cite_keys);

            if let Some(existing) = self.store.get_paper(&item.key)? {
                let desired_zot_folders: HashSet<String> =
                    incoming.folder_ids.iter().cloned().collect();
                let existing_zot_folders: HashSet<String> = existing
                    .folder_ids
                    .iter()
                    .filter(|fid| zotero_folder_ids.contains(*fid))
                    .cloned()
                    .collect();

                // Preserve every locally-owned field on `incoming`.
                incoming.unread = existing.unread;
                incoming.starred = existing.starred;
                incoming.ocr_status = existing.ocr_status.clone();
                incoming.deep_reading_status = existing.deep_reading_status.clone();
                incoming.impact_factor = existing.impact_factor;
                incoming.impact_factor_source = existing.impact_factor_source.clone();
                incoming.journal_partition = existing.journal_partition.clone();
                incoming.citation_count = existing.citation_count;
                incoming.has_pdf = existing.has_pdf;
                incoming.pdf_path = existing.pdf_path.clone();
                incoming.pdf_sha256 = existing.pdf_sha256.clone();
                incoming.created_at = existing.created_at.clone();
                incoming.domain = existing.domain.clone();
                if !existing.source_kind.trim().is_empty() {
                    incoming.source_kind = existing.source_kind.clone();
                }

                // Overlay Zotero extra onto existing local extra without dropping local keys.
                let mut merged_extra = existing.extra.clone();
                for (k, v) in &incoming.extra {
                    merged_extra.insert(k.clone(), v.clone());
                }
                incoming.extra = merged_extra;

                // Determine whether BBT citekey changed on Zotero side.
                let bbt_key = item
                    .cite_key
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty());
                let new_bbt_cite_key = if preserve_bbt_cite_keys {
                    bbt_key
                        .filter(|ck| !ck.eq_ignore_ascii_case(&existing.cite_key))
                        .map(ToString::to_string)
                } else {
                    None
                };

                // Keep existing citekey on the upsert payload; explicit pin_cite_key handles BBT updates.
                incoming.cite_key = existing.cite_key.clone();
                incoming.cite_key_pinned = existing.cite_key_pinned;
                incoming.folder_ids.clear();
                incoming.attachments.clear();

                let metadata_changed = zotero_metadata_differs(&existing, &incoming);
                let to_remove: Vec<String> = existing_zot_folders
                    .difference(&desired_zot_folders)
                    .cloned()
                    .collect();
                let to_add: Vec<String> = desired_zot_folders
                    .difference(&existing_zot_folders)
                    .cloned()
                    .collect();
                let folders_changed = !to_remove.is_empty() || !to_add.is_empty();

                if metadata_changed {
                    self.store.upsert_paper(incoming)?;
                }

                let mut citekey_updated = false;
                if let Some(ck) = new_bbt_cite_key {
                    match self.store.pin_cite_key(&existing.id, &ck, true) {
                        Ok(_) => citekey_updated = true,
                        Err(err) => warnings.push(format!(
                            "could not update BBT cite_key `{ck}` for paper `{}`: {err}",
                            existing.id
                        )),
                    }
                }

                for fid in &to_remove {
                    self.store
                        .unassign_papers(fid, std::slice::from_ref(&existing.id))?;
                }
                for fid in &to_add {
                    self.store
                        .assign_papers(fid, std::slice::from_ref(&existing.id), false)?;
                }

                let existing_paths = collect_existing_attachment_paths(&existing);
                let new_atts = self.attach_zotero_files(
                    &existing.id,
                    &item.attachments,
                    &existing_paths,
                    archive_mode,
                    &mut warnings,
                );
                attachments_linked += new_atts;

                if metadata_changed || folders_changed || citekey_updated || new_atts > 0 {
                    updated += 1;
                }
            } else {
                let saved = self.store.upsert_paper(incoming)?;
                added += 1;
                attachments_linked += self.attach_zotero_files(
                    &saved.id,
                    &item.attachments,
                    &HashSet::new(),
                    archive_mode,
                    &mut warnings,
                );
            }

            let processed = idx + 1;
            if processed == 1 || processed == total || processed % progress_step == 0 {
                emit_sync_progress(
                    ctx,
                    "items",
                    processed,
                    total,
                    added,
                    updated,
                    attachments_linked,
                );
            }
        }

        Ok(ZoteroSyncReport {
            added,
            updated,
            folders_synced,
            attachments_linked,
            duration_ms: started.elapsed().as_millis() as u64,
            warnings,
        })
    }

    fn attach_zotero_files(
        &self,
        paper_id: &str,
        attachments: &[ZoteroAttachment],
        existing_paths: &HashSet<PathBuf>,
        archive_mode: ArchiveMode,
        warnings: &mut Vec<String>,
    ) -> usize {
        let mut linked = 0usize;
        let ordered_atts = order_attachments(attachments);
        for att in ordered_atts {
            if let Some(path) = att.resolved_path.as_deref() {
                if path.is_file() {
                    let canon = fs::canonicalize(path).unwrap_or_else(|_| path.to_path_buf());
                    if existing_paths.contains(path) || existing_paths.contains(&canon) {
                        continue;
                    }
                    let role = match att.role {
                        AttachmentRole::Main => "main_pdf",
                        AttachmentRole::Supplementary | AttachmentRole::Other => "supplementary",
                    };
                    match self
                        .store
                        .add_attachment(paper_id, path, role, archive_mode)
                    {
                        Ok(_) => linked += 1,
                        Err(err) => warnings.push(format!(
                            "failed to attach `{}` for paper `{paper_id}`: {err}",
                            path.display()
                        )),
                    }
                } else {
                    warnings.push(format!(
                        "missing attachment file `{}` for paper `{paper_id}`",
                        path.display()
                    ));
                }
            } else if !att.path.is_empty()
                && att.content_type.eq_ignore_ascii_case("application/pdf")
            {
                warnings.push(format!(
                    "unresolved PDF attachment `{}` for paper `{paper_id}`",
                    att.path
                ));
            }
        }
        linked
    }

    fn sync_collection_folders(
        &self,
        collections: &[ZoteroCollection],
    ) -> Result<(HashMap<String, String>, usize, usize), SdkError> {
        let tree = self.store.org_tree()?;
        // Only inspect Zotero-sourced folders; NEVER match or modify `source = "local"` folders!
        let mut existing_by_ext_key: HashMap<String, (String, String, String)> = HashMap::new();
        let mut existing_zotero_by_parent_name: HashMap<(String, String), String> = HashMap::new();
        for f in tree.folders {
            if !f.source.eq_ignore_ascii_case("zotero") {
                continue;
            }
            if !f.external_key.trim().is_empty() {
                existing_by_ext_key.insert(
                    f.external_key.clone(),
                    (f.id.clone(), f.name.clone(), f.parent_id.clone()),
                );
            }
            existing_zotero_by_parent_name.insert((f.parent_id, f.name), f.id);
        }

        let ordered = topological_sort_collections(collections);
        let mut zot_key_to_folder_id: HashMap<String, String> =
            HashMap::with_capacity(ordered.len());
        let mut folders_created = 0usize;
        let mut folders_synced = 0usize;

        for col in ordered {
            let trimmed_name = col.name.trim();
            let folder_name = if trimmed_name.is_empty() {
                col.key.as_str()
            } else {
                trimmed_name
            };
            let parent_folder_id = col
                .parent_key
                .as_deref()
                .and_then(|pk| zot_key_to_folder_id.get(pk))
                .cloned();
            let expected_parent = parent_folder_id.clone().unwrap_or_default();

            let folder_id = if let Some((existing_id, existing_name, existing_parent)) =
                existing_by_ext_key.get(&col.key).cloned()
            {
                if existing_name != folder_name || existing_parent != expected_parent {
                    self.store.update_folder_hierarchy(
                        &existing_id,
                        folder_name,
                        parent_folder_id.as_deref(),
                    )?;
                }
                existing_id
            } else if let Some(existing_id) = existing_zotero_by_parent_name
                .get(&(expected_parent.clone(), folder_name.to_string()))
            {
                existing_id.clone()
            } else {
                let created = self.store.create_folder_with_meta(
                    folder_name,
                    parent_folder_id.as_deref(),
                    None,
                    "zotero",
                    &col.key,
                )?;
                folders_created += 1;
                existing_by_ext_key.insert(
                    col.key.clone(),
                    (
                        created.id.clone(),
                        created.name.clone(),
                        created.parent_id.clone(),
                    ),
                );
                existing_zotero_by_parent_name.insert(
                    (expected_parent, folder_name.to_string()),
                    created.id.clone(),
                );
                created.id
            };

            zot_key_to_folder_id.insert(col.key.clone(), folder_id);
            folders_synced += 1;
        }

        Ok((zot_key_to_folder_id, folders_created, folders_synced))
    }
}

impl ToolAdapter for ZoteroAdapter {
    fn tool_name(&self) -> &str {
        "zotero"
    }

    fn capability(&self) -> ToolCapability {
        let mut details = Map::new();
        details.insert("lock_free".to_string(), Value::Bool(true));
        details.insert(
            "root_dir".to_string(),
            Value::String(self.store.root_dir().to_string_lossy().into_owned()),
        );

        ToolCapability {
            protocol_version: PROTOCOL_VERSION.to_string(),
            tool: "zotero".to_string(),
            tool_version: env!("CARGO_PKG_VERSION").to_string(),
            operations: ZOTERO_OPERATIONS
                .iter()
                .map(|op| (*op).to_string())
                .collect(),
            available: true,
            supports_progress: true,
            supports_cancel: true,
            details,
        }
    }

    fn run(&self, req: &ToolRequest, ctx: &mut RunContext<'_>) -> Result<RunResult, SdkError> {
        ctx.check_cancelled()?;

        let mut start_payload = Map::new();
        start_payload.insert(
            "operation".to_string(),
            Value::String(req.operation.clone()),
        );
        ctx.emit(&req.operation, EVENT_STATE_STARTED, start_payload);

        let artifacts: Vec<Artifact> = Vec::new();
        let mut metrics = Map::new();
        let mut metadata = Map::new();
        let mut warnings: Vec<String> = Vec::new();

        match req.operation.as_str() {
            "zotero.discover" => {
                let (recommended_dir, profiles) = self.run_discover();
                metrics.insert(
                    "profile_count".to_string(),
                    Value::from(profiles.len() as u64),
                );
                metadata.insert("found".to_string(), Value::Bool(!profiles.is_empty()));
                metadata.insert(
                    "recommended_dir".to_string(),
                    Value::String(recommended_dir),
                );
                metadata.insert("profiles".to_string(), serde_json::to_value(&profiles)?);
            }
            "zotero.preview" => {
                let preview = self.run_preview(req)?;
                metrics.insert(
                    "total_items".to_string(),
                    Value::from(preview.total_items as u64),
                );
                metrics.insert(
                    "total_collections".to_string(),
                    Value::from(preview.total_collections as u64),
                );
                metrics.insert(
                    "total_attachments".to_string(),
                    Value::from(preview.total_attachments as u64),
                );
                metadata.insert("preview".to_string(), serde_json::to_value(&preview)?);
            }
            "zotero.migrate" => {
                let report = self.run_migrate(req, ctx)?;
                warnings = report.warnings.clone();
                metrics.insert("imported".to_string(), Value::from(report.imported as u64));
                metrics.insert(
                    "skipped_existing".to_string(),
                    Value::from(report.skipped_existing as u64),
                );
                metrics.insert(
                    "folders_created".to_string(),
                    Value::from(report.folders_created as u64),
                );
                metrics.insert(
                    "attachments_linked".to_string(),
                    Value::from(report.attachments_linked as u64),
                );
                metrics.insert(
                    "cite_keys_pinned".to_string(),
                    Value::from(report.cite_keys_pinned as u64),
                );
                metrics.insert("duration_ms".to_string(), Value::from(report.duration_ms));
                metadata.insert("report".to_string(), serde_json::to_value(&report)?);
            }
            "zotero.sync" => {
                let report = self.run_sync(req, ctx)?;
                warnings = report.warnings.clone();
                metrics.insert("added".to_string(), Value::from(report.added as u64));
                metrics.insert("updated".to_string(), Value::from(report.updated as u64));
                metrics.insert(
                    "folders_synced".to_string(),
                    Value::from(report.folders_synced as u64),
                );
                metrics.insert(
                    "attachments_linked".to_string(),
                    Value::from(report.attachments_linked as u64),
                );
                metrics.insert("duration_ms".to_string(), Value::from(report.duration_ms));
                metadata.insert("report".to_string(), serde_json::to_value(&report)?);
            }
            other => {
                return Err(SdkError::invalid(format!(
                    "unsupported zotero operation `{other}`"
                )));
            }
        }

        let mut done_payload = Map::new();
        done_payload.insert(
            "operation".to_string(),
            Value::String(req.operation.clone()),
        );
        ctx.emit(&req.operation, EVENT_STATE_DONE, done_payload);

        Ok(ctx.finish_ok(artifacts, metrics, warnings, metadata))
    }
}

fn resolve_data_dir(req: &ToolRequest) -> Result<PathBuf, SdkError> {
    let resolved = if let Some(raw) = optional_string(req, &["data_dir", "zotero_dir", "path"]) {
        let mut path = expand_tilde(&raw);
        if path.is_file()
            && path
                .file_name()
                .and_then(|n| n.to_str())
                .is_some_and(|n| n.eq_ignore_ascii_case("zotero.sqlite"))
        {
            if let Some(parent) = path.parent() {
                path = parent.to_path_buf();
            }
        }
        path
    } else {
        auto_detect_zotero_data_dir().ok_or_else(|| {
            SdkError::not_found(
                "no Zotero data directory detected; provide `data_dir` containing zotero.sqlite",
            )
        })?
    };

    if !resolved.join("zotero.sqlite").is_file() {
        return Err(SdkError::not_found(format!(
            "zotero.sqlite not found in `{}`",
            resolved.display()
        )));
    }
    Ok(resolved)
}

fn topological_sort_collections(collections: &[ZoteroCollection]) -> Vec<&ZoteroCollection> {
    let known: HashSet<&str> = collections.iter().map(|c| c.key.as_str()).collect();
    let mut remaining: Vec<&ZoteroCollection> = collections.iter().collect();
    remaining.sort_by(|a, b| a.path.cmp(&b.path).then_with(|| a.key.cmp(&b.key)));

    let mut placed: HashSet<&str> = HashSet::with_capacity(collections.len());
    let mut ordered: Vec<&ZoteroCollection> = Vec::with_capacity(collections.len());

    while !remaining.is_empty() {
        let mut ready = Vec::new();
        let mut deferred = Vec::new();
        for col in remaining {
            let parent_ready = match col.parent_key.as_deref() {
                None => true,
                Some(pk) => !known.contains(pk) || placed.contains(pk),
            };
            if parent_ready {
                ready.push(col);
            } else {
                deferred.push(col);
            }
        }
        if ready.is_empty() {
            ordered.extend(deferred);
            break;
        }
        for col in ready {
            placed.insert(col.key.as_str());
            ordered.push(col);
        }
        remaining = deferred;
    }

    ordered
}

fn convert_zotero_item(
    item: &ZoteroItem,
    zot_key_to_folder_id: &HashMap<String, String>,
    preserve_bbt_cite_keys: bool,
) -> (Paper, bool) {
    let cite_key_opt = item
        .cite_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty());
    let pinned = preserve_bbt_cite_keys && cite_key_opt.is_some();

    let creators: Vec<Creator> = item
        .creators
        .iter()
        .filter_map(convert_zotero_creator)
        .collect();

    let cstr = item
        .extra
        .as_deref()
        .and_then(extract_cstr_from_extra)
        .unwrap_or_default();

    let mut folder_ids: Vec<String> = Vec::new();
    let mut seen_folders: HashSet<&str> = HashSet::new();
    for ck in &item.collection_keys {
        if let Some(fid) = zot_key_to_folder_id.get(ck) {
            if seen_folders.insert(fid.as_str()) {
                folder_ids.push(fid.clone());
            }
        }
    }

    let mut extra_map = HashMap::new();
    if let Some(raw_extra) = item
        .extra
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        extra_map.insert("zotero_extra".to_string(), raw_extra.to_string());
    }

    let mut paper = Paper {
        id: item.key.clone(),
        cite_key: cite_key_opt.unwrap_or_default().to_string(),
        cite_key_pinned: pinned,
        item_type: map_zotero_item_type(&item.item_type),
        title: item.title.clone(),
        creators,
        year: item.year.unwrap_or(0),
        published_date: item.date.clone().unwrap_or_default(),
        journal: item.publication_title.clone().unwrap_or_default(),
        journal_abbrev: item.journal_abbreviation.clone().unwrap_or_default(),
        volume: item.volume.clone().unwrap_or_default(),
        issue: item.issue.clone().unwrap_or_default(),
        pages: item.pages.clone().unwrap_or_default(),
        issn: item.issn.clone().unwrap_or_default(),
        doi: item.doi.clone().unwrap_or_default(),
        pmid: item.pmid.clone().unwrap_or_default(),
        pmcid: item.pmcid.clone().unwrap_or_default(),
        arxiv_id: item.arxiv_id.clone().unwrap_or_default(),
        cstr,
        url: item.url.clone().unwrap_or_default(),
        abstract_text: item.abstract_text.clone().unwrap_or_default(),
        tags: item.tags.clone(),
        collections: item.collections.clone(),
        extra: extra_map,
        source_kind: "zotero_import".to_string(),
        source_external_id: item.key.clone(),
        folder_ids,
        ..Paper::default()
    };
    paper.normalize();
    (paper, pinned)
}

fn convert_zotero_creator(zc: &ZoteroCreator) -> Option<Creator> {
    let role = {
        let trimmed = zc.creator_type.trim();
        if trimmed.is_empty() {
            "author".to_string()
        } else {
            trimmed.to_string()
        }
    };
    if let Some(literal) = zc.name.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        return Some(Creator {
            role,
            family: String::new(),
            given: String::new(),
            literal: literal.to_string(),
            orcid: String::new(),
        });
    }
    let family = zc.last_name.trim().to_string();
    let given = zc.first_name.trim().to_string();
    if family.is_empty() && given.is_empty() {
        return None;
    }
    Some(Creator {
        role,
        family,
        given,
        literal: String::new(),
        orcid: String::new(),
    })
}

fn map_zotero_item_type(raw: &str) -> ItemType {
    match raw.trim().to_ascii_lowercase().as_str() {
        "journalarticle" | "journal_article" => ItemType::JournalArticle,
        "conferencepaper" | "conference_paper" => ItemType::ConferencePaper,
        "preprint" => ItemType::Preprint,
        "book" | "booksection" | "book_section" => ItemType::Book,
        "thesis" => ItemType::Thesis,
        "patent" => ItemType::Patent,
        "webpage" => ItemType::Webpage,
        "report" => ItemType::Report,
        other => ItemType::from_str_lossy(other),
    }
}

fn extract_cstr_from_extra(extra: &str) -> Option<String> {
    if let Some(found) = scan_cstr(extra) {
        return Some(found);
    }
    for line in extra.lines() {
        let trimmed = line.trim();
        if trimmed.len() >= 4
            && trimmed.is_char_boundary(4)
            && trimmed[..4].eq_ignore_ascii_case("cstr")
        {
            let after_label = trimmed[4..].trim_start();
            let after_sep = after_label
                .strip_prefix(':')
                .or_else(|| after_label.strip_prefix('：'));
            if let Some(val) = after_sep {
                let cleaned = normalize_cstr(val.trim());
                if !cleaned.is_empty() {
                    return Some(cleaned);
                }
            }
        }
    }
    None
}

fn order_attachments(attachments: &[ZoteroAttachment]) -> Vec<&ZoteroAttachment> {
    let mut ordered = Vec::with_capacity(attachments.len());
    for att in attachments
        .iter()
        .filter(|a| a.role == AttachmentRole::Main)
    {
        ordered.push(att);
    }
    for att in attachments
        .iter()
        .filter(|a| a.role != AttachmentRole::Main)
    {
        ordered.push(att);
    }
    ordered
}

fn zotero_metadata_differs(existing: &Paper, incoming: &Paper) -> bool {
    existing.item_type != incoming.item_type
        || existing.language != incoming.language
        || existing.title != incoming.title
        || existing.creators != incoming.creators
        || existing.first_author != incoming.first_author
        || existing.year != incoming.year
        || existing.published_date != incoming.published_date
        || existing.journal != incoming.journal
        || existing.journal_abbrev != incoming.journal_abbrev
        || existing.volume != incoming.volume
        || existing.issue != incoming.issue
        || existing.pages != incoming.pages
        || existing.issn != incoming.issn
        || existing.doi != incoming.doi
        || existing.pmid != incoming.pmid
        || existing.pmcid != incoming.pmcid
        || existing.arxiv_id != incoming.arxiv_id
        || existing.cstr != incoming.cstr
        || existing.url != incoming.url
        || existing.abstract_text != incoming.abstract_text
        || existing.tags != incoming.tags
        || existing.collections != incoming.collections
        || existing.extra != incoming.extra
}

fn collect_existing_attachment_paths(existing: &Paper) -> HashSet<PathBuf> {
    let mut paths = HashSet::new();
    let mut add = |raw: &str| {
        let trimmed = raw.trim();
        if trimmed.is_empty() {
            return;
        }
        let pb = PathBuf::from(trimmed);
        if let Ok(canon) = fs::canonicalize(&pb) {
            paths.insert(canon);
        }
        paths.insert(pb);
    };
    add(&existing.pdf_path);
    for att in &existing.attachments {
        add(&att.abs_path);
    }
    paths
}

fn emit_progress(
    ctx: &mut RunContext<'_>,
    phase: &str,
    processed: usize,
    total: usize,
    imported: usize,
    skipped_existing: usize,
    attachments_linked: usize,
) {
    let mut payload = Map::new();
    payload.insert("phase".to_string(), Value::String(phase.to_string()));
    payload.insert("processed".to_string(), Value::from(processed as u64));
    payload.insert("total".to_string(), Value::from(total as u64));
    payload.insert("imported".to_string(), Value::from(imported as u64));
    payload.insert(
        "skipped_existing".to_string(),
        Value::from(skipped_existing as u64),
    );
    payload.insert(
        "attachments_linked".to_string(),
        Value::from(attachments_linked as u64),
    );
    ctx.emit("migrate", EVENT_STATE_PROGRESS, payload);
}

fn emit_sync_progress(
    ctx: &mut RunContext<'_>,
    phase: &str,
    processed: usize,
    total: usize,
    added: usize,
    updated: usize,
    attachments_linked: usize,
) {
    let mut payload = Map::new();
    payload.insert("phase".to_string(), Value::String(phase.to_string()));
    payload.insert("processed".to_string(), Value::from(processed as u64));
    payload.insert("total".to_string(), Value::from(total as u64));
    payload.insert("added".to_string(), Value::from(added as u64));
    payload.insert("updated".to_string(), Value::from(updated as u64));
    payload.insert(
        "attachments_linked".to_string(),
        Value::from(attachments_linked as u64),
    );
    ctx.emit("sync", EVENT_STATE_PROGRESS, payload);
}

fn map_zotero_error(err: ZoteroError) -> SdkError {
    match err {
        ZoteroError::NotFound(p) => {
            SdkError::not_found(format!("Zotero resource not found: {}", p.display()))
        }
        ZoteroError::ScopeRequired(msg) | ZoteroError::InvalidExport(msg) => SdkError::invalid(msg),
        ZoteroError::ScopeInvalid { invalid_tokens } => SdkError::invalid(format!(
            "invalid Zotero collection scope: {invalid_tokens:?}"
        )),
        ZoteroError::Io(e) => SdkError::Io(e),
        ZoteroError::Json(e) => SdkError::Json(e),
        ZoteroError::SnapshotFailed(msg) => SdkError::internal(msg),
        ZoteroError::Sqlite(e) => SdkError::internal(e.to_string()),
    }
}

fn optional_string(req: &ToolRequest, keys: &[&str]) -> Option<String> {
    for key in keys {
        if let Some(val) = req.input.get(*key).and_then(Value::as_str) {
            let trimmed = val.trim();
            if !trimmed.is_empty() {
                return Some(trimmed.to_string());
            }
        }
    }
    for key in keys {
        if let Some(val) = req.options.get(*key).and_then(Value::as_str) {
            let trimmed = val.trim();
            if !trimmed.is_empty() {
                return Some(trimmed.to_string());
            }
        }
    }
    None
}

fn optional_bool(req: &ToolRequest, keys: &[&str]) -> Option<bool> {
    for key in keys {
        if let Some(v) = req.input.get(*key).and_then(Value::as_bool) {
            return Some(v);
        }
    }
    for key in keys {
        if let Some(v) = req.options.get(*key).and_then(Value::as_bool) {
            return Some(v);
        }
    }
    None
}
