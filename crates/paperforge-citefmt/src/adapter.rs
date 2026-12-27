//! PaperForge SDK Protocol 0.1.0 [`ToolAdapter`] exposing citation formatting,
//! inline rendering, bibliographic export, and runtime `.csl` registration.

use crate::export::{export_bibtex, export_csl_json, export_endnote, export_ris};
use crate::styles::{OutputFormat, StyleRegistry};
use crate::CiteFmtError;
use paperforge_library::{LibraryStore, Paper};
use paperforge_sdk::artifacts::artifact_for_file_with_mode;
use paperforge_sdk::{
    Artifact, RunContext, RunResult, SdkError, ToolAdapter, ToolCapability, ToolRequest,
    EVENT_STATE_DONE, EVENT_STATE_STARTED, PROTOCOL_VERSION,
};
use serde_json::{Map, Value};
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;

pub const CITE_OPERATIONS: &[&str] = &[
    "cite.styles",
    "cite.format",
    "cite.inline",
    "cite.export",
    "cite.register_csl",
];

/// In-process PaperForge SDK [`ToolAdapter`] for the `"cite"` tool.
#[derive(Debug, Clone)]
pub struct CiteAdapter {
    store: Arc<LibraryStore>,
    registry: Arc<StyleRegistry>,
}

impl CiteAdapter {
    pub fn new(store: Arc<LibraryStore>, registry: Arc<StyleRegistry>) -> Self {
        Self { store, registry }
    }

    pub fn with_default_registry(store: Arc<LibraryStore>) -> Self {
        Self::new(store, Arc::new(StyleRegistry::new()))
    }

    pub fn store(&self) -> &Arc<LibraryStore> {
        &self.store
    }

    pub fn registry(&self) -> &Arc<StyleRegistry> {
        &self.registry
    }

    fn resolve_papers(&self, req: &ToolRequest) -> Result<Vec<Paper>, SdkError> {
        if let Some(raw_papers) = req.input.get("papers") {
            let mut papers: Vec<Paper> = serde_json::from_value(raw_papers.clone())
                .map_err(|e| SdkError::invalid(format!("invalid `papers` payload: {e}")))?;
            for paper in &mut papers {
                paper.normalize();
            }
            return Ok(papers);
        }

        if let Some(raw_paper) = req.input.get("paper") {
            let mut paper: Paper = serde_json::from_value(raw_paper.clone())
                .map_err(|e| SdkError::invalid(format!("invalid `paper` payload: {e}")))?;
            paper.normalize();
            return Ok(vec![paper]);
        }

        let ids = if let Some(arr) = req.input.get("paper_ids").and_then(Value::as_array) {
            arr.iter()
                .filter_map(Value::as_str)
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .collect::<Vec<_>>()
        } else if let Some(single) = optional_string(req, &["paper_id", "id"]) {
            vec![single]
        } else {
            return Err(SdkError::invalid(format!(
                "{} requires `paper_ids` or `papers`",
                req.operation
            )));
        };

        let mut papers = Vec::with_capacity(ids.len());
        for id in ids {
            let found = match self.store.get_paper(&id)? {
                Some(p) => Some(p),
                None => self.store.resolve_paper(&id)?,
            };
            let paper =
                found.ok_or_else(|| SdkError::NotFound(format!("paper not found: {id}")))?;
            papers.push(paper);
        }
        Ok(papers)
    }
}

impl ToolAdapter for CiteAdapter {
    fn tool_name(&self) -> &str {
        "cite"
    }

