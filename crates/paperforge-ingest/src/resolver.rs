//! Concurrent federated scholarly metadata resolver (`ureq`) with strict
//! anti-false-match title gating and EasyScholar `.cc` 4-layer anti-ban protection.
//!
//! Backends:
//! - OpenAlex (`resolve_doi` concurrent with Crossref, `search_by_title`, inverted-index abstract reconstruction)
//! - Crossref (`resolve_doi` concurrent with OpenAlex, `search_by_title` fallback)
//! - arXiv Atom XML API (`resolve_arxiv`)
//! - Europe PMC REST JSON API (`resolve_pmid`)
//! - EasyScholar `.cc` (`/open/getPublicationRank`) strictly guarded by:
//!   1. SQLite 90-day hit / 7-day miss cache (`LibraryStore::get_journal_metric` / `put_journal_metric`)
//!   2. Normalized-name/ISSN dedup + `easyscholar_min_interval` pacing (default 350ms)
//!   3. 15-minute circuit breaker on HTTP `429`/`403` or 3 consecutive errors
//!   4. Strict `.cc` endpoint enforcement (never `.cn`)

use crate::pdfmeta::{collapse_ws, parse_date_string, strip_xml_tags, xml_unescape};
use crate::IngestError;
use paperforge_library::{
    iso_after_days, normalize_arxiv_id, normalize_doi, normalize_journal_key, now_iso,
    title_similarity, Creator, ItemType, JournalMetric, LibraryStore, Paper,
};
use regex::Regex;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::io::Read;
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};

const MAX_HTTP_BODY_BYTES: u64 = 4 * 1024 * 1024;
const EASYSCHOLAR_CIRCUIT_COOLDOWN: Duration = Duration::from_secs(15 * 60);
const EASYSCHOLAR_CONSECUTIVE_ERROR_THRESHOLD: u32 = 3;
const DEFAULT_USER_AGENT: &str = "PaperForge-Desktop/0.1.0 (mailto:support@paperforge.dev)";

/// Configuration for [`Resolver`], supporting dependency injection of mock base URLs in tests.
#[derive(Debug, Clone)]
pub struct ResolverConfig {
    pub openalex_base_url: String,
    pub crossref_base_url: String,
    pub europepmc_base_url: String,
    pub arxiv_base_url: String,
    pub unpaywall_base_url: String,
    pub unpaywall_email: String,
    pub easyscholar_base_url: String,
    pub easyscholar_secret_key: String,
    pub timeout: Duration,
    pub easyscholar_min_interval: Duration,
    pub user_agent: String,
}

impl Default for ResolverConfig {
    fn default() -> Self {
        Self {
            openalex_base_url: "https://api.openalex.org".to_string(),
            crossref_base_url: "https://api.crossref.org".to_string(),
            europepmc_base_url: "https://www.ebi.ac.uk/europepmc".to_string(),
            arxiv_base_url: "https://export.arxiv.org".to_string(),
            unpaywall_base_url: "https://api.unpaywall.org".to_string(),
            unpaywall_email: String::new(),
            easyscholar_base_url: "https://www.easyscholar.cc".to_string(),
            easyscholar_secret_key: String::new(),
            timeout: Duration::from_secs(12),
            easyscholar_min_interval: Duration::from_millis(350),
            user_agent: DEFAULT_USER_AGENT.to_string(),
        }
    }
}

/// Normalized scholarly record returned by remote metadata providers.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ResolvedPaper {
    pub paper: Paper,
    pub pdf_urls: Vec<String>,
    pub sources: Vec<String>,
}

#[derive(Debug, Default)]
struct EasyScholarGuard {
    last_call: Option<Instant>,
    consecutive_errors: u32,
    circuit_open_until: Option<Instant>,
}

/// Thread-safe federated scholarly metadata resolver.
#[derive(Debug)]
pub struct Resolver {
    config: ResolverConfig,
    agent: ureq::Agent,
    easyscholar_guard: Mutex<EasyScholarGuard>,
}

impl Resolver {
    pub fn new(mut config: ResolverConfig) -> Self {
        let email = config.unpaywall_email.trim().to_string();
        config.unpaywall_email = email.clone();
        if !email.is_empty() && config.user_agent == DEFAULT_USER_AGENT {
            config.user_agent = format!("PaperForge-Desktop/0.1.0 (mailto:{email})");
        }
        let agent = ureq::AgentBuilder::new()
            .timeout(config.timeout)
            .user_agent(&config.user_agent)
            .build();
        Self {
            config,
            agent,
            easyscholar_guard: Mutex::new(EasyScholarGuard::default()),
        }
    }

    pub fn config(&self) -> &ResolverConfig {
        &self.config
    }

    /// Reports whether the EasyScholar `.cc` circuit breaker is currently open.
    pub fn is_easyscholar_circuit_open(&self) -> bool {
        let guard = self
            .easyscholar_guard
            .lock()
            .unwrap_or_else(|p| p.into_inner());
        guard
            .circuit_open_until
            .is_some_and(|until| Instant::now() < until)
    }

    /// Queries OpenAlex, Crossref, and (when configured with `unpaywall_email`) Unpaywall
    /// concurrently for `doi` and merges the richest fields and OA PDF links.
    pub fn resolve_doi(&self, doi: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let norm = normalize_doi(doi);
        if norm.is_empty() || !norm.starts_with("10.") {
            return Ok(None);
        }

        let (oa_res, cr_res, upw_res) = std::thread::scope(|s| {
            let oa_handle = s.spawn(|| self.fetch_openalex_by_doi(&norm));
            let cr_handle = s.spawn(|| self.fetch_crossref_by_doi(&norm));
            let upw_handle = s.spawn(|| self.fetch_unpaywall_by_doi(&norm));
            let oa = oa_handle.join().unwrap_or(Ok(None));
            let cr = cr_handle.join().unwrap_or(Ok(None));
            let upw = upw_handle.join().unwrap_or(Ok(None));
            (oa, cr, upw)
        });

        let mut merged: Option<ResolvedPaper> = None;
        for candidate in [
            oa_res.ok().flatten(),
            cr_res.ok().flatten(),
            upw_res.ok().flatten(),
        ]
        .into_iter()
        .flatten()
        {
            if let Some(ref mut primary) = merged {
                merge_resolved_records(primary, &candidate);
            } else {
                merged = Some(candidate);
            }
        }

        if let Some(ref mut rec) = merged {
            if rec.paper.doi.is_empty() {
                rec.paper.doi = norm;
            }
            rec.paper.normalize();
        }
        Ok(merged)
    }

    /// Resolves an arXiv identifier via the arXiv Atom XML API.
    pub fn resolve_arxiv(&self, arxiv_id: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let norm = normalize_arxiv_id(arxiv_id);
        if norm.is_empty() {
            return Ok(None);
        }
        let base = self.config.arxiv_base_url.trim_end_matches('/');
        let url = format!("{base}/api/query?id_list={}", percent_encode(&norm));
        let Some(body) = self.http_get_text(&url)? else {
            return Ok(None);
        };
        Ok(parse_arxiv_atom(&body, &norm))
    }

