//! PaperForge SDK Protocol 0.1.0 [`ToolAdapter`] for in-memory PDF inspection and
//! page rendering via dynamically loaded `libpdfium` (zero new crates, zero disk render cache).
//!
//! - Uses pure-Rust OS dynamic loading (`dlopen`/`dlsym`/`dlclose` on Unix,
//!   `LoadLibraryW`/`GetProcAddress`/`FreeLibrary` on Windows).
//! - Serializes all PDFium FFI calls behind a process-global [`Mutex`] (PDFium is not thread-safe).
//! - Applies on-the-fly pixel theming (`light`, `sepia`, and color-preserving True Dark Pages `dark`).
//! - Encodes rendered pages strictly in memory to PNG (`flate2` + pure-Rust CRC32 + pure-Rust Base64).

use flate2::write::ZlibEncoder;
use flate2::Compression;
use paperforge_sdk::{
    Artifact, RunContext, RunResult, SdkError, ToolAdapter, ToolCapability, ToolRequest,
    EVENT_STATE_DONE, EVENT_STATE_STARTED, PROTOCOL_VERSION,
};
use paperforge_zotero::discover::{expand_tilde, home_dir};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::collections::HashSet;
use std::env;
use std::ffi::{c_char, c_int, c_ulong, c_void, CString};
use std::fs;
use std::io::Write;
use std::path::Path;
use std::ptr;
use std::sync::{Mutex, OnceLock};
use std::time::Instant;

/// Protocol 0.1.0 operations exposed by [`PdfAdapter`].
pub const PDF_OPERATIONS: &[&str] = &["pdf.doctor", "pdf.info", "pdf.render_page"];

const FPDF_BITMAP_BGRA: c_int = 4;
const FPDF_ANNOT: c_int = 0x01;
const FPDF_LCD_TEXT: c_int = 0x02;
const FPDF_WHITE_ARGB: c_ulong = 0xFFFF_FFFF;

const DEFAULT_WIDTH_PX: u32 = 1200;
const MIN_RENDER_PX: u32 = 16;
const MAX_RENDER_PX: u32 = 4096;

/// On-the-fly reading paper theme applied to rendered PDF pages in memory.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PaperTheme {
    Light,
    Sepia,
    Dark,
}

impl PaperTheme {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Light => "light",
            Self::Sepia => "sepia",
            Self::Dark => "dark",
        }
    }

    pub fn parse(raw: &str) -> Result<Self, SdkError> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "" | "light" => Ok(Self::Light),
            "sepia" => Ok(Self::Sepia),
            "dark" => Ok(Self::Dark),
            other => Err(SdkError::invalid(format!(
                "unsupported paper_theme `{other}` (expected `light`, `sepia`, or `dark`)"
            ))),
        }
    }
}

/// Diagnostic probe report returned by `pdf.doctor`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PdfDoctorReport {
    pub available: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub library_path: Option<String>,
    pub searched_paths: Vec<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

/// Page dimension entry returned by `pdf.info`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PdfPageDimensions {
    pub page: usize,
    pub width_pt: f64,
    pub height_pt: f64,
}

/// Document metadata returned by `pdf.info`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PdfInfoReport {
    pub path: String,
    pub page_count: usize,
    pub pages: Vec<PdfPageDimensions>,
}

/// Rendered page payload returned by `pdf.render_page`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PdfRenderResult {
    pub page: usize,
    pub page_count: usize,
    pub width: u32,
    pub height: u32,
    pub paper_theme: String,
    pub png_base64: String,
    pub render_ms: u64,
}

/// In-process PaperForge SDK [`ToolAdapter`] for zero-disk-cache PDF inspection and rendering.
#[derive(Debug, Default, Clone)]
pub struct PdfAdapter;

impl PdfAdapter {
    pub fn new() -> Self {
        Self
    }

    /// Probes dynamic `libpdfium` availability honestly without panicking.
    pub fn doctor(&self) -> PdfDoctorReport {
        let mut guard = global_pdfium_lock();
        if let Some(loaded) = guard.as_ref() {
            return PdfDoctorReport {
                available: true,
                library_path: Some(loaded.path.clone()),
                searched_paths: candidate_library_paths(),
                error: None,
            };
        }

        let searched_paths = candidate_library_paths();
        match try_load_pdfium(&searched_paths) {
            Ok(loaded) => {
                let lib_path = loaded.path.clone();
                *guard = Some(loaded);
                PdfDoctorReport {
                    available: true,
                    library_path: Some(lib_path),
                    searched_paths,
                    error: None,
                }
            }
            Err(err_msg) => PdfDoctorReport {
                available: false,
                library_path: None,
                searched_paths,
                error: Some(err_msg),
            },
        }
    }

