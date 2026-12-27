# PaperForge Desktop 系统架构与分阶段实施方案

> **唯一架构权威文档**。记录 PaperForge Desktop 的产品双形态定位、3 通道 Rust 引擎收口架构、双数据目录模式、PDF 瓦片渲染路线、资源性能预算与 Phase 0–3 落地路线图。

---

## 1. 产品定位与仓库边界

PaperForge Desktop 是 PaperForge 生态的**独立原生桌面客户端**（Go + MyGo 1.0 + `AsterUI`，AGPL-3.0），解决两大核心问题：

1. **彻底摆脱 Obsidian / Electron 绑定**：让纯科研阅读用户不再需要同时维护 Obsidian 与 AsterLab 两套 Markdown 桌面软件，获得原生 60fps、秒开、低内存占用的精读工作台。
2. **与 AsterLab 组成「双子星」零耦合桌面套件**：AsterLab 保持纯净轻快的实验记录本（不含 PDF/OCR/向量模型），PaperForge Desktop 作为独立进程常驻托盘，在写实验方案或论文时以**悬浮文献笔记本**形态一键贴边呼出，通过 2 ms 本地 Companion IPC 与 AsterLab（以及 Word / WPS / VS Code / Overleaf / Obsidian）协作。

### 与生态各仓的职责边界

| 仓库 | 语言/协议 | 在本架构中的角色 | 与本仓耦合方式 |
|---|---|---|---|
| `LLLin000/PaperForge-Desktop`（本仓） | Go / MyGo / AGPL-3.0 | 独立主窗口 + 悬浮文献笔记本 + Companion API v1 + 3 通道桥接 | 宿主应用 |
| `LLLin000/AsterUI` | Go / MyGo / MIT | 90/10 纸面 Token、Oklab 动效、通用控件、Craft 高质感原语、Lucide 图标 | `go.mod` 直接依赖（零领域污染） |
| `LLLin000/PaperForge` | Rust + TS | **真源后端** `paperforge-daemon` + `paperforge-reconstruct` + Obsidian 插件入口 | 仅通过伴生二进制 + NDJSON 线协议调用 |
| `LLLin000/PaperForge-embed` | Rust | `paperforge-embed serve --stdio` 保热混合检索（BM25 + Model2Vec + Rerank） | 常驻子进程 NDJSON |
| `LLLin000/paperforge-fetch` | Rust | 7 源搜索 + 校内网关解锁 + HTTP/SSE (`:18738`) + MCP (`:18739`) | 本地回环 HTTP/SSE & MCP |
| `LLLin000/PaperForge-ocr` / `trans` | Rust | 5 层冻结 IR `DocumentBundle` v2.0 与版式保持双语翻译 `translation.json` | 经 `paperforge-daemon` 调度，前端只读消费产物 |
| `LLLin000/AsterLab` | Go / MyGo | 独立实验笔记本宿主，通过 Companion API v1 与 `paper://` 双向联动 | 零代码依赖，仅走 HTTP/SSE/URI 契约 |

---

## 2. 总体架构：3 通道 Rust 引擎收口 × MyGo 双窗体壳

核查 `paperforge-daemon v2.1.13` 源码后，我们**刻意不采用**「Go 前端同时直连 5 个引擎并分别读写数据库」的松散架构，而是收口为**清晰的 3 通道拓扑**，保证即使用户同时打开 Obsidian 插件与 PaperForge Desktop 挂载同一文献库，也绝不发生 SQLite 锁竞争或状态分裂：

