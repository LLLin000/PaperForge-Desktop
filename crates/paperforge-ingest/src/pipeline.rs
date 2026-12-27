//! Zero-orphan ingest pipeline orchestrating local PDF/HTML/batch parsing,
//! federated remote enrichment, EasyScholar `.cc` metrics, 4-level duplicate
//! checks, human-readable PDF archiving, and SQLite persistence.

use crate::formats::{parse_batch_input, InputFormat};
use crate::htmlmeta::extract_html_metadata;
use crate::pdfmeta::parse_pdf_file;
use crate::resolver::{merge_paper_enrichment, ResolvedPaper, Resolver, ResolverConfig};
use crate::IngestError;
use paperforge_library::{compute_file_sha256, ArchiveMode, DedupCandidate, LibraryStore, Paper};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::path::Path;
use std::sync::Arc;

/// Controls folder assignment, file archiving mode, remote lookup, and duplicate behavior.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct IngestOptions {
    #[serde(default)]
    pub folder_id: String,
    #[serde(default)]
    pub archive_mode: ArchiveMode,
    #[serde(default)]
    pub skip_remote: bool,
    #[serde(default)]
    pub force_duplicate: bool,
}

/// Outcome of ingesting or enriching a single paper.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct IngestResult {
    pub paper: Paper,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub duplicate: Option<DedupCandidate>,
    pub was_duplicate: bool,
    pub needs_first_page_ocr: bool,
    pub remote_enriched: bool,
    pub sources: Vec<String>,
    pub pdf_urls: Vec<String>,
}

/// Input payload from the browser Clipper extension or desktop URL clipper.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ClipperRequest {
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub html: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub pdf_url: String,
    #[serde(default)]
    pub folder_id: String,
    #[serde(default)]
    pub tags: Vec<String>,
    #[serde(default)]
    pub force_duplicate: bool,
    #[serde(default)]
    pub skip_remote: bool,
}

/// Non-mutating Clipper preview returned before the user clicks Save.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ClipperPreview {
    pub paper: Paper,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub duplicate: Option<DedupCandidate>,
    pub pdf_urls: Vec<String>,
    pub sources: Vec<String>,
    pub confidence: f64,
}

/// Summary of a multi-record batch ingest operation.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct BatchIngestResult {
    pub format: InputFormat,
    pub total: usize,
    pub imported: usize,
    pub duplicates: usize,
    pub results: Vec<IngestResult>,
}

/// Callback signature used internally by [`crate::IngestAdapter`] to emit streaming stage events.
pub(crate) type StageHook<'a> = &'a mut dyn FnMut(&str, &str, Map<String, Value>);

/// End-to-end zero-orphan ingest pipeline bound to a [`LibraryStore`] and [`Resolver`].
#[derive(Debug, Clone)]
pub struct IngestPipeline {
    store: Arc<LibraryStore>,
    resolver: Arc<Resolver>,
}

impl IngestPipeline {
    pub fn new(store: Arc<LibraryStore>, resolver: Arc<Resolver>) -> Self {
        Self { store, resolver }
    }

    pub fn with_default_resolver(store: Arc<LibraryStore>) -> Self {
        Self {
            store,
            resolver: Arc::new(Resolver::new(ResolverConfig::default())),
        }
    }

    pub fn store(&self) -> &Arc<LibraryStore> {
        &self.store
    }

    pub fn resolver(&self) -> &Arc<Resolver> {
        &self.resolver
    }

    /// Ingests a local PDF file with zero-orphan fallback, optional remote metadata/IF
    /// enrichment, 4-level dedup check, human-readable archiving, and SQLite persistence.
    pub fn ingest_pdf(
        &self,
        pdf_path: &Path,
        opts: &IngestOptions,
    ) -> Result<IngestResult, IngestError> {
        let mut noop = |_stage: &str, _state: &str, _payload: Map<String, Value>| {};
        self.ingest_pdf_with_hook(pdf_path, opts, &mut noop)
    }

