//! Better-BibTeX-grade CiteKey generation, Windows-safe human-readable PDF archiving,
//! and streaming SHA-256 hashing.

use crate::model::{
    contains_cjk, next_scoped_id, now_iso, unicode_is_combining_mark, ArchiveMode, Attachment,
    Creator, Paper,
};
use crate::LibraryError;
use sha2::{Digest, Sha256};
use std::collections::HashSet;
use std::fs::{self, File};
use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use unicode_normalization::UnicodeNormalization;

const HASH_BUF_SIZE: usize = 64 * 1024;
const MAX_AUTHOR_SEGMENT_CHARS: usize = 24;
const MAX_TITLE_SEGMENT_CHARS: usize = 48;
const MAX_TITLE_WORDS: usize = 5;

const STOPWORDS: &[&str] = &[
    "a", "an", "the", "of", "in", "on", "at", "to", "for", "with", "by", "from", "as", "into",
    "about", "over", "under", "between", "through", "without", "and", "or", "but", "nor", "is",
    "are", "was", "were", "be", "been", "being", "that", "this", "these", "those", "via", "its",
    "their", "our", "your", "de", "la", "le", "les", "des", "du", "der", "die", "das", "und", "et",
];

const CJK_SURNAME_PINYIN: &[(char, &str)] = &[
    ('王', "wang"),
    ('李', "li"),
    ('张', "zhang"),
    ('張', "zhang"),
    ('刘', "liu"),
    ('劉', "liu"),
    ('陈', "chen"),
    ('陳', "chen"),
    ('杨', "yang"),
    ('楊', "yang"),
    ('黄', "huang"),
    ('黃', "huang"),
    ('赵', "zhao"),
    ('趙', "zhao"),
    ('周', "zhou"),
    ('吴', "wu"),
    ('吳', "wu"),
    ('徐', "xu"),
    ('孙', "sun"),
    ('孫', "sun"),
    ('马', "ma"),
    ('馬', "ma"),
    ('朱', "zhu"),
    ('胡', "hu"),
    ('郭', "guo"),
    ('何', "he"),
    ('林', "lin"),
    ('罗', "luo"),
    ('羅', "luo"),
    ('高', "gao"),
    ('郑', "zheng"),
    ('鄭', "zheng"),
    ('梁', "liang"),
    ('谢', "xie"),
    ('謝', "xie"),
    ('宋', "song"),
    ('唐', "tang"),
    ('许', "xu"),
    ('許', "xu"),
    ('邓', "deng"),
    ('鄧', "deng"),
    ('冯', "feng"),
    ('馮', "feng"),
    ('韩', "han"),
    ('韓', "han"),
    ('曹', "cao"),
    ('曾', "zeng"),
    ('彭', "peng"),
    ('萧', "xiao"),
    ('蕭', "xiao"),
    ('蔡', "cai"),
    ('潘', "pan"),
    ('田', "tian"),
    ('董', "dong"),
    ('袁', "yuan"),
    ('于', "yu"),
    ('余', "yu"),
    ('叶', "ye"),
    ('葉', "ye"),
    ('蒋', "jiang"),
    ('蔣', "jiang"),
    ('杜', "du"),
    ('苏', "su"),
    ('蘇', "su"),
    ('魏', "wei"),
    ('程', "cheng"),
    ('吕', "lv"),
    ('呂', "lv"),
    ('丁', "ding"),
    ('沈', "shen"),
    ('任', "ren"),
    ('姚', "yao"),
    ('卢', "lu"),
    ('盧', "lu"),
    ('傅', "fu"),
    ('钟', "zhong"),
    ('鍾', "zhong"),
    ('姜', "jiang"),
    ('崔', "cui"),
    ('谭', "tan"),
    ('譚', "tan"),
    ('廖', "liao"),
    ('范', "fan"),
    ('汪', "wang"),
    ('陆', "lu"),
    ('陸', "lu"),
    ('金', "jin"),
    ('石', "shi"),
    ('戴', "dai"),
    ('贾', "jia"),
    ('賈', "jia"),
    ('韦', "wei"),
    ('韋', "wei"),
    ('夏', "xia"),
    ('邱', "qiu"),
    ('方', "fang"),
    ('侯', "hou"),
    ('邹', "zou"),
    ('鄒', "zou"),
    ('熊', "xiong"),
    ('孟', "meng"),
    ('秦', "qin"),
    ('白', "bai"),
    ('江', "jiang"),
    ('阎', "yan"),
    ('薛', "xue"),
    ('尹', "yin"),
    ('段', "duan"),
    ('雷', "lei"),
    ('黎', "li"),
    ('史', "shi"),
    ('龙', "long"),
    ('龍', "long"),
    ('陶', "tao"),
    ('贺', "he"),
    ('顧', "gu"),
    ('顾', "gu"),
    ('毛', "mao"),
    ('郝', "hao"),
    ('龚', "gong"),
    ('邵', "shao"),
    ('万', "wan"),
    ('钱', "qian"),
    ('錢', "qian"),
    ('严', "yan"),
    ('嚴', "yan"),
    ('莫', "mo"),
    ('孔', "kong"),
];