```mermaid
flowchart LR
    subgraph Engines["PaperForge 零 Python Rust 引擎群（按进程/协议解耦）"]
        D["Channel 1 · paperforge-daemon\n(stdio NDJSON 常驻 Supervisor)\n唯一写入口: paperforge.db / Organizer /\nZotero Sync / OCR & Trans 调度 / 批注 / PDF 渲染"]
        E["Channel 2 · paperforge-embed\n(serve --stdio 保热 NDJSON)\n只读亚 2ms 混合检索 (BM25 + Model2Vec + Rerank)\n读取 indexes/embed.db"]
        F["Channel 3 · paperforge-fetch\n(127.0.0.1:18738 HTTP/SSE + :18739 MCP)\nDOI/PMID 秒抓、校内解锁、实时抓取进度"]
        B["磁盘只读产物\nOCR DocumentBundle v2.0\n+ translation.json / layout.json"]
    end

    subgraph Desktop["PaperForge Desktop (独立 MyGo 1.0 应用，复用 AsterUI)"]
        M["形态 2 · 主窗口 Main Studio\n三栏悬浮圆角岛 · 结构化精读 · 原/译双栏 · 图表画廊"]
        N["形态 1 · 悬浮文献笔记本 Floating Notebook\nPanel + Frameless + Vibrancy + ShowInactive\n速查 / 当前文献 / 引文篮"]
        C["AsterLink v1 原生 IPC + 第三方 HTTP 桥\n0600 UDS 二进制全双工 (ALNK) + 127.0.0.1:18741\n磁吸状态机 + 四层回插 + 同帧主题同步"]
        FZ["internal/fuzzy\n子序列/折叠/拼音兼容本地极速索引"]
    end

    subgraph Hosts["外部写作宿主（自有应用走原生双向，第三方走零侵入降级）"]
        AL["AsterLab (AsterLink v1 全双工 UDS: 直插/零Base64图流/主题同步)"]
        IDE["VS Code / Obsidian (HTTP/SSE 桥接 + 回调)"]
        GEN["Word / WPS / Overleaf / PPT (热键吸附 + 拖图 + 智能剪贴板)"]
        MCP["AsterNous / AI Agent (paper:// URI + MCP)"]
    end

    D <-->|"NDJSON op/argv + Push"| Desktop
    E <-->|"NDJSON search/relations"| Desktop
    F <-->|"HTTP REST + SSE /events"| Desktop
    B -.->|"只读消费图片/IR/译文坐标"| Desktop
    C <-->|"0.3ms 原生 UDS 全双工 (ALNK)"| AL
    C <-->|"HTTP/SSE 桥接"| IDE
    C -->|"Tier 2 拖拽 / Tier 3 智能剪贴板"| GEN
    MCP -.->|"paper:// 验真跳转"| C
```

### 三条通道的严格分工

| 通道 | 进程管理方式 | 负责范围 | 严禁越界 |
|---|---|---|---|
| **Channel 1: `paperforge-daemon`** | Desktop 启动时常驻拉起，带 `--parent-pid <pid> --idle-timeout 0` 与 `PAPERFORGE_DAEMON_PUSH=1` | 全部写操作（Zotero sync、`org.*`、`annotations`、`memory-card refine`、OCR/Trans 任务提交）+ 结构化元数据读取 + 伴生引擎探测 + 推送事件 | 不在主 NDJSON 管道上塞多 MB 连续高帧率 PDF 瓦片（防止阻塞队列） |
| **Channel 2: `paperforge-embed`** | 按需惰性拉起并保热常驻（`serve --stdio --db <engine>/indexes/embed.db --provider model2vec`） | 悬浮本「速查」页、`@cite` 语义补全、相似文献 `relations` | 只读查询 `embed.db`，写入/重建索引仍由 daemon 编排 |
| **Channel 3: `paperforge-fetch`** | 探测已有 `127.0.0.1:18738` 实例或按需拉起 `daemon` | 粘贴 DOI/PMID/arXiv 秒抓、实时 SSE 抓取进度条、校内网关解锁状态 | 不由 Go 重写抓取源或绕过 SessionVault |

---

## 3. 双数据目录模式（彻底脱离 Obsidian 强依赖）

现有 `paperforge-daemon` 围绕 `--vault PATH` 设计，在 Obsidian 场景下会投影 `.md` 笔记和 `Bases/PaperForge Hub.base`。PaperForge Desktop 从 Phase 0 起显式区分两种工作区模式，在同一套 `paperforge-daemon` 之上实现零分裂兼容：

1. **独立文献库模式（Standalone Library Mode — 新用户默认）**
   - 默认路径：`~/PaperForgeLibrary`（用户可在首次向导或设置中自定义）。
   - 目录内仅维护 `paperforge.json`（schema v2，配置 `vault_config.system_dir = ".paperforge"`）与 `.paperforge/` 引擎目录（`indexes/paperforge.db`、`indexes/embed.db`、`ocr/`、`config/org-snapshot.json`、`state/`）。
   - **目标演进（Phase 1/2 daemon 小补丁）**：在 `paperforge.json` 增加 `workspace_mode: "standalone" | "obsidian_vault"`；当为 `"standalone"` 时，`sync` 与 `org.assign` 仅更新 `paperforge.db` 与 `org-snapshot.json`，**不生成** Obsidian 专属 `.base` 文件与冗余空壳 `.md` 笔记。
