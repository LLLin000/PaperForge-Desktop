package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/sdk"
	"github.com/LLLin000/PaperForge-Desktop/internal/studio"
)

type stubToolAdapter struct {
	name   string
	ops    []string
	runFn  func(ctx context.Context, req sdk.ToolRequest, exec *sdk.ExecutionContext) sdk.RunResult
	mu     sync.Mutex
	called []sdk.ToolRequest
}

func (s *stubToolAdapter) Name() string         { return s.name }
func (s *stubToolAdapter) Operations() []string { return append([]string(nil), s.ops...) }

func (s *stubToolAdapter) Capability(_ context.Context) sdk.ToolCapability {
	return sdk.ToolCapability{
		ProtocolVersion:  sdk.ProtocolVersion,
		Tool:             s.name,
		ToolVersion:      "0.1.0-test",
		Operations:       s.Operations(),
		Available:        true,
		SupportsProgress: true,
		SupportsCancel:   true,
	}
}

func (s *stubToolAdapter) Run(ctx context.Context, req sdk.ToolRequest, exec *sdk.ExecutionContext) sdk.RunResult {
	s.mu.Lock()
	s.called = append(s.called, req)
	s.mu.Unlock()
	if s.runFn != nil {
		return s.runFn(ctx, req, exec)
	}
	return exec.Finish(sdk.StatusSucceeded, nil, nil, nil, nil, map[string]any{
		"operation": req.Operation,
		"input":     req.Input,
		"options":   req.Options,
	})
}

func TestDesktopAppImplementsCompanionInterfaces(t *testing.T) {
	var app any = &desktopApp{}
	if _, ok := app.(companion.Backend); !ok {
		t.Fatal("*desktopApp must implement companion.Backend")
	}
	if _, ok := app.(companion.SDKHandler); !ok {
		t.Fatal("*desktopApp must implement companion.SDKHandler")
	}
	if _, ok := app.(companion.ThemeSyncHandler); !ok {
		t.Fatal("*desktopApp must implement companion.ThemeSyncHandler")
	}
	if _, ok := app.(companion.HostContextHandler); !ok {
		t.Fatal("*desktopApp must implement companion.HostContextHandler")
	}
	if _, ok := app.(companion.PeerPresenceHandler); !ok {
		t.Fatal("*desktopApp must implement companion.PeerPresenceHandler")
	}
}

func TestDesktopAppRegistersAllEightProtocolTools(t *testing.T) {
	core := sdk.NewCoreBridge(sdk.CoreBridgeOptions{
		BinaryPath: "",
		VaultDir:   t.TempDir(),
	})
	client := sdk.NewClient(sdk.ClientOptions{})
	core.RegisterAllAdapters(client)

	got := client.RegisteredTools()
	want := []string{"cite", "embed", "fetch", "ingest", "library", "ocr", "trans", "zotero"}
	if !slices.Equal(got, want) {
		t.Fatalf("registered tools = %v, want %v", got, want)
	}
}

