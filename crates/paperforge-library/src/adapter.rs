//! PaperForge SDK Protocol 0.1.0 [`ToolAdapter`] wrapping [`LibraryStore`].

use crate::model::{Annotation, ArchiveMode, ListOptions, MergeOptions, Paper};
use crate::store::{LibraryStore, LIBRARY_SCHEMA_VERSION};
use paperforge_sdk::artifacts::artifact_for_file_with_mode;
use paperforge_sdk::{
    Artifact, RunContext, RunResult, SdkError, ToolAdapter, ToolCapability, ToolRequest,
    EVENT_STATE_DONE, EVENT_STATE_STARTED, PROTOCOL_VERSION,
};
use serde_json::{Map, Value};
use std::path::{Path, PathBuf};
use std::sync::Arc;

pub const LIBRARY_OPERATIONS: &[&str] = &[
    "library.list",
    "library.get",
    "library.resolve",
    "library.upsert",
    "library.delete",
    "library.set_flags",
    "library.pin_cite_key",
    "library.add_attachment",
    "library.org_tree",
    "library.create_folder",
    "library.rename_folder",
    "library.delete_folder",
    "library.assign_papers",
    "library.unassign_papers",
    "library.note_get",
    "library.note_save",
    "library.annotations_list",
    "library.annotation_upsert",
    "library.annotation_delete",
    "library.search",
    "library.find_duplicates",
    "library.ignore_duplicate",
    "library.merge",
    "library.bib_exports",
    "library.register_bib_export",
];

/// In-process PaperForge SDK [`ToolAdapter`] exposing [`LibraryStore`] operations
/// over Protocol 0.1.0.
#[derive(Debug, Clone)]
pub struct LibraryAdapter {
    store: Arc<LibraryStore>,
}

impl LibraryAdapter {
    pub fn new(store: Arc<LibraryStore>) -> Self {
        Self { store }
    }

    pub fn store(&self) -> &Arc<LibraryStore> {
        &self.store
    }
}

impl ToolAdapter for LibraryAdapter {
    fn tool_name(&self) -> &str {
        "library"
    }