    /// Resolves a PubMed ID (`PMID`) via the Europe PMC REST JSON API.
    pub fn resolve_pmid(&self, pmid: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let clean: String = pmid.chars().filter(char::is_ascii_digit).collect();
        if clean.is_empty() {
            return Ok(None);
        }
        let base = self.config.europepmc_base_url.trim_end_matches('/');
        let url = format!(
            "{base}/webservices/rest/search?query=EXT_ID:{clean}&format=json&resultType=core"
        );
        let Some(body) = self.http_get_text(&url)? else {
            return Ok(None);
        };
        let val: Value = match serde_json::from_str(&body) {
            Ok(v) => v,
            Err(_) => return Ok(None),
        };
        let Some(first) = val
            .get("resultList")
            .and_then(|rl| rl.get("result"))
            .and_then(Value::as_array)
            .and_then(|arr| arr.first())
        else {
            return Ok(None);
        };
        Ok(parse_europepmc_result(first))
    }

    /// Searches OpenAlex (with Crossref fallback) by title under a strict anti-false-match gate:
    /// - `title_similarity >= 0.85`, OR
    /// - `title_similarity >= 0.75` AND year within `+-1` AND first-author surname match.
    ///
    /// Automatically skips Erratum / Correction / Retraction candidates unless the query asks for one.
    pub fn search_by_title(
        &self,
        title: &str,
        first_author_surname: &str,
        year: i32,
    ) -> Result<Option<ResolvedPaper>, IngestError> {
        let query_title = collapse_ws(title);
        if query_title.chars().count() < 8 {
            return Ok(None);
        }
        let query_wants_correction = is_correction_or_retraction(&query_title);

        // 1. OpenAlex search
        let oa_base = self.config.openalex_base_url.trim_end_matches('/');
        let oa_url = format!(
            "{oa_base}/works?search={}&per-page=5",
            percent_encode(&query_title)
        );
        if let Ok(Some(body)) = self.http_get_text(&oa_url) {
            if let Ok(val) = serde_json::from_str::<Value>(&body) {
                if let Some(results) = val.get("results").and_then(Value::as_array) {
                    let candidates: Vec<ResolvedPaper> =
                        results.iter().filter_map(parse_openalex_work).collect();
                    if let Some(best) = select_best_title_candidate(
                        &query_title,
                        first_author_surname,
                        year,
                        query_wants_correction,
                        candidates,
                    ) {
                        return Ok(Some(best));
                    }
                }
            }
        }

        // 2. Crossref fallback
        let cr_base = self.config.crossref_base_url.trim_end_matches('/');
        let cr_url = format!(
            "{cr_base}/works?query.bibliographic={}&rows=5",
            percent_encode(&query_title)
        );
        if let Ok(Some(body)) = self.http_get_text(&cr_url) {
            if let Ok(val) = serde_json::from_str::<Value>(&body) {
                if let Some(items) = val
                    .get("message")
                    .and_then(|m| m.get("items"))
                    .and_then(Value::as_array)
                {
                    let candidates: Vec<ResolvedPaper> =
                        items.iter().filter_map(parse_crossref_message).collect();
                    if let Some(best) = select_best_title_candidate(
                        &query_title,
                        first_author_surname,
                        year,
                        query_wants_correction,
                        candidates,
                    ) {
                        return Ok(Some(best));
                    }
                }
            }
        }

        Ok(None)
    }

    /// Searches OpenAlex and Crossref concurrently for free-text scholarly queries,
    /// deduplicating by DOI or high title similarity (`>= 0.90`) and returning up to `limit` candidates.
    pub fn search_online(
        &self,
        query: &str,
        limit: usize,
    ) -> Result<Vec<ResolvedPaper>, IngestError> {
        let q = collapse_ws(query);
        if q.is_empty() {
            return Ok(Vec::new());
        }
        let capped = limit.clamp(1, 20);
        let oa_base = self.config.openalex_base_url.trim_end_matches('/');
        let cr_base = self.config.crossref_base_url.trim_end_matches('/');
        let oa_url = format!(
            "{oa_base}/works?search={}&per-page={capped}",
            percent_encode(&q)
        );
        let cr_url = format!(
            "{cr_base}/works?query.bibliographic={}&rows={capped}",
            percent_encode(&q)
        );

        let (oa_list, cr_list) = std::thread::scope(|s| {
            let oa_h = s.spawn(|| -> Vec<ResolvedPaper> {
                let Ok(Some(body)) = self.http_get_text(&oa_url) else {
                    return Vec::new();
                };
                let Ok(val) = serde_json::from_str::<Value>(&body) else {
                    return Vec::new();
                };
                val.get("results")
                    .and_then(Value::as_array)
                    .map(|arr| arr.iter().filter_map(parse_openalex_work).collect())
                    .unwrap_or_default()
            });
            let cr_h = s.spawn(|| -> Vec<ResolvedPaper> {
                let Ok(Some(body)) = self.http_get_text(&cr_url) else {
                    return Vec::new();
                };
                let Ok(val) = serde_json::from_str::<Value>(&body) else {
                    return Vec::new();
                };
                val.get("message")
                    .and_then(|m| m.get("items"))
                    .and_then(Value::as_array)
                    .map(|arr| arr.iter().filter_map(parse_crossref_message).collect())
                    .unwrap_or_default()
            });
            (
                oa_h.join().unwrap_or_default(),
                cr_h.join().unwrap_or_default(),
            )
        });

        let mut merged: Vec<ResolvedPaper> = Vec::new();
        for cand in oa_list.into_iter().chain(cr_list) {
            if cand.paper.title.trim().is_empty() && cand.paper.doi.trim().is_empty() {
                continue;
            }
            if let Some(existing) = merged.iter_mut().find(|cur| {
                (!cand.paper.doi.is_empty() && cur.paper.doi == cand.paper.doi)
                    || (!cand.paper.title.is_empty()
                        && !cur.paper.title.is_empty()
                        && title_similarity(&cur.paper.title, &cand.paper.title) >= 0.90)
            }) {
                merge_resolved_records(existing, &cand);
            } else if merged.len() < capped {
                merged.push(cand);
            }
        }

        Ok(merged)
    }

