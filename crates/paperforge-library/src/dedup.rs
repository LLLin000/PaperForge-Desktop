//! 4-level deduplication engine (SHA-256, DOI/PMID/arXiv/CSTR, Preprint->Published,
//! Unicode char-bigram fuzzy title) and ACID lossless paper merge preserving all
//! attachments, organizer memberships, and historical citation aliases.

use crate::model::{
    normalize_doi, now_iso, strip_arxiv_version, unicode_is_combining_mark, DedupCandidate,
    ItemType, MergeOptions, Paper,
};
use crate::store::{
    get_paper_with_conn, load_all_papers_with_conn, record_alias_with_conn,
    sync_paper_fts_with_conn, sync_paper_standard_aliases, upsert_paper_row_with_conn,
    LibraryStore,
};
use crate::LibraryError;
use rusqlite::{params, Connection, OptionalExtension};
use std::collections::{HashMap, HashSet};
use unicode_normalization::UnicodeNormalization;

const PREPRINT_VENUES: &[&str] = &[
    "arxiv",
    "biorxiv",
    "medrxiv",
    "chemrxiv",
    "ssrn",
    "research square",
    "researchsquare",
    "preprints",
    "chinaxiv",
    "osf preprints",
    "techrxiv",
];

fn normalize_title_chars(s: &str) -> Vec<char> {
    let mut out = Vec::with_capacity(s.len());
    for ch in s.nfd() {
        if unicode_is_combining_mark(ch) {
            continue;
        }
        if ch.is_alphanumeric() {
            for lc in ch.to_lowercase() {
                out.push(lc);
            }
        }
    }
    out
}

struct BigramProfile {
    len: usize,
    total_bigrams: usize,
    counts: HashMap<(char, char), usize>,
}

impl BigramProfile {
    fn from_title(title: &str) -> Self {
        let chars = normalize_title_chars(title);
        let len = chars.len();
        if len < 2 {
            return Self {
                len,
                total_bigrams: 0,
                counts: HashMap::new(),
            };
        }
        let total_bigrams = len - 1;
        let mut counts = HashMap::with_capacity(total_bigrams);
        for window in chars.windows(2) {
            *counts.entry((window[0], window[1])).or_insert(0) += 1;
        }
        Self {
            len,
            total_bigrams,
            counts,
        }
    }

    fn dice(&self, other: &Self, min_threshold: f64) -> f64 {
        if self.len == 0 || other.len == 0 {
            return 0.0;
        }
        if self.total_bigrams == 0 || other.total_bigrams == 0 {
            return 0.0;
        }
        // Exact Dice upper bound: intersection <= min(total_a, total_b).
        let min_bg = self.total_bigrams.min(other.total_bigrams) as f64;
        let sum_bg = (self.total_bigrams + other.total_bigrams) as f64;
        if (2.0 * min_bg) / sum_bg < min_threshold {
            return 0.0;
        }
        let (smaller, larger) = if self.counts.len() <= other.counts.len() {
            (&self.counts, &other.counts)
        } else {
            (&other.counts, &self.counts)
        };
        let mut intersection = 0usize;
        for (bg, &cnt_a) in smaller {
            if let Some(&cnt_b) = larger.get(bg) {
                intersection += cnt_a.min(cnt_b);
            }
        }
        (2.0 * intersection as f64) / sum_bg
    }
}

/// Computes the Unicode character-bigram Dice coefficient in `[0.0, 1.0]`.
/// Works uniformly across English, accented European, and Chinese/CJK titles.
pub fn title_similarity(a: &str, b: &str) -> f64 {
    let chars_a = normalize_title_chars(a);
    let chars_b = normalize_title_chars(b);
    if chars_a.is_empty() || chars_b.is_empty() {
        return 0.0;
    }
    if chars_a == chars_b {
        return 1.0;
    }
    if chars_a.len() < 2 || chars_b.len() < 2 {
        return 0.0;
    }
    let pa = BigramProfile::from_title(a);
    let pb = BigramProfile::from_title(b);
    pa.dice(&pb, 0.0)
}

