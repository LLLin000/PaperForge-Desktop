# PaperForge Desktop 视觉与交互设计系统（深度对齐 AsterLab × AsterUI）

> **唯一 UI/UX 权威文档**。本规范在完整研读 **`LLLin000/AsterLab`**（`AGENTS.md`、`docs/DESIGN_SYSTEM.md`、`docs/PRODUCT_AND_UX.md`、`internal/asterdoc/materials_drawer.go`、`internal/shell/`、`internal/uikit/kit/`）与 **`LLLin000/AsterUI`**（`tokens`、`motion`、`components`、`craft`、`geo`、`agent`、`icons/lucide`）源码基础上制定，确保 PaperForge Desktop 与 AsterLab 悬浮同屏时呈现**「同一套工业设计的两件精密科研桌面仪器」**。

---

## 1. 设计哲学：从 AsterLab 与 AsterUI 继承的六大原则

1. **90/10 单色纸面层级（Monochrome Paper Hierarchy）**
   - 90% 中性纸面表面（`Canvas` / `Surface` / `Elevated` / `RecessedWell`）+ 10% 克制单色墨迹 `Accent` 与语义信号色。
   - **0% AI 荧光蓝、0% 紫色/霓虹渐变、0% 界面 Emoji**；全部控制图标统一使用 `AsterUI/icons/lucide` 矢量图标。
2. **单一 Token 源与零字面量铁律**
   - 所有颜色、字号、间距、圆角、图标尺度和控件高度必须经由 `internal/theme`（底层同源于 `github.com/LLLin000/AsterUI/tokens`）读取。
   - 活跃 UI 包（`cmd/`、`internal/floatbook/`、`internal/studio/`、`internal/uikit/`）**零容忍**硬编码 `ui.Hex` / `s.RGBA`、`FontSize(数字)`、非零 `Padding(数字)`、`Radius(数字)`、`ui.GradientFill` / `LinearGradient`、原始 `ui.SelectBase` 与原始 `components.ContextMenu`。由 [`scripts/ci/check_ui_hygiene.py`](../scripts/ci/check_ui_hygiene.py) 强制 **0 违规**门禁。
3. **几何化优先，内容决定形态**
   - 用 `geo.SegmentIconBar`、`geo.StatusGlyph`、`geo.ProgressRing`、`geo.RatioBar`、`craft.ElevationCard`、`craft.ListItem` 与原图缩略图表达科研信息，彻底杜绝大框套小框、满屏 `(0)` 静默噪音与按钮墙。
4. **渐进披露与纯白纸阅读（Z1 零缩进单轴排版）**
   - 默认视口绝不暴露 `zotero_key`、`blk-`、`unit_id`、`uuid` 等工程内部编号；次要动作统一放入 `craft.ListItem` 的 `HoverEndSlot`，静止态保持纸面极度干净。
   - 结构化精读正文直接铺在 `tok.Canvas` 纸面上（`LineHeight = 1.65`），视觉重心锁定 `0px` 左轴，不给每个段落套卡片外框。
5. **两级克制反馈（Obsidian-Calm Notice + Neutral Modal）**
   - 严禁在界面内多处铺设红/绿/橙色提示横幅或三联轰炸，所有反馈严格收敛为「右上角半透明纸面轻提示」与「居中克制模态解决面板」两级（详见 §6）。
6. **键盘优先与 LIFO `Esc` 层级回退**
   - 严格沿用 Obsidian × AsterLab 键盘心智（`Ctrl+O` 快速切换文献、`Ctrl+P` 命令面板、`Alt+Shift+P` 唤出/收起悬浮本、`Esc` 经 `uikit.LayerStack` 严格逐层关闭）。

---

## 2. 色彩、主题命名与几何尺度（核实自 `AsterUI/tokens`）

### 2.1 五套同源外观预设与用户可见中文名

直接调用 `tokens.SetActiveLook(preset, liquidGlass)`，**用户可见主题名称必须与 AsterLab 1:1 对齐为朴素直观中文名**（严禁出现晦涩参数名或已退场的「630nm 暗室红」文案）：