    fn capability(&self) -> ToolCapability {
        let styles = self.registry.list_styles();
        let mut details = Map::new();
        details.insert("style_count".to_string(), Value::from(styles.len() as u64));
        details.insert(
            "default_style".to_string(),
            Value::String("gbt7714-2025".to_string()),
        );
        details.insert(
            "export_formats".to_string(),
            serde_json::json!(["bibtex", "ris", "csl-json", "endnote"]),
        );

        ToolCapability {
            protocol_version: PROTOCOL_VERSION.to_string(),
            tool: "cite".to_string(),
            tool_version: env!("CARGO_PKG_VERSION").to_string(),
            operations: CITE_OPERATIONS.iter().map(|op| (*op).to_string()).collect(),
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
            "cite.styles" => {
                let styles = self.registry.list_styles();
                let count = styles.len();
                metrics.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("count".to_string(), Value::from(count as u64));
                metadata.insert("styles".to_string(), serde_json::to_value(&styles)?);
            }
            "cite.format" => {
                let papers = self.resolve_papers(req)?;
                let style = optional_string(req, &["style", "style_id"])
                    .unwrap_or_else(|| "gbt7714-2025".to_string());
                let format_raw = optional_string(req, &["format", "output_format"])
                    .unwrap_or_else(|| "plain".to_string());
                let out_fmt = OutputFormat::parse(&format_raw)?;
                let all_formats = optional_bool(req, &["all_formats"]).unwrap_or(false);

                let canonical_style = self
                    .registry
                    .resolve_style_id(&style)
                    .unwrap_or_else(|| style.clone());

                metrics.insert("count".to_string(), Value::from(papers.len() as u64));
                metadata.insert("count".to_string(), Value::from(papers.len() as u64));
                metadata.insert("style_id".to_string(), Value::String(canonical_style));
                metadata.insert(
                    "format".to_string(),
                    Value::String(out_fmt.as_str().to_string()),
                );

                if all_formats {
                    let plain =
                        self.registry
                            .format_bibliography(&papers, &style, OutputFormat::Plain)?;
                    let markdown = self.registry.format_bibliography(
                        &papers,
                        &style,
                        OutputFormat::Markdown,
                    )?;
                    let html =
                        self.registry
                            .format_bibliography(&papers, &style, OutputFormat::Html)?;
                    let rtf =
                        self.registry
                            .format_bibliography(&papers, &style, OutputFormat::Rtf)?;

                    let content = match out_fmt {
                        OutputFormat::Plain => plain.clone(),
                        OutputFormat::Markdown => markdown.clone(),
                        OutputFormat::Html => html.clone(),
                        OutputFormat::Rtf => rtf.clone(),
                    };

                    metadata.insert("content".to_string(), Value::String(content));
                    metadata.insert("plain".to_string(), Value::String(plain));
                    metadata.insert("markdown".to_string(), Value::String(markdown));
                    metadata.insert("html".to_string(), Value::String(html));
                    metadata.insert("rtf".to_string(), Value::String(rtf));
                } else {
                    let content = self
                        .registry
                        .format_bibliography(&papers, &style, out_fmt)?;
                    metadata.insert(out_fmt.as_str().to_string(), Value::String(content.clone()));
                    metadata.insert("content".to_string(), Value::String(content));
                }
            }
            "cite.inline" => {
                let papers = self.resolve_papers(req)?;
                let style = optional_string(req, &["style", "style_id"])
                    .unwrap_or_else(|| "gbt7714-2025".to_string());
                let format_raw = optional_string(req, &["format", "output_format"])
                    .unwrap_or_else(|| "plain".to_string());
                let out_fmt = OutputFormat::parse(&format_raw)?;
                let all_formats = optional_bool(req, &["all_formats"]).unwrap_or(false);
                let numbers = extract_numbers(req);

                let canonical_style = self
                    .registry
                    .resolve_style_id(&style)
                    .unwrap_or_else(|| style.clone());

                metrics.insert("count".to_string(), Value::from(papers.len() as u64));
                metadata.insert("count".to_string(), Value::from(papers.len() as u64));
                metadata.insert("style_id".to_string(), Value::String(canonical_style));
                metadata.insert(
                    "format".to_string(),
                    Value::String(out_fmt.as_str().to_string()),
                );

                if all_formats {
                    let plain = self.registry.format_inline(
                        &papers,
                        &style,
                        &numbers,
                        OutputFormat::Plain,
                    )?;
                    let markdown = self.registry.format_inline(
                        &papers,
                        &style,
                        &numbers,
                        OutputFormat::Markdown,
                    )?;
                    let html = self.registry.format_inline(
                        &papers,
                        &style,
                        &numbers,
                        OutputFormat::Html,
                    )?;
                    let rtf = self.registry.format_inline(
                        &papers,
                        &style,
                        &numbers,
                        OutputFormat::Rtf,
                    )?;
                    let content = match out_fmt {
                        OutputFormat::Plain => plain.clone(),
                        OutputFormat::Markdown => markdown.clone(),
                        OutputFormat::Html => html.clone(),
                        OutputFormat::Rtf => rtf.clone(),
                    };
                    metadata.insert("content".to_string(), Value::String(content));
                    metadata.insert("plain".to_string(), Value::String(plain));
                    metadata.insert("markdown".to_string(), Value::String(markdown));
                    metadata.insert("html".to_string(), Value::String(html));
                    metadata.insert("rtf".to_string(), Value::String(rtf));
                } else {
                    let content = self
                        .registry
                        .format_inline(&papers, &style, &numbers, out_fmt)?;
                    metadata.insert(out_fmt.as_str().to_string(), Value::String(content.clone()));
                    metadata.insert("content".to_string(), Value::String(content));
                }
            }
            "cite.export" => {
                let papers = self.resolve_papers(req)?;
                let format_raw = optional_string(req, &["format", "export_format"])
                    .unwrap_or_else(|| "bibtex".to_string());

                let (content, norm_format, ext, media_type) =
                    match format_raw.trim().to_ascii_lowercase().as_str() {
                        "" | "bib" | "bibtex" => (
                            export_bibtex(&papers),
                            "bibtex",
                            "bib",
                            "application/x-bibtex",
                        ),
                        "ris" => (
                            export_ris(&papers),
                            "ris",
                            "ris",
                            "application/x-research-info-systems",
                        ),
                        "csl" | "csl-json" | "csl_json" | "csljson" | "json" => (
                            export_csl_json(&papers)?,
                            "csl-json",
                            "json",
                            "application/vnd.citationstyles.csl+json",
                        ),
                        "enw" | "endnote" | "refer" => (
                            export_endnote(&papers),
                            "endnote",
                            "enw",
                            "application/x-endnote-refer",
                        ),
                        other => {
                            return Err(CiteFmtError::InvalidFormat(other.to_string()).into());
                        }
                    };

                metrics.insert("count".to_string(), Value::from(papers.len() as u64));
                metrics.insert("bytes".to_string(), Value::from(content.len() as u64));
                metadata.insert("count".to_string(), Value::from(papers.len() as u64));
                metadata.insert("format".to_string(), Value::String(norm_format.to_string()));
                metadata.insert("content".to_string(), Value::String(content.clone()));

                let output_dir = req
                    .output_dir
                    .clone()
                    .or_else(|| optional_string(req, &["output_dir"]).map(PathBuf::from));
                if let Some(dir) = output_dir {
                    fs::create_dir_all(&dir)?;
                    let out_path = dir.join(format!("citations.{ext}"));
                    fs::write(&out_path, content.as_bytes())?;

                    let mut art_meta = Map::new();
                    art_meta.insert("format".to_string(), Value::String(norm_format.to_string()));
                    art_meta.insert("count".to_string(), Value::from(papers.len() as u64));
                    let artifact = artifact_for_file_with_mode(
                        "citations",
                        &out_path,
                        media_type,
                        art_meta,
                        ctx.hash_mode,
                    )?;
                    artifacts.push(artifact);
                    metadata.insert(
                        "path".to_string(),
                        Value::String(out_path.to_string_lossy().into_owned()),
                    );
                }
            }
            "cite.register_csl" => {
                let xml = if let Some(inline_xml) = optional_string(req, &["xml"]) {
                    inline_xml
                } else if let Some(path) = optional_string(req, &["path"]) {
                    fs::read_to_string(&path)?
                } else {
                    return Err(SdkError::invalid(
                        "cite.register_csl requires `xml` or `path`",
                    ));
                };

                let meta = self.registry.register_csl(&xml)?;
                metadata.insert("style_id".to_string(), Value::String(meta.id.clone()));
                metadata.insert("style".to_string(), serde_json::to_value(&meta)?);
            }
            other => {
                return Err(SdkError::invalid(format!(
                    "unsupported cite operation `{other}`"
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

fn extract_numbers(req: &ToolRequest) -> Vec<usize> {
    let arr = req
        .input
        .get("numbers")
        .and_then(Value::as_array)
        .or_else(|| req.options.get("numbers").and_then(Value::as_array));
    match arr {
        Some(items) => items
            .iter()
            .filter_map(Value::as_u64)
            .filter(|&n| n > 0)
            .map(|n| n as usize)
            .collect(),
        None => Vec::new(),
    }
}