func TestDesktopAppSDKCapabilitiesAndRunDelegation(t *testing.T) {
	libAdapter := &stubToolAdapter{
		name: "library",
		ops:  []string{"library.list", "library.upsert", "library.delete", "library.merge"},
	}
	ingestAdapter := &stubToolAdapter{
		name: "ingest",
		ops:  []string{"ingest.pdf", "ingest.clipper_save", "ingest.batch", "ingest.enrich"},
	}
	citeAdapter := &stubToolAdapter{
		name: "cite",
		ops:  []string{"cite.format", "cite.export"},
		runFn: func(_ context.Context, req sdk.ToolRequest, exec *sdk.ExecutionContext) sdk.RunResult {
			return exec.Finish(sdk.StatusSucceeded, nil, nil, nil, nil, map[string]any{
				"style_id": "gbt7714-2025",
				"plain":    "SMITH A. Tunable Hydrogels[J]. Nature Materials, 2025.",
			})
		},
	}
	zoteroAdapter := &stubToolAdapter{
		name: "zotero",
		ops:  []string{"zotero.discover", "zotero.preview", "zotero.migrate"},
	}

	client := sdk.NewClient(sdk.ClientOptions{
		EnabledTools: []string{"none"},
		Adapters:     []sdk.ToolAdapter{libAdapter, ingestAdapter, citeAdapter, zoteroAdapter},
	})

	refreshCh := make(chan struct{}, 16)
	var refreshCount atomic.Int32
	app := &desktopApp{
		sdkClient: client,
		onRefreshLibrary: func() {
			refreshCount.Add(1)
			refreshCh <- struct{}{}
		},
	}

	ctx := context.Background()

	// 1. SDKCapabilities delegates to sdk.Client.
	caps, err := app.SDKCapabilities(ctx)
	if err != nil {
		t.Fatalf("SDKCapabilities error: %v", err)
	}
	for _, tool := range []string{"library", "ingest", "cite", "zotero"} {
		cap, ok := caps[tool]
		if !ok || !cap.Available {
			t.Fatalf("expected tool %q available in capabilities, got %+v", tool, cap)
		}
		if cap.ProtocolVersion != sdk.ProtocolVersion {
			t.Fatalf("tool %q protocol_version=%q, want %q", tool, cap.ProtocolVersion, sdk.ProtocolVersion)
		}
	}

	// 2. Read-only operations succeed and do NOT trigger library refresh.
	citeRes := app.SDKRun(ctx, sdk.NewRequest("cite.format").WithInput("paper_ids", []string{"PF0001"}))
	if !citeRes.IsOK() {
		t.Fatalf("cite.format failed: %+v", citeRes)
	}
	if gotPlain, _ := citeRes.Metadata["plain"].(string); !strings.Contains(gotPlain, "SMITH A.") {
		t.Fatalf("unexpected cite.format plain output: %q", gotPlain)
	}
	listRes := app.SDKRun(ctx, sdk.NewRequest("library.list"))
	if !listRes.IsOK() {
		t.Fatalf("library.list failed: %+v", listRes)
	}
	time.Sleep(40 * time.Millisecond)
	if got := refreshCount.Load(); got != 0 {
		t.Fatalf("read-only ops must not trigger refresh; got %d", got)
	}

	// 3. Failed mutating operation must NOT trigger library refresh.
	failIngest := &stubToolAdapter{
		name: "ingest",
		ops:  []string{"ingest.pdf", "ingest.clipper_save", "ingest.batch", "ingest.enrich"},
		runFn: func(_ context.Context, _ sdk.ToolRequest, exec *sdk.ExecutionContext) sdk.RunResult {
			return exec.Finish(sdk.StatusFailed, nil, nil, nil, &sdk.ErrorInfo{
				Code:    sdk.ErrInvalidInput,
				Message: "bad pdf",
			}, nil)
		},
	}
	client.RegisterAdapter(failIngest)
	failRes := app.SDKRun(ctx, sdk.NewRequest("ingest.pdf").WithInput("path", "/missing.pdf"))
	if failRes.IsOK() {
		t.Fatalf("expected failed ingest.pdf result, got %+v", failRes)
	}
	time.Sleep(40 * time.Millisecond)
	if got := refreshCount.Load(); got != 0 {
		t.Fatalf("failed mutating op must not trigger refresh; got %d", got)
	}

	// Restore succeeding ingest adapter and verify all 8 required mutating ops trigger refresh.
	client.RegisterAdapter(ingestAdapter)
	mutatingOps := []string{
		"library.upsert",
		"library.delete",
		"library.merge",
		"ingest.pdf",
		"ingest.clipper_save",
		"ingest.batch",
		"ingest.enrich",
		"zotero.migrate",
	}
	for _, op := range mutatingOps {
		res := app.SDKRun(ctx, sdk.NewRequest(op))
		if !res.IsOK() {
			t.Fatalf("%s failed: %+v", op, res)
		}
		select {
		case <-refreshCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("expected library refresh trigger for mutating op %q", op)
		}
	}
	if got := int(refreshCount.Load()); got != len(mutatingOps) {
		t.Fatalf("refresh count = %d, want %d", got, len(mutatingOps))
	}

	// 4. Nil sdkClient degrades cleanly with ErrNotInstalled.
	uninit := &desktopApp{}
	uninitRes := uninit.SDKRun(ctx, sdk.NewRequest("library.list"))
	if uninitRes.IsOK() || uninitRes.Error == nil || uninitRes.Error.Code != sdk.ErrNotInstalled {
		t.Fatalf("expected ErrNotInstalled for nil sdkClient, got %+v", uninitRes)
	}
}