fn is_preprint_paper(p: &Paper) -> bool {
    if p.item_type == ItemType::Preprint {
        return true;
    }
    let j_lower = p.journal.trim().to_ascii_lowercase();
    if !j_lower.is_empty() && PREPRINT_VENUES.iter().any(|v| j_lower.contains(v)) {
        return true;
    }
    !p.arxiv_id.trim().is_empty() && j_lower.is_empty()
}

fn paper_sha256_set(p: &Paper) -> HashSet<String> {
    let mut set = HashSet::new();
    let main = p.pdf_sha256.trim().to_ascii_lowercase();
    if !main.is_empty() {
        set.insert(main);
    }
    for att in &p.attachments {
        let sha = att.sha256.trim().to_ascii_lowercase();
        if !sha.is_empty() {
            set.insert(sha);
        }
    }
    set
}

fn richness_score(p: &Paper) -> i32 {
    let mut score = 0i32;
    if !is_preprint_paper(p) {
        score += 50;
    }
    if !p.doi.trim().is_empty() {
        score += 15;
    }
    if p.has_pdf || !p.pdf_path.trim().is_empty() {
        score += 12;
    }
    if p.cite_key_pinned {
        score += 10;
    }
    if !p.journal.trim().is_empty() {
        score += 8;
    }
    if p.ocr_status.eq_ignore_ascii_case("done") {
        score += 6;
    }
    if !p.abstract_text.trim().is_empty() {
        score += 5;
    }
    if !p.pmid.trim().is_empty() || !p.pmcid.trim().is_empty() || !p.cstr.trim().is_empty() {
        score += 4;
    }
    if !p.volume.trim().is_empty() || !p.pages.trim().is_empty() {
        score += 2;
    }
    if p.impact_factor > 0.0 {
        score += 2;
    }
    score += p.creators.len().min(6) as i32;
    score
}

fn choose_primary<'a>(a: &'a Paper, b: &'a Paper) -> (&'a Paper, &'a Paper) {
    let sa = richness_score(a);
    let sb = richness_score(b);
    if sa != sb {
        return if sa > sb { (a, b) } else { (b, a) };
    }
    // Earlier created_at wins if both non-empty; otherwise lexicographically smaller ID.
    if !a.created_at.is_empty() && !b.created_at.is_empty() && a.created_at != b.created_at {
        return if a.created_at < b.created_at {
            (a, b)
        } else {
            (b, a)
        };
    }
    if a.id <= b.id {
        (a, b)
    } else {
        (b, a)
    }
}

struct PreparedPaper<'a> {
    paper: &'a Paper,
    shas: HashSet<String>,
    norm_doi: String,
    pmid: String,
    base_arxiv: String,
    cstr: String,
    is_preprint: bool,
    title_norm: Vec<char>,
    bigrams: BigramProfile,
}

impl<'a> PreparedPaper<'a> {
    fn new(paper: &'a Paper) -> Self {
        let title_norm = normalize_title_chars(&paper.title);
        let bigrams = BigramProfile::from_title(&paper.title);
        Self {
            paper,
            shas: paper_sha256_set(paper),
            norm_doi: normalize_doi(&paper.doi).to_ascii_lowercase(),
            pmid: paper.pmid.trim().to_string(),
            base_arxiv: strip_arxiv_version(&paper.arxiv_id).to_ascii_lowercase(),
            cstr: paper.cstr.trim().to_ascii_lowercase(),
            is_preprint: is_preprint_paper(paper),
            title_norm,
            bigrams,
        }
    }
}