const WINDOWS_RESERVED_NAMES: &[&str] = &[
    "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8",
    "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
];

fn fold_special_latin(ch: char) -> Option<&'static str> {
    match ch {
        'ø' | 'Ø' => Some("o"),
        'ł' | 'Ł' => Some("l"),
        'ß' => Some("ss"),
        'æ' | 'Æ' => Some("ae"),
        'œ' | 'Œ' => Some("oe"),
        'ð' | 'Ð' | 'đ' | 'Đ' => Some("d"),
        'þ' | 'Þ' => Some("th"),
        _ => None,
    }
}

/// Folds Unicode Latin diacritics via NFD to lowercase ASCII alphanumerics.
pub(crate) fn fold_ascii_alnum(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for ch in input.chars() {
        if let Some(repl) = fold_special_latin(ch) {
            out.push_str(repl);
            continue;
        }
        for decomposed in ch.nfd() {
            if unicode_is_combining_mark(decomposed) {
                continue;
            }
            if decomposed.is_ascii_alphanumeric() {
                out.push(decomposed.to_ascii_lowercase());
            }
        }
    }
    out
}

fn cjk_surname_to_pinyin(surname: &str) -> Option<&'static str> {
    let first = surname.trim().chars().next()?;
    CJK_SURNAME_PINYIN
        .iter()
        .find(|(ch, _)| *ch == first)
        .map(|(_, py)| *py)
}

fn author_cite_segment(paper: &Paper) -> String {
    let raw_surname = if let Some(first) = paper.creators.first() {
        first.surname()
    } else if !paper.first_author.trim().is_empty() {
        Creator::parse_creator_string(&paper.first_author).surname()
    } else {
        String::new()
    };

    let trimmed = raw_surname.trim();
    if trimmed.is_empty() {
        return "anon".to_string();
    }

    let folded = fold_ascii_alnum(trimmed);
    if !folded.is_empty() {
        return folded.chars().take(20).collect();
    }

    if let Some(py) = cjk_surname_to_pinyin(trimmed) {
        return py.to_string();
    }

    if contains_cjk(trimmed) {
        return "zh".to_string();
    }

    "anon".to_string()
}

fn title_cite_word(title: &str) -> String {
    let mut first_any = String::new();
    let mut current = String::new();

    let flush_word = |word: &mut String, first_any: &mut String| -> Option<String> {
        if word.is_empty() {
            return None;
        }
        let w = std::mem::take(word);
        if first_any.is_empty() {
            *first_any = w.clone();
        }
        if w.len() >= 2 && !STOPWORDS.contains(&w.as_str()) {
            Some(w.chars().take(16).collect())
        } else {
            None
        }
    };

    for ch in title.chars() {
        if let Some(repl) = fold_special_latin(ch) {
            current.push_str(repl);
            continue;
        }
        let mut pushed_alnum = false;
        for decomposed in ch.nfd() {
            if unicode_is_combining_mark(decomposed) {
                continue;
            }
            if decomposed.is_ascii_alphanumeric() {
                current.push(decomposed.to_ascii_lowercase());
                pushed_alnum = true;
            }
        }
        if !pushed_alnum {
            if let Some(hit) = flush_word(&mut current, &mut first_any) {
                return hit;
            }
        }
    }
    if let Some(hit) = flush_word(&mut current, &mut first_any) {
        return hit;
    }

    if !first_any.is_empty() {
        return first_any.chars().take(16).collect();
    }

    // Pure CJK title with no ASCII tokens: leave empty so `zhang2025` / `zh2025` stays crisp.
    String::new()
}