    /// Looks up journal impact factor & partition using EasyScholar `.cc` with 4-layer anti-ban:
    /// 1. SQLite 90-day hit / 7-day miss cache (`store.get_journal_metric`).
    /// 2. Normalized-name/ISSN dedup + `easyscholar_min_interval` pacing.
    /// 3. 15-minute circuit breaker on HTTP `429`/`403` or 3 consecutive errors.
    /// 4. Strict `easyscholar.cc` target (rejects `.cn`) and writes back hits/misses to SQLite.
    pub fn lookup_journal_metric(
        &self,
        store: &LibraryStore,
        journal: &str,
        issn: &str,
    ) -> Result<Option<JournalMetric>, IngestError> {
        let trimmed_journal = journal.trim();
        let trimmed_issn = issn.trim();
        let norm_key = normalize_journal_key(trimmed_journal, trimmed_issn);
        if norm_key.is_empty() {
            return Ok(None);
        }

        // Layer 1: Fast-path SQLite cache check (90d hit / 7d miss TTL).
        if let Some(cached) = store.get_journal_metric(trimmed_journal, trimmed_issn)? {
            return Ok(if cached.is_miss { None } else { Some(cached) });
        }

        let base = self
            .config
            .easyscholar_base_url
            .trim()
            .trim_end_matches('/');
        if base.is_empty() {
            return Ok(None);
        }
        // Strict safety guard: NEVER call easyscholar.cn.
        if base.to_ascii_lowercase().contains("easyscholar.cn") {
            return Err(IngestError::InvalidInput(
                "easyscholar.cn is forbidden; target https://www.easyscholar.cc".to_string(),
            ));
        }
        // Avoid calling live easyscholar.cc without an API key (mock servers on localhost still run).
        if base.to_ascii_lowercase().contains("easyscholar.cc")
            && self.config.easyscholar_secret_key.trim().is_empty()
        {
            return Ok(None);
        }

        // Layers 2 & 3: Serialize under EasyScholarGuard for dedup, pacing, and circuit breaker.
        let mut guard = self
            .easyscholar_guard
            .lock()
            .unwrap_or_else(|p| p.into_inner());

        // Check circuit breaker before any sleep or HTTP call.
        if let Some(until) = guard.circuit_open_until {
            if Instant::now() < until {
                return Ok(None);
            }
            guard.circuit_open_until = None;
            guard.consecutive_errors = 0;
        }

        // Re-check SQLite cache under lock to deduplicate concurrent requests for the same journal/ISSN.
        if let Some(cached) = store.get_journal_metric(trimmed_journal, trimmed_issn)? {
            return Ok(if cached.is_miss { None } else { Some(cached) });
        }

        // Enforce pacing (`easyscholar_min_interval`, default 350ms, 0 in tests).
        if !self.config.easyscholar_min_interval.is_zero() {
            if let Some(prev) = guard.last_call {
                let elapsed = prev.elapsed();
                if elapsed < self.config.easyscholar_min_interval {
                    std::thread::sleep(self.config.easyscholar_min_interval - elapsed);
                }
            }
        }
        guard.last_call = Some(Instant::now());

        let pub_query = if !trimmed_journal.is_empty() {
            trimmed_journal
        } else {
            trimmed_issn
        };
        let mut url = format!(
            "{base}/open/getPublicationRank?secretKey={}&publicationName={}",
            percent_encode(self.config.easyscholar_secret_key.trim()),
            percent_encode(pub_query)
        );
        if !trimmed_issn.is_empty() {
            url.push_str("&issn=");
            url.push_str(&percent_encode(trimmed_issn));
        }

        // Layer 4: Execute bounded HTTP GET and handle rate-limit / error / hit / miss caching.
        match self.agent.get(&url).call() {
            Ok(resp) => {
                let body = read_response_bounded(resp)?;
                let parsed: Value = match serde_json::from_str(&body) {
                    Ok(v) => v,
                    Err(_) => {
                        record_easyscholar_error(&mut guard, false);
                        return Ok(None);
                    }
                };

                // Detect API-level rate-limit / auth codes inside JSON payload.
                if let Some(code) = parsed.get("code").and_then(Value::as_i64) {
                    if code == 429 || code == 403 {
                        record_easyscholar_error(&mut guard, true);
                        return Ok(None);
                    }
                    if code >= 500 {
                        record_easyscholar_error(&mut guard, false);
                        return Ok(None);
                    }
                }

                guard.consecutive_errors = 0;

                if let Some((if_val, partition)) = extract_easyscholar_rank(&parsed) {
                    let metric = JournalMetric {
                        norm_name: norm_key,
                        journal: trimmed_journal.to_string(),
                        issn: trimmed_issn.to_string(),
                        impact_factor: if_val,
                        partition,
                        source: "easyscholar".to_string(),
                        is_miss: false,
                        fetched_at: now_iso(),
                        expires_at: iso_after_days(90),
                    };
                    let _ = store.put_journal_metric(&metric);
                    Ok(Some(metric))
                } else {
                    let miss = JournalMetric {
                        norm_name: norm_key,
                        journal: trimmed_journal.to_string(),
                        issn: trimmed_issn.to_string(),
                        impact_factor: 0.0,
                        partition: String::new(),
                        source: "easyscholar".to_string(),
                        is_miss: true,
                        fetched_at: now_iso(),
                        expires_at: iso_after_days(7),
                    };
                    let _ = store.put_journal_metric(&miss);
                    Ok(None)
                }
            }
            Err(ureq::Error::Status(code, _)) => {
                let immediate_trip = code == 429 || code == 403;
                record_easyscholar_error(&mut guard, immediate_trip);
                Ok(None)
            }
            Err(ureq::Error::Transport(_)) => {
                record_easyscholar_error(&mut guard, false);
                Ok(None)
            }
        }
    }

    fn fetch_openalex_by_doi(&self, norm_doi: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let base = self.config.openalex_base_url.trim_end_matches('/');
        let encoded_doi = encode_doi_path(norm_doi);
        let url = format!("{base}/works/https://doi.org/{encoded_doi}");
        let Some(body) = self.http_get_text(&url)? else {
            return Ok(None);
        };
        let val: Value = match serde_json::from_str(&body) {
            Ok(v) => v,
            Err(_) => return Ok(None),
        };
        Ok(parse_openalex_work(&val))
    }

    fn fetch_crossref_by_doi(&self, norm_doi: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let base = self.config.crossref_base_url.trim_end_matches('/');
        let encoded_doi = encode_doi_path(norm_doi);
        let url = format!("{base}/works/{encoded_doi}");
        let Some(body) = self.http_get_text(&url)? else {
            return Ok(None);
        };
        let val: Value = match serde_json::from_str(&body) {
            Ok(v) => v,
            Err(_) => return Ok(None),
        };
        let msg = val.get("message").unwrap_or(&val);
        Ok(parse_crossref_message(msg))
    }

    fn fetch_unpaywall_by_doi(&self, norm_doi: &str) -> Result<Option<ResolvedPaper>, IngestError> {
        let email = self.config.unpaywall_email.trim();
        if email.is_empty() {
            return Ok(None);
        }
        let base = self.config.unpaywall_base_url.trim().trim_end_matches('/');
        if base.is_empty() {
            return Ok(None);
        }
        let encoded_doi = encode_doi_path(norm_doi);
        let url = format!("{base}/v2/{encoded_doi}?email={}", percent_encode(email));
        let Some(body) = self.http_get_text(&url)? else {
            return Ok(None);
        };
        let val: Value = match serde_json::from_str(&body) {
            Ok(v) => v,
            Err(_) => return Ok(None),
        };
        Ok(parse_unpaywall_record(&val))
    }