2. **挂载已有 Vault 模式（Mounted Vault Mode — 老用户零迁移）**
   - 直接指向用户现有的 Obsidian Vault 或 AsterLab 目录。
   - 复用同一套 `paperforge.json` 与 `<engine_dir>/indexes/paperforge.db`，所有分组、6 维记忆、批注与 OCR 产物双端实时共享。

---

## 4. 双窗体生命周期设计（基于已验证 MyGo `v1.0.0-beta.14` 原语）

所有窗口生命周期完全建立在经源码核实可用的 MyGo 1.0 原语上：

1. **单实例与托盘常驻**：
   - 启动调用 `mygo.App.RequestSingleInstanceLock()`；二次启动触发 `OnSecondInstance` 将既有悬浮本或主窗口唤至前台。
   - `mygo.App.OnWindowAllClosed(func() {})` 保持后台常驻，`mygo.NewTray(...)` 提供系统托盘菜单（`唤出悬浮文献本` / `打开精读主窗口` / `切换工作区` / `退出`）。
   - 注册 `mygo.App.RegisterURLScheme("paperforge")` + `mygo.App.OnOpenURL(...)` 处理冷启动与跨应用深链（如 `paperforge://summon?cite_key=...&page=4`）。
   - macOS 激活策略策略化：仅悬浮本后台常驻时保持低打扰；用户主动打开主窗口时保证 Dock / 应用切换器行为符合桌面精读软件预期（不在 `mygo.json` 硬写永久 `LSUIElement: true`）。
2. **形态 1：悬浮文献笔记本窗口（Floating Companion Notebook）**
   - 预创建为隐藏态（`Hidden: true`），后续只 `Show` / `ShowInactive` / `Hide`，永不销毁重建，确保二次唤醒 `< 30 ms`。
   - 构造参数（Windows 必须在创建时即传入 `Vibrancy`，事后无法从无材质切换为有材质）：
     ```go
     mygo.WindowOptions{
         Panel:        true,
         Hidden:       true,
         Frameless:    true,
         Transparent:  true,
         Vibrancy:     mygo.VibrancyGlass, // macOS Liquid Glass / Windows 11 Acrylic
         CornerRadius: 14,                 // 对应 tok.DialogRadius
         AlwaysOnTop:  true,
         SkipTaskbar:  true,
         Width:        420,
         Height:       680,
         MinWidth:     360,
         MinHeight:    480,
         StateKey:     "floating-notebook",
     }
     ```
   - 关闭拦截：`panel.OnClose` 在 `!e.Quitting` 时 `e.PreventDefault(); panel.Hide()`。
   - 失焦策略：`panel.OnBlur` 检查 `pinned` Signal——未钉住时自动轻退隐藏，钉住时点外部宿主（如 AsterLab 敲字）保持常驻不挡输入法焦点。
   - 全局热键：`mygo.GlobalShortcut.Register("Alt+Shift+P", ...)`（可在设置页自定义，冲突时温和 Toast 提示用户改键）。
3. **形态 2：独立主窗口（Main Reading & Synthesis Studio）**
   - 按需延迟创建（冷启动若仅由 `paperforge://summon` 或热键触发，不创建主窗口，守住 `< 50 MB` 后台内存预算）。
   - `StateKey: "main-studio"` 记住窗口尺寸/位置/最大化状态，关闭主窗口时同样拦截为隐藏至托盘。
   - 从悬浮本点击右上角 `⤢`（或调用 `POST /v1/float/expand`）时，将 `{cite_key, page, figure_id, highlight_id}` 原地交接给主窗口。

---

## 5. PDF 25%–400% 渲染与双语对照架构（已核实防坑路线）

核查 `PaperForge/crates/paperforge-daemon/src/pdf_render_ops.rs` 后确认：daemon 已经通过 `libloading` 实现了零 Python、零编译期 C 链接的动态 `libpdfium` 加载与全局 `Mutex` 串行化，但现有 `view-pdf` 接口有以下限制：

- DPI 硬限 `72..=300`、最大边长硬限 `1600 px`（不支持 25% 缩略图与 400% @ 2x HiDPI 精细瓦片）；
- 每次调用重新读取整份 PDF 到内存并重新打开/关闭 `FPDF_LoadMemDocument`；
- 缺少 `FPDFText_*`（划词选区与全文页内高亮坐标）、`FPDFBookmark_*`（目录大纲）、`FPDF_RenderPageBitmapWithMatrix`（像素对齐零接缝子瓦片）；
- 走主 stdin/stdout 顺序 NDJSON 管道传输 base64 PNG 会造成队头阻塞。