| `AsterUI/tokens` 常量 | 用户可见中文名 | Light 核心表面 (`Canvas / Surface / Accent`) | Dark 核心表面 (`Canvas / Surface / Accent`) | 适用场景 |
|---|---|---|---|---|
| `tokens.PresetPaper` | **默认** | `#F4F4F3 / #FFFFFF / #18181B`（冷瓷水银，0% AI 蓝） | `#0E0E10 / #131316 / #EAEAEF`（OLED 墨黑 × 精加工钛） | 科研精读默认推荐 |
| `tokens.PresetWarm` | **暖纸** | `#F5F3EE / #FCFBF8 / #2B6457`（暖雪花石 × 矿物青瓷） | `#121D1A / #172420 / #6DC4B0`（松青深纸） | 长时间夜间温和护眼 |
| `tokens.PresetAmber` | **柔暖** | `#F2F1EE / #FAF9F7 / #171718`（矿石暖纸 × 琥珀信息） | `#1B1613 / #221C18 / #E59642`（烟熏胡桃 × 仪器琥珀） | 暖色调书房环境 |
| `tokens.PresetZinc` | **冷灰** | `#F3F4F3 / #FFFFFF / #344E63`（北欧纸面 × 普鲁士墨） | `#1C232C / #222B35 / #8AB0CE`（建筑石板 × 雾钢） | 高密文献表格筛查 |
| `tokens.PresetDarkroom` | **纯黑** | *(恒定暗室模式)* | `#000000 / #0C0C0C / #D0D0D0`（DaVinci / Capture One 无彩色 OLED 纯黑） | 暗室实验 / 夜间零眩光 |

> **关键约束**：`Fill1..Fill4` 仅用于半透明墨迹填充（禁止作边线）；`Line1..Line4` 与 `HairlineDivider` 仅用于 1px 发丝线（禁止作背景填充）；所有遮罩层统一使用 `tok.Scrim`（浅 `rgba(0,0,0,0.28)` / 深 `rgba(0,0,0,0.56)`），严禁使用 `tok.Text.Alpha(...)`。

### 2.2 严格 4px 栅格、四档同心圆角、字号与光学对齐

| 维度 | `AsterUI/tokens` 唯一来源 | 基准取值 (`Scale = 1.0`, `DensityDefault`) | 强制用法规范 |
|---|---|---|---|
| **间距栅格** | `tok.Spacing4..48` / `tok.Space(n)` | `4 / 8 / 12 / 16 / 20 / 24 / 32 / 48` | 顶层块间距 `Spacing16`；卡片内 `Spacing12`；控件行内 `Spacing8`/`Spacing4`；禁止 `Spacing8 + 2` 算术绕过 |
| **四档圆角** | `ControlRadius / PanelRadius / DialogRadius / PillRadius` | `6 / 10 / 14 / 999` | 嵌套子容器**必须**使用 `tok.InnerControlRadius(pad)` / `tok.InnerPanelRadius(pad)` / `tok.InnerDialogRadius(pad)` / `tokens.ConcentricRadius(outer, pad)`（`max(2, R_outer - pad)`），杜绝内外同值 |
| **字号层级** | `TextPage / TextSection / TextBody / TextProse / TextData / TextMeta` | `18 / 13 / 13 / 13 / 12 / 11`（注：CJK 正文/列表可读性底线以 `TextData (12px)` 以上为主，仅次级元数据/角标允许 `TextMeta`） | 一切年份、页码、影响因子、检索得分、缩放比例、抓取进度**必须**配 `s.FontFeatures("tnum")` 等宽数字 |
| **偶数图标** | `IconSm / IconMd / IconLg` + `IconBoxSize` | `12 / 14 / 16` + `20` | 行内/列表/顶栏图标统一套入 `craft.IconBox(tok, lucide.*, color)` 或 `components.IconBox`，保证异形 SVG 光学居中 |
| **控件高度** | `ButtonHeight / InputHeight / RowHeight` | `26 / 26 / 24`（Compact `22/22/22`，Comfortable `30/30/30`） | 顶栏 `44px` + 分段胶囊 `28px` 居中（对齐 `AsterUI` commit `49d29f2` 防边框碰撞修复） |

---

## 3. MyGo 1.0 Signals 与线程安全编写纪律（核实自 `AsterUI`）

研读 `AsterUI/components/helpers.go`（commit `1beee93`）与 `AsterLab/prototypes/mygo-run/main.go` 后，确立 4 条编写硬规则：

