# PaperForge 跨应用原生通信协议规范 v1（AsterLink Native IPC + 第三方 HTTP 桥接）

> **跨仓库契约权威文档**（机器可校验 Schema 见 [`protocol/companion-v1.schema.json`](../protocol/companion-v1.schema.json)，独立零依赖 MIT 线协议包见 [`github.com/LLLin000/AsterLink`](https://github.com/LLLin000/AsterLink) `v0.1.0`）。
>
> **双层协议设计哲学**：
> - **第一层 · 自研原生全双工二进制帧协议 `AsterLink v1`（`ALNK` over `0600` Unix Domain Socket）**：专为 **AsterLab ↔ PaperForge Desktop ↔ AsterNous** 等自有桌面应用打造——单条持久全双工连接、`< 0.3 ms` 往返、零 TCP 端口冲突、零防火墙弹窗、无需宿主反启 HTTP 回调端口、原生零 Base64 二进制图流（`FrameBinary`）、实时 `FrameCancel` 取消、同帧主题/缩放同步（`host.theme`）与断线秒级自动退磁。
> - **第二层 · 回环 HTTP/SSE 兼容桥接（`127.0.0.1:18741`，可选）**：复用完全一致的 `Backend` 处理器与消息 Schema，让 **VS Code、Obsidian、Office JS / Word 插件、Overleaf 浏览器扩展、Python 脚本**用 20 行代码即刻接入。
> - **第三层 · 零插件 OS 原生兜底**：全局热键 `Alt+Shift+P` + 前景窗口边缘吸附 + OS 原生拖拽 + 宿主感知智能剪贴板，任何软件零配置即用。

---

## 1. 服务发现与安全边界（Discovery & Auth）

### 1.1 统一握手文件 `~/.paperforge/companion.json`

PaperForge Desktop 启动后，以 `0600` 权限**原子写入**（临时文件 + `fsync` + `rename`）握手文件，同时通告原生 `AsterLink v1` 套接字与 HTTP 兼容桥接：

```json
{
  "protocol_version": "1.0",
  "app_version": "0.1.0",
  "pid": 12840,
  "started_at": "2026-12-27T02:00:00Z",
  "native_ipc": {
    "protocol": "asterlink/1",
    "transport": "unix",
    "address": "<home>/.paperforge/run/asterlink.sock"
  },
  "http_addr": "127.0.0.1:18741",
  "mcp_http_addr": "127.0.0.1:18739",
  "token": "pf_boot_9f8e7d6c5b4a...",
  "uri_scheme": "paperforge://",
  "capabilities": [
    "asterlink.v1",
    "float.summon",
    "float.anchor",
    "float.hide",
    "float.expand",
    "cite.suggest",
    "paper.card",
    "paper.figure_bytes",
    "events.native",
    "events.sse",
    "host.insert",
    "host.theme",
    "host.context",
    "insert.callback",
    "paper.uri"
  ]
}
```

### 1.2 安全防线（双传输共同执行）

1. **原生 `AsterLink v1`（Unix Domain Socket）**：
   - 套接字目录 `0700`、套接字文件 `0600`，由 OS 内核强制同用户隔离；支持 macOS、Linux 与 Windows 10 (1803+) / Windows 11（Go stdlib `net.Listen("unix", ...)`，零 CGo）；
   - 握手首帧 `FrameHello` 必须携带 `companion.json` 中的 256-bit 随机 `token`（服务端使用 `subtle.ConstantTimeCompare` 校验）；
   - 单帧载荷硬上限 `16 MiB`。
2. **第三方 HTTP/SSE 桥接（`127.0.0.1:18741`，占用时自动回退 `:0`）**：
   - 仅允许绑定回环地址，强检 `Authorization: Bearer <token>`；
   - 强制校验回环 `Host`（防 DNS 重绑定）并拒绝任意 `Origin`（防浏览器网页脚本跨站窃读文献库）；请求体硬上限 `2 MiB`。
3. **冷启动兜底（`paperforge://`）**：
   - 当 `companion.json` 不存在或套接字连接失败时，宿主唤起 `paperforge://summon?host=asterlab&tab=paper&cite_key=smith2025gel&page=4&focus=inactive&pin=1`，Desktop 以悬浮本形态冷启动并立刻发布新套接字与握手文件。

---

## 2. 第一层：自研原生协议 `AsterLink v1`（`ALNK`）线规

### 2.1 16 字节定长二进制帧头（大端序）

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|    'A'    |    'L'    |    'N'    |    'K'    |  Magic (4B)   |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
| Version=1 | FrameType |         Flags         |  Meta  (4B)   |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                         StreamID (uint32)                     |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                       PayloadLen (uint32)                     |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                       Payload Bytes ...                       |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
```

| `FrameType` | 名称 | 方向 | 语义 |
|---|---|---|---|
| `0x01` | `FrameHello` | Client → Server | 握手认证：`{app, app_version, pid, window_id, os_window_handle, token, preferred_format, capabilities}` |
| `0x02` | `FrameHelloAck` | Server → Client | 握手应答：`{ok, peer_id, server_app, server_version, server_pid, capabilities, initial_state}` |
| `0x03` | `FrameRequest` | **双向对称** | 多路复用异步 RPC（`StreamID > 0`），载荷 `{method, body}` |
| `0x04` | `FrameResponse` | **双向对称** | 匹配 `StreamID` 的应答，载荷 `{ok, body, error?, has_binary?, content_type?, binary_bytes?}` |
| `0x05` | `FrameEvent` | **双向对称** | 零等待实时事件流（`StreamID = 0`），载荷 `{topic, seq, body}` |
| `0x06` | `FrameBinary` | **双向对称** | 紧随 `has_binary=true` 应答发送的**零 Base64 原始字节流**（如 PNG/WebP 论文拆图或 PDF 瓦片），`Flags & 0x01` 标志 `FlagEndOfStream` |
| `0x07` | `FrameCancel` | **双向对称** | 立即取消指定 `StreamID` 的在途 RPC（直接映射至处理函数的 `ctx.Done()`，如用户快速连打 `@cite` 立即取消陈旧检索） |
| `0x08`/`0x09` | `FramePing`/`FramePong` | 双向 | 轻量心跳与对端崩溃秒级感知 |

### 2.2 全双工方法与事件目录（一条连接全搞定）

#### A. 宿主 → PaperForge Desktop（`FrameRequest`）
- `float.summon`：唤出 / 磁吸定位 / 静默翻页（`focus: "inactive"` 走 `ShowInactive()` 绝不抢光标）
- `float.hide`：一键隐藏至托盘（保热 `paperforge-embed`）
- `float.expand`：原地交接 `{cite_key, page, figure_id, highlight_id}` 给主窗口精读
- `cite.suggest`：毫秒级模糊 + 语义补全（支持 `FrameCancel` 随打字即刻打断旧请求）
- `paper.card`：拉取 6 维研究记忆、方法参数、拆图清单与 BibTeX
- `paper.figure_bytes`：返回图表元数据 + **紧随的 `FrameBinary` 原始 PNG/WebP 字节**（供 AsterLab `Ctrl+Hover` 预览卡或直接贴图，零 Base64 膨胀）
- `paper.uri.open`：解析并跳转任意 `paper://...` 证据链接

#### B. PaperForge Desktop → 宿主（**同一条 Socket 反向 `FrameRequest`，宿主零需反开 HTTP 端口**）
- `host.insert`：推送统一 `InsertPayload`（`citation | evidence_quote | figure_card | method_snippet | bibliography`），宿主直接在当前光标处落字/插图并返回 `{inserted: true}`
- `host.focus_return`：插入后平滑将键盘焦点交还宿主窗口

#### C. 双向实时事件（`FrameEvent`）
- **宿主 → PaperForge**：
  - `host.anchor`：窗口移动/缩放/最小化/恢复/关闭（走 UDS 微秒开销，断连时服务端自动视为 `closed` 释放磁吸）
  - `host.theme`：`{preset, dark, liquid_glass, text_scale}` — **AsterLab 切换「默认 / 暖纸 / 柔暖 / 冷灰 / 纯黑」或字号缩放时，悬浮本同帧同步切换**
  - `host.context`：`{window_id, project_hint, cite_key, file_path}` — 后台预热对应课题引文篮与悬停文献卡
- **PaperForge → 宿主**：
  - `paper.focused`、`basket.updated`、`fetch.progress`、`ocr.ready`、`float.state`

### 2.3 AsterLab Go 原生接入示例（5 行直连）

```go
sess, _, err := asterlink.Dial(ctx, hs.NativeIPC.Address, asterlink.Hello{
    App: "asterlab", WindowID: "asterlab-main-1",
    Token: hs.Token, PreferredFormat: "markdown",
})
// 1) 同连接接收 PaperForge 直插回调（无需自建 HTTP 服务器）
sess.HandleRequest("host.insert", onInsertPayload)
// 2) 同帧同步主题与窗口磁吸
_ = sess.SendEvent("host.theme", asterlink.ThemeSyncEvent{Preset: "darkroom", Dark: true})
// 3) 零 Base64 读取论文拆图原字节
res, _ := sess.CallWithBinary(ctx, "paper.figure_bytes", map[string]string{"cite_key": "smith2025gel", "figure_id": "figure_002"})
```

> **许可洁净说明**：`PaperForge-Desktop` 主应用采用 AGPL-3.0；原生线协议已独立发布为 [`github.com/LLLin000/AsterLink`](https://github.com/LLLin000/AsterLink)（MIT 许可、零第三方依赖，`v0.1.0`），供 AsterLab / AsterNous 及任意第三方桌面客户端直接 `go get` 引用，无传染性许可顾虑。

---

## 3. 第二层：第三方宿主 HTTP/SSE 兼容桥接（`127.0.0.1:18741`）

面向 VS Code、Obsidian、Office JS / Word 插件、Overleaf 浏览器扩展与脚本，暴露与 `AsterLink v1` 完全同源语义的 6 个极简端点（均需 `Authorization: Bearer <token>`）：

| 端点 | 方法 | 对应原生能力 |
|---|---|---|
| `/v1/health` | `GET` | 探活 + 返回 `float_state / pinned / active_tab / active_cite_key` |
| `/v1/float/summon` | `POST` | 等价 `float.summon`（支持附带回环 `callback.insert_url`） |
| `/v1/float/anchor` | `POST` | 等价 `host.anchor`（~80 ms 节流） |
| `/v1/float/hide` & `/v1/float/expand` | `POST` | 等价 `float.hide` & `float.expand` |
| `/v1/cite/suggest?q=&limit=8&mode=auto` | `GET` | 等价 `cite.suggest`（`< 20 ms` 无界面补全） |
| `/v1/papers/{cite_key}/card` | `GET` | 等价 `paper.card`（无头结构化证据卡） |
| `/v1/events` | `GET` (SSE) | 实时事件流（首帧 `event: snapshot`，后续 `paper.focused` / `basket.updated` / `fetch.progress` / `ocr.ready` / `float.state` + 25s keepalive） |

---

## 4. 四层优雅降级回插通道（PaperForge → 宿主）

| 优先级 | 通道 | 适用宿主 | 特点 |
|---|---|---|---|
| **Tier 0 · `AsterLink` 原生双向 RPC** | 同 Socket `host.insert`（支持附带 `FrameBinary`） | AsterLab / AsterNous / 自有套件 | `< 0.5 ms`、零剪贴板污染、零反开端口、支持溯源元数据与原图字节 |
| **Tier 1 · 回环 HTTP 回调** | `POST callback.insert_url`（强检 loopback 防 SSRF，2s 超时） | VS Code / Obsidian / Office JS 插件 | 零剪贴板污染，20 行插件即可接入 |
| **Tier 2 · 系统原生拖拽** | OS 原生 Drag-and-Drop（文件 URL + 多 MIME） | 任意桌面软件（PPT / Word / AsterLab） | 拖 Figure 缩略图直接贴高清原图 |
| **Tier 3 · 宿主感知智能剪贴板** | 按前台进程名自动选格式（`markdown` / `latex` / `plain` / `bibtex`）+ 右上角轻提示 | Word / WPS / Overleaf / Typora / 浏览器 | **零插件、零配置即用** |

---

## 5. 磁吸与手动脱离状态机 & 平台兼容矩阵

1. **防窗口打架规则**：仅当 `state == docked && docked_window_id == window_id` 时响应宿主移动/最小化/恢复；用户一旦手动拖离，立刻切为 `detached` 并忽略后续宿主 `anchor`；拖回宿主边缘 **`<= 16 px`** 才亮起细吸附线并重新 `docked`。
2. **屏幕防溢出**：`outside_or_inner` 优先贴宿主右外缘（`8 px` 留白）；窄屏不足悬浮本宽度时自动折返为贴宿主右内缘浮动（`12 px` 内缩）。
3. **跨平台定位**：Windows（DWM 扩展框边界）与 macOS（`Panel: true` + `NSWorkspace` / AX 窗口边界）与 Linux X11（EWMH）支持精确贴边；Linux Wayland 由合成器接管绝对坐标，悬浮本正常呼出置顶且绝不报错。

---

## 6. 统一 `paper://` URI 语法（人机同源验真）

| `paper://` URI | 含义 | 路由动作 |
|---|---|---|
| `paper://search?q=<query>&mode=hybrid&limit=5` | 混合语义检索 | 切至悬浮本「速查」页填入检索词 |
| `paper://doc/<cite_key>` | 文献主卡 | 切至「当前文献」页 |
| `paper://doc/<cite_key>/summary` | 6 维研究记忆 | 展示或返回 `summary_6d` |
| `paper://doc/<cite_key>/page/<N>` | 跳转至第 N 页 | 悬浮本静默翻页高亮或主窗口定位 |
| `paper://doc/<cite_key>/figures[/<id>]` | 拆出图表流 / 指定图灯箱 | 滚动至拆出图表或直接打开高清灯箱 |
| `paper://doc/<cite_key>/bibtex` | 标准 BibTeX | 返回或复制该篇 BibTeX |