fn match_prepared_pair(
    a: &PreparedPaper<'_>,
    b: &PreparedPaper<'_>,
) -> Option<(u8, f64, String, bool)> {
    // Level 1: Identical PDF SHA-256
    if !a.shas.is_empty() && !b.shas.is_empty() && a.shas.iter().any(|h| b.shas.contains(h)) {
        return Some((1, 1.0, "Identical PDF SHA-256 digest".to_string(), false));
    }

    // Level 2: Exact persistent identifier (DOI / PMID / version-stripped arXiv / CSTR)
    if !a.norm_doi.is_empty() && a.norm_doi == b.norm_doi {
        return Some((
            2,
            1.0,
            format!("Identical DOI ({})", a.norm_doi),
            a.is_preprint != b.is_preprint,
        ));
    }
    if !a.pmid.is_empty() && a.pmid == b.pmid {
        return Some((
            2,
            1.0,
            format!("Identical PMID ({})", a.pmid),
            a.is_preprint != b.is_preprint,
        ));
    }
    if !a.base_arxiv.is_empty() && a.base_arxiv == b.base_arxiv {
        return Some((
            2,
            1.0,
            format!("Identical arXiv ID ({})", a.base_arxiv),
            a.is_preprint != b.is_preprint,
        ));
    }
    if !a.cstr.is_empty() && a.cstr == b.cstr {
        return Some((
            2,
            1.0,
            format!("Identical CSTR ({})", a.cstr),
            a.is_preprint != b.is_preprint,
        ));
    }

    // Need substantive titles for L3 / L4
    if a.title_norm.len() < 4 || b.title_norm.len() < 4 {
        return None;
    }

    let exact_title = a.title_norm == b.title_norm;

    // Level 3: Preprint -> Published upgrade (one preprint, one published, high title similarity)
    if a.is_preprint != b.is_preprint {
        let year_ok =
            a.paper.year == 0 || b.paper.year == 0 || (a.paper.year - b.paper.year).abs() <= 3;
        if year_ok {
            let sim = if exact_title {
                1.0
            } else {
                a.bigrams.dice(&b.bigrams, 0.85)
            };
            if sim >= 0.85 {
                return Some((
                    3,
                    sim,
                    format!(
                        "Preprint-to-published upgrade (title similarity {:.0}%)",
                        sim * 100.0
                    ),
                    true,
                ));
            }
        }
    }

    // Level 4: Fuzzy title similarity >= 0.90 within +-1 year
    let year_close =
        a.paper.year == 0 || b.paper.year == 0 || (a.paper.year - b.paper.year).abs() <= 1;
    if year_close {
        let sim = if exact_title {
            1.0
        } else {
            a.bigrams.dice(&b.bigrams, 0.90)
        };
        if sim >= 0.90 {
            return Some((
                4,
                sim,
                format!("Fuzzy title match ({:.0}% similarity)", sim * 100.0),
                false,
            ));
        }
    }

    None
}

fn canonical_pair(a: &str, b: &str) -> (String, String) {
    if a <= b {
        (a.to_string(), b.to_string())
    } else {
        (b.to_string(), a.to_string())
    }
}

pub(crate) fn find_duplicates_with_conn(
    conn: &Connection,
) -> Result<Vec<DedupCandidate>, LibraryError> {
    let papers = load_all_papers_with_conn(conn)?;
    if papers.len() < 2 {
        return Ok(Vec::new());
    }

    let mut ignored: HashSet<(String, String)> = HashSet::new();
    {
        let mut stmt = conn.prepare("SELECT paper_a, paper_b FROM dedup_ignored")?;
        let rows = stmt.query_map([], |row| {
            Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))
        })?;
        for row in rows {
            let (a, b) = row?;
            ignored.insert(canonical_pair(&a, &b));
        }
    }

    let prepared: Vec<PreparedPaper<'_>> = papers.iter().map(PreparedPaper::new).collect();
    let mut candidates = Vec::new();

    for i in 0..prepared.len() {
        for j in (i + 1)..prepared.len() {
            let pair_key = canonical_pair(&prepared[i].paper.id, &prepared[j].paper.id);
            if ignored.contains(&pair_key) {
                continue;
            }
            if let Some((level, score, reason, is_preprint_upgrade)) =
                match_prepared_pair(&prepared[i], &prepared[j])
            {
                let (primary, secondary) = choose_primary(prepared[i].paper, prepared[j].paper);
                candidates.push(DedupCandidate {
                    primary_id: primary.id.clone(),
                    secondary_id: secondary.id.clone(),
                    level,
                    score,
                    reason,
                    is_preprint_upgrade,
                });
            }
        }
    }

    candidates.sort_by(|a, b| {
        a.level
            .cmp(&b.level)
            .then_with(|| b.score.total_cmp(&a.score))
            .then_with(|| a.primary_id.cmp(&b.primary_id))
            .then_with(|| a.secondary_id.cmp(&b.secondary_id))
    });

    Ok(candidates)
}

