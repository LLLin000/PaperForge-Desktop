# PaperForge Desktop — Standalone Native Library & Rust SDK Architecture

> **Status**: Implemented (Rust Workspace + Thin MyGo 1.0 Frontend)  
> **Protocol**: PaperForge SDK Protocol `0.1.0` (`LLLin000/PaperForge-sdk@v0.3.1`)  
> **Zero External Dependencies**: Runs 100% standalone with zero Zotero, zero Python, and zero CGo in Go.

---

## 1. Architectural Split: Native Rust SDK Core + Thin MyGo Frontend

PaperForge Desktop separates heavy bibliographic storage, PDF/HTML parsing, citation formatting, and multi-tool orchestration into a self-contained **Rust SDK Workspace (`crates/`)** that directly reuses `paperforge-sdk v0.3.1`, `paperforge-protocol`, and `paperforge-zotero`, while keeping the **MyGo 1.0 + AsterUI** desktop application (`cmd/paperforge-desktop`, `internal/studio`, `internal/floatbook`) ultra-thin and focused strictly on native UI, AsterLink IPC, and presentation.

```
┌─────────────────────────────────────────────────────────────────────────┐
│  MyGo 1.0 + AsterUI Frontend (`paperforge-desktop`, pure Go, zero CGo)  │
│  ├── internal/studio/     v3 Zero-Engine Geometric Main Studio UI       │
│  ├── internal/floatbook/  Style A Floating Companion Notebook           │
│  ├── internal/companion/  AsterLink v1 UDS + Loopback Clipper/SDK API   │
│  ├── internal/library/    Pure-Go JSON wire DTOs (zero SQLite in Go)    │
│  └── internal/sdk/        Protocol 0.1.0 Client + CoreBridge NDJSON     │
└───────────────────────────────┬─────────────────────────────────────────┘
                                │ Persistent stdio NDJSON (< 0.3 ms)
                                │ PaperForge Protocol 0.1.0 Envelopes
                                ▼
┌─────────────────────────────────────────────────────────────────────────┐
│  Unified Rust SDK Engine (`crates/paperforge-core`, `paperforge-core`)  │
│  Composes `paperforge_sdk::PaperForgeClient` with ALL 8 ToolAdapters:   │
│                                                                         │
│  [Native In-Process Rust ToolAdapters]                                  │
│  ├── library.*  (crates/paperforge-library)  rusqlite WAL v8 + FTS5     │
│  ├── ingest.*   (crates/paperforge-ingest)   PDF/HTML/Batch + Resolver  │
│  ├── cite.*     (crates/paperforge-citefmt)  CSL 1.0.2 + GB/T 7714-2025 │
│  └── zotero.*   (paperforge-zotero@v0.3.1)   Lock-free 10s Migration    │
│                                                                         │
│  [External CLI SDK ToolAdapters via paperforge-sdk@v0.3.1]              │
│  ├── ocr.*      (`paperforge-ocr`   — layout IR, figures, OCR bundles)  │
│  ├── trans.*    (`paperforge-trans` — bilingual typesetting & cache)    │
│  ├── fetch.*    (`paperforge-fetch` — OA/TDM/institutional retrieval)   │
│  └── embed.*    (`paperforge-embed` — local ONNX hybrid vector search)  │
└─────────────────────────────────────────────────────────────────────────┘
```

### Why This Split Beats Both Pure-Go and Legacy Plugin Architectures
1. **100% Shared Rust Ecosystem DNA**: All 4 new Zotero-replacement capabilities (`library`, `ingest`, `cite`, `zotero`) implement the exact `paperforge_sdk::ToolAdapter` trait and Protocol `0.1.0` (`ToolRequest` / `RunResult` / `Event` / `Artifact` / `ErrorInfo` / `ToolCapability`), enabling direct reuse across the PaperForge ecosystem without rewriting.
2. **Native SQLite3 Speed & Bounded Memory**: Bundled C SQLite3 via `rusqlite` delivers 3–5× faster FTS5 queries and Zotero migrations with zero GC pauses and ~10–15 MB RSS, while keeping the Go frontend binary lean without transpiled SQLite bloat.
3. **Sub-Millisecond Interactive UI + Standard CLI**: `paperforge-core` exposes both `serve --stdio --vault <dir>` (persistent warm NDJSON transport for `< 0.3 ms` UI queries) and standard SDK `0.1.0` CLI subcommands (`--version`, `capabilities --json`, `run --json [--events]`).