### 明确选定的 Phase 2 工程路线（零 Go CGo）

1. **严禁在 Go 侧引入 CGo 绑定 Pdfium**，保持 `PaperForge-Desktop` 纯 Go 跨平台构建与零 C 依赖打包。
2. **结构化精读 + 图表画廊（Phase 1/2 先行）**：直接消费 `PaperForge-ocr` 的 `derived/resolved_document.json`、`derived/blocks.structured.jsonl`、`assets/figures/*.png`、`assets/tables/*.png` 与 `PaperForge-trans` 的 `translation.json`，**零 PDF 渲染即可提供最快的科研扫读与双语对照体验**。
3. **原版 / 译版 PDF 双栏瓦片引擎（Phase 2 扩展 Rust 侧）**：
   - 在 `paperforge-daemon` 中扩展一个**独立的本地二进制瓦片/文本端点**（loopback HTTP `127.0.0.1:0` + Bearer Token，输出 raw PNG/WebP 字节流，不走 NDJSON base64），内部维护：
     - 有界 LRU `FPDF_DOCUMENT` 句柄缓存（例如最多 4 份打开文档，空闲 60s 自动回收）；
     - `GET /pdf/meta?key=...` → `{page_count, pages: [{width_pt, height_pt, rotation}], outline[]}`；
     - `GET /pdf/tile?key=...&page=N&scale=S&x=..&y=..&w=..&h=..` → 使用 `FPDF_RenderPageBitmapWithMatrix` 输出零接缝瓦片并支持请求取消；
     - `GET /pdf/text?key=...&page=N` → 使用 `FPDFText_*` 返回字符/词级选区框；
   - Go 前端通过有界内存瓦片 LRU（`<= 64 MB`）解码贴图到 MyGo 画布，结合 `translation.json` 的 `units[].block_ids` ↔ `placed_lines[]`（均为 PDF `pt` 左上角坐标）实现**毫秒级原/译同步滚动与双向段落高亮**。

---

## 6. 存储、内存与性能预算（硬指标）

| 指标 | 目标预算 | 保障机制 |
|---|---|---|
| 托盘模式冷启动 | `< 300 ms` | 不预建主窗口；`paperforge-embed` 异步预热不阻塞 UI 首帧 |
| 后台托盘常驻 RSS（仅 Go 壳） | `< 50 MB` | 无 Electron / WebView；隐藏窗口不持有大尺寸 PDF 瓦片缓冲 |
| 悬浮本二次唤醒（热键 / IPC） | `< 30 ms` | 窗口常驻隐藏，`Show` / `ShowInactive` 零重建 |
| `@cite` 无头补全 (`/v1/cite/suggest`) | `< 20 ms` | 内存折叠/模糊索引（微秒级）+ 并行 `paperforge-embed serve --stdio`（`< 5 ms`） |
| 磁盘缓存纪律 | 零冗余页图落盘 | PDF 瓦片仅存有界内存 LRU（切文档/隐藏窗口即时降额）；OCR 拆图直接复用 `.paperforge/ocr/<KEY>/assets/` |
| 并发与锁安全 | 零 `paperforge.db` 写冲突 | 所有写操作单口经 `paperforge-daemon` 序列化；Companion HTTP 服务器读写状态全锁保护 + `go test -race` 强制验证 |

---

## 7. 包结构与代码分层