    fn http_get_text(&self, url: &str) -> Result<Option<String>, IngestError> {
        match self.agent.get(url).call() {
            Ok(resp) => Ok(Some(read_response_bounded(resp)?)),
            Err(ureq::Error::Status(404, _)) => Ok(None),
            Err(ureq::Error::Status(code, _)) => {
                Err(IngestError::Http(format!("HTTP {code} for {url}")))
            }
            Err(ureq::Error::Transport(e)) => {
                Err(IngestError::Http(format!("transport error for {url}: {e}")))
            }
        }
    }
}

fn parse_unpaywall_record(val: &Value) -> Option<ResolvedPaper> {
    let obj = val.as_object()?;
    let mut paper = Paper::default();
    if let Some(title) = obj.get("title").and_then(Value::as_str) {
        paper.title = collapse_ws(title);
    }
    if let Some(doi) = obj.get("doi").and_then(Value::as_str) {
        paper.doi = normalize_doi(doi);
    }
    if let Some(journal) = obj.get("journal_name").and_then(Value::as_str) {
        paper.journal = collapse_ws(journal);
    }
    if let Some(year) = obj.get("year").and_then(Value::as_i64) {
        if (1500..=2200).contains(&year) {
            paper.year = year as i32;
        }
    }
    let mut pdf_urls = Vec::new();
    if let Some(best) = obj.get("best_oa_location").and_then(Value::as_object) {
        if let Some(u) = best.get("url_for_pdf").and_then(Value::as_str) {
            push_unique_url(&mut pdf_urls, u);
        }
        if paper.url.is_empty() {
            if let Some(u) = best.get("url_for_landing_page").and_then(Value::as_str) {
                paper.url = u.trim().to_string();
            }
        }
    }
    if let Some(locs) = obj.get("oa_locations").and_then(Value::as_array) {
        for loc in locs {
            if let Some(u) = loc.get("url_for_pdf").and_then(Value::as_str) {
                push_unique_url(&mut pdf_urls, u);
            }
        }
    }
    if paper.title.is_empty() && paper.doi.is_empty() && pdf_urls.is_empty() {
        return None;
    }
    paper.normalize();
    Some(ResolvedPaper {
        paper,
        pdf_urls,
        sources: vec!["unpaywall".to_string()],
    })
}

fn read_response_bounded(resp: ureq::Response) -> Result<String, IngestError> {
    let mut reader = resp.into_reader().take(MAX_HTTP_BODY_BYTES);
    let mut buf = Vec::new();
    reader.read_to_end(&mut buf)?;
    Ok(String::from_utf8_lossy(&buf).into_owned())
}

fn record_easyscholar_error(guard: &mut EasyScholarGuard, immediate_trip: bool) {
    guard.consecutive_errors = guard.consecutive_errors.saturating_add(1);
    if immediate_trip || guard.consecutive_errors >= EASYSCHOLAR_CONSECUTIVE_ERROR_THRESHOLD {
        guard.circuit_open_until = Some(Instant::now() + EASYSCHOLAR_CIRCUIT_COOLDOWN);
    }
}

// ---------------------------------------------------------------------------
// OpenAlex Parser (including Abstract Inverted-Index Reconstruction)
// ---------------------------------------------------------------------------

/// Reconstructs an abstract string from an OpenAlex `abstract_inverted_index` JSON object.
pub fn reconstruct_openalex_abstract(inv_idx: &Value) -> String {
    let Some(map) = inv_idx.as_object() else {
        return String::new();
    };
    let mut positioned: Vec<(usize, &str)> = Vec::new();
    for (word, positions) in map {
        let Some(arr) = positions.as_array() else {
            continue;
        };
        for pos_val in arr {
            if let Some(pos) = pos_val.as_u64() {
                if pos <= 50_000 {
                    positioned.push((pos as usize, word.as_str()));
                }
            }
        }
    }
    if positioned.is_empty() {
        return String::new();
    }
    positioned.sort_by_key(|(pos, _)| *pos);
    let mut out = String::new();
    for (idx, (_, word)) in positioned.into_iter().enumerate() {
        if idx > 0 {
            out.push(' ');
        }
        out.push_str(word);
    }
    collapse_ws(&out)
}

