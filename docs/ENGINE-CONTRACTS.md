# Rust 引擎真实线协议与产物契约（逐行源码核实版）

> 本文档严格核实自 `PaperForge`（`paperforge-daemon v2.1.13`）、`PaperForge-embed v0.2.0`、`paperforge-fetch`、`PaperForge-ocr`（Bundle `v2.0.0`）、`PaperForge-trans`（Schema `v0.1.0`）与 `PaperForge-sdk`（Protocol `0.1.0`）的真实源码。`internal/engine` 中的全部 Go 客户端代码严格以此为唯一契约。

---

## 1. Channel 1：`paperforge-daemon`（`v2.1.13`，唯一写入口）

### 1.1 常驻启动参数与环境变量
```bash
PAPERFORGE_DAEMON_PUSH=1 \
paperforge-daemon --stdio --idle-timeout 0 --parent-pid <desktop_pid>
```
- `--idle-timeout 0`：禁止空闲自退；`--parent-pid` 保证 Desktop 进程异常退出时子进程自动清理全部在途任务。
- `PAPERFORGE_DAEMON_PUSH=1`：开启 stdout 主动推送事件（`state.changed`、`task.updated`、`notice.push`、`storage.updated`、`vault.delta`、`activity.settled`）。

### 1.2 精确 NDJSON 线协议（注意：非 JSON-RPC 2.0）
stdin 每行一个 JSON 请求（顺序处理），stdout 每行一个 JSON 帧（写锁串行化）：

1. **模式 A · 直接 RPC（`op` 模式，顶层平铺参数，无 `params` 嵌套）**：
   ```json
   {"id": "req-1", "op": "vault.papers", "vault": "<vault>", "offset": 0, "limit": 50, "query": "biofilm"}
   ```
2. **模式 B · CLI 复用（`argv` 模式，省略 `op`）**：
   ```json
   {"id": "req-2", "vault": "<vault>", "argv": ["memory-card", "read", "AB12CD34", "--json"]}
   ```
3. **响应信封与双重编码 `stdout` 关键防坑点**：
   ```json
   {
     "id": "req-1",
     "ok": true,
     "exit_code": 0,
     "stdout": "{\"ok\":true,\"command\":\"...\",\"version\":\"2.1.13\",\"data\":{...},\"error\":null}",
     "stderr": ""
   }
   ```
   - **必须先解析外层信封，再按 `exit_code == 0`（而非仅看 `ok`，因为 `argv` 模式响应会省略顶层 `ok`）判断成败**，随后对 `stdout` 字符串做二次 `json.Unmarshal`。
   - **区分响应帧与推送帧**：含 `"id"` 字段为请求响应；含 `"event"` 且无 `"id"` 为异步推送帧（`PushFrame` / `stream.chunk` / `stream.end`）。

### 1.3 Desktop 核心消费的 `op` 与 `argv` 子集
- **健康与管理**：`ping`、`shutdown`、`daemon.health`、`daemon.trim`、`kernel.state`、`kernel.capabilities`
- **文献库与 Organizer SSOT**：`vault.snapshot`、`vault.papers`、`org.tree`、`org.folder.create|rename|delete`、`org.assign`
- **任务与同步**：`job.submit`（`sync` / `ocr` / `embed` / `setup`）、`job.stream`、`job.list`、`job.cancel`、`activity.list`
- **伴生桥接**：`native.embed.status|search|relations`、`native.trans.status|paper_status|start|render`、`native.fetch.status|run|schools`、`native.reconstruct.status|render`、`native.zotero.discover|collections`、`native.ground.quote`
- **CLI 复用（`argv`）**：`search`、`retrieve`、`related`、`memory-card read|refine|history`、`annotations pdf-info|list|add|update|delete`、`view-pdf`、`paper-lookup`、`paper-status`、`config list|get|set`

### 1.4 真实 SQLite 路径与真源表（只读参考，严禁 Go 直写）
- 真实路径为 **`<engine_dir>/indexes/paperforge.db`**（Schema v7，WAL 模式，跨进程写锁 `paperforge.db.write.lock`）。
- 核心表：
  - `papers`（36 列，PK `zotero_key`，含 `citation_key`, `title`, `year`, `doi`, `pmid`, `journal`, `first_author`, `authors_json`, `abstract`, `impact_factor`, `journal_partition`, `has_pdf`, `ocr_status`, `pdf_path`, `paper_root`）+ `paper_fts`（FTS5）
  - `org_folders`、`org_memberships`（修改分组零向量重建）
  - `paper_memory_cards`（6 维记忆固定 slug：`overview`、`idea_logic`、`methods_params`、`research_craft`、`critique_limits`、`my_connection`）
  - `object_units` / `body_units` / `body_units_fts` / `paper_annotations`

### 1.5 Phase 2 规划在 `PaperForge` 主仓补充的最小 daemon 增量
1. `paperforge.json` 增加 `workspace_mode: "standalone" | "obsidian_vault"`，独立模式下 `sync` / `org.assign` 不写 `.base` 与冗余 `.md`。
2. 增加独立回环二进制 PDF 瓦片/文本端点（`127.0.0.1:0` + Bearer Token + LRU `FPDF_DOCUMENT` 句柄缓存 + `FPDF_RenderPageBitmapWithMatrix` + `FPDFText_*`），彻底替代 `view-pdf` 的 `300 DPI / 1600px / NDJSON base64` 限制。

---

## 2. Channel 2：`paperforge-embed`（`v0.2.0`，保热混合检索）