    fn run_info(&self, req: &ToolRequest) -> Result<PdfInfoReport, SdkError> {
        let raw_path = required_string(req, &["path", "pdf_path"])?;
        let pdf_path = expand_tilde(&raw_path);
        if !pdf_path.is_file() {
            return Err(SdkError::not_found(format!(
                "PDF file not found: `{}`",
                pdf_path.display()
            )));
        }

        let pdf_bytes = fs::read(&pdf_path)?;
        if pdf_bytes.is_empty() {
            return Err(SdkError::invalid(format!(
                "PDF file is empty: `{}`",
                pdf_path.display()
            )));
        }

        let mut guard = global_pdfium_lock();
        let pdfium = ensure_pdfium_loaded(&mut guard)?;
        let doc = pdfium.open_document(pdf_bytes)?;
        let page_count = doc.page_count();
        let mut pages = Vec::with_capacity(page_count);
        for idx in 0..page_count {
            let (width_pt, height_pt) = doc.page_size_pt(idx)?;
            pages.push(PdfPageDimensions {
                page: idx + 1,
                width_pt,
                height_pt,
            });
        }

        Ok(PdfInfoReport {
            path: pdf_path.to_string_lossy().into_owned(),
            page_count,
            pages,
        })
    }

    fn run_render_page(&self, req: &ToolRequest) -> Result<PdfRenderResult, SdkError> {
        let started = Instant::now();
        let raw_path = required_string(req, &["path", "pdf_path"])?;
        let pdf_path = expand_tilde(&raw_path);
        if !pdf_path.is_file() {
            return Err(SdkError::not_found(format!(
                "PDF file not found: `{}`",
                pdf_path.display()
            )));
        }

        let page_1based = optional_usize(req, &["page"]).unwrap_or(1);
        if page_1based == 0 {
            return Err(SdkError::invalid(
                "`page` must be a 1-based page index >= 1",
            ));
        }

        let width_px = optional_u32(req, &["width_px"]);
        let max_edge_px = optional_u32(req, &["max_edge_px"]);
        let theme_raw = optional_string(req, &["paper_theme", "theme"]).unwrap_or_default();
        let theme = PaperTheme::parse(&theme_raw)?;

        let pdf_bytes = fs::read(&pdf_path)?;
        if pdf_bytes.is_empty() {
            return Err(SdkError::invalid(format!(
                "PDF file is empty: `{}`",
                pdf_path.display()
            )));
        }

        // Render via PDFium strictly inside the process-global Mutex, then release the lock
        // before running CPU pixel theming and PNG compression.
        let (page_count, width, height, mut rgba) = {
            let mut guard = global_pdfium_lock();
            let pdfium = ensure_pdfium_loaded(&mut guard)?;
            let doc = pdfium.open_document(pdf_bytes)?;
            let page_count = doc.page_count();
            if page_count == 0 {
                return Err(SdkError::invalid(format!(
                    "PDF document has 0 pages: `{}`",
                    pdf_path.display()
                )));
            }
            if page_1based > page_count {
                return Err(SdkError::invalid(format!(
                    "page {page_1based} out of range (document has {page_count} pages)"
                )));
            }
            let page_idx = page_1based - 1;
            let (w_pt, h_pt) = doc.page_size_pt(page_idx)?;
            let (target_w, target_h) = compute_target_dimensions(w_pt, h_pt, width_px, max_edge_px);
            let rgba = doc.render_page_rgba(page_idx, target_w, target_h)?;
            (page_count, target_w, target_h, rgba)
        };

        apply_paper_theme(&mut rgba, theme);
        let png_bytes = encode_rgba_to_png(&rgba, width, height)?;
        let png_base64 = encode_base64(&png_bytes);

        Ok(PdfRenderResult {
            page: page_1based,
            page_count,
            width,
            height,
            paper_theme: theme.as_str().to_string(),
            png_base64,
            render_ms: started.elapsed().as_millis() as u64,
        })
    }
}

impl ToolAdapter for PdfAdapter {
    fn tool_name(&self) -> &str {
        "pdf"
    }