func TestDesktopAppCompanionHTTPSDKBridgeRoundTrip(t *testing.T) {
	ingestAdapter := &stubToolAdapter{
		name: "ingest",
		ops:  []string{"ingest.clipper_preview", "ingest.clipper_save"},
	}
	citeAdapter := &stubToolAdapter{
		name: "cite",
		ops:  []string{"cite.format"},
		runFn: func(_ context.Context, _ sdk.ToolRequest, exec *sdk.ExecutionContext) sdk.RunResult {
			return exec.Finish(sdk.StatusSucceeded, nil, nil, nil, nil, map[string]any{
				"plain": "[1] 张明. 仿生水凝胶[J]. 科学通报, 2025.",
			})
		},
	}
	client := sdk.NewClient(sdk.ClientOptions{
		EnabledTools: []string{"none"},
		Adapters:     []sdk.ToolAdapter{ingestAdapter, citeAdapter},
	})

	refreshCh := make(chan struct{}, 4)
	app := &desktopApp{
		sdkClient: client,
		onRefreshLibrary: func() {
			refreshCh <- struct{}{}
		},
	}

	srv, err := companion.StartServer(companion.ServerOptions{
		ListenAddr: "127.0.0.1:0",
		AppVersion: appVersion,
		Backend:    app,
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close(context.Background())

	base := "http://" + srv.Addr()
	httpClient := &http.Client{Timeout: 3 * time.Second}

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal %s: %v", path, err)
			}
			body = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, body)
		if err != nil {
			t.Fatalf("new request %s: %v", path, err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("do %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return resp.StatusCode, raw
	}

	// GET /v1/sdk/capabilities
	status, raw := doJSON(http.MethodGet, "/v1/sdk/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/sdk/capabilities: status=%d body=%s", status, raw)
	}
	var caps map[string]sdk.ToolCapability
	if err := json.Unmarshal(raw, &caps); err != nil {
		t.Fatalf("unmarshal capabilities: %v", err)
	}
	if !caps["ingest"].Available || !caps["cite"].Available {
		t.Fatalf("expected ingest & cite available, got %+v", caps)
	}

	// POST /v1/clipper/save -> delegates to ingest.clipper_save and triggers refresh
	status, raw = doJSON(http.MethodPost, "/v1/clipper/save", companion.ClipperRequest{
		URL:   "https://arxiv.org/abs/2501.00001",
		Title: "Viscoelastic Biomaterials",
	})
	if status != http.StatusOK {
		t.Fatalf("POST /v1/clipper/save: status=%d body=%s", status, raw)
	}
	select {
	case <-refreshCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected /v1/clipper/save to trigger native library refresh")
	}

	// POST /v1/cite/format -> delegates to cite.format
	status, raw = doJSON(http.MethodPost, "/v1/cite/format", companion.CiteFormatHTTPRequest{
		PaperIDs: []string{"PF0003"},
		Style:    "gbt7714-2025",
	})
	if status != http.StatusOK {
		t.Fatalf("POST /v1/cite/format: status=%d body=%s", status, raw)
	}
	var citeRes sdk.RunResult
	if err := json.Unmarshal(raw, &citeRes); err != nil {
		t.Fatalf("unmarshal cite result: %v", err)
	}
	if !citeRes.IsOK() || !strings.Contains(citeRes.Metadata["plain"].(string), "张明") {
		t.Fatalf("unexpected /v1/cite/format response: %+v", citeRes)
	}
}

func TestStudioActionsAllWired(t *testing.T) {
	app := &desktopApp{}
	actions := app.studioActions()

	checks := []struct {
		name string
		ok   bool
	}{
		{"OnSearch", actions.OnSearch != nil},
		{"OnSelectPaper", actions.OnSelectPaper != nil},
		{"OnOpenReader", actions.OnOpenReader != nil},
		{"OnSummonFloatBook", actions.OnSummonFloatBook != nil},
		{"OnSyncZotero", actions.OnSyncZotero != nil},
		{"OnImportPDF", actions.OnImportPDF != nil},
		{"OnImportBatch", actions.OnImportBatch != nil},
		{"OnPreviewZotero", actions.OnPreviewZotero != nil},
		{"OnMigrateZotero", actions.OnMigrateZotero != nil},
		{"OnCreateFolder", actions.OnCreateFolder != nil},
		{"OnDeleteFolder", actions.OnDeleteFolder != nil},
		{"OnAssignFolder", actions.OnAssignFolder != nil},
		{"OnMergeDuplicate", actions.OnMergeDuplicate != nil},
		{"OnIgnoreDuplicate", actions.OnIgnoreDuplicate != nil},
		{"OnPinCiteKey", actions.OnPinCiteKey != nil},
		{"OnEnrichPaper", actions.OnEnrichPaper != nil},
		{"OnFormatCitation", actions.OnFormatCitation != nil},
		{"OnCopyText", actions.OnCopyText != nil},
		{"OnExportBibTeX", actions.OnExportBibTeX != nil},
		{"OnRegisterBibExport", actions.OnRegisterBibExport != nil},
		{"OnEvidenceSearch", actions.OnEvidenceSearch != nil},
		{"OnRunOCR", actions.OnRunOCR != nil},
		{"OnInsertCite", actions.OnInsertCite != nil},
		{"OnApplyPreset", actions.OnApplyPreset != nil},
		{"OnToggleDark", actions.OnToggleDark != nil},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("studio.Actions.%s is nil; every Studio v3 action must be wired", c.name)
		}
	}
}

