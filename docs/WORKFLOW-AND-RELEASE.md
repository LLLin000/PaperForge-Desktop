# PaperForge Desktop 工程工作流、验证门禁与发版指南

> 借鉴 `AsterLab/docs/WORKFLOW_AND_RELEASE.md` 与 `PaperForge/AGENTS.md` 建立的四级验证体系与 AGPL-3.0 发版规范。

---

## 1. 开发环境与依赖管理

- **Go 工具链**：需要 **Go 1.27+**（与 `github.com/LLLin000/AsterUI` 对齐，`GOTOOLCHAIN=auto` 可自动拉取对应版本）。
- **核心依赖**：
  - `github.com/egoist/mygo v1.0.0-beta.14`（与 `AsterUI` 锁齐，避免同屏组件 API 漂移）
  - `github.com/LLLin000/AsterUI`（MIT，引用精确 commit 或正式语义化 tag，禁止在主干提交相对路径本地 `replace`）
- **开发期本地联调 `AsterUI`**：如需并行修改 `AsterUI`，使用临时 `go.work`（勿提交入库）而非污染 `go.mod`。

---

## 2. 四级本地验收门禁（合并 / 推送前必须全绿）

### L0 · 静态 UI 规范门禁（活跃 UI 包必须 0 违规）
```bash
python3 scripts/ci/check_ui_hygiene.py
```
检查 `cmd/`、`internal/floatbook/`、`internal/studio/`、`internal/uikit/` 内零硬编码色值/字号/间距/圆角、零渐变、零 UI Emoji、零 `ui.SelectBase`、零 `components.ContextMenu`。

### L1 · Go 静态检查与竞态单测
```bash
go vet ./...
go test -race ./...
```
覆盖：
- `github.com/LLLin000/AsterLink@v0.1.0`（独立 MIT 仓库）：`ALNK` 16 字节二进制帧编解码、`0600` Unix Domain Socket 隔离、双向对称 RPC、`FrameBinary` 零 Base64 图流、`host.theme` 同步与 `FrameCancel` 即时取消；
- `internal/engine`：`paperforge-daemon` 双重编码 `stdout` + 推送帧解析、`paperforge-embed serve --stdio` NDJSON 往返、`paperforge-fetch` HTTP/SSE 解析、`DocumentBundle` v2.0 与 `translation.json` 读取及 `Manager` 融合检索；
- `internal/companion`：双传输伴生服务（主 `AsterLink v1` UDS + 第三方回环 HTTP/SSE）、反 DNS 重绑定 / 反 CORS 安全测试、磁吸/脱离状态机边界、四层 `InsertPayload` 降级与 `paper://` URI 解析；
- `internal/winprobe`：跨平台零 CGo 前景窗口探测与宿主插入格式推断；
- `internal/fuzzy`：多词/子序列/折叠规范化打分与排序稳定性；
- `internal/uikit` / `internal/floatbook` / `internal/studio`：`LayerStack` LIFO `Esc` 链、零 untracked Signal 读取、`Darkroom` 灯箱与端到端交互渲染测试。

### L2 · 双构建形态编译校验
```bash
# 开发态构建
go build ./cmd/paperforge-desktop

# 正式发布态构建（剥离 F12 底层检查器）
go build -tags=mygo_noinspector ./cmd/paperforge-desktop
```

### L3 · 实机窗口像素验真（涉及 UI 改动时必跑）
沿用 `AsterLab` 实机验收模式：
1. 以 `-tags e2e` 构建测试二进制，注入隔离临时工作区与随机回环自动化端口（`MYGO_AUTOMATION=tcp:127.0.0.1:<port>`、`PAPERFORGE_DESKTOP_HOME=<tmp>`）。
2. 在 **默认浅色 / 默认深色 / 纯黑暗室** 三套主题下，分别截取：
   - 悬浮文献笔记本 3 活页（`420×680`）+ 暗色背景上悬浮对比度验证；
   - 主窗口三栏悬浮岛（`1280×800` 及窄屏 `900×600`）+ `SidePeek` 展开态 + 暗室灯箱态。
3. 肉眼逐张核查：零截断、零溢出、零透底重影、零英文原始枚举与工程黑话。

---

## 3. 正式发版与 AGPL-3.0 合规清单

1. **版本策略**：默认遵循语义化补丁递增（`v0.1.0 -> v0.1.1`），同步更新 `mygo.json` 中的 `version`。
2. **正式产物要求**：
   - 必须携带 `-tags=mygo_noinspector` 剥离调试检查器；
   - 不将真实 API Key、Token 或本地 `companion.json` 打入发行包；
   - 伴生 Rust 二进制（`paperforge-daemon`、`paperforge-embed`、`paperforge-fetch`、`paperforge-ocr-rs`、`paperforge-trans`）以独立版本清单 + SHA-256 校验按需获取或随安装包明确标注来源版本与各自许可协议。
3. **AGPL-3.0 合规**：
   - 分发二进制时随附根目录 [LICENSE](../LICENSE) 全文与源码仓库链接；
   - 任何修改后的网络服务/本地 Companion API 分发形式均遵守 AGPL-3.0 第 13 条源码对应提供要求。