impl LibraryStore {
    /// Checks an incoming (not yet persisted) paper against the library across all 4
    /// deduplication levels and returns the highest-priority match, if any.
    pub fn check_incoming_duplicate(
        &self,
        incoming: &Paper,
    ) -> Result<Option<DedupCandidate>, LibraryError> {
        let mut norm_incoming = incoming.clone();
        norm_incoming.normalize();
        let prep_in = PreparedPaper::new(&norm_incoming);

        let conn = self.lock_conn();
        let existing = load_all_papers_with_conn(&conn)?;
        let mut best: Option<DedupCandidate> = None;

        for item in &existing {
            if !norm_incoming.id.is_empty() && item.id == norm_incoming.id {
                continue;
            }
            let prep_ex = PreparedPaper::new(item);
            if let Some((level, score, reason, is_preprint_upgrade)) =
                match_prepared_pair(&prep_ex, &prep_in)
            {
                let candidate = DedupCandidate {
                    primary_id: item.id.clone(),
                    secondary_id: norm_incoming.id.clone(),
                    level,
                    score,
                    reason,
                    is_preprint_upgrade,
                };
                let replace = match &best {
                    None => true,
                    Some(prev) => {
                        candidate.level < prev.level
                            || (candidate.level == prev.level && candidate.score > prev.score)
                    }
                };
                if replace {
                    best = Some(candidate);
                }
            }
        }

        Ok(best)
    }

    /// Scans the library for duplicate candidates across all 4 levels, excluding ignored pairs.
    pub fn find_duplicates(&self) -> Result<Vec<DedupCandidate>, LibraryError> {
        let conn = self.lock_conn();
        find_duplicates_with_conn(&conn)
    }

    /// Permanently suppresses a duplicate pair `(a, b)` from future [`Self::find_duplicates`] scans.
    pub fn ignore_duplicate(&self, a: &str, b: &str, reason: &str) -> Result<(), LibraryError> {
        let ta = a.trim();
        let tb = b.trim();
        if ta.is_empty() || tb.is_empty() || ta == tb {
            return Err(LibraryError::InvalidInput(
                "ignore_duplicate requires two distinct non-empty paper IDs".to_string(),
            ));
        }
        let (pa, pb) = canonical_pair(ta, tb);
        let conn = self.lock_conn();
        conn.execute(
            "INSERT INTO dedup_ignored (paper_a, paper_b, reason, created_at)
             VALUES (?1, ?2, ?3, ?4)
             ON CONFLICT(paper_a, paper_b) DO UPDATE SET
                reason = excluded.reason,
                created_at = excluded.created_at",
            params![&pa, &pb, reason.trim(), now_iso()],
        )?;
        Ok(())
    }