/// Generates a deterministic, ASCII-safe, Better-BibTeX-style CiteKey with NFD diacritic
/// folding, stopword filtering, CJK fallback, and `a..z` collision suffixes.
pub fn generate_cite_key(paper: &Paper, existing: &HashSet<String>) -> String {
    let author = author_cite_segment(paper);
    let year = if paper.year > 0 {
        paper.year.to_string()
    } else {
        String::new()
    };
    let word = title_cite_word(&paper.title);

    let mut base = format!("{author}{year}{word}");
    if base.is_empty() {
        base = "paper".to_string();
    }

    let existing_lower: HashSet<String> = existing.iter().map(|k| k.to_ascii_lowercase()).collect();

    if !existing_lower.contains(&base.to_ascii_lowercase()) {
        return base;
    }

    for suffix in 'a'..='z' {
        let candidate = format!("{base}{suffix}");
        if !existing_lower.contains(&candidate.to_ascii_lowercase()) {
            return candidate;
        }
    }

    let mut idx = 2u32;
    loop {
        let candidate = format!("{base}{idx}");
        if !existing_lower.contains(&candidate.to_ascii_lowercase()) {
            return candidate;
        }
        idx += 1;
    }
}

fn sanitize_filename_token(raw: &str, max_chars: usize) -> String {
    let mut out = String::new();
    let mut prev_sep = true;
    for ch in raw.trim().chars() {
        if ch.is_control()
            || matches!(
                ch,
                '<' | '>' | ':' | '"' | '/' | '\\' | '|' | '?' | '*' | '\u{007F}'
            )
        {
            if !prev_sep {
                out.push('_');
                prev_sep = true;
            }
            continue;
        }
        if ch.is_whitespace() || matches!(ch, '_' | ',' | ';' | '(' | ')' | '[' | ']' | '{' | '}') {
            if !prev_sep {
                out.push('_');
                prev_sep = true;
            }
            continue;
        }
        if ch.is_alphanumeric() || ch == '-' {
            out.push(ch);
            prev_sep = false;
        } else if !prev_sep {
            out.push('_');
            prev_sep = true;
        }
    }
    let cleaned = out.trim_matches(['_', '.', '-', ' ']);
    let mut truncated: String = cleaned.chars().take(max_chars).collect();
    truncated = truncated.trim_matches(['_', '.', '-', ' ']).to_string();
    let upper = truncated.to_ascii_uppercase();
    if WINDOWS_RESERVED_NAMES.contains(&upper.as_str()) {
        truncated.push('_');
    }
    truncated
}

fn short_title_segment(title: &str) -> String {
    if contains_cjk(title) {
        let sanitized = sanitize_filename_token(title, 24);
        return if sanitized.is_empty() {
            "Untitled".to_string()
        } else {
            sanitized
        };
    }

    let mut words: Vec<String> = Vec::new();
    let mut total_len = 0usize;
    for raw_word in title.split(|c: char| !c.is_alphanumeric() && c != '-') {
        let token = sanitize_filename_token(raw_word, 24);
        if token.is_empty() {
            continue;
        }
        let added = token.chars().count() + usize::from(!words.is_empty());
        if !words.is_empty()
            && (words.len() >= MAX_TITLE_WORDS || total_len + added > MAX_TITLE_SEGMENT_CHARS)
        {
            break;
        }
        total_len += added;
        words.push(token);
    }
    if words.is_empty() {
        "Untitled".to_string()
    } else {
        words.join("_")
    }
}

fn role_archive_suffix(role: &str) -> String {
    match role.trim().to_ascii_lowercase().as_str() {
        "" | "main_pdf" | "pdf" => String::new(),
        "supplementary" | "si" | "supplement" => "_SI".to_string(),
        "preprint" => "_Preprint".to_string(),
        "zh" | "translated_zh" | "translation_zh" | "bilingual_zh" => "_ZH".to_string(),
        other => {
            let clean = sanitize_filename_token(other, 16);
            if clean.is_empty() {
                String::new()
            } else {
                format!("_{clean}")
            }
        }
    }
}

