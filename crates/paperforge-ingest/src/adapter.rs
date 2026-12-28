//! PaperForge SDK Protocol 0.1.0 [`ToolAdapter`] exposing [`IngestPipeline`]
//! under tool `"ingest"` with streaming stage events (`parse`, `resolve`, `archive`)
//! and SHA-256 verified `source_pdf` artifacts.

use crate::pipeline::{ClipperRequest, IngestOptions, IngestPipeline};
use crate::resolver::Resolver;
use paperforge_library::{ArchiveMode, LibraryStore};
use paperforge_sdk::artifacts::artifact_for_file_with_mode;
use paperforge_sdk::{
    Artifact, RunContext, RunResult, SdkError, ToolAdapter, ToolCapability, ToolRequest,
    EVENT_STATE_DONE, EVENT_STATE_STARTED, PROTOCOL_VERSION,
};
use serde_json::{Map, Value};
use std::path::Path;
use std::sync::Arc;

/// Protocol 0.1.0 operations exposed by [`IngestAdapter`].
pub const INGEST_OPERATIONS: &[&str] = &[
    "ingest.pdf",
    "ingest.clipper_preview",
    "ingest.clipper_save",
    "ingest.batch",
    "ingest.enrich",
    "ingest.search_online",
];

/// In-process PaperForge SDK [`ToolAdapter`] wrapping [`IngestPipeline`].
#[derive(Debug, Clone)]
pub struct IngestAdapter {
    pipeline: Arc<IngestPipeline>,
}

impl IngestAdapter {
    pub fn new(pipeline: Arc<IngestPipeline>) -> Self {
        Self { pipeline }
    }

    pub fn with_store(store: Arc<LibraryStore>) -> Self {
        Self {
            pipeline: Arc::new(IngestPipeline::with_default_resolver(store)),
        }
    }

    pub fn with_store_and_resolver(store: Arc<LibraryStore>, resolver: Arc<Resolver>) -> Self {
        Self {
            pipeline: Arc::new(IngestPipeline::new(store, resolver)),
        }
    }

    pub fn pipeline(&self) -> &Arc<IngestPipeline> {
        &self.pipeline
    }
}

impl ToolAdapter for IngestAdapter {
    fn tool_name(&self) -> &str {
        "ingest"
    }