    fn capability(&self) -> ToolCapability {
        let mut details = Map::new();
        details.insert(
            "root_dir".to_string(),
            Value::String(self.store.root_dir().to_string_lossy().into_owned()),
        );
        details.insert(
            "db_path".to_string(),
            Value::String(self.store.db_path().to_string_lossy().into_owned()),
        );
        details.insert(
            "schema_version".to_string(),
            Value::from(LIBRARY_SCHEMA_VERSION),
        );

        ToolCapability {
            protocol_version: PROTOCOL_VERSION.to_string(),
            tool: "library".to_string(),
            tool_version: env!("CARGO_PKG_VERSION").to_string(),
            operations: LIBRARY_OPERATIONS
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

        let mut artifacts: Vec<Artifact> = Vec::new();
        let mut metrics = Map::new();
        let mut metadata = Map::new();

        match req.operation.as_str() {
            "library.list" => {
                let opts = parse_list_options(req)?;
                let papers = self.store.list_papers(&opts)?;
                let count = papers.len();
                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("papers".to_string(), serde_json::to_value(&papers)?);
            }
            "library.get" => {
                let id = required_string(req, &["id", "paper_id"])?;
                let paper = self.store.get_paper(&id)?;
                metadata.insert("found".to_string(), Value::Bool(paper.is_some()));
                metadata.insert("paper".to_string(), serde_json::to_value(&paper)?);
            }
            "library.resolve" => {
                let key = required_string(req, &["key", "key_or_alias", "id", "query"])?;
                let paper = self.store.resolve_paper(&key)?;
                metadata.insert("found".to_string(), Value::Bool(paper.is_some()));
                metadata.insert("paper".to_string(), serde_json::to_value(&paper)?);
            }
            "library.upsert" => {
                let paper: Paper = if let Some(nested) = req.input.get("paper") {
                    serde_json::from_value(nested.clone())
                        .map_err(|e| SdkError::invalid(format!("invalid paper payload: {e}")))?
                } else {
                    serde_json::from_value(Value::Object(req.input.clone()))
                        .map_err(|e| SdkError::invalid(format!("invalid paper payload: {e}")))?
                };
                let saved = self.store.upsert_paper(paper)?;
                metadata.insert("id".to_string(), Value::String(saved.id.clone()));
                metadata.insert(
                    "cite_key".to_string(),
                    Value::String(saved.cite_key.clone()),
                );
                metadata.insert("paper".to_string(), serde_json::to_value(&saved)?);
            }
            "library.delete" => {
                let id = required_string(req, &["id", "paper_id"])?;
                self.store.delete_paper(&id)?;
                metadata.insert("deleted".to_string(), Value::Bool(true));
                metadata.insert("id".to_string(), Value::String(id));
            }
            "library.set_flags" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let unread = optional_bool(req, &["unread"]);
                let starred = optional_bool(req, &["starred"]);
                let updated = self.store.set_paper_flags(&paper_id, unread, starred)?;
                metadata.insert("id".to_string(), Value::String(updated.id.clone()));
                metadata.insert("unread".to_string(), Value::Bool(updated.unread));
                metadata.insert("starred".to_string(), Value::Bool(updated.starred));
                metadata.insert("paper".to_string(), serde_json::to_value(&updated)?);
            }
            "library.pin_cite_key" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let cite_key = optional_string(req, &["cite_key"]).unwrap_or_default();
                let pinned = optional_bool(req, &["pinned"]).unwrap_or(true);
                let updated = self.store.pin_cite_key(&paper_id, &cite_key, pinned)?;
                metadata.insert(
                    "cite_key".to_string(),
                    Value::String(updated.cite_key.clone()),
                );
                metadata.insert(
                    "cite_key_pinned".to_string(),
                    Value::Bool(updated.cite_key_pinned),
                );
                metadata.insert("paper".to_string(), serde_json::to_value(&updated)?);
            }
            "library.add_attachment" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let src_path = required_string(req, &["path", "src_path"])?;
                let role =
                    optional_string(req, &["role"]).unwrap_or_else(|| "main_pdf".to_string());
                let mode = optional_string(req, &["mode"])
                    .map(|m| ArchiveMode::from_str_lossy(&m))
                    .unwrap_or_default();
                let attachment =
                    self.store
                        .add_attachment(&paper_id, Path::new(&src_path), &role, mode)?;
                if !attachment.abs_path.is_empty() && Path::new(&attachment.abs_path).is_file() {
                    let mut art_meta = Map::new();
                    art_meta.insert(
                        "paper_id".to_string(),
                        Value::String(attachment.paper_id.clone()),
                    );
                    art_meta.insert(
                        "rel_path".to_string(),
                        Value::String(attachment.rel_path.clone()),
                    );
                    let artifact = artifact_for_file_with_mode(
                        &attachment.role,
                        Path::new(&attachment.abs_path),
                        &attachment.mime,
                        art_meta,
                        ctx.hash_mode,
                    )?;
                    artifacts.push(artifact);
                }
                metadata.insert("attachment".to_string(), serde_json::to_value(&attachment)?);
            }
            "library.org_tree" => {
                let tree = self.store.org_tree()?;
                metrics.insert(
                    "folder_count".to_string(),
                    Value::from(tree.folders.len() as u64),
                );
                metrics.insert(
                    "paper_count".to_string(),
                    Value::from(tree.counts.total as u64),
                );
                metadata.insert("folders".to_string(), serde_json::to_value(&tree.folders)?);
                metadata.insert(
                    "memberships".to_string(),
                    serde_json::to_value(&tree.memberships)?,
                );
                metadata.insert("counts".to_string(), serde_json::to_value(&tree.counts)?);
                metadata.insert("org_tree".to_string(), serde_json::to_value(&tree)?);
            }
            "library.create_folder" => {
                let name = required_string(req, &["name"])?;
                let parent_id = optional_string(req, &["parent_id"]);
                let color = optional_string(req, &["color"]);
                let source =
                    optional_string(req, &["source"]).unwrap_or_else(|| "local".to_string());
                let external_key = optional_string(req, &["external_key"]).unwrap_or_default();
                let folder = self.store.create_folder_with_meta(
                    &name,
                    parent_id.as_deref(),
                    color.as_deref(),
                    &source,
                    &external_key,
                )?;
                metadata.insert("folder".to_string(), serde_json::to_value(&folder)?);
            }
            "library.rename_folder" => {
                let folder_id = required_string(req, &["folder_id", "id"])?;
                let name = required_string(req, &["name"])?;
                let color = optional_string(req, &["color"]);
                let folder = self
                    .store
                    .rename_folder(&folder_id, &name, color.as_deref())?;
                metadata.insert("folder".to_string(), serde_json::to_value(&folder)?);
            }
            "library.delete_folder" => {
                let folder_id = required_string(req, &["folder_id", "id"])?;
                self.store.delete_folder(&folder_id)?;
                metadata.insert("deleted".to_string(), Value::Bool(true));
                metadata.insert("folder_id".to_string(), Value::String(folder_id));
            }
            "library.assign_papers" => {
                let folder_id = required_string(req, &["folder_id"])?;
                let paper_ids = extract_paper_ids(req)?;
                let remove = optional_bool(req, &["remove"]).unwrap_or(false);
                let updated = self.store.assign_papers(&folder_id, &paper_ids, remove)?;
                metrics.insert("updated".to_string(), Value::from(updated as u64));
                metadata.insert("folder_id".to_string(), Value::String(folder_id));
                metadata.insert("updated".to_string(), Value::from(updated as u64));
                metadata.insert("remove".to_string(), Value::Bool(remove));
            }
            "library.unassign_papers" => {
                let folder_id = required_string(req, &["folder_id"])?;
                let paper_ids = extract_paper_ids(req)?;
                let removed = self.store.unassign_papers(&folder_id, &paper_ids)?;
                metrics.insert("removed".to_string(), Value::from(removed as u64));
                metrics.insert("updated".to_string(), Value::from(removed as u64));
                metadata.insert("folder_id".to_string(), Value::String(folder_id));
                metadata.insert("removed".to_string(), Value::from(removed as u64));
                metadata.insert("updated".to_string(), Value::from(removed as u64));
            }
            "library.note_get" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let note = self.store.get_note(&paper_id)?;
                metadata.insert("exists".to_string(), Value::Bool(note.exists));
                metadata.insert("path".to_string(), Value::String(note.path.clone()));
                metadata.insert("content".to_string(), Value::String(note.content.clone()));
                metadata.insert("note".to_string(), serde_json::to_value(&note)?);
            }
            "library.note_save" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let content = required_string_allow_empty(req, &["content"])?;
                let note = self.store.save_note(&paper_id, &content)?;
                metadata.insert("saved".to_string(), Value::Bool(true));
                metadata.insert("path".to_string(), Value::String(note.path.clone()));
                metadata.insert("note".to_string(), serde_json::to_value(&note)?);
            }
            "library.annotations_list" => {
                let paper_id = required_string(req, &["paper_id", "id"])?;
                let annotations = self.store.list_annotations(&paper_id)?;
                let count = annotations.len();
                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("paper_id".to_string(), Value::String(paper_id));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert(
                    "annotations".to_string(),
                    serde_json::to_value(&annotations)?,
                );
            }
            "library.annotation_upsert" => {
                let mut ann: Annotation = if let Some(nested) = req.input.get("annotation") {
                    serde_json::from_value(nested.clone()).map_err(|e| {
                        SdkError::invalid(format!("invalid annotation payload: {e}"))
                    })?
                } else {
                    serde_json::from_value(Value::Object(req.input.clone())).map_err(|e| {
                        SdkError::invalid(format!("invalid annotation payload: {e}"))
                    })?
                };
                let paper_id = optional_string(req, &["paper_id"])
                    .or_else(|| {
                        if !ann.paper_id.trim().is_empty() {
                            Some(ann.paper_id.trim().to_string())
                        } else {
                            None
                        }
                    })
                    .ok_or_else(|| {
                        SdkError::invalid("library.annotation_upsert requires `paper_id`")
                    })?;
                if req.input.get("annotation").is_none()
                    && req
                        .input
                        .get("annotation_id")
                        .and_then(Value::as_str)
                        .is_some()
                {
                    if let Some(aid) = optional_string(req, &["annotation_id"]) {
                        ann.id = aid;
                    }
                }
                let sync_to_note = optional_bool(req, &["sync_to_note"]).unwrap_or(false);
                let saved = self.store.upsert_annotation(&paper_id, ann, sync_to_note)?;
                metadata.insert("id".to_string(), Value::String(saved.id.clone()));
                metadata.insert(
                    "paper_id".to_string(),
                    Value::String(saved.paper_id.clone()),
                );
                metadata.insert("annotation".to_string(), serde_json::to_value(&saved)?);
            }
            "library.annotation_delete" => {
                let paper_id = required_string(req, &["paper_id"])?;
                let annotation_id = required_string(req, &["annotation_id", "annot_id", "id"])?;
                let deleted = self.store.delete_annotation(&paper_id, &annotation_id)?;
                metadata.insert("deleted".to_string(), Value::Bool(deleted));
                metadata.insert("paper_id".to_string(), Value::String(paper_id));
                metadata.insert("annotation_id".to_string(), Value::String(annotation_id));
            }
            "library.search" => {
                let query = optional_string(req, &["query", "q"]).unwrap_or_default();
                let limit = optional_usize(req, &["limit"]).unwrap_or(50);
                let evidence_limit = optional_usize(req, &["evidence_limit"]).unwrap_or(50);
                let bundle = self.store.search_library(&query, limit, evidence_limit)?;
                let paper_count = bundle.papers.len();
                let evidence_count = bundle.evidence.len();
                metrics.insert("paper_count".to_string(), Value::from(paper_count as u64));
                metrics.insert(
                    "evidence_count".to_string(),
                    Value::from(evidence_count as u64),
                );
                metadata.insert("query".to_string(), Value::String(query));
                metadata.insert("paper_count".to_string(), Value::from(paper_count as u64));
                metadata.insert(
                    "evidence_count".to_string(),
                    Value::from(evidence_count as u64),
                );
                metadata.insert("papers".to_string(), serde_json::to_value(&bundle.papers)?);
                metadata.insert(
                    "evidence".to_string(),
                    serde_json::to_value(&bundle.evidence)?,
                );
            }
            "library.find_duplicates" => {
                let duplicates = self.store.find_duplicates()?;
                let count = duplicates.len();
                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("duplicates".to_string(), serde_json::to_value(&duplicates)?);
            }
            "library.ignore_duplicate" => {
                let a = required_string(req, &["primary_id", "paper_a"])?;
                let b = required_string(req, &["secondary_id", "paper_b"])?;
                let reason = optional_string(req, &["reason"]).unwrap_or_default();
                self.store.ignore_duplicate(&a, &b, &reason)?;
                metadata.insert("ignored".to_string(), Value::Bool(true));
                metadata.insert("paper_a".to_string(), Value::String(a));
                metadata.insert("paper_b".to_string(), Value::String(b));
            }
            "library.merge" => {
                let primary_id = required_string(req, &["primary_id"])?;
                let secondary_id = required_string(req, &["secondary_id"])?;
                let opts = parse_merge_options(req)?;
                let merged = self.store.merge_papers(&primary_id, &secondary_id, opts)?;
                metadata.insert("primary_id".to_string(), Value::String(primary_id));
                metadata.insert("secondary_id".to_string(), Value::String(secondary_id));
                metadata.insert("paper".to_string(), serde_json::to_value(&merged)?);
            }
            "library.bib_exports" => {
                let exports = self.store.list_bib_exports()?;
                let count = exports.len();
                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("exports".to_string(), serde_json::to_value(&exports)?);
            }
            "library.register_bib_export" => {
                let folder_id = optional_string(req, &["folder_id"]);
                let output_path = optional_string(req, &["output_path", "path"])
                    .map(PathBuf::from)
                    .or_else(|| req.output_dir.as_ref().map(|dir| dir.join("refs.bib")))
                    .ok_or_else(|| {
                        SdkError::invalid(
                            "library.register_bib_export requires `output_path` (or `output_dir`)",
                        )
                    })?;
                let target = self
                    .store
                    .register_bib_export(folder_id.as_deref(), &output_path)?;
                if output_path.is_file() {
                    let mut art_meta = Map::new();
                    art_meta.insert("export_id".to_string(), Value::String(target.id.clone()));
                    if !target.folder_id.is_empty() {
                        art_meta.insert(
                            "folder_id".to_string(),
                            Value::String(target.folder_id.clone()),
                        );
                    }
                    let artifact = artifact_for_file_with_mode(
                        "citations",
                        &output_path,
                        "application/x-bibtex",
                        art_meta,
                        ctx.hash_mode,
                    )?;
                    artifacts.push(artifact);
                }
                metadata.insert("export".to_string(), serde_json::to_value(&target)?);
            }
            other => {
                return Err(SdkError::invalid(format!(
                    "unsupported library operation `{other}`"
                )));
            }
        }

        let mut done_payload = Map::new();
        done_payload.insert(
            "operation".to_string(),
            Value::String(req.operation.clone()),
        );
        done_payload.insert("artifacts".to_string(), Value::from(artifacts.len() as u64));
        ctx.emit(&req.operation, EVENT_STATE_DONE, done_payload);

        Ok(ctx.finish_ok(artifacts, metrics, Vec::new(), metadata))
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