### 2.1 启动方式与关键事实澄清
```bash
paperforge-embed serve --stdio \
  --db "<engine_dir>/indexes/embed.db" \
  --provider model2vec
```
- **独立索引库**：`paperforge-embed` 只读/写 `<engine_dir>/indexes/embed.db`（`index_meta`、`units`、`units_fts`），**从不直接读取 `paperforge.db`**。
- **Model2Vec 事实**：`potion-multilingual-128M`（256 维）在 `paperforge-embed` 中是**纯 Rust 静态 Model2Vec**（`--provider model2vec`，加载 `model.pfm2v` / `model2vec.json` / `tokenizer.json + embeddings.fp16.npy` / `model.safetensors`），无需 ONNX Runtime。
- 模型目录查找顺序：`--model-dir` → `PAPERFORGE_FAST_EMBED_DIR` → `PAPERFORGE_MODELS_DIR` → `~/.paperforge/models`。

### 2.2 精确 NDJSON 协议（`src/serve.rs`）
支持且仅支持 **7 个 `op`**：`ping`、`doctor`、`models`、`index`、`search`、`relations`、`shutdown`（无 `health` 或 `status` op）。

- **检索请求**：
  ```json
  {
    "id": "s-1",
    "op": "search",
    "db": "<engine_dir>/indexes/embed.db",
    "query": "MRSA biofilm pH responsive hydrogel",
    "mode": "hybrid",
    "limit": 10,
    "max_per_doc": 2,
    "rerank": true
  }
  ```
- **相似文献请求**：
  ```json
  {"id": "r-1", "op": "relations", "db": "<engine_dir>/indexes/embed.db", "doc_id": "AB12CD34", "limit": 10}
  ```
- **统一响应信封（`RunResult`，直接 JSON，无二次编码）**：
  `{ "id", "protocol_version": "0.1.0", "tool": "embed", "tool_version": "0.2.0", "job_id", "status": "succeeded|partial|failed|cancelled", "artifacts", "metrics", "warnings", "error", "metadata": { "query", "mode", "hits": [SearchHit...] } }`
  其中 `SearchHit` 含：`doc_id`, `unit_id`, `kind` (`body|object`), `section_path`, `page`, `block_id`, `text`, `score`, `evidence_confidence`, `rrf_score`, `bm25_score`, `vec_score`, `channels`, `query_intent`, `metadata`。

---

## 3. Channel 3：`paperforge-fetch`（三端口本地架构）

| 端口（仅 `127.0.0.1`） | 协议 | Desktop 用途 |
|---|---|---|
| `127.0.0.1:18737` | TCP NDJSON Daemon | 低层命令控制（`ping`、`fetch`、`batch_fetch`、`subscribe`、`control_job`、`shutdown`） |
| `127.0.0.1:18738` | HTTP/1.1 + SSE | **Desktop 主接入面**：`GET /api/health`、`GET /api/snapshot`、`GET /api/sessions`、`GET /events`（SSE 实时抓取进度，首帧 `event: snapshot`，后续 `event: runtime`）、`POST /api/fetch`、`POST /api/search`、`POST /api/jobs/control`、`POST /api/export/citations` |
| `127.0.0.1:18739` | MCP Streamable HTTP | 供 AsterNous / 外部 AI Agent 调用 13 个检索与获取工具（`POST /mcp`、`GET /health`） |

安全注意：HTTP `:18738` 与 MCP `:18739` 内置 loopback `Host`/`Origin` 防护与凭据脱敏；Go 客户端调用时严禁打印 Cookie 或 `openalex_api_key`。

---

## 4. 只读磁盘产物契约：OCR `DocumentBundle` v2.0 & `PaperForge-trans` v0.1

### 4.1 OCR `DocumentBundle` v2.0（`<engine_dir>/ocr/<KEY>/`）
- `derived/blocks.structured.jsonl`（注意不是 `blocks.jsonl`）：每行含 `doc_id`, `block_id`, `page`, `text`, `bbox: {x0, y0, x1, y1, space: "page_normalized"}`, `role`, `zone`, `reading_order`, `heading_level`, `_object_owner_id`, `_object_consumed`。
- `derived/figure_inventory.json`：`matched_figures[]`（含 `figure_id`, `figure_number`, `page`, `legend_block_id`, `inner_text_block_ids`, `text`, `crop_bbox`, `image_path: "assets/figures/<figure_id>.png"`）——`figure_inner_text` 已在裁切时吸收进图片，**绝不在图下重复倾倒文字**。
- `derived/table_inventory.json`：`tables[]`（含 `table_id`, `page`, `caption_text`, `image_path: "assets/tables/<table_id>.png"`, `assistive_text`）。
- `derived/resolved_document.json` & `exports/fulltext.md` & `exports/render-map.json`：结构化精读视图的完整输入。

### 4.2 `PaperForge-trans` `translation.json` & `layout.json`（Schema `0.1.0`）
- **统一坐标系**：全部 `bbox` 均为 `[x0, y0, x1, y1]`（单位 PDF `pt`，左上角 `(0, 0)` 原点）；`layout.json` 的 `page_sizes[page] = [width_pt, height_pt]` 负责与 OCR `page_normalized` 互转。
- **双语双向锚定**：`translation.json::units[]` 中每条记录同时绑定：
  - 原文侧：`block_ids[]` + `source_text` + `context`（章节路径）+ `owner_id`；
  - 译文侧：`target_text` + `placed_lines[]`（每行含 `{page, bbox, text, font_size, style}`，其中 `text` 可能包含行内 `<sup>` / `<sub>` 标记，前端渲染时需安全解析为上下标）。
- 零网络本地复现译文 PDF：`paperforge-trans render <pdf> -b <bundle> --cache <cache.json> --stdout`（经 `paperforge-daemon` 的 `native.trans.render` 调度）。