func TestZoteroMetadataDecoders(t *testing.T) {
	discRes := sdk.RunResult{
		Status: sdk.StatusSucceeded,
		Metadata: map[string]any{
			"candidates": []any{
				map[string]any{"data_dir": "/data/zotero"},
			},
		},
	}
	if dir := extractDiscoveredZoteroDir(discRes); dir != "/data/zotero" {
		t.Fatalf("extractDiscoveredZoteroDir = %q, want /data/zotero", dir)
	}

	prevRes := sdk.RunResult{
		Status: sdk.StatusSucceeded,
		Metadata: map[string]any{
			"preview": map[string]any{
				"data_dir":          "/data/zotero",
				"total_items":       420,
				"total_collections": 18,
				"total_attachments": 310,
				"has_bbt":           true,
				"estimated_seconds": 3.4,
			},
		},
	}
	prev := decodeZoteroPreview(prevRes, "")
	if prev.DataDir != "/data/zotero" || prev.TotalItems != 420 || prev.TotalCollections != 18 ||
		prev.TotalAttachments != 310 || !prev.HasBBT || prev.EstimatedSeconds != 3.4 {
		t.Fatalf("unexpected decoded ZoteroPreviewInfo: %+v", prev)
	}

	migRes := sdk.RunResult{
		Status: sdk.StatusSucceeded,
		Metrics: map[string]any{
			"duration_ms": float64(1850),
		},
		Metadata: map[string]any{
			"report": map[string]any{
				"imported":           415,
				"skipped_existing":   5,
				"folders_created":    18,
				"attachments_linked": 310,
				"cite_keys_pinned":   402,
				"warnings":           []string{"1 linked attachment offline"},
			},
		},
	}
	rep := decodeZoteroReport(migRes)
	if rep.Imported != 415 || rep.SkippedExisting != 5 || rep.FoldersCreated != 18 ||
		rep.AttachmentsLinked != 310 || rep.CiteKeysPinned != 402 || rep.DurationMs != 1850 ||
		len(rep.Warnings) != 1 {
		t.Fatalf("unexpected decoded ZoteroMigrateSummary: %+v", rep)
	}
}