1. **禁止在视图构造期直接调用 `c.Theme()`**：
   - 在 MyGo 1.0 Signals 中，构造期裸读 `c.Theme()` 会触发未跟踪 Signal 警告。
   - **正确写法**：一次性的尺寸/间距计算调用 `components.Tokens()`（内部走 `ui.Untrack(c.Theme)`）；所有需要随浅/深/纯黑主题切换自动重绘的属性，统一放进 `theme.DynamicStyle(func(tok theme.Tokens) s.Attr { ... })`（底层即 `s.Dynamic` + `tokens.GetTokens(c.Theme())`）。
2. **后台 goroutine 绝不直接改 UI Signal**：
   - Companion HTTP 请求、SSE 事件、Rust 引擎子进程响应均在后台 goroutine 到达，写入任何 `ui.Signal[T]` 或调用 `components.PushToast` 前，**必须**经由 `mygo.RunOnMain(func() { ... })` 或 `win.Update(func() { ... })` 切回主线程。
3. **无框窗口磨砂与高不透明度读数原则**：
   - 遵循 `AsterUI/tokens/surface.go` 的 Tern 规则：**「阅读与输入区读作实体纸面，折叠/工具栏才作玻璃」**。
   - 悬浮本顶栏与浮层命令面板采用 `tokens.ApplyPanelGlass` / `tokens.ApplyFluidFloatingBar`；正文阅读、摘要卡片与搜索输入框采用高不透明度瓷面底色（如 `ApplyComposerFrost` 的 `0.88–0.90` 不透明度或 `resolveStenoPalette` 抬高明度纸面），杜绝背景文字透底重影。
4. **窗口外观自动同步**：
   - 窗口初始化时统一调用 `tokens.ApplyThemes(c)`，切换预设后调用 `tokens.SetActiveLook(...)` + 刷新已打开窗口主题，确保主窗口与悬浮本外观毫秒级一致。

---

## 4. `AsterUI` 复用矩阵与零污染边界

核实 `AsterUI` 全部 7 个包后，PaperForge Desktop 的复用边界如下：

| 直接复用 `AsterUI`（零重写） | 用途映射 | 保留在 `PaperForge-Desktop` 私有包（严禁污染 `AsterUI`） |
|---|---|---|
| `AsterUI/tokens` | 5 套预设、`GetTokens`/`ApplyThemes`、`ConcentricRadius`、`ApplyCeramicSheet`、`ApplyPanelGlass`、`ApplyFluidFloatingBar`、`ApplyLiquidCard`、`ApplyScrollEdgeGlass`、`TopLitBorder`、`CategoricalPalette` | `internal/theme`：Style A 活页纸面调色板（`ResolveSheetPalette`）与暗室画布标定 |
| `AsterUI/motion` | `Instant` / `Micro` / `Snappy` / `Fluid` / `Hero` / `QuickPalette` / `Popover` / `Modal` / `Lightbox`、`TactilePress`、`TactileRowPress`、`FloatingBarTransition`、`AccordionTransition`、`ReduceMotion` | — |
| `AsterUI/components` | `Button`、`IconButton`、`Badge`、`TextBox`、`Select`、`Switch`、`Tabs`、`DialogWith`、`AlertDialog`、`Popover`、`Tooltip`、`Toasts`、`CommandPalette`、`PreviewCard`、`HairlineDivider` | `internal/uikit`：`LayerStack`（LIFO `Esc` 链）、Figure 暗室灯箱（借鉴 `AsterLab` `darkroom_lightbox.go`）、面向科研用户的中文报错翻译器 |
| `AsterUI/craft` | `ElevationCard` / `ElevationFloating` / `ElevationModal`、`RecessedWell`、`IconBox`、`ShortcutKeycaps` / `Keycap`、`ListItem`（含 `HoverEndSlot`）、`FilterBar`、`SidePeek`、安全三角 `ContextMenu` | `internal/floatbook`：Style A 悬浮活页文献本（活页装订脊、速查证据卡、当前文献 6 维记忆+拆图流、引文篮导出） |
| `AsterUI/geo` | `SegmentIconBar`（28px 居中分段胶囊）、`StatusGlyph`、`ProgressRing`、`RatioBar`、`DensityMeter` | `internal/studio`：主窗口三栏悬浮岛、Z1 结构化精读、`pdfium` 瓦片双栏画布、`translation.json` 对照行、原生纸面图表画廊 |
| `AsterUI/icons/lucide` | 全部 UI 矢量图标（`Search`, `BookOpen`, `Quote`, `Pin`, `Maximize2`, `X`, `Copy`, `ArrowDownToLine`, `Layers`, `Image`, `FileText`, `RefreshCw`, `Download`, `Folder` 等） | `internal/companion`：Local Companion HTTP/SSE、OS 前景窗口探针、磁吸状态机、三层 `InsertPayload` 回插、`paper://` 路由 |
| `AsterUI/agent` | Phase 2/3 主窗口右栏「文献追问」直接复用 `UserBubble`、`AssistantTurn`、`Composer`、`CitationBar`、`FloatingOrbButton`、`WriteOnlySecretField` | `internal/engine` & `internal/fuzzy`：3 通道 Rust 引擎桥接与本地模糊检索引擎 |