fn parse_openalex_work(val: &Value) -> Option<ResolvedPaper> {
    let obj = val.as_object()?;
    let title = obj
        .get("title")
        .or_else(|| obj.get("display_name"))
        .and_then(Value::as_str)
        .map(collapse_ws)
        .unwrap_or_default();

    let mut paper = Paper {
        title,
        ..Paper::default()
    };
    let mut pdf_urls = Vec::new();

    if let Some(ty) = obj.get("type").and_then(Value::as_str) {
        paper.item_type = ItemType::from_str_lossy(ty);
    }
    if let Some(y) = obj.get("publication_year").and_then(Value::as_i64) {
        if (1500..=2200).contains(&y) {
            paper.year = y as i32;
        }
    }
    if let Some(pd) = obj.get("publication_date").and_then(Value::as_str) {
        paper.published_date = pd.trim().to_string();
    }
    if let Some(lang) = obj.get("language").and_then(Value::as_str) {
        paper.language = lang.trim().to_ascii_lowercase();
    }
    if let Some(cited) = obj.get("cited_by_count").and_then(Value::as_i64) {
        paper.citation_count = cited.max(0) as i32;
    }

    // Identifiers
    if let Some(doi) = obj.get("doi").and_then(Value::as_str) {
        paper.doi = normalize_doi(doi);
    }
    if let Some(ids) = obj.get("ids").and_then(Value::as_object) {
        if paper.doi.is_empty() {
            if let Some(d) = ids.get("doi").and_then(Value::as_str) {
                paper.doi = normalize_doi(d);
            }
        }
        if let Some(pm) = ids.get("pmid").and_then(Value::as_str) {
            let digits: String = pm.chars().filter(char::is_ascii_digit).collect();
            if !digits.is_empty() {
                paper.pmid = digits;
            }
        }
        if let Some(pmc) = ids.get("pmcid").and_then(Value::as_str) {
            if let Some(idx) = pmc.to_ascii_uppercase().find("PMC") {
                let tail = &pmc[idx..];
                let end = tail
                    .find(|c: char| !c.is_ascii_alphanumeric())
                    .unwrap_or(tail.len());
                paper.pmcid = tail[..end].to_ascii_uppercase();
            }
        }
    }

    // Authorships with ORCID
    if let Some(authorships) = obj.get("authorships").and_then(Value::as_array) {
        for auth in authorships {
            let Some(author_obj) = auth.get("author").and_then(Value::as_object) else {
                continue;
            };
            let display = author_obj
                .get("display_name")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim();
            if display.is_empty() {
                continue;
            }
            let mut creator = Creator::parse_creator_string(display);
            if let Some(orcid) = author_obj.get("orcid").and_then(Value::as_str) {
                creator.orcid = strip_orcid_prefix(orcid);
            }
            paper.creators.push(creator);
        }
    }

    // Primary location / venue / OA PDF
    if let Some(loc) = obj.get("primary_location").and_then(Value::as_object) {
        if let Some(src) = loc.get("source").and_then(Value::as_object) {
            if let Some(name) = src.get("display_name").and_then(Value::as_str) {
                paper.journal = collapse_ws(name);
            }
            if let Some(issn) = src.get("issn_l").and_then(Value::as_str).or_else(|| {
                src.get("issn")
                    .and_then(Value::as_array)
                    .and_then(|a| a.first())
                    .and_then(Value::as_str)
            }) {
                paper.issn = issn.trim().to_string();
            }
            if let Some(pub_name) = src.get("host_organization_name").and_then(Value::as_str) {
                paper.publisher = collapse_ws(pub_name);
            }
        }
        if let Some(pdf) = loc.get("pdf_url").and_then(Value::as_str) {
            push_unique_url(&mut pdf_urls, pdf);
        }
        if paper.url.is_empty() {
            if let Some(lp) = loc.get("landing_page_url").and_then(Value::as_str) {
                paper.url = lp.trim().to_string();
            }
        }
    }
    if let Some(best_oa) = obj.get("best_oa_location").and_then(Value::as_object) {
        if let Some(pdf) = best_oa.get("pdf_url").and_then(Value::as_str) {
            push_unique_url(&mut pdf_urls, pdf);
        }
    }
    if let Some(oa) = obj.get("open_access").and_then(Value::as_object) {
        if let Some(oa_url) = oa.get("oa_url").and_then(Value::as_str) {
            push_unique_url(&mut pdf_urls, oa_url);
        }
    }

    // Biblio (volume / issue / pages)
    if let Some(bib) = obj.get("biblio").and_then(Value::as_object) {
        if let Some(v) = bib.get("volume").and_then(Value::as_str) {
            paper.volume = v.trim().to_string();
        }
        if let Some(i) = bib.get("issue").and_then(Value::as_str) {
            paper.issue = i.trim().to_string();
        }
        let fp = bib
            .get("first_page")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim();
        let lp = bib
            .get("last_page")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim();
        if !fp.is_empty() && !lp.is_empty() && fp != lp {
            paper.pages = format!("{fp}-{lp}");
        } else if !fp.is_empty() {
            paper.pages = fp.to_string();
        }
    }

    // Inverted-index abstract reconstruction
    if let Some(inv) = obj.get("abstract_inverted_index") {
        let abs = reconstruct_openalex_abstract(inv);
        if !abs.is_empty() {
            paper.abstract_text = abs;
        }
    }

    if paper.title.is_empty() && paper.doi.is_empty() {
        return None;
    }

    paper.normalize();
    Some(ResolvedPaper {
        paper,
        pdf_urls,
        sources: vec!["openalex".to_string()],
    })
}

// ---------------------------------------------------------------------------
// Crossref Parser
// ---------------------------------------------------------------------------

fn parse_crossref_message(val: &Value) -> Option<ResolvedPaper> {
    let obj = val.as_object()?;
    let title = obj
        .get("title")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .and_then(Value::as_str)
        .map(|s| collapse_ws(&xml_unescape(&strip_xml_tags(s))))
        .unwrap_or_default();

    let mut paper = Paper {
        title,
        ..Paper::default()
    };
    let mut pdf_urls = Vec::new();

    if let Some(ty) = obj.get("type").and_then(Value::as_str) {
        paper.item_type = ItemType::from_str_lossy(ty);
    }
    if let Some(doi) = obj.get("DOI").and_then(Value::as_str) {
        paper.doi = normalize_doi(doi);
    }
    if let Some(url) = obj.get("URL").and_then(Value::as_str) {
        paper.url = url.trim().to_string();
    }
    if let Some(journal) = obj
        .get("container-title")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .and_then(Value::as_str)
    {
        paper.journal = collapse_ws(&xml_unescape(journal));
    }
    if let Some(abbrev) = obj
        .get("short-container-title")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .and_then(Value::as_str)
    {
        paper.journal_abbrev = collapse_ws(&xml_unescape(abbrev));
    }
    if let Some(vol) = obj.get("volume").and_then(Value::as_str) {
        paper.volume = vol.trim().to_string();
    }
    if let Some(iss) = obj.get("issue").and_then(Value::as_str) {
        paper.issue = iss.trim().to_string();
    }
    if let Some(pg) = obj.get("page").and_then(Value::as_str) {
        paper.pages = pg.trim().to_string();
    }
    if let Some(issn) = obj
        .get("ISSN")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .and_then(Value::as_str)
    {
        paper.issn = issn.trim().to_string();
    }
    if let Some(isbn) = obj
        .get("ISBN")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .and_then(Value::as_str)
    {
        paper.isbn = isbn.trim().to_string();
    }
    if let Some(pub_name) = obj.get("publisher").and_then(Value::as_str) {
        paper.publisher = collapse_ws(pub_name);
    }
    if let Some(cited) = obj.get("is-referenced-by-count").and_then(Value::as_i64) {
        paper.citation_count = cited.max(0) as i32;
    }
    if let Some(abs) = obj.get("abstract").and_then(Value::as_str) {
        let cleaned = collapse_ws(&xml_unescape(&strip_xml_tags(abs)));
        let cleaned = cleaned
            .strip_prefix("Abstract ")
            .or_else(|| cleaned.strip_prefix("ABSTRACT "))
            .unwrap_or(&cleaned)
            .trim()
            .to_string();
        if !cleaned.is_empty() {
            paper.abstract_text = cleaned;
        }
    }

    // Date extraction
    for key in ["published-print", "published-online", "issued", "created"] {
        if paper.year > 0 {
            break;
        }
        if let Some(parts) = obj
            .get(key)
            .and_then(|d| d.get("date-parts"))
            .and_then(Value::as_array)
            .and_then(|outer| outer.first())
            .and_then(Value::as_array)
        {
            let nums: Vec<i32> = parts
                .iter()
                .filter_map(|v| v.as_i64().map(|n| n as i32))
                .collect();
            if let Some(&y) = nums.first() {
                if (1500..=2200).contains(&y) {
                    paper.year = y;
                    paper.published_date = match nums.as_slice() {
                        [yr, mo, dy, ..] => format!("{yr:04}-{mo:02}-{dy:02}"),
                        [yr, mo] => format!("{yr:04}-{mo:02}"),
                        [yr] => format!("{yr:04}"),
                        _ => String::new(),
                    };
                }
            }
        }
    }

    // Authors
    if let Some(authors) = obj.get("author").and_then(Value::as_array) {
        for a in authors {
            let Some(amap) = a.as_object() else {
                continue;
            };
            let family = amap
                .get("family")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let given = amap
                .get("given")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let literal = amap
                .get("name")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let orcid = amap
                .get("ORCID")
                .and_then(Value::as_str)
                .map(strip_orcid_prefix)
                .unwrap_or_default();
            let c = Creator {
                role: "author".to_string(),
                family,
                given,
                literal,
                orcid,
            };
            if !c.display_name().is_empty() {
                paper.creators.push(c);
            }
        }
    }

    // PDF links
    if let Some(links) = obj.get("link").and_then(Value::as_array) {
        for l in links {
            let ct = l
                .get("content-type")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_ascii_lowercase();
            if ct.contains("pdf") {
                if let Some(u) = l.get("URL").and_then(Value::as_str) {
                    push_unique_url(&mut pdf_urls, u);
                }
            }
        }
    }

    if paper.title.is_empty() && paper.doi.is_empty() {
        return None;
    }

    paper.normalize();
    Some(ResolvedPaper {
        paper,
        pdf_urls,
        sources: vec!["crossref".to_string()],
    })
}