/// Formats a Windows-safe, human-readable relative archive path:
/// `papers/<year>/<Author>_<Year>_<ShortTitle><_SI|_Preprint|_ZH>.<ext>`.
pub fn format_archive_rel_path(paper: &Paper, role: &str, ext: &str) -> String {
    let year_str = if paper.year > 0 {
        paper.year.to_string()
    } else {
        "undated".to_string()
    };

    let raw_author = if let Some(first) = paper.creators.first() {
        first.surname()
    } else if !paper.first_author.trim().is_empty() {
        Creator::parse_creator_string(&paper.first_author).surname()
    } else {
        String::new()
    };
    let author = {
        let s = sanitize_filename_token(&raw_author, MAX_AUTHOR_SEGMENT_CHARS);
        if s.is_empty() {
            "Unknown".to_string()
        } else {
            s
        }
    };

    let short_title = short_title_segment(&paper.title);
    let suffix = role_archive_suffix(role);
    let clean_ext = {
        let e: String = ext
            .trim()
            .trim_start_matches('.')
            .chars()
            .filter(|c| c.is_ascii_alphanumeric())
            .map(|c| c.to_ascii_lowercase())
            .collect();
        if e.is_empty() {
            "pdf".to_string()
        } else {
            e
        }
    };

    format!("papers/{year_str}/{author}_{year_str}_{short_title}{suffix}.{clean_ext}")
}

/// Computes lowercase hex SHA-256 and byte length using a bounded 64 KiB streaming buffer.
pub fn compute_file_sha256(path: &Path) -> Result<(String, u64), LibraryError> {
    let mut file = File::open(path).map_err(|err| {
        if err.kind() == std::io::ErrorKind::NotFound {
            LibraryError::NotFound(format!("file not found: {}", path.display()))
        } else {
            LibraryError::Io(err)
        }
    })?;
    let mut hasher = Sha256::new();
    let mut buf = [0u8; HASH_BUF_SIZE];
    let mut total_bytes = 0u64;
    loop {
        let n = file.read(&mut buf)?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
        total_bytes = total_bytes.saturating_add(n as u64);
    }
    Ok((hex::encode(hasher.finalize()), total_bytes))
}

fn mime_for_ext(ext: &str) -> &'static str {
    match ext
        .trim()
        .trim_start_matches('.')
        .to_ascii_lowercase()
        .as_str()
    {
        "pdf" => "application/pdf",
        "xml" => "application/xml",
        "html" | "htm" => "text/html",
        "md" | "markdown" => "text/markdown",
        "txt" => "text/plain",
        "json" => "application/json",
        "csv" => "text/csv",
        "png" => "image/png",
        "jpg" | "jpeg" => "image/jpeg",
        "zip" => "application/zip",
        "bib" => "application/x-bibtex",
        _ => "application/octet-stream",
    }
}

fn normalize_slash_path(path: &Path) -> String {
    path.to_string_lossy().replace('\\', "/")
}

fn atomic_copy_file(src: &Path, dst: &Path) -> Result<(), LibraryError> {
    if let Some(parent) = dst.parent() {
        fs::create_dir_all(parent)?;
    }
    let tmp_name = format!(
        ".{}.tmp.{}.{}",
        dst.file_name()
            .and_then(|n| n.to_str())
            .unwrap_or("archive"),
        std::process::id(),
        next_scoped_id("cp")
    );
    let tmp_path = dst
        .parent()
        .map(|p| p.join(&tmp_name))
        .unwrap_or_else(|| PathBuf::from(&tmp_name));

    let copy_res = (|| -> Result<(), LibraryError> {
        let mut reader = File::open(src)?;
        let mut writer = File::create(&tmp_path)?;
        let mut buf = [0u8; HASH_BUF_SIZE];
        loop {
            let n = reader.read(&mut buf)?;
            if n == 0 {
                break;
            }
            writer.write_all(&buf[..n])?;
        }
        writer.sync_all()?;
        Ok(())
    })();

    if let Err(err) = copy_res {
        let _ = fs::remove_file(&tmp_path);
        return Err(err);
    }

    if let Err(err) = fs::rename(&tmp_path, dst) {
        let _ = fs::remove_file(&tmp_path);
        return Err(LibraryError::Io(err));
    }
    Ok(())
}