> **未来跨仓抽离候选项**（待 Phase 1/2 实机跑通后再评估回流，避免过早抽象）：
> 1. `FloatingSheetChrome`（顶部 1px `SpecularRimTop` + 居中建筑感装订孔/金属针 + 抬高暗色纸面容器）可抽回 `AsterUI/craft`，供 AsterLab「备料速记本」与 PaperForge「悬浮文献本」共享。
> 2. 模糊检索包（`fzf` 子序列打分 + 中文拼音全拼/首字母/多音字折叠）可独立为共享零依赖 Go 小包，供 AsterLab 与 PaperForge Desktop 共同 `go get`。

---

## 5. 双形态界面详细设计规范

### 5.1 形态 1：Style A 悬浮文献笔记本（Floating Companion Notebook）

直接脱胎于 `AsterLab/prototypes/mygo-run/internal/asterdoc/materials_drawer.go` 中的 `RenderFloatingStenoPad`（立式活页速记本物理隐喻），并升级为**独立进程系统级悬浮活页本**：

#### 物理壳体与材质标定
- **尺寸与持久化**：默认 `420 × 680 px`（允许拖拽边缘在 `360–540 × 480–860 px` 缩放，`StateKey: "floating-notebook"` 记住上次位置与尺寸）。
- **四周边框与暗色抬高规则（直接复用 `resolveStenoPalette` 经验）**：
  - 浅色模式：纸面底 `tok.Surface`（次页 `tok.Surface.Mix(tok.Elevated, 0.35)`），`1px` `tok.Line2` 发丝边，顶部 `1px` `tok.SpecularRimTop` 顶光，双层柔和投影。
  - 深色/纯黑模式：**刻意将纸面明度抬高**为 `tok.Elevated.Mix(tok.Text, 0.08)` + `1px` `tok.BorderStrong` 轮廓 + 钛灰装订针（`tok.TextMuted.Mix(tok.Text, 0.35)`），**彻底防止悬浮在深色 AsterLab / VS Code / Overleaf 上方时「融进暗底分不清边界」**。
- **顶部「活页装订脊 + 磁吸拖动栏」（唯一顶栏，高度紧凑）**：
  - 顶部 `16–20px` 精致建筑感装订区（9 枚居中圆孔 + 2px 金属装订针，`DragWindow` 可拖动整个悬浮本；处于磁吸贴靠宿主状态时，贴靠侧缘渲染极淡 2px `tok.Accent.Alpha(0.45)` 吸附指示线，手动拖离后即刻消失）。
  - 顶栏左侧：**3 个活页胶囊**（`geo.SegmentIconBar`，锁定 `28px` 居中，不碰边框）：
    1. `速查`（`lucide.Search`）
    2. `当前文献`（`lucide.BookOpen`）
    3. `引文篮`（`lucide.Quote` + 仅当篮内 `> 0` 时显示等宽数字计数，0 篇时静默不显示 `(0)`）
  - 顶栏右侧：**严格只留 3 个 26px 图标按钮**（`components.IconButton(..., ButtonGhost)` + `Tooltip`）：
    1. `钉住 / 取消置顶`（`lucide.Pin` / `lucide.PinOff`；钉住态以 `tok.Accent` 实色点亮，点击外部不收起）
    2. `在主窗口精读`（`lucide.Maximize2`；原地交接当前文献、页码与图表至主窗口）
    3. `收起至托盘`（`lucide.X`；隐藏窗口，进程常驻）