    /// Losslessly merges `secondary_id` into `primary_id` inside a single ACID SQLite transaction:
    /// - Combines richest bibliographic metadata (respecting `opts`).
    /// - Re-parents attachments, demoting a conflicting secondary `main_pdf` to `preprint` or `supplementary`.
    /// - Unions `org_memberships`, `tags`, `collections`, and `extra`.
    /// - Preserves secondary ID, CiteKey, DOI, PMID, arXiv ID, CSTR, and SHA-256 in `paper_aliases`
    ///   so existing citations never break.
    /// - Deletes secondary, updates primary & FTS5, mirrors `org-snapshot.json`, and syncs `.bib` exports.
    pub fn merge_papers(
        &self,
        primary_id: &str,
        secondary_id: &str,
        opts: MergeOptions,
    ) -> Result<Paper, LibraryError> {
        let pid = primary_id.trim();
        let sid = secondary_id.trim();
        if pid.is_empty() || sid.is_empty() {
            return Err(LibraryError::InvalidInput(
                "primary_id and secondary_id are required".to_string(),
            ));
        }
        if pid == sid {
            return Err(LibraryError::InvalidInput(
                "cannot merge a paper into itself".to_string(),
            ));
        }

        let mut conn = self.lock_conn();
        {
            let tx = conn.transaction()?;

            let mut primary = get_paper_with_conn(&tx, pid)?
                .ok_or_else(|| LibraryError::NotFound(format!("primary paper not found: {pid}")))?;
            let secondary = get_paper_with_conn(&tx, sid)?.ok_or_else(|| {
                LibraryError::NotFound(format!("secondary paper not found: {sid}"))
            })?;

            let secondary_was_preprint = is_preprint_paper(&secondary);
            let primary_had_main_pdf = primary.has_pdf
                || !primary.pdf_path.trim().is_empty()
                || primary.attachments.iter().any(|a| a.role == "main_pdf");
            let mut primary_att_shas: HashSet<String> = primary
                .attachments
                .iter()
                .map(|a| a.sha256.trim().to_ascii_lowercase())
                .filter(|s| !s.is_empty())
                .collect();

            merge_metadata_fields(&mut primary, &secondary, opts);
            primary.updated_at = now_iso();

            // 1. Re-parent secondary attachments to primary
            for att in &secondary.attachments {
                let sha_lower = att.sha256.trim().to_ascii_lowercase();
                if !sha_lower.is_empty() && primary_att_shas.contains(&sha_lower) {
                    tx.execute(
                        "DELETE FROM paper_attachments WHERE id = ?1",
                        params![&att.id],
                    )?;
                    continue;
                }
                let new_role = if att.role == "main_pdf" && primary_had_main_pdf {
                    if secondary_was_preprint {
                        "preprint"
                    } else {
                        "supplementary"
                    }
                } else {
                    att.role.as_str()
                };
                tx.execute(
                    "UPDATE paper_attachments SET paper_id = ?1, role = ?2 WHERE id = ?3",
                    params![pid, new_role, &att.id],
                )?;
                if !sha_lower.is_empty() {
                    primary_att_shas.insert(sha_lower);
                }
            }

            // 2. Union organizer memberships
            tx.execute(
                "INSERT OR IGNORE INTO org_memberships (folder_id, paper_key, added_at)
                 SELECT folder_id, ?1, added_at FROM org_memberships WHERE paper_key = ?2",
                params![pid, sid],
            )?;
            tx.execute(
                "DELETE FROM org_memberships WHERE paper_key = ?1",
                params![sid],
            )?;

            // 3. Preserve historical aliases from secondary
            let sec_aliases: Vec<(String, String)> = {
                let mut stmt =
                    tx.prepare("SELECT alias, alias_type FROM paper_aliases WHERE paper_id = ?1")?;
                let rows = stmt.query_map(params![sid], |row| {
                    Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))
                })?;
                let mut list = Vec::new();
                for row in rows {
                    list.push(row?);
                }
                list
            };
            tx.execute(
                "DELETE FROM paper_aliases WHERE paper_id = ?1",
                params![sid],
            )?;

            if opts.keep_secondary_as_alias {
                for (alias, alias_type) in sec_aliases {
                    record_alias_with_conn(&tx, pid, &alias, &alias_type)?;
                }
                record_alias_with_conn(&tx, pid, &secondary.id, "merged_id")?;
                record_alias_with_conn(&tx, pid, &secondary.cite_key, "merged_cite_key")?;
                record_alias_with_conn(&tx, pid, &secondary.doi, "merged_doi")?;
                record_alias_with_conn(&tx, pid, &secondary.pmid, "merged_pmid")?;
                record_alias_with_conn(&tx, pid, &secondary.arxiv_id, "merged_arxiv")?;
                record_alias_with_conn(&tx, pid, &secondary.cstr, "merged_cstr")?;
                record_alias_with_conn(&tx, pid, &secondary.pdf_sha256, "merged_sha256")?;
            }