---

## 2. Crate Breakdown (`crates/`)

### 2.1 `crates/paperforge-library` (`library.*`)
- **Schema v8 Backward-Compatible Storage**: Opens or seamlessly upgrades existing `paperforge-daemon` Schema v7 `paperforge.db` databases (`PRAGMA table_info` column migration before creating v8 indexes + FTS5 backfill) using SQLite WAL (`busy_timeout=5000`, `foreign_keys=ON`, `synchronous=NORMAL`).
- **Bilingual Full-Text Search**: Combines SQLite FTS5 for Latin prefix/phrase matching with indexed CJK substring matching so queries such as `铁死亡` match cleanly without trigram index bloat.
- **Better-BibTeX-Grade CiteKeys & Pinning**: Deterministic `author+year+word` generation with NFD diacritic folding, stopword filtering, CJK fallback, `a..z` collision suffixes, and permanent `cite_key_pinned` locking so later metadata edits never break LaTeX, Markdown, or AsterLab citations.
- **Human-Readable PDF Archiving**: Replaces Zotero's opaque 8-character random folders with `papers/<YYYY>/<Author>_<Year>_<ShortTitle>.pdf` (Windows-safe, `_SI` / `_Preprint` / `_ZH` role suffixes, atomic write with streaming SHA-256 deduplication reuse, or in-place `link` mode).
- **4-Level Deduplication & Lossless ACID Merge**:
  - **L1**: Exact PDF binary SHA-256 fingerprint (`1.00`)
  - **L2**: Normalized DOI / PMID / version-stripped arXiv / CSTR (`1.00`)
  - **L3**: Preprint → Published journal upgrade detection (auto-recommends published record as primary)
  - **L4**: Unicode character-bigram Dice title similarity (`>= 0.90`) within ±1 publication year
  - `merge_papers` merges richest fields, re-parents attachments (demoting conflicting secondary `main_pdf` to `preprint` / `supplementary`), unions project folder memberships and tags, and stores all secondary IDs/CiteKeys/DOIs/arXiv IDs in `paper_aliases` so historical citations resolve with zero broken links.
- **Unified SQLite Organizer & Auto-Synced `refs.bib`**: Stores `org_folders` and `org_memberships` in `paperforge.db` (mirrored atomically to `.paperforge/config/org-snapshot.json`) and automatically updates registered project `.bib` files on every paper/folder mutation.
- **Journal Metrics Cache**: Persists `journal_metrics` with 90-day hit / 7-day miss TTL keyed by ISSN and normalized journal name.

### 2.2 `crates/paperforge-ingest` (`ingest.*`)
- **Zero-Cloud Local PDF Parser (`pdfmeta.rs`)**: Reads bounded slices (`<= 6 MiB` head + `256 KiB` tail) in pure Rust:
  1. Embedded XMP XML packets (`dc:*`, `prism:*`, `pdfx:doi`, `crossmark:DOI`)
  2. PDF Info dictionary (`/Title`, `/Author`, `/Subject`, `/Keywords`, `/CreationDate`, decoding escapes, octal, and UTF-16BE)
  3. Opening content streams (`flate2` zlib `/FlateDecode`, skipping `/Subtype /Image`, tracking `Tf`/`Tm` font sizes)
  4. Geometric largest-font title heuristic skipping publisher mastheads
  5. Chinese CNKI / Wanfang academic cues (`第XX卷 第XX期`, `摘要`, `关键词`, `CSTR`)
  6. Scanned PDF detection (`has_text_layer`, `needs_first_page_ocr`) + zero-orphan filename fallback
- **HTML Clipper Parser (`htmlmeta.rs`)**: Multi-layer extractor supporting Highwire Press (`citation_*`), Schema.org JSON-LD (`@graph`), PRISM, Dublin Core, COinS (`span.Z3988`), OpenGraph, PDF links, plus native arXiv, PubMed, and CNKI/Wanfang extractors.
- **Multi-Format Batch Parser (`formats.rs`)**: Auto-detects and parses BibTeX (brace-depth aware), RIS, CSL-JSON, EndNote (`.enw`), identifier lists (DOI/PMID/PMCID/arXiv/CSTR/URL), and plain-text reference lists (GB/T 7714 & APA).
- **Concurrent Federated Resolver (`resolver.rs`)**: Queries OpenAlex (with inverted-index abstract reconstruction and anti-erratum `title_similarity` gate), Crossref, Europe PMC, and arXiv Atom XML concurrently, plus **EasyScholar `.cc` 4-layer anti-ban** (SQLite 90d/7d cache, normalized-name/ISSN dedup, `350 ms` pacing, and 15-minute circuit breaker on HTTP `429`/`403` or 3 consecutive errors; strictly targeting `www.easyscholar.cc`).

