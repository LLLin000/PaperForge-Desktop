# PaperForge Desktop — Agent & Developer Operating Guide

本文件是所有开发者与 AI Agent 在 `PaperForge-Desktop` 仓库工作的**唯一入口**。借鉴 `AsterLab` 与 `PaperForge` 的工程纪律，全部规范已收敛为 **5 份权威文档**，严禁在仓库内另起平行规划、散落草稿或重复规范文档。

---

## 1. 权威规范地图

| 你要改什么 | 唯一权威文档 |
|---|---|
| 总体架构、3 通道引擎收口、独立库/Vault 双模式、PDF 瓦片路线、分阶段计划 | [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) |
| 视觉 Token（`AsterUI`）、Signals 规则、Style A 悬浮本与主窗口布局、静默反馈与 UI Hygiene | [`docs/DESIGN-SYSTEM.md`](docs/DESIGN-SYSTEM.md) |
| Local Companion HTTP/SSE 规范、`companion.json`、磁吸状态机、三层回插与 `paper://` | [`docs/COMPANION-PROTOCOL-v1.md`](docs/COMPANION-PROTOCOL-v1.md) & [`protocol/companion-v1.schema.json`](protocol/companion-v1.schema.json) |
| `paperforge-daemon` / `embed` / `fetch` / `ocr` / `trans` 真实线协议与 SQLite 真源边界 | [`docs/ENGINE-CONTRACTS.md`](docs/ENGINE-CONTRACTS.md) |
| 工具链、测试、静态 UI 卫生门禁、实机像素验真与 AGPL-3.0 发版规范 | [`docs/WORKFLOW-AND-RELEASE.md`](docs/WORKFLOW-AND-RELEASE.md) |

---

## 2. 八条不可违背的核心铁律

1. **单一 Token 源与零字面量铁律（继承 AsterLab / AsterUI）**：
   活跃 UI 包（`cmd/`、`internal/floatbook/`、`internal/studio/`、`internal/uikit/`）严禁出现 `ui.Hex`/`s.RGBA`、`FontSize(数字)`、非零 `Padding(数字)`、`Radius(数字)`、UI Emoji、原始 `ui.SelectBase`、原始 `components.ContextMenu` 与渐变背景；全部取自 `AsterUI/tokens`（经由 `internal/theme`），由 `python3 scripts/ci/check_ui_hygiene.py` 强制 0 违规门禁。
2. **MyGo 1.0 Signals 与主线程安全铁律**：
   构造视图时读布局度量用 `components.Tokens()`（untracked peek），响应主题切换的样式一律包入 `s.Dynamic(...)`（`themeStyle`），严禁在构造期未跟踪读取 `c.Theme()`；所有后台 goroutine（HTTP Companion、SSE、引擎子进程回调）写 UI Signal 或触发 Toast 必须经 `mygo.RunOnMain(...)` / `win.Update(...)` / `c.Post(...)` 回到 UI 主线程。
3. **单写入口与零状态分裂铁律**：
   `paperforge-daemon` 是对 `paperforge.db`、Organizer 分组、Zotero 同步、批注与 OCR/Trans 任务的**唯一写入口**。Go 前端严禁直接写 `paperforge.db` 或绕过 daemon 修改 Vault `.md`/`.base` 文件；`paperforge-embed serve --stdio` 与 `paperforge-fetch` 仅承担只读热检索与抓取进度通道。
4. **反膨胀与 90/10 科研克制美学铁律**：
   悬浮文献笔记本严格限制为 **3 个活页**（`速查` / `当前文献` / `引文篮`）与右上角 **3 个图标按钮**（`钉住` / `展开` / `收起`），严禁塞入功能墙、多联红绿横幅或炫技装饰。所有面向用户的主题名称统一为朴素中文名（`默认 / 暖纸 / 柔暖 / 冷灰 / 纯黑`），严禁暴露内部编号（`zotero_key`/`blk-`/`uuid`）或直接抛出 Go/Rust 底层英文错误栈。
5. **两级克制反馈与 LIFO `Esc` 铁律**：
   非阻碍提示统一走右上角 Obsidian-Calm `components.Toasts()`（单行、去重、无红绿粗框）；阻碍性错误、引擎异常或冲突走居中 `components.DialogWith` 并用一句克制中文说明「发生了什么 + 本地数据是否安全 + 下一步怎么做」。所有弹层、灯箱、菜单与悬浮本必须接入 `uikit.LayerStack` 严格按 LIFO 顺序响应 `Esc`。
6. **本地安全边界铁律**：
   主通道 **AsterLink v1**（`ALNK`）仅使用 `0700` 目录 + `0600` 权限 OS 原生 Unix Domain Socket，握手首帧强制常时间比对每次启动生成的 256-bit 随机 Token；第三方兼容 HTTP/SSE 桥接仅允许绑定 `127.0.0.1`，强制拒绝非 loopback `Host`（防 DNS 重绑定）与任意跨域 `Origin`（防网页脚本偷读文献库）。严禁向日志、stdout 或响应体打印任何 API Key、Cookie、Session Secret 或会话 Token。
7. **存储 / 内存 / 性能三轴平衡铁律**：
   严格守住冷启动 `< 300 ms`、托盘常驻内存 `< 50 MB`、二次唤醒 `< 30 ms`、`@cite` 补全 `< 20 ms` 的预算。PDF 页面瓦片仅在有界内存 LRU 中缓存，严禁把整本 PDF 渲染图重复落盘；严禁在 Go 侧引入 CGo 封装 Pdfium（由 Rust 引擎侧动态加载 `libpdfium` 统一承载）。
8. **不污染 `AsterUI` 边界铁律**：
   `AsterUI` 仅承载通用科研桌面 UI 原语；所有文献元数据、BibTeX/引文篮、PDF 瓦片画布、双语译文对照行、Companion HTTP/SSE 与 OS 窗口探针逻辑必须严格留在 `PaperForge-Desktop` 私有 `internal/` 包中。

---

## 3. 必跑门禁命令（提交 / 推送前必须全绿）

```bash
# 1. 静态 UI 卫生门禁（活跃 UI 包必须 0 违规）
python3 scripts/ci/check_ui_hygiene.py

# 2. Go 静态检查与全量测试（带竞态检测）
go vet ./...
go test -race ./...

# 3. 验证桌面端与正式无检查器版本均可编译
go build ./cmd/paperforge-desktop
go build -tags=mygo_noinspector ./cmd/paperforge-desktop
```

> 凡触及 UI 布局、配色、动效或窗口交互的改动，在具备图形渲染环境时必须额外运行实机像素验真（`-tags e2e` + `MYGO_AUTOMATION` 核查浅色 / 深色 / 纯黑三套主题截图），严禁仅凭代码数值验收。

---

## 4. 许可与卫生红线

- 本仓协议为 **AGPL-3.0**（见 `LICENSE`），新增源码文件如需版权头请保持与 AGPL-3.0 一致；引入第三方依赖须确认与 AGPL-3.0 兼容（如 `AsterUI` MIT、`mygo`、`stdlib`）。
- 严禁将机器绝对路径（如 `/Users/<name>/...`、`C:\Users\...`）、真实 Token/Key、`companion.json` 或测试生成的临时 Vault 提交进仓库。
- 单次提交对应一个逻辑变更，提交说明写清「改了什么 + 为什么」。
