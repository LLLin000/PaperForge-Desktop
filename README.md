# PaperForge Desktop

> **独立原生 MyGo 文献精读工作台 × 跨应用悬浮文献笔记本（Floating Companion Notebook）**
>
> GNU Affero General Public License v3.0 ([LICENSE](LICENSE))

**PaperForge Desktop** 是 PaperForge 生态的独立原生桌面前端，基于 **Go + [MyGo 1.0](https://github.com/egoist/mygo) + [AsterUI](https://github.com/LLLin000/AsterUI)** 构建，直接复用 PaperForge 零 Python Rust 引擎群（`paperforge-daemon`、`paperforge-embed`、`paperforge-fetch`、`paperforge-ocr-rs`、`paperforge-trans`）。

---

## 核心产品双形态

1. **悬浮文献笔记本（Floating Companion Notebook）**
   - 继承 [AsterLab](https://github.com/LLLin000/AsterLab) **Style A 立式活页速记本**物理隐喻，以 MyGo 原生 `Panel + Frameless + Vibrancy + AlwaysOnTop` 窗口常驻系统托盘。
   - 一键全局热键（默认 `Alt+Shift+P`）或由宿主通过本地 Companion API（`127.0.0.1` + `paperforge://`）在 `< 30 ms` 内无焦点唤出（`ShowInactive`），支持与 **AsterLab、VS Code (LaTeX)、Obsidian、Word / WPS、Overleaf (浏览器)** 贴边磁吸随行。
   - 严格保持极简三活页：**「速查」**（混合语义检索 + 标题/拼音模糊匹配 + 粘贴 DOI 秒抓）、**「当前文献」**（6 维研究记忆 + 方法参数 + 拆出图表流与高清灯箱）、**「引文篮」**（课题级引文收集 + 一键导出 BibTeX / RIS / 期刊格式化参考文献）。
2. **独立主窗口（Full Reading & Synthesis Studio）**
   - 彻底脱离 Obsidian / Electron 依赖，遵循 AsterUI / AsterLab 90/10 单色纸面与三栏悬浮圆角岛设计语言。
   - 三视图无缝切换：**结构化精读**（消费 `PaperForge-ocr` 冻结 IR）、**原版 / 译版 PDF 双栏**（消费 `PaperForge-trans` `translation.json` 与 `libpdfium` 瓦片渲染）、**图表画廊**（全库/单篇拆出图表速览），配按需展开的 6 维记忆与相似文献 `SidePeek` 抽屉。

---

## 总体架构（3 通道共享真源）

```text
PaperForge Desktop (Go + MyGo 1.0 + AsterUI)
├── cmd/paperforge-desktop      双窗体应用入口（托盘常驻 + 全局热键 + URL Scheme + 主窗口 + 悬浮本）
├── github.com/LLLin000/AsterLink (独立 MIT 仓库 v0.1.0) 零依赖原生全双工二进制帧 IPC（ALNK over 0600 UDS）
├── internal/theme              AsterUI/tokens 适配层（单 Token 真源 + 活页纸面/暗室标定）
├── internal/uikit              LayerStack LIFO Esc 链、暗室灯箱（Lightbox）、图片 LRU 缓存与中文错误转译
├── internal/floatbook          形态 1：Style A 悬浮文献笔记本（速查 / 当前文献 / 引文篮）
├── internal/studio             形态 2：独立文献工作台主窗口（Base 文献库 + 224px 侧边栏 + 筛选抽屉 + 精读 + 设置）
├── internal/companion          双传输伴生服务（主通道 AsterLink v1 UDS + 第三方 HTTP/SSE 桥接 + 磁吸状态机 + 四层回插）
├── internal/winprobe           跨平台零 CGo 前景窗口探测（Windows DWM / macOS AX / Linux X11+Wayland）
├── internal/fuzzy              混合模糊检索（fzf 风格子序列打分 + 折叠规范化，供 <20ms 补全）
└── internal/engine             3 通道 Rust 伴生引擎桥接 + OCR DocumentBundle v2.0 / translation.json 读取：
                                  1) paperforge-daemon  (唯一写入口 + 元数据/Organizer/OCR/Trans/PDF 编排)
                                  2) paperforge-embed   (serve --stdio 保热 NDJSON 混合语义检索)
                                  3) paperforge-fetch   (127.0.0.1:18738 HTTP/SSE 抓取进度 + :18739 MCP)
```

---

## 权威文档索引

所有设计与工程规范收敛在以下 5 份权威文档中（遵循 AsterLab 单一权威文档原则）：

| 文档 | 内容范围 |
|---|---|
| [AGENTS.md](AGENTS.md) | 开发者与 AI Agent 唯一入口、八条核心铁律、必跑门禁 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 双形态架构、3 通道引擎收口、独立库/Vault 双模式、PDF 瓦片路线、Phase 0–3 路线图 |
| [docs/DESIGN-SYSTEM.md](docs/DESIGN-SYSTEM.md) | 深度对齐 `AsterLab` & `AsterUI` 的视觉 Token、Signals 规范、Style A 悬浮本与主窗口交互规范 |
| [docs/COMPANION-PROTOCOL-v1.md](docs/COMPANION-PROTOCOL-v1.md) | 跨应用悬浮伴生接口规范 v1（`companion.json`、6 端点、磁吸状态机、三层回插、`paper://`）与 [JSON Schema](protocol/companion-v1.schema.json) |
| [docs/ENGINE-CONTRACTS.md](docs/ENGINE-CONTRACTS.md) | 逐行核查后的 Rust 引擎真实线协议（`paperforge-daemon` / `embed` / `fetch` / `ocr` / `trans`）与 Phase 2 增量接口 |
| [docs/WORKFLOW-AND-RELEASE.md](docs/WORKFLOW-AND-RELEASE.md) | 构建、测试、静态 UI 门禁、实机视觉验真与正式发版规范 |

---

## 快速开始（Phase 0 开发与验证）

前置要求：**Go 1.27+**（与 `AsterUI` 一致，`GOTOOLCHAIN=auto` 可自动拉取）及 Python 3（运行静态 UI 卫生门禁）。

```bash
# 1. 运行全量单元测试（engine 线协议 + companion HTTP/SSE + 磁吸状态机 + 模糊检索）
go test ./...

# 2. 运行静态检查与 UI 规范门禁（活跃 UI 包必须 0 违规）
go vet ./...
python3 scripts/ci/check_ui_hygiene.py

# 3. 本地构建桌面端（无图形环境可先验证编译；桌面环境可直接运行）
go build ./cmd/paperforge-desktop
```

---

## 与 PaperForge 生态的关系

- **[LLLin000/PaperForge](https://github.com/LLLin000/PaperForge)**：Obsidian 生态入口 + `paperforge-daemon` / `paperforge-reconstruct` 真源内核。与 `PaperForge-Desktop` 共享同一套 Rust 后端与 SQLite 文献库，双前端并存、互不冲突。
- **[LLLin000/AsterUI](https://github.com/LLLin000/AsterUI)**：90/10 单色纸面 MyGo 1.0 UIKit（MIT），作为本仓通用 UI 底座。
- **[LLLin000/AsterLab](https://github.com/LLLin000/AsterLab)**：原生 MyGo 科研实验笔记工作台，与本仓构成**「AsterLab 做自己的科学 + PaperForge 悬浮本查别人的科学」**双子星桌面套件。

## License

本项目采用 **GNU Affero General Public License v3.0 (AGPL-3.0)** 开源，详见 [LICENSE](LICENSE)。