    pub(crate) fn ingest_pdf_with_hook(
        &self,
        pdf_path: &Path,
        opts: &IngestOptions,
        hook: StageHook<'_>,
    ) -> Result<IngestResult, IngestError> {
        if !pdf_path.is_file() {
            return Err(IngestError::NotFound(format!(
                "PDF file not found: {}",
                pdf_path.display()
            )));
        }

        // Stage 1: parse
        let mut parse_start = Map::new();
        parse_start.insert(
            "path".to_string(),
            Value::String(pdf_path.to_string_lossy().into_owned()),
        );
        hook("parse", "started", parse_start);

        let (sha256, _file_bytes) = compute_file_sha256(pdf_path)?;
        let meta = parse_pdf_file(pdf_path)?;
        let filename = pdf_path
            .file_name()
            .and_then(|n| n.to_str())
            .unwrap_or("document.pdf");
        let title_from_fallback = meta.title.trim().is_empty();

        let mut paper = meta.to_paper(filename);
        paper.pdf_sha256 = sha256;
        paper.source_kind = "native_drop".to_string();

        let mut sources = meta.sources.clone();
        if title_from_fallback {
            push_unique(&mut sources, "pdf_filename");
        }
        let mut pdf_urls = Vec::new();
        let needs_first_page_ocr = meta.needs_first_page_ocr;

        let mut parse_done = Map::new();
        parse_done.insert(
            "has_text_layer".to_string(),
            Value::Bool(meta.has_text_layer),
        );
        parse_done.insert(
            "needs_first_page_ocr".to_string(),
            Value::Bool(needs_first_page_ocr),
        );
        parse_done.insert("doi".to_string(), Value::String(paper.doi.clone()));
        hook("parse", "done", parse_done);

        // Fast-path exact SHA-256 duplicate check before remote calls when not forced.
        if !opts.force_duplicate {
            if let Some(dup) = self.store.check_incoming_duplicate(&paper)? {
                if dup.level == 1 {
                    let existing = self
                        .store
                        .get_paper(&dup.primary_id)?
                        .unwrap_or_else(|| paper.clone());
                    return Ok(IngestResult {
                        paper: existing,
                        duplicate: Some(dup),
                        was_duplicate: true,
                        needs_first_page_ocr,
                        remote_enriched: false,
                        sources,
                        pdf_urls,
                    });
                }
            }
        }

        // Stage 2: resolve
        let mut resolve_start = Map::new();
        resolve_start.insert("skip_remote".to_string(), Value::Bool(opts.skip_remote));
        hook("resolve", "started", resolve_start);

        let mut remote_enriched = false;
        if !opts.skip_remote {
            remote_enriched = self.enrich_paper_in_memory(
                &mut paper,
                title_from_fallback,
                &mut sources,
                &mut pdf_urls,
            );
        }

        let mut resolve_done = Map::new();
        resolve_done.insert("remote_enriched".to_string(), Value::Bool(remote_enriched));
        resolve_done.insert(
            "sources".to_string(),
            Value::Array(sources.iter().cloned().map(Value::String).collect()),
        );
        hook("resolve", "done", resolve_done);

        // Full 4-level duplicate check (covers DOI / PMID / arXiv / CSTR / Preprint / Fuzzy title).
        let dup = self.store.check_incoming_duplicate(&paper)?;
        if let Some(cand) = dup.clone() {
            if !opts.force_duplicate {
                let existing = self
                    .store
                    .get_paper(&cand.primary_id)?
                    .unwrap_or_else(|| paper.clone());
                return Ok(IngestResult {
                    paper: existing,
                    duplicate: Some(cand),
                    was_duplicate: true,
                    needs_first_page_ocr,
                    remote_enriched,
                    sources,
                    pdf_urls,
                });
            }
        }

        // Stage 3: archive & persist
        let mut archive_start = Map::new();
        archive_start.insert(
            "archive_mode".to_string(),
            Value::String(opts.archive_mode.as_str().to_string()),
        );
        hook("archive", "started", archive_start);

        if !opts.folder_id.trim().is_empty() {
            paper.folder_ids.push(opts.folder_id.trim().to_string());
        }
        let saved = self.store.upsert_paper(paper)?;
        let attachment =
            self.store
                .add_attachment(&saved.id, pdf_path, "main_pdf", opts.archive_mode)?;
        let hydrated = self.store.get_paper(&saved.id)?.unwrap_or(saved);

        let mut archive_done = Map::new();
        archive_done.insert("paper_id".to_string(), Value::String(hydrated.id.clone()));
        archive_done.insert(
            "cite_key".to_string(),
            Value::String(hydrated.cite_key.clone()),
        );
        archive_done.insert("rel_path".to_string(), Value::String(attachment.rel_path));
        hook("archive", "done", archive_done);

        Ok(IngestResult {
            paper: hydrated,
            duplicate: dup,
            was_duplicate: false,
            needs_first_page_ocr,
            remote_enriched,
            sources,
            pdf_urls,
        })
    }