// ---------------------------------------------------------------------------
// arXiv Atom XML Parser
// ---------------------------------------------------------------------------

fn parse_arxiv_atom(xml: &str, queried_id: &str) -> Option<ResolvedPaper> {
    static ENTRY_RE: OnceLock<Regex> = OnceLock::new();
    let entry_re =
        ENTRY_RE.get_or_init(|| Regex::new(r"(?is)<entry\b[^>]*>(.*?)</entry>").unwrap());
    let entry_body = &entry_re.captures(xml)?[1];

    let title = extract_xml_tag_text(entry_body, "title").unwrap_or_default();
    if title.is_empty() || title.eq_ignore_ascii_case("error") {
        return None;
    }

    let mut paper = Paper {
        title,
        arxiv_id: queried_id.to_string(),
        item_type: ItemType::Preprint,
        ..Paper::default()
    };
    let mut pdf_urls = Vec::new();

    if let Some(summary) = extract_xml_tag_text(entry_body, "summary") {
        paper.abstract_text = summary;
    }
    if let Some(pub_str) = extract_xml_tag_text(entry_body, "published") {
        let (y, d) = parse_date_string(&pub_str);
        if y > 0 {
            paper.year = y;
        }
        if !d.is_empty() {
            paper.published_date = d;
        }
    }
    if let Some(doi) = extract_xml_tag_text(entry_body, "arxiv:doi") {
        paper.doi = normalize_doi(&doi);
    }
    if let Some(jref) = extract_xml_tag_text(entry_body, "arxiv:journal_ref") {
        paper.journal = jref;
        paper.item_type = ItemType::JournalArticle;
    }
    if let Some(id_url) = extract_xml_tag_text(entry_body, "id") {
        paper.url = id_url;
    }

    // Authors: `<author><name>...</name></author>`
    static AUTHOR_RE: OnceLock<Regex> = OnceLock::new();
    let author_re = AUTHOR_RE.get_or_init(|| {
        Regex::new(r"(?is)<author\b[^>]*>.*?<name\b[^>]*>(.*?)</name>.*?</author>").unwrap()
    });
    for cap in author_re.captures_iter(entry_body) {
        let name = collapse_ws(&xml_unescape(&strip_xml_tags(&cap[1])));
        let c = Creator::parse_creator_string(&name);
        if !c.display_name().is_empty() {
            paper.creators.push(c);
        }
    }

    // PDF link: `<link ... title="pdf" href="...">` or `type="application/pdf"`
    static LINK_RE: OnceLock<Regex> = OnceLock::new();
    let link_re = LINK_RE.get_or_init(|| Regex::new(r"(?is)<link\b([^>]+)/?>").unwrap());
    static HREF_RE: OnceLock<Regex> = OnceLock::new();
    let href_re =
        HREF_RE.get_or_init(|| Regex::new(r#"(?i)\bhref\s*=\s*["']([^"']+)["']"#).unwrap());
    for cap in link_re.captures_iter(entry_body) {
        let attrs = &cap[1];
        let lower = attrs.to_ascii_lowercase();
        if lower.contains("title=\"pdf\"")
            || lower.contains("title='pdf'")
            || lower.contains("application/pdf")
        {
            if let Some(hcap) = href_re.captures(attrs) {
                push_unique_url(&mut pdf_urls, &xml_unescape(&hcap[1]));
            }
        }
    }
    if pdf_urls.is_empty() {
        push_unique_url(
            &mut pdf_urls,
            &format!("https://arxiv.org/pdf/{queried_id}.pdf"),
        );
    }

    paper.normalize();
    Some(ResolvedPaper {
        paper,
        pdf_urls,
        sources: vec!["arxiv".to_string()],
    })
}

fn extract_xml_tag_text(xml: &str, tag: &str) -> Option<String> {
    let open = format!("<{tag}");
    let close = format!("</{tag}>");
    let start = xml.find(&open)?;
    let rest = &xml[start + open.len()..];
    let gt = rest.find('>')?;
    let inner = &rest[gt + 1..];
    let end = inner.find(&close)?;
    let cleaned = collapse_ws(&xml_unescape(&strip_xml_tags(&inner[..end])));
    if cleaned.is_empty() {
        None
    } else {
        Some(cleaned)
    }
}

// ---------------------------------------------------------------------------
// Europe PMC Parser
// ---------------------------------------------------------------------------

fn parse_europepmc_result(val: &Value) -> Option<ResolvedPaper> {
    let obj = val.as_object()?;
    let title = obj
        .get("title")
        .and_then(Value::as_str)
        .map(|s| {
            collapse_ws(&xml_unescape(&strip_xml_tags(s)))
                .trim_end_matches('.')
                .to_string()
        })
        .unwrap_or_default();
    if title.is_empty() {
        return None;
    }

    let mut paper = Paper {
        title,
        ..Paper::default()
    };
    let mut pdf_urls = Vec::new();

    if let Some(pmid) = obj.get("pmid").and_then(Value::as_str) {
        paper.pmid = pmid.trim().to_string();
    }
    if let Some(pmcid) = obj.get("pmcid").and_then(Value::as_str) {
        paper.pmcid = pmcid.trim().to_ascii_uppercase();
    }
    if let Some(doi) = obj.get("doi").and_then(Value::as_str) {
        paper.doi = normalize_doi(doi);
    }
    if let Some(abs) = obj.get("abstractText").and_then(Value::as_str) {
        paper.abstract_text = collapse_ws(&xml_unescape(&strip_xml_tags(abs)));
    }
    if let Some(pg) = obj.get("pageInfo").and_then(Value::as_str) {
        paper.pages = pg.trim().to_string();
    }
    if let Some(cited) = obj.get("citedByCount").and_then(Value::as_i64) {
        paper.citation_count = cited.max(0) as i32;
    }
    if let Some(y_str) = obj.get("pubYear").and_then(Value::as_str) {
        if let Ok(y) = y_str.trim().parse::<i32>() {
            paper.year = y;
        }
    } else if let Some(y) = obj.get("pubYear").and_then(Value::as_i64) {
        paper.year = y as i32;
    }

    if let Some(ji) = obj.get("journalInfo").and_then(Value::as_object) {
        if let Some(vol) = ji.get("volume").and_then(Value::as_str) {
            paper.volume = vol.trim().to_string();
        }
        if let Some(iss) = ji.get("issue").and_then(Value::as_str) {
            paper.issue = iss.trim().to_string();
        }
        if paper.year == 0 {
            if let Some(y) = ji.get("yearOfPublication").and_then(Value::as_i64) {
                paper.year = y as i32;
            }
        }
        if let Some(dp) = ji.get("dateOfPublication").and_then(Value::as_str) {
            let (_, d) = parse_date_string(dp);
            if !d.is_empty() {
                paper.published_date = d;
            }
        }
        if let Some(j) = ji.get("journal").and_then(Value::as_object) {
            if let Some(name) = j.get("title").and_then(Value::as_str) {
                paper.journal = collapse_ws(name);
            }
            if let Some(abbrev) = j
                .get("medlineAbbreviation")
                .or_else(|| j.get("isoabbreviation"))
                .and_then(Value::as_str)
            {
                paper.journal_abbrev = collapse_ws(abbrev);
            }
            if let Some(issn) = j
                .get("issn")
                .or_else(|| j.get("essn"))
                .and_then(Value::as_str)
            {
                paper.issn = issn.trim().to_string();
            }
        }
    }

    if let Some(authors) = obj
        .get("authorList")
        .and_then(|al| al.get("author"))
        .and_then(Value::as_array)
    {
        for a in authors {
            let Some(amap) = a.as_object() else {
                continue;
            };
            let family = amap
                .get("lastName")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let given = amap
                .get("firstName")
                .or_else(|| amap.get("initials"))
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let full = amap
                .get("fullName")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
            let orcid = amap
                .get("authorId")
                .and_then(Value::as_object)
                .filter(|id| {
                    id.get("type")
                        .and_then(Value::as_str)
                        .is_some_and(|t| t.eq_ignore_ascii_case("orcid"))
                })
                .and_then(|id| id.get("value"))
                .and_then(Value::as_str)
                .map(strip_orcid_prefix)
                .unwrap_or_default();

            let creator = if !family.is_empty() || !given.is_empty() {
                Creator {
                    role: "author".to_string(),
                    family,
                    given,
                    literal: String::new(),
                    orcid,
                }
            } else if !full.is_empty() {
                let mut c = Creator::parse_creator_string(&full);
                c.orcid = orcid;
                c
            } else {
                Creator::default()
            };
            if !creator.display_name().is_empty() {
                paper.creators.push(creator);
            }
        }
    }

    if let Some(urls) = obj
        .get("fullTextUrlList")
        .and_then(|l| l.get("fullTextUrl"))
        .and_then(Value::as_array)
    {
        for u in urls {
            let style = u
                .get("documentStyle")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_ascii_lowercase();
            if style == "pdf" {
                if let Some(href) = u.get("url").and_then(Value::as_str) {
                    push_unique_url(&mut pdf_urls, href);
                }
            }
        }
    }

    paper.normalize();
    Some(ResolvedPaper {
        paper,
        pdf_urls,
        sources: vec!["europepmc".to_string()],
    })
}

// ---------------------------------------------------------------------------
// EasyScholar `.cc` Rank Extractor
// ---------------------------------------------------------------------------

fn extract_easyscholar_rank(val: &Value) -> Option<(f64, String)> {
    let data = val.get("data").unwrap_or(val);
    let rank_obj = data
        .get("officialRank")
        .and_then(|or| or.get("all").or_else(|| or.get("select")))
        .or_else(|| data.get("customRank").and_then(|cr| cr.get("rank")))
        .unwrap_or(data);

    let if_val = extract_f64_field(rank_obj, &["sciif", "impact_factor", "impactFactor", "if"])
        .or_else(|| extract_f64_field(data, &["sciif", "impact_factor", "impactFactor"]))
        .unwrap_or(0.0);

    let partition = extract_str_field(
        rank_obj,
        &[
            "sciUp",
            "sciUpSmall",
            "sci",
            "partition",
            "jcr",
            "cscd",
            "pku",
            "cssci",
        ],
    )
    .or_else(|| extract_str_field(data, &["partition", "sciUp", "sci"]))
    .unwrap_or_default();

    if if_val > 0.0 || !partition.is_empty() {
        Some((if_val, partition))
    } else {
        None
    }
}

fn extract_f64_field(val: &Value, keys: &[&str]) -> Option<f64> {
    let obj = val.as_object()?;
    for key in keys {
        match obj.get(*key) {
            Some(Value::Number(n)) => {
                if let Some(f) = n.as_f64() {
                    if f > 0.0 {
                        return Some(f);
                    }
                }
            }
            Some(Value::String(s)) => {
                if let Ok(f) = s.trim().parse::<f64>() {
                    if f > 0.0 {
                        return Some(f);
                    }
                }
            }
            _ => {}
        }
    }
    None
}

fn extract_str_field(val: &Value, keys: &[&str]) -> Option<String> {
    let obj = val.as_object()?;
    for key in keys {
        if let Some(Value::String(s)) = obj.get(*key) {
            let trimmed = s.trim();
            if !trimmed.is_empty() && trimmed != "-" && !trimmed.eq_ignore_ascii_case("none") {
                return Some(trimmed.to_string());
            }
        }
    }
    None
}

// ---------------------------------------------------------------------------
// Anti-False-Match Title Gate & Record Merging
// ---------------------------------------------------------------------------

fn is_correction_or_retraction(title: &str) -> bool {
    let lower = title.trim().to_ascii_lowercase();
    const MARKERS: &[&str] = &[
        "erratum",
        "corrigendum",
        "correction:",
        "correction to",
        "author correction",
        "publisher correction",
        "retraction",
        "retracted:",
        "withdrawal",
        "expression of concern",
        "addendum:",
        "reply to",
        "comment on",
    ];
    if MARKERS.iter().any(|m| lower.contains(m)) {
        return true;
    }
    title.contains("勘误") || title.contains("更正") || title.contains("撤稿")
}

fn select_best_title_candidate(
    query_title: &str,
    first_author_surname: &str,
    query_year: i32,
    query_wants_correction: bool,
    candidates: Vec<ResolvedPaper>,
) -> Option<ResolvedPaper> {
    let surname_norm = first_author_surname.trim().to_ascii_lowercase();
    let mut best: Option<(f64, ResolvedPaper)> = None;

    for cand in candidates {
        if cand.paper.title.trim().is_empty() {
            continue;
        }
        if !query_wants_correction && is_correction_or_retraction(&cand.paper.title) {
            continue;
        }
        let sim = title_similarity(query_title, &cand.paper.title);
        let year_ok =
            query_year > 0 && cand.paper.year > 0 && (query_year - cand.paper.year).abs() <= 1;
        let surname_ok = !surname_norm.is_empty()
            && cand.paper.creators.iter().any(|c| {
                let s = c.surname().to_ascii_lowercase();
                let d = c.display_name().to_ascii_lowercase();
                s == surname_norm || d.contains(&surname_norm)
            });

        let passes = sim >= 0.85 || (sim >= 0.75 && year_ok && surname_ok);
        if !passes {
            continue;
        }

        let rank_score =
            sim + if year_ok { 0.03 } else { 0.0 } + if surname_ok { 0.03 } else { 0.0 };
        let replace = match &best {
            None => true,
            Some((prev_score, _)) => rank_score > *prev_score,
        };
        if replace {
            best = Some((rank_score, cand));
        }
    }

    best.map(|(_, cand)| cand)
}

fn merge_resolved_records(primary: &mut ResolvedPaper, secondary: &ResolvedPaper) {
    merge_paper_enrichment(&mut primary.paper, &secondary.paper);
    for url in &secondary.pdf_urls {
        push_unique_url(&mut primary.pdf_urls, url);
    }
    for src in &secondary.sources {
        if !primary.sources.iter().any(|s| s == src) {
            primary.sources.push(src.clone());
        }
    }
}

/// Backfills missing or richer bibliographic fields from `remote` into `target`
/// without clobbering local user attachments, folders, or pinned CiteKeys.
pub fn merge_paper_enrichment(target: &mut Paper, remote: &Paper) {
    // Replace bare placeholder titles (like `DOI 10.1038/...` or `arXiv:...` or empty)
    let target_is_placeholder = target.title.trim().is_empty()
        || target.title.starts_with("DOI 10.")
        || target.title.starts_with("arXiv:")
        || target.title.starts_with("PMID ")
        || target.title.starts_with("CSTR:")
        || target.title.starts_with("http://")
        || target.title.starts_with("https://")
        || target.title == "Untitled PDF";
    if target_is_placeholder && !remote.title.trim().is_empty() {
        target.title = remote.title.clone();
    }

    // Upgrade Preprint -> Published if remote is a published work
    if target.item_type == ItemType::Preprint && remote.item_type != ItemType::Preprint {
        target.item_type = remote.item_type;
    }

    macro_rules! fill_if_empty {
        ($field:ident) => {
            if target.$field.trim().is_empty() && !remote.$field.trim().is_empty() {
                target.$field = remote.$field.clone();
            }
        };
    }

    fill_if_empty!(journal);
    fill_if_empty!(journal_abbrev);
    fill_if_empty!(volume);
    fill_if_empty!(issue);
    fill_if_empty!(pages);
    fill_if_empty!(issn);
    fill_if_empty!(isbn);
    fill_if_empty!(publisher);
    fill_if_empty!(doi);
    fill_if_empty!(pmid);
    fill_if_empty!(pmcid);
    fill_if_empty!(arxiv_id);
    fill_if_empty!(cstr);
    fill_if_empty!(url);
    fill_if_empty!(published_date);

    if target.year == 0 && remote.year > 0 {
        target.year = remote.year;
    }

    // Creators: prefer richer list (more authors, or same count with more ORCIDs/structured names)
    let target_score = creator_list_richness(&target.creators);
    let remote_score = creator_list_richness(&remote.creators);
    if remote_score > target_score {
        // Carry over any ORCIDs already present on target if remote missed them
        let mut merged = remote.creators.clone();
        for (i, c) in merged.iter_mut().enumerate() {
            if c.orcid.is_empty() {
                if let Some(prev) = target.creators.get(i) {
                    if !prev.orcid.is_empty() && prev.surname().eq_ignore_ascii_case(&c.surname()) {
                        c.orcid = prev.orcid.clone();
                    }
                }
            }
        }
        target.creators = merged;
        target.first_author.clear();
    } else if target.creators.len() == remote.creators.len() {
        for (tc, rc) in target.creators.iter_mut().zip(&remote.creators) {
            if tc.orcid.is_empty() && !rc.orcid.is_empty() {
                tc.orcid = rc.orcid.clone();
            }
        }
    }

    // Abstract: keep longer text
    if remote.abstract_text.trim().len() > target.abstract_text.trim().len() {
        target.abstract_text = remote.abstract_text.clone();
    }

    // Citation count: keep max
    if remote.citation_count > target.citation_count {
        target.citation_count = remote.citation_count;
    }

    // Metrics
    if target.impact_factor <= 0.0 && remote.impact_factor > 0.0 {
        target.impact_factor = remote.impact_factor;
    }
    fill_if_empty!(impact_factor_source);
    fill_if_empty!(journal_partition);

    // Union tags
    for tag in &remote.tags {
        let trimmed = tag.trim();
        if !trimmed.is_empty()
            && !target
                .tags
                .iter()
                .any(|existing| existing.eq_ignore_ascii_case(trimmed))
        {
            target.tags.push(trimmed.to_string());
        }
    }

    target.normalize();
}

fn creator_list_richness(creators: &[Creator]) -> usize {
    let structured = creators
        .iter()
        .filter(|c| !c.family.is_empty() && !c.given.is_empty())
        .count();
    let orcids = creators.iter().filter(|c| !c.orcid.is_empty()).count();
    creators.len() * 10 + structured * 2 + orcids * 3
}

// ---------------------------------------------------------------------------
// URL & String Helpers
// ---------------------------------------------------------------------------

fn strip_orcid_prefix(raw: &str) -> String {
    let trimmed = raw.trim();
    for pref in ["https://orcid.org/", "http://orcid.org/", "orcid:"] {
        if trimmed.len() > pref.len() && trimmed[..pref.len()].eq_ignore_ascii_case(pref) {
            return trimmed[pref.len()..].trim().to_string();
        }
    }
    trimmed.to_string()
}

fn push_unique_url(list: &mut Vec<String>, url: &str) {
    let trimmed = url.trim();
    if !trimmed.is_empty() && !list.iter().any(|existing| existing == trimmed) {
        list.push(trimmed.to_string());
    }
}

fn encode_doi_path(doi: &str) -> String {
    let mut out = String::with_capacity(doi.len());
    for b in doi.bytes() {
        if b.is_ascii_alphanumeric()
            || matches!(b, b'-' | b'_' | b'.' | b'~' | b'/' | b':' | b'(' | b')')
        {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

pub(crate) fn percent_encode(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for b in input.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}