    fn capability(&self) -> ToolCapability {
        let mut details = Map::new();
        details.insert(
            "root_dir".to_string(),
            Value::String(
                self.pipeline
                    .store()
                    .root_dir()
                    .to_string_lossy()
                    .into_owned(),
            ),
        );
        details.insert(
            "easyscholar_endpoint".to_string(),
            Value::String(
                self.pipeline
                    .resolver()
                    .config()
                    .easyscholar_base_url
                    .clone(),
            ),
        );
        details.insert(
            "unpaywall_configured".to_string(),
            Value::Bool(
                !self
                    .pipeline
                    .resolver()
                    .config()
                    .unpaywall_email
                    .trim()
                    .is_empty(),
            ),
        );

        ToolCapability {
            protocol_version: PROTOCOL_VERSION.to_string(),
            tool: "ingest".to_string(),
            tool_version: env!("CARGO_PKG_VERSION").to_string(),
            operations: INGEST_OPERATIONS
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
            "ingest.pdf" => {
                let pdf_path_str = required_string(req, &["path", "pdf_path", "file"])?;
                let opts = parse_ingest_options(req);
                let src_path = Path::new(&pdf_path_str);

                let result = {
                    let mut emit = |stage: &str, state: &str, payload: Map<String, Value>| {
                        ctx.emit(stage, state, payload);
                    };
                    self.pipeline
                        .ingest_pdf_with_hook(src_path, &opts, &mut emit)?
                };

                ctx.check_cancelled()?;

                // Attach `source_pdf` artifact with streaming SHA-256 (preferring archived path).
                let artifact_path = if !result.paper.pdf_path.is_empty()
                    && Path::new(&result.paper.pdf_path).is_file()
                {
                    Path::new(&result.paper.pdf_path)
                } else {
                    src_path
                };
                if artifact_path.is_file() {
                    let mut art_meta = Map::new();
                    art_meta.insert(
                        "paper_id".to_string(),
                        Value::String(result.paper.id.clone()),
                    );
                    art_meta.insert(
                        "cite_key".to_string(),
                        Value::String(result.paper.cite_key.clone()),
                    );
                    art_meta.insert(
                        "original_path".to_string(),
                        Value::String(pdf_path_str.clone()),
                    );
                    let artifact = artifact_for_file_with_mode(
                        "source_pdf",
                        artifact_path,
                        "application/pdf",
                        art_meta,
                        ctx.hash_mode,
                    )?;
                    artifacts.push(artifact);
                }

                metrics.insert(
                    "was_duplicate".to_string(),
                    Value::Bool(result.was_duplicate),
                );
                metrics.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );

                metadata.insert("id".to_string(), Value::String(result.paper.id.clone()));
                metadata.insert(
                    "cite_key".to_string(),
                    Value::String(result.paper.cite_key.clone()),
                );
                metadata.insert("paper".to_string(), serde_json::to_value(&result.paper)?);
                metadata.insert(
                    "duplicate".to_string(),
                    serde_json::to_value(&result.duplicate)?,
                );
                metadata.insert(
                    "was_duplicate".to_string(),
                    Value::Bool(result.was_duplicate),
                );
                metadata.insert(
                    "needs_first_page_ocr".to_string(),
                    Value::Bool(result.needs_first_page_ocr),
                );
                metadata.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );
                metadata.insert(
                    "sources".to_string(),
                    serde_json::to_value(&result.sources)?,
                );
                metadata.insert(
                    "pdf_urls".to_string(),
                    serde_json::to_value(&result.pdf_urls)?,
                );
            }
            "ingest.clipper_preview" => {
                let clip_req = parse_clipper_request(req)?;
                let preview = {
                    let mut emit = |stage: &str, state: &str, payload: Map<String, Value>| {
                        ctx.emit(stage, state, payload);
                    };
                    self.pipeline
                        .preview_clipper_page_with_hook(&clip_req, &mut emit)?
                };

                metrics.insert("confidence".to_string(), Value::from(preview.confidence));
                metadata.insert("paper".to_string(), serde_json::to_value(&preview.paper)?);
                metadata.insert(
                    "duplicate".to_string(),
                    serde_json::to_value(&preview.duplicate)?,
                );
                metadata.insert(
                    "pdf_urls".to_string(),
                    serde_json::to_value(&preview.pdf_urls)?,
                );
                metadata.insert(
                    "sources".to_string(),
                    serde_json::to_value(&preview.sources)?,
                );
                metadata.insert("confidence".to_string(), Value::from(preview.confidence));
            }
            "ingest.clipper_save" => {
                let clip_req = parse_clipper_request(req)?;
                let result = {
                    let mut emit = |stage: &str, state: &str, payload: Map<String, Value>| {
                        ctx.emit(stage, state, payload);
                    };
                    self.pipeline
                        .ingest_clipper_page_with_hook(&clip_req, &mut emit)?
                };

                metrics.insert(
                    "was_duplicate".to_string(),
                    Value::Bool(result.was_duplicate),
                );
                metrics.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );

                metadata.insert("id".to_string(), Value::String(result.paper.id.clone()));
                metadata.insert(
                    "cite_key".to_string(),
                    Value::String(result.paper.cite_key.clone()),
                );
                metadata.insert("paper".to_string(), serde_json::to_value(&result.paper)?);
                metadata.insert(
                    "duplicate".to_string(),
                    serde_json::to_value(&result.duplicate)?,
                );
                metadata.insert(
                    "was_duplicate".to_string(),
                    Value::Bool(result.was_duplicate),
                );
                metadata.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );
                metadata.insert(
                    "sources".to_string(),
                    serde_json::to_value(&result.sources)?,
                );
                metadata.insert(
                    "pdf_urls".to_string(),
                    serde_json::to_value(&result.pdf_urls)?,
                );
            }
            "ingest.batch" => {
                let raw_text = required_string(req, &["text", "raw_text", "content"])?;
                let opts = parse_ingest_options(req);

                let batch = {
                    let mut emit = |stage: &str, state: &str, payload: Map<String, Value>| {
                        ctx.emit(stage, state, payload);
                    };
                    self.pipeline
                        .ingest_batch_text_with_hook(&raw_text, &opts, &mut emit)?
                };

                let papers: Vec<_> = batch.results.iter().map(|r| &r.paper).collect();

                metrics.insert("total".to_string(), Value::from(batch.total as u64));
                metrics.insert("imported".to_string(), Value::from(batch.imported as u64));
                metrics.insert(
                    "duplicates".to_string(),
                    Value::from(batch.duplicates as u64),
                );

                metadata.insert(
                    "format".to_string(),
                    Value::String(batch.format.as_str().to_string()),
                );
                metadata.insert("total".to_string(), Value::from(batch.total as u64));
                metadata.insert("imported".to_string(), Value::from(batch.imported as u64));
                metadata.insert(
                    "duplicates".to_string(),
                    Value::from(batch.duplicates as u64),
                );
                metadata.insert("papers".to_string(), serde_json::to_value(&papers)?);
                metadata.insert("results".to_string(), serde_json::to_value(&batch.results)?);
            }
            "ingest.enrich" => {
                let paper_id = required_string(req, &["paper_id", "id", "key"])?;
                let result = {
                    let mut emit = |stage: &str, state: &str, payload: Map<String, Value>| {
                        ctx.emit(stage, state, payload);
                    };
                    self.pipeline.enrich_paper_with_hook(&paper_id, &mut emit)?
                };

                metrics.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );

                metadata.insert("id".to_string(), Value::String(result.paper.id.clone()));
                metadata.insert(
                    "cite_key".to_string(),
                    Value::String(result.paper.cite_key.clone()),
                );
                metadata.insert("paper".to_string(), serde_json::to_value(&result.paper)?);
                metadata.insert(
                    "remote_enriched".to_string(),
                    Value::Bool(result.remote_enriched),
                );
                metadata.insert(
                    "sources".to_string(),
                    serde_json::to_value(&result.sources)?,
                );
                metadata.insert(
                    "pdf_urls".to_string(),
                    serde_json::to_value(&result.pdf_urls)?,
                );
            }
            "ingest.search_online" => {
                let query = required_string(req, &["query", "q"])?;
                let limit = optional_usize(req, &["limit"]).unwrap_or(8).clamp(1, 20);
                let results = self.pipeline.resolver().search_online(&query, limit)?;
                let papers: Vec<_> = results.iter().map(|r| &r.paper).collect();
                let count = results.len();

                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("query".to_string(), Value::String(query));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("papers".to_string(), serde_json::to_value(&papers)?);
                metadata.insert("results".to_string(), serde_json::to_value(&results)?);
            }
            other => {
                return Err(SdkError::invalid(format!(
                    "unsupported ingest operation `{other}`"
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
            keys.first().copied().unwrap_or("input")
        ))
    })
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

fn optional_string_list(req: &ToolRequest, keys: &[&str]) -> Vec<String> {
    for key in keys {
        if let Some(arr) = req.input.get(*key).and_then(Value::as_array) {
            return arr
                .iter()
                .filter_map(Value::as_str)
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .collect();
        }
        if let Some(arr) = req.options.get(*key).and_then(Value::as_array) {
            return arr
                .iter()
                .filter_map(Value::as_str)
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .collect();
        }
    }
    Vec::new()
}

fn parse_ingest_options(req: &ToolRequest) -> IngestOptions {
    let folder_id = optional_string(req, &["folder_id"]).unwrap_or_default();
    let archive_mode = optional_string(req, &["archive_mode", "mode"])
        .map(|s| ArchiveMode::from_str_lossy(&s))
        .unwrap_or_default();
    let skip_remote = optional_bool(req, &["skip_remote"]).unwrap_or(false);
    let force_duplicate = optional_bool(req, &["force_duplicate"]).unwrap_or(false);
    IngestOptions {
        folder_id,
        archive_mode,
        skip_remote,
        force_duplicate,
    }
}

fn parse_clipper_request(req: &ToolRequest) -> Result<ClipperRequest, SdkError> {
    let url = optional_string(req, &["url", "page_url"]).unwrap_or_default();
    let html = optional_string(req, &["html", "raw_html"]).unwrap_or_default();
    let title = optional_string(req, &["title"]).unwrap_or_default();
    if url.is_empty() && html.is_empty() && title.is_empty() {
        return Err(SdkError::invalid(format!(
            "{} requires at least one of `url`, `html`, or `title`",
            req.operation
        )));
    }
    let pdf_url = optional_string(req, &["pdf_url"]).unwrap_or_default();
    let folder_id = optional_string(req, &["folder_id"]).unwrap_or_default();
    let tags = optional_string_list(req, &["tags"]);
    let force_duplicate = optional_bool(req, &["force_duplicate"]).unwrap_or(false);
    let skip_remote = optional_bool(req, &["skip_remote"]).unwrap_or(false);
    Ok(ClipperRequest {
        url,
        html,
        title,
        pdf_url,
        folder_id,
        tags,
        force_duplicate,
        skip_remote,
    })
}