    fn capability(&self) -> ToolCapability {
        let report = self.doctor();
        let mut details = Map::new();
        details.insert("in_memory_only".to_string(), Value::Bool(true));
        details.insert(
            "pdfium_available".to_string(),
            Value::Bool(report.available),
        );
        if let Some(lib_path) = &report.library_path {
            details.insert("library_path".to_string(), Value::String(lib_path.clone()));
        }
        details.insert(
            "searched_paths".to_string(),
            Value::Array(
                report
                    .searched_paths
                    .iter()
                    .map(|p| Value::String(p.clone()))
                    .collect(),
            ),
        );
        if let Some(err) = &report.error {
            details.insert("error".to_string(), Value::String(err.clone()));
        }

        // The in-process adapter itself is always available so `pdf.doctor` can execute and
        // honestly report `available: false` (plus `searched_paths`) when `libpdfium` is absent.
        ToolCapability {
            protocol_version: PROTOCOL_VERSION.to_string(),
            tool: "pdf".to_string(),
            tool_version: env!("CARGO_PKG_VERSION").to_string(),
            operations: PDF_OPERATIONS.iter().map(|op| (*op).to_string()).collect(),
            available: true,
            supports_progress: false,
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

        match req.operation.as_str() {
            "pdf.doctor" => {
                let report = self.doctor();
                metadata.insert("available".to_string(), Value::Bool(report.available));
                if let Some(path) = &report.library_path {
                    metadata.insert("library_path".to_string(), Value::String(path.clone()));
                }
                metadata.insert(
                    "searched_paths".to_string(),
                    serde_json::to_value(&report.searched_paths)?,
                );
                if let Some(err) = &report.error {
                    metadata.insert("error".to_string(), Value::String(err.clone()));
                }
                metadata.insert("doctor".to_string(), serde_json::to_value(&report)?);
            }
            "pdf.info" => {
                let info = self.run_info(req)?;
                metrics.insert(
                    "page_count".to_string(),
                    Value::from(info.page_count as u64),
                );
                metadata.insert("path".to_string(), Value::String(info.path.clone()));
                metadata.insert(
                    "page_count".to_string(),
                    Value::from(info.page_count as u64),
                );
                metadata.insert("pages".to_string(), serde_json::to_value(&info.pages)?);
            }
            "pdf.render_page" => {
                let rendered = self.run_render_page(req)?;
                metrics.insert("page".to_string(), Value::from(rendered.page as u64));
                metrics.insert(
                    "page_count".to_string(),
                    Value::from(rendered.page_count as u64),
                );
                metrics.insert("width".to_string(), Value::from(rendered.width as u64));
                metrics.insert("height".to_string(), Value::from(rendered.height as u64));
                metrics.insert("render_ms".to_string(), Value::from(rendered.render_ms));
                metadata.insert("page".to_string(), Value::from(rendered.page as u64));
                metadata.insert(
                    "page_count".to_string(),
                    Value::from(rendered.page_count as u64),
                );
                metadata.insert("width".to_string(), Value::from(rendered.width as u64));
                metadata.insert("height".to_string(), Value::from(rendered.height as u64));
                metadata.insert(
                    "paper_theme".to_string(),
                    Value::String(rendered.paper_theme),
                );
                metadata.insert("png_base64".to_string(), Value::String(rendered.png_base64));
                metadata.insert("render_ms".to_string(), Value::from(rendered.render_ms));
            }
            other => {
                return Err(SdkError::invalid(format!(
                    "unsupported pdf operation `{other}`"
                )));
            }
        }

        let mut done_payload = Map::new();
        done_payload.insert(
            "operation".to_string(),
            Value::String(req.operation.clone()),
        );
        ctx.emit(&req.operation, EVENT_STATE_DONE, done_payload);

        Ok(ctx.finish_ok(artifacts, metrics, Vec::new(), metadata))
    }
}

// ---------------------------------------------------------------------------
// Dimension Calculation & On-the-Fly Pixel Theming
// ---------------------------------------------------------------------------

pub(crate) fn compute_target_dimensions(
    width_pt: f64,
    height_pt: f64,
    width_px: Option<u32>,
    max_edge_px: Option<u32>,
) -> (u32, u32) {
    let w_pt = if width_pt.is_finite() && width_pt > 1.0 {
        width_pt
    } else {
        595.0
    };
    let h_pt = if height_pt.is_finite() && height_pt > 1.0 {
        height_pt
    } else {
        842.0
    };

    let mut scale = match (width_px, max_edge_px) {
        (Some(w), _) if w > 0 => f64::from(w) / w_pt,
        (None, Some(m)) if m > 0 => f64::from(m) / w_pt.max(h_pt),
        _ => f64::from(DEFAULT_WIDTH_PX) / w_pt,
    };

    if let Some(max_edge) = max_edge_px {
        if max_edge > 0 {
            let current_max = (w_pt * scale).max(h_pt * scale);
            if current_max > f64::from(max_edge) {
                scale *= f64::from(max_edge) / current_max;
            }
        }
    }

    let mut out_w = (w_pt * scale).round().max(f64::from(MIN_RENDER_PX));
    let mut out_h = (h_pt * scale).round().max(f64::from(MIN_RENDER_PX));

    let max_dim = out_w.max(out_h);
    if max_dim > f64::from(MAX_RENDER_PX) {
        let clamp_scale = f64::from(MAX_RENDER_PX) / max_dim;
        out_w = (out_w * clamp_scale).round().max(1.0);
        out_h = (out_h * clamp_scale).round().max(1.0);
    }

    (
        (out_w as u32).clamp(1, MAX_RENDER_PX),
        (out_h as u32).clamp(1, MAX_RENDER_PX),
    )
}

#[inline]
fn smoothstep(edge0: f32, edge1: f32, x: f32) -> f32 {
    let t = ((x - edge0) / (edge1 - edge0)).clamp(0.0, 1.0);
    t * t * (3.0 - 2.0 * t)
}

/// Applies on-the-fly reading paper theming to an RGBA8 pixel buffer in place.
///
/// - [`PaperTheme::Light`]: unchanged original pixels.
/// - [`PaperTheme::Sepia`]: maps neutral paper/ink to warm archival paper (`#F5EFE1` / `#241F1A`)
///   while preserving saturated colors.
/// - [`PaperTheme::Dark`]: True Dark Pages transform mapping white/low-saturation paper & dark
///   monochrome ink to `#1b1d22` (`rgb(27,29,34)`) paper + `#e4e5ea` (`rgb(228,229,234)`) ink
///   while preserving high-saturation colorful figure/chart pixels intact.
pub(crate) fn apply_paper_theme(rgba: &mut [u8], theme: PaperTheme) {
    match theme {
        PaperTheme::Light => {}
        PaperTheme::Sepia => {
            const SEPIA_INK: (f32, f32, f32) = (36.0, 31.0, 26.0);
            const SEPIA_PAPER: (f32, f32, f32) = (245.0, 239.0, 225.0);
            for px in rgba.chunks_exact_mut(4) {
                let rf = f32::from(px[0]) / 255.0;
                let gf = f32::from(px[1]) / 255.0;
                let bf = f32::from(px[2]) / 255.0;
                let chroma = rf.max(gf).max(bf) - rf.min(gf).min(bf);
                let lum = 0.2126 * rf + 0.7152 * gf + 0.0722 * bf;

                let sr = SEPIA_INK.0 + lum * (SEPIA_PAPER.0 - SEPIA_INK.0);
                let sg = SEPIA_INK.1 + lum * (SEPIA_PAPER.1 - SEPIA_INK.1);
                let sb = SEPIA_INK.2 + lum * (SEPIA_PAPER.2 - SEPIA_INK.2);

                let color_preserve = smoothstep(0.08, 0.28, chroma);
                let inv_w = 1.0 - color_preserve;
                px[0] = (sr * inv_w + f32::from(px[0]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
                px[1] = (sg * inv_w + f32::from(px[1]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
                px[2] = (sb * inv_w + f32::from(px[2]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
            }
        }
        PaperTheme::Dark => {
            // `#1b1d22` dark paper background, `#e4e5ea` light monochrome ink
            const DARK_PAPER: (f32, f32, f32) = (27.0, 29.0, 34.0);
            const DARK_INK: (f32, f32, f32) = (228.0, 229.0, 234.0);
            for px in rgba.chunks_exact_mut(4) {
                let rf = f32::from(px[0]) / 255.0;
                let gf = f32::from(px[1]) / 255.0;
                let bf = f32::from(px[2]) / 255.0;
                let chroma = rf.max(gf).max(bf) - rf.min(gf).min(bf);
                let lum = 0.2126 * rf + 0.7152 * gf + 0.0722 * bf;
                let inv_lum = 1.0 - lum;

                let dr = DARK_PAPER.0 + inv_lum * (DARK_INK.0 - DARK_PAPER.0);
                let dg = DARK_PAPER.1 + inv_lum * (DARK_INK.1 - DARK_PAPER.1);
                let db = DARK_PAPER.2 + inv_lum * (DARK_INK.2 - DARK_PAPER.2);

                let color_preserve = smoothstep(0.08, 0.25, chroma);
                let inv_w = 1.0 - color_preserve;
                px[0] = (dr * inv_w + f32::from(px[0]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
                px[1] = (dg * inv_w + f32::from(px[1]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
                px[2] = (db * inv_w + f32::from(px[2]) * color_preserve)
                    .round()
                    .clamp(0.0, 255.0) as u8;
            }
        }
    }
}

// ---------------------------------------------------------------------------
// In-Memory PNG Encoder (`flate2` + Pure-Rust IEEE CRC32 + Pure-Rust Base64)
// ---------------------------------------------------------------------------

const PNG_SIGNATURE: [u8; 8] = [137, 80, 78, 71, 13, 10, 26, 10];

fn crc32_table() -> &'static [u32; 256] {
    static TABLE: OnceLock<[u32; 256]> = OnceLock::new();
    TABLE.get_or_init(|| {
        let mut table = [0u32; 256];
        let mut n = 0usize;
        while n < 256 {
            let mut c = n as u32;
            let mut k = 0;
            while k < 8 {
                if (c & 1) != 0 {
                    c = 0xEDB8_8320 ^ (c >> 1);
                } else {
                    c >>= 1;
                }
                k += 1;
            }
            table[n] = c;
            n += 1;
        }
        table
    })
}

pub(crate) fn crc32_ieee(data: &[u8]) -> u32 {
    crc32_update(0xFFFF_FFFFu32, data) ^ 0xFFFF_FFFF
}

fn crc32_update(mut crc: u32, data: &[u8]) -> u32 {
    let table = crc32_table();
    for &byte in data {
        let idx = ((crc ^ u32::from(byte)) & 0xFF) as usize;
        crc = table[idx] ^ (crc >> 8);
    }
    crc
}

fn push_png_chunk(out: &mut Vec<u8>, chunk_type: &[u8; 4], data: &[u8]) {
    let len = data.len() as u32;
    out.extend_from_slice(&len.to_be_bytes());
    let crc_start = out.len();
    out.extend_from_slice(chunk_type);
    out.extend_from_slice(data);
    let crc = crc32_ieee(&out[crc_start..]);
    out.extend_from_slice(&crc.to_be_bytes());
}

/// Encodes an RGBA8 buffer (`width * height * 4` bytes) strictly in memory into a compact
/// standard 8-bit RGB PNG (`color_type = 2`, filter `0`, zlib-compressed via `flate2`).
pub(crate) fn encode_rgba_to_png(
    rgba: &[u8],
    width: u32,
    height: u32,
) -> Result<Vec<u8>, SdkError> {
    if width == 0 || height == 0 {
        return Err(SdkError::invalid("PNG width and height must be non-zero"));
    }
    let expected_len = (width as usize)
        .checked_mul(height as usize)
        .and_then(|px| px.checked_mul(4))
        .ok_or_else(|| SdkError::invalid("PNG dimensions overflow"))?;
    if rgba.len() != expected_len {
        return Err(SdkError::invalid(format!(
            "RGBA buffer length mismatch: expected {expected_len}, got {}",
            rgba.len()
        )));
    }

    let row_rgb_bytes = (width as usize) * 3;
    let mut raw_scanlines = Vec::with_capacity((row_rgb_bytes + 1) * (height as usize));
    for y in 0..(height as usize) {
        // Filter type 0 (None)
        raw_scanlines.push(0u8);
        let row_start = y * (width as usize) * 4;
        let row = &rgba[row_start..row_start + (width as usize) * 4];
        for px in row.chunks_exact(4) {
            raw_scanlines.push(px[0]);
            raw_scanlines.push(px[1]);
            raw_scanlines.push(px[2]);
        }
    }

    let mut encoder = ZlibEncoder::new(Vec::new(), Compression::fast());
    encoder.write_all(&raw_scanlines)?;
    let idat_data = encoder.finish()?;

    let mut ihdr = [0u8; 13];
    ihdr[0..4].copy_from_slice(&width.to_be_bytes());
    ihdr[4..8].copy_from_slice(&height.to_be_bytes());
    ihdr[8] = 8; // bit depth: 8 bits/channel
    ihdr[9] = 2; // color type: Truecolor RGB
    ihdr[10] = 0; // compression method: deflate
    ihdr[11] = 0; // filter method: adaptive
    ihdr[12] = 0; // interlace method: none

    let mut png = Vec::with_capacity(8 + 25 + idat_data.len() + 24);
    png.extend_from_slice(&PNG_SIGNATURE);
    push_png_chunk(&mut png, b"IHDR", &ihdr);
    push_png_chunk(&mut png, b"IDAT", &idat_data);
    push_png_chunk(&mut png, b"IEND", &[]);
    Ok(png)
}

/// Pure-Rust RFC 4648 standard Base64 encoder (zero external crates).
pub(crate) fn encode_base64(input: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    if input.is_empty() {
        return String::new();
    }
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    let mut chunks = input.chunks_exact(3);
    for chunk in &mut chunks {
        let n = (u32::from(chunk[0]) << 16) | (u32::from(chunk[1]) << 8) | u32::from(chunk[2]);
        out.push(TABLE[((n >> 18) & 0x3F) as usize] as char);
        out.push(TABLE[((n >> 12) & 0x3F) as usize] as char);
        out.push(TABLE[((n >> 6) & 0x3F) as usize] as char);
        out.push(TABLE[(n & 0x3F) as usize] as char);
    }
    let rem = chunks.remainder();
    match rem.len() {
        1 => {
            let n = u32::from(rem[0]) << 16;
            out.push(TABLE[((n >> 18) & 0x3F) as usize] as char);
            out.push(TABLE[((n >> 12) & 0x3F) as usize] as char);
            out.push('=');
            out.push('=');
        }
        2 => {
            let n = (u32::from(rem[0]) << 16) | (u32::from(rem[1]) << 8);
            out.push(TABLE[((n >> 18) & 0x3F) as usize] as char);
            out.push(TABLE[((n >> 12) & 0x3F) as usize] as char);
            out.push(TABLE[((n >> 6) & 0x3F) as usize] as char);
            out.push('=');
        }
        _ => {}
    }
    out
}

// ---------------------------------------------------------------------------
// Dynamic PDFium Loading & Thread-Safe Global FFI Wrapper
// ---------------------------------------------------------------------------

type FpdfDocument = *mut c_void;
type FpdfPage = *mut c_void;
type FpdfBitmap = *mut c_void;

type FnInitLibrary = unsafe extern "system" fn();
type FnLoadMemDocument =
    unsafe extern "system" fn(*const c_void, c_int, *const c_char) -> FpdfDocument;
type FnCloseDocument = unsafe extern "system" fn(FpdfDocument);
type FnGetPageCount = unsafe extern "system" fn(FpdfDocument) -> c_int;
type FnLoadPage = unsafe extern "system" fn(FpdfDocument, c_int) -> FpdfPage;
type FnClosePage = unsafe extern "system" fn(FpdfPage);
type FnGetPageWidth = unsafe extern "system" fn(FpdfPage) -> f64;
type FnGetPageHeight = unsafe extern "system" fn(FpdfPage) -> f64;
type FnBitmapCreateEx =
    unsafe extern "system" fn(c_int, c_int, c_int, *mut c_void, c_int) -> FpdfBitmap;
type FnBitmapFillRect = unsafe extern "system" fn(FpdfBitmap, c_int, c_int, c_int, c_int, c_ulong);
type FnRenderPageBitmap =
    unsafe extern "system" fn(FpdfBitmap, FpdfPage, c_int, c_int, c_int, c_int, c_int, c_int);
type FnBitmapDestroy = unsafe extern "system" fn(FpdfBitmap);
type FnGetLastError = unsafe extern "system" fn() -> c_ulong;

struct PdfiumApi {
    init_library: FnInitLibrary,
    load_mem_document: FnLoadMemDocument,
    close_document: FnCloseDocument,
    get_page_count: FnGetPageCount,
    load_page: FnLoadPage,
    close_page: FnClosePage,
    get_page_width: FnGetPageWidth,
    get_page_height: FnGetPageHeight,
    bitmap_create_ex: FnBitmapCreateEx,
    bitmap_fill_rect: FnBitmapFillRect,
    render_page_bitmap: FnRenderPageBitmap,
    bitmap_destroy: FnBitmapDestroy,
    get_last_error: Option<FnGetLastError>,
}

struct LoadedPdfium {
    path: String,
    _lib: DynamicLibrary,
    api: PdfiumApi,
}

// SAFETY: Access to `LoadedPdfium` is strictly serialized behind `PDFIUM_STATE` global `Mutex`.
unsafe impl Send for LoadedPdfium {}

static PDFIUM_STATE: OnceLock<Mutex<Option<LoadedPdfium>>> = OnceLock::new();

fn global_pdfium_lock() -> std::sync::MutexGuard<'static, Option<LoadedPdfium>> {
    PDFIUM_STATE
        .get_or_init(|| Mutex::new(None))
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
}

fn ensure_pdfium_loaded(slot: &mut Option<LoadedPdfium>) -> Result<&LoadedPdfium, SdkError> {
    if slot.is_none() {
        let paths = candidate_library_paths();
        let loaded = try_load_pdfium(&paths).map_err(|msg| {
            SdkError::not_found(format!(
                "libpdfium unavailable ({msg}); searched paths: {}",
                paths.join(", ")
            ))
        })?;
        *slot = Some(loaded);
    }
    Ok(slot.as_ref().expect("pdfium loaded"))
}

struct PdfDocumentGuard<'a> {
    api: &'a PdfiumApi,
    doc: FpdfDocument,
    // Kept alive strictly until after `FPDF_CloseDocument` runs in `Drop`.
    _bytes: Vec<u8>,
}

impl<'a> Drop for PdfDocumentGuard<'a> {
    fn drop(&mut self) {
        if !self.doc.is_null() {
            unsafe { (self.api.close_document)(self.doc) };
            self.doc = ptr::null_mut();
        }
    }
}

struct PdfPageGuard<'a> {
    api: &'a PdfiumApi,
    page: FpdfPage,
}

impl<'a> Drop for PdfPageGuard<'a> {
    fn drop(&mut self) {
        if !self.page.is_null() {
            unsafe { (self.api.close_page)(self.page) };
            self.page = ptr::null_mut();
        }
    }
}

struct PdfBitmapGuard<'a> {
    api: &'a PdfiumApi,
    bitmap: FpdfBitmap,
}

impl<'a> Drop for PdfBitmapGuard<'a> {
    fn drop(&mut self) {
        if !self.bitmap.is_null() {
            unsafe { (self.api.bitmap_destroy)(self.bitmap) };
            self.bitmap = ptr::null_mut();
        }
    }
}

impl LoadedPdfium {
    fn open_document(&self, bytes: Vec<u8>) -> Result<PdfDocumentGuard<'_>, SdkError> {
        let len_i32 = c_int::try_from(bytes.len())
            .map_err(|_| SdkError::invalid("PDF file exceeds 2 GiB in-memory limit"))?;
        let doc = unsafe {
            (self.api.load_mem_document)(bytes.as_ptr().cast::<c_void>(), len_i32, ptr::null())
        };
        if doc.is_null() {
            let code = self.api.get_last_error.map(|f| unsafe { f() }).unwrap_or(0);
            return Err(SdkError::invalid(format!(
                "PDFium failed to open PDF document (error code {code})"
            )));
        }
        Ok(PdfDocumentGuard {
            api: &self.api,
            doc,
            _bytes: bytes,
        })
    }
}

impl<'a> PdfDocumentGuard<'a> {
    fn page_count(&self) -> usize {
        let n = unsafe { (self.api.get_page_count)(self.doc) };
        n.max(0) as usize
    }

    fn load_page(&self, page_index: usize) -> Result<PdfPageGuard<'a>, SdkError> {
        let idx =
            c_int::try_from(page_index).map_err(|_| SdkError::invalid("page index overflow"))?;
        let page = unsafe { (self.api.load_page)(self.doc, idx) };
        if page.is_null() {
            return Err(SdkError::invalid(format!(
                "PDFium failed to load page {}",
                page_index + 1
            )));
        }
        Ok(PdfPageGuard {
            api: self.api,
            page,
        })
    }

    fn page_size_pt(&self, page_index: usize) -> Result<(f64, f64), SdkError> {
        let guard = self.load_page(page_index)?;
        let w = unsafe { (self.api.get_page_width)(guard.page) };
        let h = unsafe { (self.api.get_page_height)(guard.page) };
        Ok((w, h))
    }

    fn render_page_rgba(
        &self,
        page_index: usize,
        width: u32,
        height: u32,
    ) -> Result<Vec<u8>, SdkError> {
        let page_guard = self.load_page(page_index)?;
        let w_i32 =
            c_int::try_from(width).map_err(|_| SdkError::invalid("render width exceeds c_int"))?;
        let h_i32 = c_int::try_from(height)
            .map_err(|_| SdkError::invalid("render height exceeds c_int"))?;
        let stride = (width as usize)
            .checked_mul(4)
            .ok_or_else(|| SdkError::invalid("render stride overflow"))?;
        let stride_i32 = c_int::try_from(stride)
            .map_err(|_| SdkError::invalid("render stride exceeds c_int"))?;
        let buf_len = stride
            .checked_mul(height as usize)
            .ok_or_else(|| SdkError::invalid("render buffer size overflow"))?;

        let mut buffer = vec![0xFFu8; buf_len];
        let bitmap = unsafe {
            (self.api.bitmap_create_ex)(
                w_i32,
                h_i32,
                FPDF_BITMAP_BGRA,
                buffer.as_mut_ptr().cast::<c_void>(),
                stride_i32,
            )
        };
        if bitmap.is_null() {
            return Err(SdkError::internal(
                "PDFium failed to allocate in-memory bitmap",
            ));
        }
        let bitmap_guard = PdfBitmapGuard {
            api: self.api,
            bitmap,
        };

        unsafe {
            (self.api.bitmap_fill_rect)(bitmap_guard.bitmap, 0, 0, w_i32, h_i32, FPDF_WHITE_ARGB);
            (self.api.render_page_bitmap)(
                bitmap_guard.bitmap,
                page_guard.page,
                0,
                0,
                w_i32,
                h_i32,
                0,
                FPDF_ANNOT | FPDF_LCD_TEXT,
            );
        }
        drop(bitmap_guard);

        // Convert BGRA (PDFium native byte order) -> RGBA8 in place.
        for px in buffer.chunks_exact_mut(4) {
            px.swap(0, 2);
            px[3] = 255;
        }
        Ok(buffer)
    }
}

fn platform_lib_filename() -> &'static str {
    #[cfg(target_os = "macos")]
    {
        "libpdfium.dylib"
    }
    #[cfg(target_os = "windows")]
    {
        "pdfium.dll"
    }
    #[cfg(all(unix, not(target_os = "macos")))]
    {
        "libpdfium.so"
    }
}

pub(crate) fn candidate_library_paths() -> Vec<String> {
    let lib_name = platform_lib_filename();
    let mut candidates: Vec<String> = Vec::new();
    let mut seen: HashSet<String> = HashSet::new();

    let mut push = |p: String| {
        let trimmed = p.trim().to_string();
        if !trimmed.is_empty() && seen.insert(trimmed.clone()) {
            candidates.push(trimmed);
        }
    };

    // 1. Explicit environment variable override (`PAPERFORGE_PDFIUM_LIB`)
    if let Ok(env_val) = env::var("PAPERFORGE_PDFIUM_LIB") {
        let trimmed = env_val.trim();
        if !trimmed.is_empty() {
            let expanded = expand_tilde(trimmed);
            if expanded.is_dir() {
                push(expanded.join(lib_name).to_string_lossy().into_owned());
            } else {
                push(expanded.to_string_lossy().into_owned());
            }
        }
    }

    // 2. `~/.paperforge/lib/<lib_name>`
    if let Some(home) = home_dir() {
        push(
            home.join(".paperforge")
                .join("lib")
                .join(lib_name)
                .to_string_lossy()
                .into_owned(),
        );
    }

    // 3. Executable sibling directory (`<exe_dir>/<lib_name>` and `<exe_dir>/lib/<lib_name>`)
    if let Ok(exe) = env::current_exe() {
        if let Some(exe_dir) = exe.parent() {
            push(exe_dir.join(lib_name).to_string_lossy().into_owned());
            push(
                exe_dir
                    .join("lib")
                    .join(lib_name)
                    .to_string_lossy()
                    .into_owned(),
            );
        }
    }

    // 4. Platform system paths + OS loader fallback name
    #[cfg(target_os = "macos")]
    {
        push(format!("/opt/homebrew/lib/{lib_name}"));
        push(format!("/usr/local/lib/{lib_name}"));
    }
    #[cfg(all(unix, not(target_os = "macos")))]
    {
        push(format!("/usr/local/lib/{lib_name}"));
        push(format!("/usr/lib/{lib_name}"));
        push(format!("/usr/lib/x86_64-linux-gnu/{lib_name}"));
        push(format!("/usr/lib/aarch64-linux-gnu/{lib_name}"));
    }
    push(lib_name.to_string());

    candidates
}

fn try_load_pdfium(candidates: &[String]) -> Result<LoadedPdfium, String> {
    let mut last_err = String::from("libpdfium not found in any candidate path");

    for cand in candidates {
        // Avoid probing absolute paths that clearly don't exist on disk before invoking dlopen/LoadLibraryW.
        let as_path = Path::new(cand);
        if as_path.is_absolute() && !as_path.is_file() {
            continue;
        }
        match DynamicLibrary::open(cand) {
            Ok(lib) => match resolve_pdfium_api(&lib) {
                Ok(api) => {
                    unsafe { (api.init_library)() };
                    return Ok(LoadedPdfium {
                        path: cand.clone(),
                        _lib: lib,
                        api,
                    });
                }
                Err(sym_err) => {
                    last_err = format!("loaded `{cand}` but symbol resolution failed: {sym_err}");
                }
            },
            Err(load_err) => {
                last_err = format!("failed to load `{cand}`: {load_err}");
            }
        }
    }

    Err(last_err)
}

fn resolve_pdfium_api(lib: &DynamicLibrary) -> Result<PdfiumApi, String> {
    macro_rules! load_sym {
        ($name:literal, $ty:ty) => {{
            let ptr = lib.symbol($name)?;
            // SAFETY: PDFium C ABI function pointers match the standard `fpdfview.h` prototypes.
            unsafe { std::mem::transmute::<*mut c_void, $ty>(ptr) }
        }};
    }

    let get_last_error = lib
        .symbol("FPDF_GetLastError")
        .ok()
        .map(|ptr| unsafe { std::mem::transmute::<*mut c_void, FnGetLastError>(ptr) });

    Ok(PdfiumApi {
        init_library: load_sym!("FPDF_InitLibrary", FnInitLibrary),
        load_mem_document: load_sym!("FPDF_LoadMemDocument", FnLoadMemDocument),
        close_document: load_sym!("FPDF_CloseDocument", FnCloseDocument),
        get_page_count: load_sym!("FPDF_GetPageCount", FnGetPageCount),
        load_page: load_sym!("FPDF_LoadPage", FnLoadPage),
        close_page: load_sym!("FPDF_ClosePage", FnClosePage),
        get_page_width: load_sym!("FPDF_GetPageWidth", FnGetPageWidth),
        get_page_height: load_sym!("FPDF_GetPageHeight", FnGetPageHeight),
        bitmap_create_ex: load_sym!("FPDFBitmap_CreateEx", FnBitmapCreateEx),
        bitmap_fill_rect: load_sym!("FPDFBitmap_FillRect", FnBitmapFillRect),
        render_page_bitmap: load_sym!("FPDF_RenderPageBitmap", FnRenderPageBitmap),
        bitmap_destroy: load_sym!("FPDFBitmap_Destroy", FnBitmapDestroy),
        get_last_error,
    })
}

// ---------------------------------------------------------------------------
// Zero-Dependency OS Dynamic Library Loader (Unix `dlopen` / Windows `LoadLibraryW`)
// ---------------------------------------------------------------------------

struct DynamicLibrary {
    handle: *mut c_void,
}

#[cfg(unix)]
mod os_dl {
    use super::*;

    #[cfg(target_os = "macos")]
    const RTLD_FLAGS: c_int = 0x2 | 0x4; // RTLD_NOW | RTLD_LOCAL
    #[cfg(not(target_os = "macos"))]
    const RTLD_FLAGS: c_int = 0x2; // RTLD_NOW | RTLD_LOCAL (0)

    #[cfg_attr(target_os = "linux", link(name = "dl"))]
    extern "C" {
        fn dlopen(filename: *const c_char, flag: c_int) -> *mut c_void;
        fn dlsym(handle: *mut c_void, symbol: *const c_char) -> *mut c_void;
        fn dlclose(handle: *mut c_void) -> c_int;
        fn dlerror() -> *const c_char;
    }

    fn last_dl_error() -> String {
        unsafe {
            let err = dlerror();
            if err.is_null() {
                "unknown dynamic loader error".to_string()
            } else {
                std::ffi::CStr::from_ptr(err).to_string_lossy().into_owned()
            }
        }
    }

    impl DynamicLibrary {
        pub(super) fn open(path: &str) -> Result<Self, String> {
            let c_path =
                CString::new(path).map_err(|_| "invalid NUL in library path".to_string())?;
            let handle = unsafe { dlopen(c_path.as_ptr(), RTLD_FLAGS) };
            if handle.is_null() {
                Err(last_dl_error())
            } else {
                Ok(Self { handle })
            }
        }

        pub(super) fn symbol(&self, name: &str) -> Result<*mut c_void, String> {
            let c_name =
                CString::new(name).map_err(|_| "invalid NUL in symbol name".to_string())?;
            let sym = unsafe { dlsym(self.handle, c_name.as_ptr()) };
            if sym.is_null() {
                Err(format!("missing symbol `{name}`: {}", last_dl_error()))
            } else {
                Ok(sym)
            }
        }
    }

    impl Drop for DynamicLibrary {
        fn drop(&mut self) {
            if !self.handle.is_null() {
                unsafe {
                    let _ = dlclose(self.handle);
                }
                self.handle = ptr::null_mut();
            }
        }
    }
}

#[cfg(windows)]
mod os_dl {
    use super::*;
    use std::ffi::OsStr;
    use std::os::windows::ffi::OsStrExt;

    #[link(name = "kernel32")]
    extern "system" {
        fn LoadLibraryW(lp_lib_file_name: *const u16) -> *mut c_void;
        fn GetProcAddress(h_module: *mut c_void, lp_proc_name: *const c_char) -> *mut c_void;
        fn FreeLibrary(h_module: *mut c_void) -> c_int;
    }

    impl DynamicLibrary {
        pub(super) fn open(path: &str) -> Result<Self, String> {
            let wide: Vec<u16> = OsStr::new(path)
                .encode_wide()
                .chain(std::iter::once(0))
                .collect();
            let handle = unsafe { LoadLibraryW(wide.as_ptr()) };
            if handle.is_null() {
                Err(format!("LoadLibraryW failed for `{path}`"))
            } else {
                Ok(Self { handle })
            }
        }

        pub(super) fn symbol(&self, name: &str) -> Result<*mut c_void, String> {
            let c_name =
                CString::new(name).map_err(|_| "invalid NUL in symbol name".to_string())?;
            let sym = unsafe { GetProcAddress(self.handle, c_name.as_ptr()) };
            if sym.is_null() {
                Err(format!("missing symbol `{name}`"))
            } else {
                Ok(sym)
            }
        }
    }

    impl Drop for DynamicLibrary {
        fn drop(&mut self) {
            if !self.handle.is_null() {
                unsafe {
                    let _ = FreeLibrary(self.handle);
                }
                self.handle = ptr::null_mut();
            }
        }
    }
}

// ---------------------------------------------------------------------------
// Request Helpers
// ---------------------------------------------------------------------------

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
            keys.first().copied().unwrap_or("path")
        ))
    })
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

fn optional_u32(req: &ToolRequest, keys: &[&str]) -> Option<u32> {
    optional_usize(req, keys).and_then(|v| u32::try_from(v).ok())
}