func TestGetPaperCardAndBasketOfflineFallback(t *testing.T) {
	ws := engine.ResolveWorkspacePaths(t.TempDir(), engine.WorkspaceStandalone)
	mgr := engine.NewManager(engine.ManagerOptions{
		Workspace: ws,
		Binaries:  &engine.BinaryInventory{},
	})
	mgr.SeedPapers([]engine.PaperSummary{
		{
			ZoteroKey:   "PF1001",
			CitationKey: "smith2025gel",
			Title:       "Viscoelastic Hydrogels for Osteogenesis",
			FirstAuthor: "Alice Smith",
			Authors:     []string{"Alice Smith", "Wei Chen"},
			Year:        2025,
			Journal:     "Nature Materials",
			DOI:         "10.1038/s41563-025-02104-x",
		},
	})

	app := &desktopApp{
		ws:  ws,
		mgr: mgr,
	}

	ctx := context.Background()
	card, err := app.GetPaperCard(ctx, "smith2025gel")
	if err != nil || card == nil || card.Title != "Viscoelastic Hydrogels for Osteogenesis" {
		t.Fatalf("GetPaperCard hit failed: card=%+v err=%v", card, err)
	}
	miss, err := app.GetPaperCard(ctx, "nonexistent")
	if err != nil || miss != nil {
		t.Fatalf("GetPaperCard miss: got card=%+v err=%v, want nil, nil", miss, err)
	}

	bib := app.formatBasketOutput(ctx, []engine.PaperCard{*card}, "bibtex")
	if !strings.Contains(bib, "@article{smith2025gel,") {
		t.Fatalf("offline bibtex fallback unexpected: %s", bib)
	}
	ris := app.formatBasketOutput(ctx, []engine.PaperCard{*card}, "ris")
	if !strings.Contains(ris, "TY  - JOUR") {
		t.Fatalf("offline ris fallback unexpected: %s", ris)
	}
	nat := app.formatBasketOutput(ctx, []engine.PaperCard{*card}, "nature")
	if !strings.Contains(nat, "Viscoelastic Hydrogels for Osteogenesis") {
		t.Fatalf("offline nature fallback unexpected: %s", nat)
	}
}