    /// Extracts Clipper metadata and runs a live non-mutating 4-level duplicate check.
    pub fn preview_clipper_page(
        &self,
        req: &ClipperRequest,
    ) -> Result<ClipperPreview, IngestError> {
        let mut noop = |_stage: &str, _state: &str, _payload: Map<String, Value>| {};
        self.preview_clipper_page_with_hook(req, &mut noop)
    }

    pub(crate) fn preview_clipper_page_with_hook(
        &self,
        req: &ClipperRequest,
        hook: StageHook<'_>,
    ) -> Result<ClipperPreview, IngestError> {
        let mut parse_start = Map::new();
        parse_start.insert("url".to_string(), Value::String(req.url.clone()));
        hook("parse", "started", parse_start);

        let mut extracted = extract_html_metadata(&req.url, &req.html);
        apply_clipper_overrides(req, &mut extracted.paper, &mut extracted.pdf_urls);

        let duplicate = self.store.check_incoming_duplicate(&extracted.paper)?;

        let mut parse_done = Map::new();
        parse_done.insert("confidence".to_string(), Value::from(extracted.confidence));
        parse_done.insert(
            "duplicate_found".to_string(),
            Value::Bool(duplicate.is_some()),
        );
        hook("parse", "done", parse_done);

        Ok(ClipperPreview {
            paper: extracted.paper,
            duplicate,
            pdf_urls: extracted.pdf_urls,
            sources: extracted.sources,
            confidence: extracted.confidence,
        })
    }

    /// Extracts, optionally enriches, checks duplicates, and persists a Clipper web page.
    pub fn ingest_clipper_page(&self, req: &ClipperRequest) -> Result<IngestResult, IngestError> {
        let mut noop = |_stage: &str, _state: &str, _payload: Map<String, Value>| {};
        self.ingest_clipper_page_with_hook(req, &mut noop)
    }

    pub(crate) fn ingest_clipper_page_with_hook(
        &self,
        req: &ClipperRequest,
        hook: StageHook<'_>,
    ) -> Result<IngestResult, IngestError> {
        let mut parse_start = Map::new();
        parse_start.insert("url".to_string(), Value::String(req.url.clone()));
        hook("parse", "started", parse_start);

        let mut extracted = extract_html_metadata(&req.url, &req.html);
        apply_clipper_overrides(req, &mut extracted.paper, &mut extracted.pdf_urls);
        let mut paper = extracted.paper;
        let mut sources = extracted.sources;
        let mut pdf_urls = extracted.pdf_urls;

        let mut parse_done = Map::new();
        parse_done.insert("title".to_string(), Value::String(paper.title.clone()));
        hook("parse", "done", parse_done);

        let mut resolve_start = Map::new();
        resolve_start.insert("skip_remote".to_string(), Value::Bool(req.skip_remote));
        hook("resolve", "started", resolve_start);

        let mut remote_enriched = false;
        if !req.skip_remote {
            remote_enriched =
                self.enrich_paper_in_memory(&mut paper, false, &mut sources, &mut pdf_urls);
        }

        let mut resolve_done = Map::new();
        resolve_done.insert("remote_enriched".to_string(), Value::Bool(remote_enriched));
        hook("resolve", "done", resolve_done);

        let dup = self.store.check_incoming_duplicate(&paper)?;
        if let Some(cand) = dup.clone() {
            if !req.force_duplicate {
                let existing = self
                    .store
                    .get_paper(&cand.primary_id)?
                    .unwrap_or_else(|| paper.clone());
                return Ok(IngestResult {
                    paper: existing,
                    duplicate: Some(cand),
                    was_duplicate: true,
                    needs_first_page_ocr: false,
                    remote_enriched,
                    sources,
                    pdf_urls,
                });
            }
        }

        hook("archive", "started", Map::new());
        if !req.folder_id.trim().is_empty() {
            paper.folder_ids.push(req.folder_id.trim().to_string());
        }
        let saved = self.store.upsert_paper(paper)?;

        let mut archive_done = Map::new();
        archive_done.insert("paper_id".to_string(), Value::String(saved.id.clone()));
        archive_done.insert(
            "cite_key".to_string(),
            Value::String(saved.cite_key.clone()),
        );
        hook("archive", "done", archive_done);

        Ok(IngestResult {
            paper: saved,
            duplicate: dup,
            was_duplicate: false,
            needs_first_page_ocr: false,
            remote_enriched,
            sources,
            pdf_urls,
        })
    }