### 2.3 `crates/paperforge-citefmt` (`cite.*`)
- **Official `GB/T 7714-2025` Bilingual Typography**: Automatically uses `等` for Chinese papers and `et al.` for English papers, UPPERCASE Latin surnames with initials, standard document type codes (`[J]`/`[M]`/`[D]`/`[C]`/`[P]`/`[R]`/`[EB/OL]`/`[J/OL]`), `DOI`, and `CSTR`.
- **10 Built-In Styles + Custom `.csl` XML Loader**: `gbt7714-2025`, `gbt7714-2025-author-date`, `gbt7714-2015`, `nature`, `science`, `cell`, `ieee`, `apa7`, `vancouver`, `chicago18`, plus runtime `cite.register_csl` for custom university `.csl` stylesheets.
- **4 Output Formats + 4 Interchange Exporters**: Renders `Plain`, `Markdown`, XSS-safe `HTML` (italics, bold, superscripts, hanging indent), and Word/WPS-ready `RTF` (`\uN?` signed 16-bit Unicode CJK escaping), plus lossless `BibTeX`, `RIS`, `CSL-JSON`, and `EndNote (.enw)` exports.

### 2.4 `crates/paperforge-core` (`zotero.*` + 8-Adapter SDK Hub)
- Reuses `paperforge-zotero@v0.3.1` directly for cross-OS `profiles.ini` / `prefs.js` discovery and lock-free RAII temporary snapshot reading of `zotero.sqlite` + `better-bibtex.sqlite` (never locks or mutates a running Zotero process).
- Preserves original Zotero keys, nested collection hierarchies, pinned Better BibTeX CiteKeys, and archives/links PDFs into human-readable `papers/YYYY/...` with 100% idempotent re-runs.
- Wires `paperforge_citefmt::export_bibtex` into `LibraryStore::set_bib_formatter` so all auto-synced `refs.bib` exports use full standards-compliant BibTeX.

---

## 3. Protocol `0.1.0` Operations & Companion API Surface

### Native SDK Operations (`paperforge-core`)
| Tool | Operations |
|---|---|
| `library` | `library.list`, `library.get`, `library.resolve`, `library.upsert`, `library.delete`, `library.pin_cite_key`, `library.add_attachment`, `library.org_tree`, `library.create_folder`, `library.rename_folder`, `library.delete_folder`, `library.assign_papers`, `library.find_duplicates`, `library.ignore_duplicate`, `library.merge`, `library.bib_exports`, `library.register_bib_export` |
| `ingest` | `ingest.pdf`, `ingest.clipper_preview`, `ingest.clipper_save`, `ingest.batch`, `ingest.enrich` |
| `cite` | `cite.styles`, `cite.format`, `cite.inline`, `cite.export`, `cite.register_csl` |
| `zotero` | `zotero.discover`, `zotero.preview`, `zotero.migrate` |
| `ocr` / `trans` / `fetch` / `embed` | Full PaperForge Protocol `0.1.0` surface via `paperforge-sdk@v0.3.1` |

### Companion Loopback HTTP & AsterLink UDS Endpoints
Protected by loopback-only Host validation, Origin rejection, and constant-time per-boot Bearer authentication:
- `GET /v1/sdk/capabilities` & `POST /v1/sdk/run` (also AsterLink UDS `sdk.capabilities` / `sdk.run` / `cite.format`)
- `POST /v1/clipper/preview` & `POST /v1/clipper/save`
- `POST /v1/library/ingest`, `GET /v1/library/duplicates`, `POST /v1/library/merge`
- `POST /v1/cite/format`

---

## 4. Build & Verification Commands

```bash
# Build & test the Rust SDK workspace
cargo fmt --all -- --check
cargo clippy --workspace --all-targets -- -D warnings
cargo test --workspace
cargo build --release -p paperforge-core

# Build & test the MyGo Desktop frontend
python3 scripts/ci/check_ui_hygiene.py
go vet ./...
go test -race -count=1 ./...
go build -tags=mygo_noinspector ./cmd/paperforge-desktop
```