fn required_string(req: &ToolRequest, keys: &[&str]) -> Result<String, SdkError> {
    optional_string(req, keys).ok_or_else(|| {
        SdkError::invalid(format!(
            "{} requires `{}`",
            req.operation,
            keys.first().copied().unwrap_or("id")
        ))
    })
}

fn required_string_allow_empty(req: &ToolRequest, keys: &[&str]) -> Result<String, SdkError> {
    for key in keys {
        if let Some(val) = req.input.get(*key).and_then(Value::as_str) {
            return Ok(val.to_string());
        }
    }
    for key in keys {
        if let Some(val) = req.options.get(*key).and_then(Value::as_str) {
            return Ok(val.to_string());
        }
    }
    Err(SdkError::invalid(format!(
        "{} requires `{}`",
        req.operation,
        keys.first().copied().unwrap_or("content")
    )))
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

fn optional_usize(req: &ToolRequest, keys: &[&str]) -> Option<usize> {
    for key in keys {
        if let Some(v) = req.input.get(*key).and_then(Value::as_u64) {
            return Some(v as usize);
        }
    }
    for key in keys {
        if let Some(v) = req.options.get(*key).and_then(Value::as_u64) {
            return Some(v as usize);
        }
    }
    None
}

fn extract_paper_ids(req: &ToolRequest) -> Result<Vec<String>, SdkError> {
    if let Some(arr) = req.input.get("paper_ids").and_then(Value::as_array) {
        let ids: Vec<String> = arr
            .iter()
            .filter_map(Value::as_str)
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .collect();
        return Ok(ids);
    }
    if let Some(single) = optional_string(req, &["paper_id", "id"]) {
        return Ok(vec![single]);
    }
    Err(SdkError::invalid(format!(
        "{} requires `paper_ids` array (or `paper_id`)",
        req.operation
    )))
}

fn parse_list_options(req: &ToolRequest) -> Result<ListOptions, SdkError> {
    let mut merged = req.options.clone();
    for (k, v) in &req.input {
        merged.insert(k.clone(), v.clone());
    }
    serde_json::from_value(Value::Object(merged))
        .map_err(|e| SdkError::invalid(format!("invalid list options: {e}")))
}

fn parse_merge_options(req: &ToolRequest) -> Result<MergeOptions, SdkError> {
    let mut merged = req.options.clone();
    if let Some(Value::Object(nested)) = req.input.get("options") {
        for (k, v) in nested {
            merged.insert(k.clone(), v.clone());
        }
    }
    for key in [
        "prefer_secondary_title",
        "prefer_secondary_venue",
        "keep_secondary_as_alias",
    ] {
        if let Some(v) = req.input.get(key) {
            merged.insert(key.to_string(), v.clone());
        }
    }
    serde_json::from_value(Value::Object(merged))
        .map_err(|e| SdkError::invalid(format!("invalid merge options: {e}")))
}