    /// Parses and ingests batch text (BibTeX, RIS, CSL-JSON, EndNote, IDs, or reference lists).
    pub fn ingest_batch_text(
        &self,
        raw: &str,
        opts: &IngestOptions,
    ) -> Result<BatchIngestResult, IngestError> {
        let mut noop = |_stage: &str, _state: &str, _payload: Map<String, Value>| {};
        self.ingest_batch_text_with_hook(raw, opts, &mut noop)
    }

    pub(crate) fn ingest_batch_text_with_hook(
        &self,
        raw: &str,
        opts: &IngestOptions,
        hook: StageHook<'_>,
    ) -> Result<BatchIngestResult, IngestError> {
        hook("parse", "started", Map::new());
        let (parsed_papers, format) = parse_batch_input(raw)?;
        let total = parsed_papers.len();

        let mut parse_done = Map::new();
        parse_done.insert(
            "format".to_string(),
            Value::String(format.as_str().to_string()),
        );
        parse_done.insert("total".to_string(), Value::from(total as u64));
        hook("parse", "done", parse_done);

        let mut resolve_start = Map::new();
        resolve_start.insert("skip_remote".to_string(), Value::Bool(opts.skip_remote));
        hook("resolve", "started", resolve_start);

        let mut prepared: Vec<(Paper, bool, Vec<String>, Vec<String>)> = Vec::with_capacity(total);
        for mut paper in parsed_papers {
            let mut sources = vec![format!("batch_{}", format.as_str())];
            let mut pdf_urls = Vec::new();
            let mut remote_enriched = false;
            if !opts.skip_remote {
                remote_enriched =
                    self.enrich_paper_in_memory(&mut paper, false, &mut sources, &mut pdf_urls);
            }
            prepared.push((paper, remote_enriched, sources, pdf_urls));
        }

        let mut resolve_done = Map::new();
        resolve_done.insert("resolved".to_string(), Value::from(prepared.len() as u64));
        hook("resolve", "done", resolve_done);

        hook("archive", "started", Map::new());
        let mut imported = 0usize;
        let mut duplicates = 0usize;
        let mut results = Vec::with_capacity(total);

        for (mut paper, remote_enriched, sources, pdf_urls) in prepared {
            let dup = self.store.check_incoming_duplicate(&paper)?;
            if let Some(cand) = dup.clone() {
                if !opts.force_duplicate {
                    duplicates += 1;
                    let existing = self
                        .store
                        .get_paper(&cand.primary_id)?
                        .unwrap_or_else(|| paper.clone());
                    results.push(IngestResult {
                        paper: existing,
                        duplicate: Some(cand),
                        was_duplicate: true,
                        needs_first_page_ocr: false,
                        remote_enriched,
                        sources,
                        pdf_urls,
                    });
                    continue;
                }
            }

            if !opts.folder_id.trim().is_empty() {
                paper.folder_ids.push(opts.folder_id.trim().to_string());
            }
            let saved = self.store.upsert_paper(paper)?;
            imported += 1;
            results.push(IngestResult {
                paper: saved,
                duplicate: dup,
                was_duplicate: false,
                needs_first_page_ocr: false,
                remote_enriched,
                sources,
                pdf_urls,
            });
        }

        let mut archive_done = Map::new();
        archive_done.insert("imported".to_string(), Value::from(imported as u64));
        archive_done.insert("duplicates".to_string(), Value::from(duplicates as u64));
        hook("archive", "done", archive_done);

        Ok(BatchIngestResult {
            format,
            total,
            imported,
            duplicates,
            results,
        })
    }

    /// Performs 1-click metadata + EasyScholar `.cc` journal metric backfill for an existing paper.
    pub fn enrich_paper(&self, paper_id: &str) -> Result<IngestResult, IngestError> {
        let mut noop = |_stage: &str, _state: &str, _payload: Map<String, Value>| {};
        self.enrich_paper_with_hook(paper_id, &mut noop)
    }

