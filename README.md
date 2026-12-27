# PaperForge Desktop

> **独立原生 MyGo 文献精读工作台 × 跨应用悬浮文献笔记本（Floating Companion Notebook）**
>
> GNU Affero General Public License v3.0 ([LICENSE](LICENSE))

**PaperForge Desktop** 是 PaperForge 生态的独立原生科研文献管理与精读桌面端（完全摆脱 Zotero 与 Electron 依赖），采用 **薄 MyGo 1.0 + [AsterUI](https://github.com/LLLin000/AsterUI) 前端 × 原生 Rust SDK 后端（`crates/`，遵循 `PaperForge-sdk` Protocol `0.1.0`）** 双层架构，并无缝编排 `paperforge-ocr`、`paperforge-trans`、`paperforge-fetch`、`paperforge-embed` 独立组件。

---

## 核心产品双形态

1. **独立主工作台（v3 零引擎术语 + 几何语言 Main Studio）**
   - 彻底替代 Zotero：原生 SQLite WAL Schema v8 文献库、Better-BibTeX 级 CiteKey 固定、`papers/YYYY/Author_Year_ShortTitle.pdf` 人性化存档、四级查重与无损合并（保留历史 CiteKey 别名零断链）、项目级自动 `refs.bib` 同步、Zotero 10 秒只读无锁迁移。
   - **中英双语引文引擎**：内置 `GB/T 7714-2025`（自动区分中文 `等` / 英文 `et al.` + `[J]/[M]/[D]/[C]` + `CSTR`）、`Nature`、`Science`、`Cell`、`APA 7th`、`IEEE`、`Vancouver`、`Chicago 18th`、自定义 `.csl` XML 解析，以及 Word/WPS 富文本 RTF & HTML 输出。
   - **三情境极简工作流**：`文献库`（224px 项目树 + 表格/卡片 + 速览侧抽屉 + 查重工作台）、`证据与综述`（跨论文语义检索 + 6 维对比矩阵）、动态 `论文精读`（结构化精读 / 原·译双栏 / 暗房图表画廊）。
2. **悬浮文献笔记本（Floating Companion Notebook）**
   - 继承 [AsterLab](https://github.com/LLLin000/AsterLab) **Style A 立式活页速记本**物理隐喻，以 MyGo 原生 `Panel + Frameless + Vibrancy + AlwaysOnTop` 窗口常驻系统托盘。
   - 一键全局热键（默认 `Alt+Shift+P`）或由宿主通过本地 Companion API（`AsterLink v1 UDS` + `127.0.0.1` + `paperforge://`）无焦点唤出，支持与 **AsterLab、VS Code (LaTeX)、Obsidian、Word / WPS、Overleaf** 贴边磁吸随行。
   - 保持极简三活页：**「速查」**、**「当前文献」**（6 维记忆 + 拆出图表流与暗房灯箱）、**「引文篮」**。

---

## 总体架构（Rust SDK `0.1.0` 后端 × 薄 MyGo 前端）

```text
PaperForge Desktop
├── crates/                     原生 Rust SDK 后端工作区（直连 PaperForge-sdk@v0.3.1）
│   ├── paperforge-library      rusqlite WAL v8 + FTS5/CJK + CiteKey 固定 + 人性化存档 + 4 级查重合并 + LibraryAdapter
│   ├── paperforge-ingest       纯 Rust PDF/HTML Clipper/批量解析 + OpenAlex/Crossref/EPMC/arXiv/EasyScholar .cc + IngestAdapter
│   ├── paperforge-citefmt      CSL 1.0.2 + GB/T 7714-2025 双语 + 自定义 .csl + RTF/HTML + BibTeX/RIS/EndNote + CiteAdapter
│   └── paperforge-core         统一 Rust SDK 引擎（编排 ocr/trans/fetch/embed + library/ingest/cite/zotero，支持常驻 stdio NDJSON 与标准 CLI）
├── cmd/paperforge-desktop      薄 MyGo 双窗体前端入口（托盘常驻 + 全局热键 + URL Scheme + 主工作台 + 悬浮本）
├── internal/sdk                Go 侧 PaperForge Protocol 0.1.0 客户端 + paperforge-core 常驻 stdio NDJSON 桥
├── internal/library            纯 Go 零 SQLite JSON wire DTO（与 Rust crates/paperforge-library 1:1 对齐）
├── internal/studio             形态 2：v3 几何主工作台（文献库 / 查重合并 / 沉浸精读 / 证据综述 / 统一导入中心 / 设置）
├── internal/floatbook          形态 1：Style A 悬浮文献笔记本（速查 / 当前文献 / 引文篮）
├── internal/companion          双传输伴生服务（AsterLink v1 UDS + Clipper/Library/SDK 0.1.0 本地受保护 HTTP/SSE）
├── internal/theme              AsterUI/tokens 适配层（单 Token 真源 + 活页纸面/暗室标定）
├── internal/uikit              LayerStack LIFO Esc 链、暗室灯箱（Lightbox）、图片 LRU 缓存与中文错误转译
├── internal/winprobe           跨平台零 CGo 前景窗口探测（Windows DWM / macOS AX / Linux X11+Wayland）
├── internal/fuzzy              混合模糊检索（fzf 风格子序列打分 + 折叠规范化）
└── internal/engine             OCR DocumentBundle v2.0 / translation.json 读取与外部伴生通道桥接
```

---

## 权威文档索引

| 文档 | 内容范围 |
|---|---|
| [AGENTS.md](AGENTS.md) | 开发者与 AI Agent 唯一入口、八条核心铁律、必跑门禁 |
| [docs/NATIVE-LIBRARY-ARCHITECTURE.md](docs/NATIVE-LIBRARY-ARCHITECTURE.md) | 独立去 Zotero 原生文献库、Rust SDK `0.1.0` 工作区与 Clipper/SDK API 架构 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 双形态架构、独立库/Vault 双模式、PDF 瓦片路线、Phase 0–3 路线图 |
| [docs/DESIGN-SYSTEM.md](docs/DESIGN-SYSTEM.md) | 深度对齐 `AsterLab` & `AsterUI` 的视觉 Token、Signals 规范、Style A 悬浮本与主窗口交互规范 |
| [docs/COMPANION-PROTOCOL-v1.md](docs/COMPANION-PROTOCOL-v1.md) | 跨应用悬浮伴生接口规范 v1（`companion.json`、磁吸状态机、四层回插、`paper://`）与 [JSON Schema](protocol/companion-v1.schema.json) |
| [docs/ENGINE-CONTRACTS.md](docs/ENGINE-CONTRACTS.md) | Rust 引擎线协议与增量接口 |
| [docs/WORKFLOW-AND-RELEASE.md](docs/WORKFLOW-AND-RELEASE.md) | 构建、测试、静态 UI 门禁、实机视觉验真与正式发版规范 |

---

## 快速开始（构建与验证）

前置要求：**Rust 1.75+**、**Go 1.27+**（与 `AsterUI` 一致，`GOTOOLCHAIN=auto` 可自动拉取）及 Python 3（运行静态 UI 卫生门禁）。

```bash
# 1. 构建并验证原生 Rust SDK 后端（paperforge-core 及 4 个工作区 crate）
cargo fmt --all -- --check
cargo clippy --workspace --all-targets -- -D warnings
cargo test --workspace
cargo build --release -p paperforge-core

# 2. 运行 Go 全量单元测试（含 -race 并发检测与无头 MyGo UI 渲染测试）
go test -race -count=1 ./...

# 3. 运行静态检查与 UI 规范门禁（活跃 UI 包必须 0 违规）
go vet ./...
python3 scripts/ci/check_ui_hygiene.py

# 4. 本地构建桌面端前端（与 target/release/paperforge-core 自动配合运行）
go build -tags=mygo_noinspector ./cmd/paperforge-desktop
```

---

## 与 PaperForge 生态的关系

- **[LLLin000/PaperForge](https://github.com/LLLin000/PaperForge)**：Obsidian 生态入口 + `paperforge-daemon` / `paperforge-reconstruct` 真源内核。与 `PaperForge-Desktop` 共享同一套 Rust 后端与 SQLite 文献库，双前端并存、互不冲突。
- **[LLLin000/AsterUI](https://github.com/LLLin000/AsterUI)**：90/10 单色纸面 MyGo 1.0 UIKit（MIT），作为本仓通用 UI 底座。
- **[LLLin000/AsterLab](https://github.com/LLLin000/AsterLab)**：原生 MyGo 科研实验笔记工作台，与本仓构成**「AsterLab 做自己的科学 + PaperForge 悬浮本查别人的科学」**双子星桌面套件。

## License

本项目采用 **GNU Affero General Public License v3.0 (AGPL-3.0)** 开源，详见 [LICENSE](LICENSE)。