#### 三个极简活页的严格内容契约（严禁堆砌功能墙）
1. **活页 1 ·「速查」（Search & Ask）**
   - 顶部单一输入框（`components.TextBox`，自动聚焦，`Esc` 首次清空输入、二次收起悬浮本）：
     - 输入自然语言科研问题 → `paperforge-embed serve --stdio` 混合检索 + `internal/fuzzy` 标题/作者/期刊实时补全；
     - 直接粘贴 `10.xxxx/...` DOI / `PMID:` / `arXiv:` URL → 自动识别并浮现单行轻动作「用 PaperForge-fetch 获取全文」（不弹窗打断）。
   - 命中列表使用 `craft.ElevationCard` 呈现精简**证据卡片**：
     - 第 1 行：论文标题（最多 2 行截断）+ 右侧等宽年份/期刊缩写（`tnum`）；
     - 第 2 行：最相关的 1–2 段原文/中文译文对照摘录（命中词轻高亮）；
     - 第 3 行（如有命中图表）：横向小缩略图条（点击直接进暗室灯箱放大）；
     - 底部行为条（仅 2 个直达动作 + 1 个收纳图标）：`复制 [@key]`、`插入宿主`（自动按当前挂靠宿主显示为「插入 AsterLab」「复制 LaTeX」「插入 Word」等）+ 图标按钮「收进引文篮」。
2. **活页 2 ·「当前文献」（Active Paper Card）**
   - 头部：标题、第一作者等 + 年份 + 期刊 + 影响因子/分区（如有，等宽数字），单行零折行噪音。
   - 主体采用干净的发丝线分隔区块（拒绝大框套小框）：
     - **6 维研究记忆摘要**（消费 `paper_memory_cards` 的 `overview` / `idea_logic` / `methods_params` / `research_craft` / `critique_limits` / `my_connection`，空维度自动折叠不占版面）；
     - **关键方法参数快览**（浓度 / 温度 / 时间 / 品系 / 仪器等表格行，等宽数字 + 数值与单位留 1 空格）；
     - **拆出图表流**（横向/双列缩略图网格，点击进高清暗室灯箱 `Esc` 退出，支持原生 OS 拖拽插图到 AsterLab / PPT / Word，并附带真实 DOI 与页码溯源）。
3. **活页 3 ·「引文篮」（Citation Basket）**
   - 按当前课题（自动响应宿主 `project_hint`）聚合本轮写作引用的文献列表，支持移除与重排。
   - 底部固定极简导出栏：格式切换 `BibTeX | RIS | Nature / Biomaterials 文本`，单一 Primary CTA「一键复制 / 导出参考文献表」。

---

### 5.2 形态 2：PaperForge 独立主窗口（Full Reading & Synthesis Studio）

1:1 遵循 AsterLab 的**桌面三栏统一悬浮圆角岛**骨架，消除直角撞圆角：

```text
┌────┬───────────────────┬────────────────────────────────────────────┬──────────────────┐
│40px│  左悬浮岛 (224px) │           中悬浮岛 (主阅读画布, Grow)       │ 右侧按需抽屉      │
│无框│  PanelRadius(10)  │           PanelRadius(10)                  │ craft.SidePeek   │
│轨  │                   │ ┌────────────────────────────────────────┐ │ (默认折叠，不占位) │
│    │ · 全部文献        │ │ 44px 顶栏: 返回/前进 | 3段切换胶囊(28px) │ │ · 6维研究记忆    │
│ 书 │ · 最近精读        │ │ [结构化精读 | 原/译双栏 | 图表画廊]      │ │ · 批注摘录       │
│ 索 │ · Organizer 分组树│ │                  | 追问 | 记忆抽屉 | ⋯ │ │ · 相似文献推荐   │
│ 抓 │ · Zotero 集合(只读)│ ├────────────────────────────────────────┤ │ · 文献对话追问   │
│ 设 │ · 待抓取队列(SSE) │ │  Z1 纯白纸精读 / PDF双栏瓦片 / 纸面画廊 │ │   (AsterUI/agent)│
└────┴───────────────────┴────────────────────────────────────────────┴──────────────────┘
     <-- 8px 桌面留白沟槽 -->                                         <-- 24px 底部状态栏 -->
```