fn with_collision_suffix(rel_path: &str, suffix_num: u32) -> String {
    if let Some(dot) = rel_path.rfind('.') {
        let slash = rel_path.rfind('/').unwrap_or(0);
        if dot > slash {
            return format!("{}_{}{}", &rel_path[..dot], suffix_num, &rel_path[dot..]);
        }
    }
    format!("{rel_path}_{suffix_num}")
}

/// Archives a file into the library according to `mode`:
/// - `ArchiveMode::Copy`: atomic temp+rename into `papers/<year>/...`, reusing identical
///   SHA-256 files and appending `_2`, `_3`, ... on content collisions.
/// - `ArchiveMode::Link`: records the existing path in place without copying.
pub fn archive_file(
    library_root: &Path,
    src_path: &Path,
    paper: &Paper,
    role: &str,
    mode: ArchiveMode,
) -> Result<Attachment, LibraryError> {
    let meta = fs::metadata(src_path).map_err(|err| {
        if err.kind() == std::io::ErrorKind::NotFound {
            LibraryError::NotFound(format!("source file not found: {}", src_path.display()))
        } else {
            LibraryError::Io(err)
        }
    })?;
    if !meta.is_file() {
        return Err(LibraryError::InvalidInput(format!(
            "attachment source is not a file: {}",
            src_path.display()
        )));
    }

    let (sha256, bytes) = compute_file_sha256(src_path)?;
    let ext = src_path
        .extension()
        .and_then(|e| e.to_str())
        .filter(|e| !e.trim().is_empty())
        .unwrap_or("pdf");
    let norm_role = {
        let r = role.trim();
        if r.is_empty() {
            "main_pdf".to_string()
        } else {
            r.to_string()
        }
    };
    let mime = mime_for_ext(ext).to_string();

    match mode {
        ArchiveMode::Link => {
            let abs = if src_path.is_absolute() {
                src_path.to_path_buf()
            } else {
                std::env::current_dir()?.join(src_path)
            };
            let rel_path = match abs.strip_prefix(library_root) {
                Ok(rel) => normalize_slash_path(rel),
                Err(_) => normalize_slash_path(&abs),
            };
            let label = abs
                .file_name()
                .and_then(|n| n.to_str())
                .unwrap_or("attachment")
                .to_string();
            Ok(Attachment {
                id: next_scoped_id("att"),
                paper_id: paper.id.clone(),
                role: norm_role,
                rel_path,
                abs_path: abs.to_string_lossy().into_owned(),
                mime,
                bytes,
                sha256,
                label,
                created_at: now_iso(),
            })
        }
        ArchiveMode::Copy => {
            let base_rel = format_archive_rel_path(paper, &norm_role, ext);
            let mut candidate_rel = base_rel.clone();
            let mut candidate_abs = library_root.join(&candidate_rel);
            let mut reuse_existing = false;
            let mut collision_idx = 2u32;

            loop {
                if !candidate_abs.exists() {
                    break;
                }
                if candidate_abs.is_file() {
                    if let Ok((existing_sha, _)) = compute_file_sha256(&candidate_abs) {
                        if existing_sha.eq_ignore_ascii_case(&sha256) {
                            reuse_existing = true;
                            break;
                        }
                    }
                }
                candidate_rel = with_collision_suffix(&base_rel, collision_idx);
                candidate_abs = library_root.join(&candidate_rel);
                collision_idx += 1;
            }

            if !reuse_existing {
                atomic_copy_file(src_path, &candidate_abs)?;
            }

            let abs_path = if candidate_abs.is_absolute() {
                candidate_abs.clone()
            } else {
                std::env::current_dir()?.join(&candidate_abs)
            };
            let label = abs_path
                .file_name()
                .and_then(|n| n.to_str())
                .unwrap_or("attachment")
                .to_string();

            Ok(Attachment {
                id: next_scoped_id("att"),
                paper_id: paper.id.clone(),
                role: norm_role,
                rel_path: candidate_rel,
                abs_path: abs_path.to_string_lossy().into_owned(),
                mime,
                bytes,
                sha256,
                label,
                created_at: now_iso(),
            })
        }
    }
}