            // 3b. Re-parent secondary structured annotations to primary before cascading delete
            tx.execute(
                "UPDATE paper_annotations SET paper_id = ?1 WHERE paper_id = ?2",
                params![pid, sid],
            )?;

            // 4. Clean up secondary records & delete secondary paper
            tx.execute("DELETE FROM paper_fts WHERE paper_id = ?1", params![sid])?;
            tx.execute(
                "DELETE FROM dedup_ignored WHERE paper_a = ?1 OR paper_b = ?1",
                params![sid],
            )?;
            tx.execute("DELETE FROM papers WHERE zotero_key = ?1", params![sid])?;

            // 5. Persist merged primary row, FTS5, and standard aliases
            upsert_paper_row_with_conn(&tx, &primary)?;
            sync_paper_fts_with_conn(&tx, &primary)?;
            sync_paper_standard_aliases(&tx, &primary)?;

            // Clean any leftover stale `paper_attachments` check for primary's `has_pdf`
            let att_has_pdf: Option<(String, String)> = tx
                .query_row(
                    "SELECT abs_path, sha256 FROM paper_attachments
                     WHERE paper_id = ?1 AND role = 'main_pdf'
                     ORDER BY created_at ASC LIMIT 1",
                    params![pid],
                    |row| Ok((row.get(0)?, row.get(1)?)),
                )
                .optional()?;
            if primary.pdf_path.trim().is_empty() {
                if let Some((abs_path, sha)) = att_has_pdf {
                    if !abs_path.trim().is_empty() {
                        tx.execute(
                            "UPDATE papers SET has_pdf = 1, pdf_path = ?1, pdf_sha256 = CASE WHEN pdf_sha256 <> '' THEN pdf_sha256 ELSE ?2 END WHERE zotero_key = ?3",
                            params![&abs_path, &sha, pid],
                        )?;
                    }
                }
            }

            tx.commit()?;
        }

        let merged = get_paper_with_conn(&conn, pid)?
            .ok_or_else(|| LibraryError::NotFound(format!("merged paper not found: {pid}")))?;
        let _ = self.write_org_snapshot_with_conn(&conn);
        let _ = self.sync_bib_exports_with_conn(&conn);
        Ok(merged)
    }
}