func TestLoadDocumentBundleForPaper(t *testing.T) {
	root := t.TempDir()
	ws := engine.ResolveWorkspacePaths(root, engine.WorkspaceStandalone)
	bundleDir := filepath.Join(ws.OCRDir, "PF0001")
	derivedDir := filepath.Join(bundleDir, "derived")
	if err := os.MkdirAll(derivedDir, 0o755); err != nil {
		t.Fatalf("mkdir derived: %v", err)
	}

	imgPath := filepath.Join(bundleDir, "fig1.png")
	if err := os.WriteFile(imgPath, []byte("png"), 0o600); err != nil {
		t.Fatalf("write fig1.png: %v", err)
	}

	blocksJSONL := strings.Join([]string{
		`{"doc_id":"PF0001","block_id":"b1","page":1,"text":"Introduction","role":"heading","heading_level":1}`,
		`{"doc_id":"PF0001","block_id":"b2","page":1,"text":"Hydrogel viscoelasticity controls stem cell fate.","role":"body"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(derivedDir, "blocks.structured.jsonl"), []byte(blocksJSONL), 0o600); err != nil {
		t.Fatalf("write blocks.structured.jsonl: %v", err)
	}

	figInv := `{"matched_figures":[{"figure_id":"fig_1","figure_number":1,"page":2,"text":"Stress relaxation curves","image_path":"fig1.png"}]}`
	if err := os.WriteFile(filepath.Join(derivedDir, "figure_inventory.json"), []byte(figInv), 0o600); err != nil {
		t.Fatalf("write figure_inventory.json: %v", err)
	}

	transJSON := `{"schema_version":"0.1.0","doc_id":"PF0001","source_lang":"en","target_lang":"zh","units":[{"unit_id":"u1","source_text":"Hydrogel viscoelasticity controls stem cell fate.","target_text":"水凝胶黏弹性调控干细胞命运。","context":"Introduction"}]}`
	if err := os.WriteFile(filepath.Join(bundleDir, "translation.json"), []byte(transJSON), 0o600); err != nil {
		t.Fatalf("write translation.json: %v", err)
	}

	app := &desktopApp{ws: ws}
	bundle, art := app.loadDocumentBundleForPaper(library.Paper{ID: "PF0001", CiteKey: "smith2025gel"})
	if bundle == nil {
		t.Fatal("expected non-nil DocumentBundle")
	}
	if len(bundle.Sections) != 1 || bundle.Sections[0].Heading != "Introduction" || len(bundle.Sections[0].Paragraphs) != 1 {
		t.Fatalf("unexpected sections: %+v", bundle.Sections)
	}
	if !bundle.HasTranslation || len(bundle.Translation) != 1 {
		t.Fatalf("expected bilingual translation units, got %+v", bundle.Translation)
	}
	if len(bundle.Figures) != 1 || len(art.Figures) != 1 || bundle.Figures[0].Label != "Figure 1" {
		t.Fatalf("expected 1 figure, got %+v", bundle.Figures)
	}
}

func TestDesktopAppCoreBridgeNDJSONIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script mock skipped on Windows")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}

	tmpDir := t.TempDir()
	fakeCore := filepath.Join(tmpDir, "paperforge-core")
	script := `#!/usr/bin/env python3
import json, sys

paper = {
    "id": "PF9001",
    "cite_key": "zhang2025gel",
    "title": "仿生黏弹性水凝胶支架",
    "creators": [{"role": "author", "family": "张", "given": "明"}],
    "first_author": "张明",
    "year": 2025,
    "journal": "科学通报",
    "cstr": "32001.14.TB.2025.00412",
    "has_pdf": True,
    "pdf_path": "/vault/papers/2025/Zhang_2025.pdf",
    "ocr_status": "done",
}

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    req = json.loads(line)
    rid = req.get("id", "")
    method = req.get("method", "")
    if method == "ping":
        out = {"type": "result", "id": rid, "ok": True, "version": "0.1.0-mock"}
    elif method == "capabilities":
        out = {
            "type": "result",
            "id": rid,
            "ok": True,
            "capabilities": {
                "library": {"protocol_version": "0.1.0", "tool": "library", "tool_version": "0.1.0", "operations": ["library.list", "library.resolve", "library.org_tree", "library.find_duplicates", "library.bib_exports"], "available": True},
                "cite": {"protocol_version": "0.1.0", "tool": "cite", "tool_version": "0.1.0", "operations": ["cite.format", "cite.export"], "available": True},
            },
        }
    elif method == "run":
        tr = req.get("request", {})
        op = tr.get("operation", "")
        tool = op.split(".")[0] if "." in op else op
        meta = {}
        if op == "library.list":
            meta = {"papers": [paper]}
        elif op in ("library.resolve", "library.get"):
            meta = {"paper": paper}
        elif op == "library.org_tree":
            meta = {"org_tree": {"folders": [], "memberships": {}, "counts": {"total": 1}}}
        elif op == "library.find_duplicates":
            meta = {"duplicates": []}
        elif op == "library.bib_exports":
            meta = {"targets": []}
        elif op == "cite.format":
            meta = {
                "style_id": tr.get("options", {}).get("style", "gbt7714-2025"),
                "plain": "[1] 张明. 仿生黏弹性水凝胶支架[J]. 科学通报, 2025.",
                "markdown": "[1] 张明. 仿生黏弹性水凝胶支架[J]. *科学通报*, 2025.",
                "html": "<p>[1] 张明. 仿生黏弹性水凝胶支架[J]. 科学通报, 2025.</p>",
                "rtf": "{\\rtf1\\ansi [1]}",
            }
        elif op == "cite.export":
            meta = {"content": "@article{zhang2025gel,\n  title = {仿生黏弹性水凝胶支架}\n}"}
        out = {
            "type": "result",
            "id": rid,
            "ok": True,
            "result": {
                "protocol_version": "0.1.0",
                "tool": tool,
                "tool_version": "0.1.0",
                "job_id": tr.get("job_id", "j1"),
                "status": "succeeded",
                "artifacts": [],
                "metadata": meta,
            },
        }
    else:
        out = {"type": "result", "id": rid, "ok": False, "error": "unknown method"}
    sys.stdout.write(json.dumps(out) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(fakeCore, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake paperforge-core: %v", err)
	}

	ws := engine.ResolveWorkspacePaths(tmpDir, engine.WorkspaceStandalone)
	core := sdk.NewCoreBridge(sdk.CoreBridgeOptions{
		BinaryPath: fakeCore,
		VaultDir:   ws.RootDir,
	})
	client := sdk.NewClient(sdk.ClientOptions{
		EnabledTools: []string{"none"},
	})
	core.RegisterAllAdapters(client)

	mgr := engine.NewManager(engine.ManagerOptions{
		Workspace: ws,
		Binaries:  &engine.BinaryInventory{},
	})
	app := &desktopApp{
		ws:        ws,
		core:      core,
		sdkClient: client,
		mgr:       mgr,
		citeCache: make(map[string]studio.CitationPreview),
	}
	defer app.shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. GetPaperCard misses empty mgr and falls back cleanly to core.ResolvePaper -> ToPaperCard().
	card, err := app.GetPaperCard(ctx, "zhang2025gel")
	if err != nil || card == nil {
		t.Fatalf("GetPaperCard core fallback failed: card=%+v err=%v", card, err)
	}
	if card.CiteKey != "zhang2025gel" || card.Title != "仿生黏弹性水凝胶支架" {
		t.Fatalf("unexpected fallback PaperCard: %+v", card)
	}

	// 2. formatBasketOutput delegates to Rust cite.format (GB/T 7714-2025) & cite.export (bibtex).
	gbt := app.formatBasketOutput(ctx, []engine.PaperCard{*card}, "gbt7714-2025")
	if !strings.Contains(gbt, "张明. 仿生黏弹性水凝胶支架[J]") {
		t.Fatalf("expected Rust GB/T 7714-2025 output, got: %q", gbt)
	}
	bib := app.formatBasketOutput(ctx, []engine.PaperCard{*card}, "bibtex")
	if !strings.Contains(bib, "@article{zhang2025gel,") {
		t.Fatalf("expected Rust BibTeX export, got: %q", bib)
	}

	// 3. handleStudioFormatCitation calls core.FormatCitation and populates citeCache.
	prev := app.handleStudioFormatCitation([]string{"PF9001"}, "gbt7714-2025")
	if !strings.Contains(prev.Plain, "科学通报") {
		t.Fatalf("unexpected studio CitationPreview: %+v", prev)
	}
	if _, cached := app.getCiteCache([]string{"PF9001"}, "gbt7714-2025"); !cached {
		t.Fatal("expected citation preview to be cached after FormatCitation")
	}

	// 4. refreshNativeLibrary seeds mgr.Papers so FloatBook searches native SQLite papers with zero daemon.
	app.refreshNativeLibrary()
	seeded := mgr.Papers()
	if len(seeded) != 1 || seeded[0].CitationKey != "zhang2025gel" {
		t.Fatalf("expected refreshNativeLibrary to seed mgr.Papers, got %+v", seeded)
	}
}