```text
PaperForge-Desktop/
├── LICENSE                          # GNU AGPL-3.0 官方全文
├── README.md                        # 生态定位与快速开始
├── AGENTS.md                        # 开发者与 Agent 唯一入口
├── go.mod / go.sum                  # Go 1.27+ / MyGo 1.0 / AsterUI
├── mygo.json                        # 应用元数据与 paperforge:// URL Scheme
├── protocol/
│   └── companion-v1.schema.json     # Companion API v1 机器可校验 JSON Schema
├── docs/
│   ├── ARCHITECTURE.md              # 本文档
│   ├── DESIGN-SYSTEM.md             # AsterUI × AsterLab 视觉与交互权威规范
│   ├── COMPANION-PROTOCOL-v1.md     # 跨应用悬浮伴生接口与三层回插规范
│   ├── ENGINE-CONTRACTS.md          # Rust 引擎真实线协议与 Phase 2 增量契约
│   └── WORKFLOW-AND-RELEASE.md      # 工程工作流、门禁与发版 SOP
├── scripts/ci/
│   └── check_ui_hygiene.py          # 0 违规静态 UI 规范门禁
├── pkg/
│   └── asterlink/                   # 零依赖自研原生全双工二进制帧 IPC（ALNK over 0600 UDS，供 AsterLab 直连）
├── cmd/paperforge-desktop/
│   ├── main.go                      # 应用启动、单实例、托盘、全局热键、URL Scheme、双窗体调度
│   ├── inspector_enabled.go         # 开发态辅助钩子（!mygo_noinspector）
│   └── inspector_disabled.go        # 正式版剥离钩子（mygo_noinspector）
└── internal/
    ├── theme/                       # AsterUI/tokens 薄封装 + Style A 活页调色板 + 暗室标定
    ├── uikit/                       # LayerStack (LIFO Esc)、中文错误翻译与轻适配组件
    ├── fuzzy/                       # 折叠规范化 + fzf 风格打分器（支持标题/作者/期刊/CiteKey）
    ├── engine/                      # 3 通道 Rust 引擎桥接（daemon / embed / fetch / workspace）
    ├── companion/                   # Companion API v1 服务器、companion.json、磁吸状态机、三层回插、paper://
    ├── floatbook/                   # 形态 1：Style A 悬浮文献笔记本视图与状态机
    └── studio/                      # 形态 2：独立主窗口精读工作台视图与状态机
```

---

## 8. 分阶段落地路线图

| 阶段 | 周期估算 | 核心交付 | 硬验收标准 |
|---|---|---|---|
| **Phase 0 · 协议、规范与核心骨架**（本阶段） | 1 周 | 建立 `PaperForge-Desktop`（AGPL-3.0）；冻结 5 份权威规范与 `companion-v1.schema.json`；实现 `internal/engine`（`daemon` + `embed` + `fetch` 真实线协议客户端）、`internal/companion`（完整 6 HTTP/SSE 端点 + `companion.json` + 磁吸状态机 + 三层回插 + `paper://` 解析）、`internal/fuzzy`、MyGo + `AsterUI` 双窗体壳与 `check_ui_hygiene.py` | `go test -race ./...`、`go vet ./...`、`check_ui_hygiene.py`（0 违规）、`go build` 与 `-tags=mygo_noinspector` 全绿 |
| **Phase 1 · 悬浮文献笔记本 MVP** | 2 周 | 接入真实本地 `paperforge-daemon` / `paperforge-embed` / `paperforge-fetch` 二进制；补全「速查」证据卡、「当前文献」6 维记忆 + 拆出 Figure 缩略图流 + 高清暗室灯箱、「引文篮」BibTeX/RIS/期刊格式导出；补 OS 原生前景窗口探针（Windows DWM / macOS AX） | 在 AsterLab 写笔记时 `Alt+Shift+P` 秒唤悬浮本，搜论文、看拆图、一键回插 `[@key]` 与导出 BibTeX；实机浅色/深色/纯黑像素验收通过 |
| **Phase 2 · 独立主窗口精读工作台** | 2–3 周 | 在 `paperforge-daemon` 增补独立库模式与二进制 PDF 瓦片/文本端点；完成主窗口文献导航与 Organizer 树、`PaperForge-ocr` Z1 纸面结构化精读、`PaperForge-trans` 原/译双栏同步滚动、原生纸面图表画廊、`SidePeek` 记忆与相似文献抽屉、抓取队列进度条 | 可完全脱离 Obsidian 完成「搜文献 → 解锁下载 → OCR 建库 → 精读/翻译 → 记笔记 → 导引文」全闭环 |
| **Phase 3 · 双子星深度联动与 Agent 验真** | 1–2 周 | AsterLab 侧接入 `GET /v1/cite/suggest`（`@cite` 补全）、`GET /v1/papers/{key}/card`（`Ctrl+Hover` 预览卡）与点击 `[[@key]]` 静默翻页悬浮本（`ShowInactive`）；统一 `paper://` 证据胶囊点击跳转高亮验真；可选抽离 `FloatingSheetChrome` 回 `AsterUI` | 论文写作全流程引文与方法对照 100% 可一键回溯至真实论文页码与原图 |