fn merge_metadata_fields(primary: &mut Paper, secondary: &Paper, opts: MergeOptions) {
    // Title
    if (opts.prefer_secondary_title && !secondary.title.trim().is_empty())
        || primary.title.trim().is_empty()
    {
        primary.title = secondary.title.clone();
    }

    // Venue & publication details
    let upgrade_preprint = is_preprint_paper(primary) && !is_preprint_paper(secondary);
    let take_sec_venue = opts.prefer_secondary_venue || upgrade_preprint;

    if take_sec_venue && !secondary.journal.trim().is_empty() {
        primary.journal = secondary.journal.clone();
        if secondary.item_type != ItemType::Preprint {
            primary.item_type = secondary.item_type;
        }
    } else if primary.journal.trim().is_empty() && !secondary.journal.trim().is_empty() {
        primary.journal = secondary.journal.clone();
    }

    if (take_sec_venue || primary.year == 0) && secondary.year > 0 {
        primary.year = secondary.year;
    }

    macro_rules! merge_str_field {
        ($field:ident, $prefer_sec:expr) => {
            if ($prefer_sec && !secondary.$field.trim().is_empty())
                || primary.$field.trim().is_empty()
            {
                primary.$field = secondary.$field.clone();
            }
        };
    }

    merge_str_field!(published_date, take_sec_venue);
    merge_str_field!(journal_abbrev, take_sec_venue);
    merge_str_field!(volume, take_sec_venue);
    merge_str_field!(issue, take_sec_venue);
    merge_str_field!(pages, take_sec_venue);
    merge_str_field!(issn, take_sec_venue);
    merge_str_field!(isbn, take_sec_venue);
    merge_str_field!(publisher, take_sec_venue);

    // Persistent identifiers: fill missing without discarding primary's
    merge_str_field!(doi, upgrade_preprint);
    merge_str_field!(pmid, false);
    merge_str_field!(pmcid, false);
    merge_str_field!(arxiv_id, false);
    merge_str_field!(cstr, false);
    merge_str_field!(url, false);
    merge_str_field!(domain, false);

    // Creators: pick richer list
    let primary_orcid_cnt = primary
        .creators
        .iter()
        .filter(|c| !c.orcid.trim().is_empty())
        .count();
    let secondary_orcid_cnt = secondary
        .creators
        .iter()
        .filter(|c| !c.orcid.trim().is_empty())
        .count();
    if secondary.creators.len() > primary.creators.len()
        || (secondary.creators.len() == primary.creators.len()
            && secondary_orcid_cnt > primary_orcid_cnt)
    {
        primary.creators = secondary.creators.clone();
    }
    if primary.first_author.trim().is_empty() {
        primary.first_author = secondary.first_author.clone();
    }

    // Abstract: keep longer text
    if secondary.abstract_text.trim().len() > primary.abstract_text.trim().len() {
        primary.abstract_text = secondary.abstract_text.clone();
    }

    // Metrics
    if primary.impact_factor <= 0.0 && secondary.impact_factor > 0.0 {
        primary.impact_factor = secondary.impact_factor;
    }
    merge_str_field!(impact_factor_source, false);
    merge_str_field!(journal_partition, false);
    if secondary.citation_count > primary.citation_count {
        primary.citation_count = secondary.citation_count;
    }

    // PDF fallback if primary lacked PDF
    if (!primary.has_pdf || primary.pdf_path.trim().is_empty())
        && (secondary.has_pdf || !secondary.pdf_path.trim().is_empty())
    {
        primary.has_pdf = true;
        primary.pdf_path = secondary.pdf_path.clone();
        if primary.pdf_sha256.trim().is_empty() {
            primary.pdf_sha256 = secondary.pdf_sha256.clone();
        }
    }

    // OCR / deep reading progression
    if primary.ocr_status.trim().is_empty()
        || (!primary.ocr_status.eq_ignore_ascii_case("done")
            && secondary.ocr_status.eq_ignore_ascii_case("done"))
    {
        primary.ocr_status = secondary.ocr_status.clone();
    }
    if primary.deep_reading_status.trim().is_empty()
        || (!primary.deep_reading_status.eq_ignore_ascii_case("done")
            && secondary.deep_reading_status.eq_ignore_ascii_case("done"))
    {
        primary.deep_reading_status = secondary.deep_reading_status.clone();
    }

    // Union tags and collections (case-insensitive dedup preserving order)
    for tag in &secondary.tags {
        let trimmed = tag.trim();
        if !trimmed.is_empty()
            && !primary
                .tags
                .iter()
                .any(|existing| existing.eq_ignore_ascii_case(trimmed))
        {
            primary.tags.push(trimmed.to_string());
        }
    }
    for col in &secondary.collections {
        let trimmed = col.trim();
        if !trimmed.is_empty()
            && !primary
                .collections
                .iter()
                .any(|existing| existing.eq_ignore_ascii_case(trimmed))
        {
            primary.collections.push(trimmed.to_string());
        }
    }

    // Preserve reading/star state
    primary.starred = primary.starred || secondary.starred;
    primary.unread = primary.unread && secondary.unread;

    // Merge extra KV pairs
    for (k, v) in &secondary.extra {
        primary.extra.entry(k.clone()).or_insert_with(|| v.clone());
    }

    primary.normalize();
}