    pub(crate) fn enrich_paper_with_hook(
        &self,
        paper_id: &str,
        hook: StageHook<'_>,
    ) -> Result<IngestResult, IngestError> {
        let trimmed = paper_id.trim();
        if trimmed.is_empty() {
            return Err(IngestError::InvalidInput(
                "paper_id is required".to_string(),
            ));
        }

        let mut paper = self
            .store
            .get_paper(trimmed)?
            .or_else(|| self.store.resolve_paper(trimmed).ok().flatten())
            .ok_or_else(|| IngestError::NotFound(format!("paper not found: {trimmed}")))?;

        let mut resolve_start = Map::new();
        resolve_start.insert("paper_id".to_string(), Value::String(paper.id.clone()));
        hook("resolve", "started", resolve_start);

        let mut sources = Vec::new();
        let mut pdf_urls = Vec::new();
        let remote_enriched =
            self.enrich_paper_in_memory(&mut paper, false, &mut sources, &mut pdf_urls);

        let mut resolve_done = Map::new();
        resolve_done.insert("remote_enriched".to_string(), Value::Bool(remote_enriched));
        hook("resolve", "done", resolve_done);

        hook("archive", "started", Map::new());
        let saved = if remote_enriched {
            self.store.upsert_paper(paper)?
        } else {
            paper
        };

        let mut archive_done = Map::new();
        archive_done.insert("paper_id".to_string(), Value::String(saved.id.clone()));
        hook("archive", "done", archive_done);

        Ok(IngestResult {
            paper: saved,
            duplicate: None,
            was_duplicate: false,
            needs_first_page_ocr: false,
            remote_enriched,
            sources,
            pdf_urls,
        })
    }

    fn enrich_paper_in_memory(
        &self,
        paper: &mut Paper,
        allow_title_replace: bool,
        sources: &mut Vec<String>,
        pdf_urls: &mut Vec<String>,
    ) -> bool {
        let mut enriched = false;

        let resolved: Option<ResolvedPaper> = if !paper.doi.trim().is_empty() {
            self.resolver.resolve_doi(&paper.doi).ok().flatten()
        } else if !paper.arxiv_id.trim().is_empty() {
            self.resolver.resolve_arxiv(&paper.arxiv_id).ok().flatten()
        } else if !paper.pmid.trim().is_empty() {
            self.resolver.resolve_pmid(&paper.pmid).ok().flatten()
        } else if !paper.title.trim().is_empty() {
            let surname = paper
                .creators
                .first()
                .map(|c| c.surname())
                .unwrap_or_default();
            self.resolver
                .search_by_title(&paper.title, &surname, paper.year)
                .ok()
                .flatten()
        } else {
            None
        };

        if let Some(rec) = resolved {
            if allow_title_replace && !rec.paper.title.trim().is_empty() {
                paper.title = rec.paper.title.clone();
            }
            merge_paper_enrichment(paper, &rec.paper);
            for s in rec.sources {
                push_unique(sources, &s);
            }
            for u in rec.pdf_urls {
                push_unique(pdf_urls, &u);
            }
            enriched = true;
        }

        // EasyScholar `.cc` journal metrics lookup (strictly fail-soft & 4-layer anti-ban guarded).
        if (!paper.journal.trim().is_empty() || !paper.issn.trim().is_empty())
            && (paper.impact_factor <= 0.0 || paper.journal_partition.trim().is_empty())
        {
            if let Ok(Some(metric)) =
                self.resolver
                    .lookup_journal_metric(&self.store, &paper.journal, &paper.issn)
            {
                if !metric.is_miss {
                    if paper.impact_factor <= 0.0 && metric.impact_factor > 0.0 {
                        paper.impact_factor = metric.impact_factor;
                        enriched = true;
                    }
                    if paper.impact_factor_source.trim().is_empty() && !metric.source.is_empty() {
                        paper.impact_factor_source = metric.source.clone();
                    }
                    if paper.journal_partition.trim().is_empty() && !metric.partition.is_empty() {
                        paper.journal_partition = metric.partition.clone();
                        enriched = true;
                    }
                    push_unique(sources, "easyscholar");
                }
            }
        }

        enriched
    }
}

fn apply_clipper_overrides(req: &ClipperRequest, paper: &mut Paper, pdf_urls: &mut Vec<String>) {
    if paper.title.trim().is_empty() && !req.title.trim().is_empty() {
        paper.title = req.title.trim().to_string();
    }
    if !req.pdf_url.trim().is_empty() {
        let u = req.pdf_url.trim().to_string();
        if !pdf_urls.iter().any(|existing| existing == &u) {
            pdf_urls.insert(0, u);
        }
    }
    for tag in &req.tags {
        let trimmed = tag.trim();
        if !trimmed.is_empty()
            && !paper
                .tags
                .iter()
                .any(|existing| existing.eq_ignore_ascii_case(trimmed))
        {
            paper.tags.push(trimmed.to_string());
        }
    }
    paper.source_kind = "clipper".to_string();
    paper.normalize();
}

fn push_unique(list: &mut Vec<String>, item: &str) {
    let trimmed = item.trim();
    if !trimmed.is_empty() && !list.iter().any(|e| e == trimmed) {
        list.push(trimmed.to_string());
    }
}