- **外侧 `40px` 左侧图标轨**：无边框直接贴 `tok.RailBackground` 桌面（文献库 / 全局检索 / 获取队列 / 设置），与 AsterLab 保持统一节奏。
- **左悬浮岛（默认 `224px`，可折叠）**：复用 `craft.ListItem` 展示全部文献、最近精读、Organizer 树（`org.tree` SSOT，移动分组 0 向量重建）、只读 Zotero 集合与 `paperforge-fetch` 实时抓取进度（用 `geo.ProgressRing` / `geo.StatusGlyph`）。
- **中悬浮岛（主阅读画布）**：顶部单一 `44px` 顶栏，居中 `28px` 三段切换胶囊：
  1. **结构化精读**：消费 `PaperForge-ocr` `derived/resolved_document.json` 与 `assets/`，严格执行 Z1 零缩进单轴白纸排版（`LineHeight = 1.65`），段落右侧悬停显现「对照中文译文」（消费 `translation.json`）。
  2. **原版 / 译版 PDF 双栏**：消费 `libpdfium` 二进制瓦片与 `translation.json` 坐标映射，支持 25%–400% 平滑锚点缩放、页锁同步滚动与双向段落高亮。
  3. **图表画廊**：**严格继承当前主题的原生纸面背景**（绝不强加割裂黑底，仅在点击单图放大进入暗室灯箱时切暗室环境），支持按 Figure / Table 筛选与一键拖出/复制溯源。
- **右栏（`craft.SidePeek` 按需展开，默认关闭）**：6 维记忆编辑、批注列表、相似文献（`paperforge-embed relations`）及基于 `AsterUI/agent` 的文献追问。
- **全局命令与快速切换（沿用 AsterLab Obsidian 拆分心智）**：
  - `Ctrl+O`：快速切换文献（模糊/拼音 + 语义，单行左右对齐，磨砂面板 `ApplyPanelGlass`）；
  - `Ctrl+P`：命令面板（单行极简命令，无冗余二级文案；主题切换、工作区切换、导出均收敛为子视图）。

---

## 6. 两级克制反馈与文案纪律（继承 `AsterLab DESIGN_SYSTEM.md §5`）

1. **非阻碍性轻提示 → 右上角 Obsidian 风格半透明纸面轻提示**：
   - 统一由 `components.Toasts()` / `components.PushToast(...)` 承载，固定在右上角安全区并自动避开右侧工具轨，单行紧凑、同类去重、3.5s 自动消隐，左侧仅一枚 `14px` 语义图标，**严禁红/绿/橙粗边框**。
   - 示例：「已插入引文 [@smith2025]」「已复制 LaTeX 引文」「已同步 12 篇 Zotero 文献」。
2. **阻碍性错误 / 冲突 / 权限问题 → 居中克制模态面板（`components.DialogWith`）**：
   - **报错翻译铁律**：面向用户严禁直吐 Go/Rust 底层英文错误（如 `connectex`、`EOF`、`SQLITE_BUSY`），必须经 `internal/uikit/errtranslate.go` 转译为一句克制中文，清晰包含三要素：**发生了什么 + 本地文献库是否安全 + 下一步点哪里**。
3. **文案纪律**：
   - 书面科研中文、去感叹号、去营销口号、去口语；
   - 数值与单位之间严格留 1 个半角空格（`37 °C`、`100 µL`、`24 h`、`128 MB`、`400%` 除外）；
   - 右键菜单强制统一调用 **`craft.ContextMenu`**（内置安全三角区与 `m.Submenu` 级联防误关），严禁调用 `components.ContextMenu`。

---

## 7. LIFO `LayerStack` 全局 `Esc` 优先级链

复用 `AsterLab/internal/uikit/kit/layer_stack.go` 的 `LayerStack` 模式（落地为 `internal/uikit/layer_stack.go`），每帧按绘制顺序从底到顶注册活动层，按下 `Esc` **严格只关闭最顶层**：

- **悬浮本窗口**：右键菜单 → Figure 暗室灯箱 → 清空当前搜索输入（若有输入）→ 隐藏悬浮本至托盘。
- **主窗口**：右键菜单 → Figure 暗室灯箱 → 命令面板子视图返回 → 命令面板 / 快速切换 → `SidePeek` 记忆抽屉 → 模态对话框。
