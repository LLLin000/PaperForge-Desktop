package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/library"
)

// CoreBridgeOptions configures the persistent stdio NDJSON connection to the
// Rust `paperforge-core` SDK backend binary.
type CoreBridgeOptions struct {
	BinaryPath string // optional; auto-discovered if empty
	VaultDir   string // library root directory passed via --vault
	Env        map[string]string
}

// DiscoverCoreBinary locates the compiled Rust `paperforge-core` binary via:
// PAPERFORGE_CORE_BIN -> exe sibling -> repo target/{release,debug} -> ~/.paperforge/bin -> PATH.
func DiscoverCoreBinary() string {
	if raw := strings.TrimSpace(os.Getenv("PAPERFORGE_CORE_BIN")); raw != "" {
		if info, err := os.Stat(raw); err == nil && !info.IsDir() {
			return raw
		}
	}
	exeName := "paperforge-core"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	var candidates []string
	if selfExe, err := os.Executable(); err == nil {
		dir := filepath.Dir(selfExe)
		candidates = append(candidates,
			filepath.Join(dir, exeName),
			filepath.Join(dir, "..", "target", "release", exeName),
			filepath.Join(dir, "..", "target", "debug", exeName),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "target", "release", exeName),
			filepath.Join(wd, "target", "debug", exeName),
			filepath.Join(wd, "bin", exeName),
		)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".paperforge", "bin", exeName))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return ""
}

// wireRequest is one NDJSON request line sent to `paperforge-core serve --stdio`.
type wireRequest struct {
	ID      string       `json:"id"`
	Method  string       `json:"method"` // "ping" | "capabilities" | "run" | "cancel"
	Request *ToolRequest `json:"request,omitempty"`
	JobID   string       `json:"job_id,omitempty"`
}

// wireResponse is one NDJSON line emitted by `paperforge-core serve --stdio`.
type wireResponse struct {
	Type         string                    `json:"type"` // "event" | "result"
	ID           string                    `json:"id"`
	OK           bool                      `json:"ok,omitempty"`
	Version      string                    `json:"version,omitempty"`
	Event        *Event                    `json:"event,omitempty"`
	Result       *RunResult                `json:"result,omitempty"`
	Capabilities map[string]ToolCapability `json:"capabilities,omitempty"`
	Error        string                    `json:"error,omitempty"`
}

type pendingCall struct {
	onEvent func(Event)
	doneCh  chan wireResponse
}

// CoreBridge maintains a resident, auto-reconnecting stdio NDJSON connection to
// Rust `paperforge-core serve --stdio --vault <dir>` so MyGo UI interactions
// complete in < 1 ms while speaking 100% standard PaperForge Protocol 0.1.0.
type CoreBridge struct {
	opts  CoreBridgeOptions
	bin   string
	reqID atomic.Uint64

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	waitDone chan struct{}
	pending  map[string]*pendingCall
	closed   bool
	version  string
}

// NewCoreBridge creates a lazy-starting bridge to `paperforge-core`.
func NewCoreBridge(opts CoreBridgeOptions) *CoreBridge {
	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = DiscoverCoreBinary()
	}
	return &CoreBridge{
		opts:    opts,
		bin:     bin,
		pending: make(map[string]*pendingCall),
	}
}

// BinaryPath returns the resolved path to `paperforge-core` (empty if absent).
func (b *CoreBridge) BinaryPath() string { return b.bin }

// Available reports whether a `paperforge-core` executable was found.
func (b *CoreBridge) Available() bool { return b.bin != "" }

// Start ensures the resident `paperforge-core serve --stdio` process is running.
func (b *CoreBridge) Start(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return errors.New("core bridge closed")
	}
	if b.cmd != nil && b.stdin != nil {
		return nil
	}
	return b.startLocked(ctx)
}

func (b *CoreBridge) startLocked(_ context.Context) error {
	if b.bin == "" {
		return errors.New("paperforge-core binary not found")
	}
	args := []string{"serve", "--stdio"}
	if v := strings.TrimSpace(b.opts.VaultDir); v != "" {
		args = append(args, "--vault", v)
	}
	cmd := exec.Command(b.bin, args...)
	configureProcess(cmd)
	if len(b.opts.Env) > 0 {
		env := os.Environ()
		for k, v := range b.opts.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("paperforge-core stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("paperforge-core stdout pipe: %w", err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start paperforge-core: %w", err)
	}
	waitDone := make(chan struct{})
	b.cmd = cmd
	b.stdin = stdin
	b.waitDone = waitDone
	go b.readLoop(cmd, stdout, waitDone)
	return nil
}

func (b *CoreBridge) readLoop(cmd *exec.Cmd, stdout io.Reader, waitDone chan struct{}) {
	defer close(waitDone)
	br := bufio.NewReaderSize(stdout, 128*1024)
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var resp wireResponse
			if uerr := json.Unmarshal([]byte(trimmed), &resp); uerr == nil && resp.ID != "" {
				b.mu.Lock()
				call := b.pending[resp.ID]
				if resp.Type != "event" {
					delete(b.pending, resp.ID)
				}
				b.mu.Unlock()
				if call != nil {
					if resp.Type == "event" && resp.Event != nil {
						if call.onEvent != nil {
							call.onEvent(*resp.Event)
						}
					} else {
						select {
						case call.doneCh <- resp:
						default:
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Wait()
	b.mu.Lock()
	if b.cmd == cmd {
		b.cmd = nil
		b.stdin = nil
		b.waitDone = nil
	}
	for id, call := range b.pending {
		select {
		case call.doneCh <- wireResponse{Type: "result", ID: id, Error: "paperforge-core connection closed"}:
		default:
		}
		delete(b.pending, id)
	}
	b.mu.Unlock()
}

// Close gracefully shuts down the resident `paperforge-core` process.
func (b *CoreBridge) Close() error {
	b.mu.Lock()
	b.closed = true
	stdin := b.stdin
	cmd := b.cmd
	waitDone := b.waitDone
	b.stdin = nil
	b.cmd = nil
	b.waitDone = nil
	b.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if waitDone != nil {
		select {
		case <-waitDone:
		case <-time.After(1500 * time.Millisecond):
			if cmd != nil && cmd.Process != nil {
				killProcessTree(cmd)
			}
			<-waitDone
		}
	}
	return nil
}

func (b *CoreBridge) send(ctx context.Context, req wireRequest, onEvent func(Event)) (wireResponse, error) {
	if req.ID == "" {
		req.ID = fmt.Sprintf("r-%d", b.reqID.Add(1))
	}
	call := &pendingCall{
		onEvent: onEvent,
		doneCh:  make(chan wireResponse, 1),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return wireResponse{}, errors.New("core bridge closed")
	}
	if b.cmd == nil || b.stdin == nil {
		if err := b.startLocked(ctx); err != nil {
			b.mu.Unlock()
			return wireResponse{}, err
		}
	}
	b.pending[req.ID] = call
	raw, err := json.Marshal(req)
	if err != nil {
		delete(b.pending, req.ID)
		b.mu.Unlock()
		return wireResponse{}, err
	}
	raw = append(raw, '\n')
	_, werr := b.stdin.Write(raw)
	if werr != nil {
		delete(b.pending, req.ID)
		b.mu.Unlock()
		return wireResponse{}, werr
	}
	b.mu.Unlock()

	select {
	case resp := <-call.doneCh:
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.pending, req.ID)
		if req.Request != nil && req.Request.JobID != "" && b.stdin != nil {
			cancelMsg, _ := json.Marshal(wireRequest{
				ID:     fmt.Sprintf("c-%d", b.reqID.Add(1)),
				Method: "cancel",
				JobID:  req.Request.JobID,
			})
			_, _ = b.stdin.Write(append(cancelMsg, '\n'))
		}
		b.mu.Unlock()
		return wireResponse{}, ctx.Err()
	}
}

// Ping verifies the resident Rust `paperforge-core` process is alive.
func (b *CoreBridge) Ping(ctx context.Context) (string, error) {
	resp, err := b.send(ctx, wireRequest{Method: "ping"}, nil)
	if err != nil {
		return "", err
	}
	if resp.Version != "" {
		b.mu.Lock()
		b.version = resp.Version
		b.mu.Unlock()
	}
	return resp.Version, nil
}

// Capabilities queries all capabilities advertised by Rust `paperforge-core`.
func (b *CoreBridge) Capabilities(ctx context.Context) (map[string]ToolCapability, error) {
	resp, err := b.send(ctx, wireRequest{Method: "capabilities"}, nil)
	if err != nil {
		return nil, err
	}
	if resp.Capabilities == nil {
		return map[string]ToolCapability{}, nil
	}
	return resp.Capabilities, nil
}

// Run executes a standard PaperForge Protocol 0.1.0 ToolRequest against `paperforge-core`.
func (b *CoreBridge) Run(ctx context.Context, req ToolRequest, onEvent func(Event)) RunResult {
	if req.ProtocolVersion == "" {
		req.ProtocolVersion = ProtocolVersion
	}
	if req.JobID == "" {
		req.JobID = generateJobID()
	}
	toolName := req.Operation
	if idx := strings.IndexByte(toolName, '.'); idx > 0 {
		toolName = toolName[:idx]
	}
	resp, err := b.send(ctx, wireRequest{Method: "run", Request: &req}, onEvent)
	if err != nil {
		code := ErrInternal
		status := StatusFailed
		if errors.Is(err, context.Canceled) {
			code = ErrCancelled
			status = StatusCancelled
		} else if errors.Is(err, context.DeadlineExceeded) {
			code = ErrTimeout
		} else if !b.Available() {
			code = ErrNotInstalled
		}
		return RunResult{
			ProtocolVersion: ProtocolVersion,
			Tool:            toolName,
			JobID:           req.JobID,
			Status:          status,
			Artifacts:       []Artifact{},
			Error:           &ErrorInfo{Code: code, Message: err.Error(), Stage: toolName},
		}
	}
	if resp.Result == nil {
		return RunResult{
			ProtocolVersion: ProtocolVersion,
			Tool:            toolName,
			JobID:           req.JobID,
			Status:          StatusFailed,
			Artifacts:       []Artifact{},
			Error:           &ErrorInfo{Code: ErrInternal, Message: "empty result from paperforge-core", Stage: toolName},
		}
	}
	return *resp.Result
}

// RegisterAllAdapters registers Rust `paperforge-core` ToolAdapters onto a Go sdk.Client
// for all native tools (`library`, `ingest`, `cite`, `zotero`), composing them alongside
// external `ocr`, `trans`, `fetch`, and `embed` adapters under one Protocol 0.1.0 Client.
func (b *CoreBridge) RegisterAllAdapters(client *Client) {
	if client == nil {
		return
	}
	specs := []struct {
		tool string
		ops  []string
	}{
		{
			tool: "library",
			ops: []string{
				"library.list", "library.get", "library.resolve", "library.upsert",
				"library.delete", "library.pin_cite_key", "library.add_attachment",
				"library.org_tree", "library.create_folder", "library.rename_folder",
				"library.delete_folder", "library.assign_papers", "library.find_duplicates",
				"library.ignore_duplicate", "library.merge", "library.bib_exports",
				"library.register_bib_export",
			},
		},
		{
			tool: "ingest",
			ops: []string{
				"ingest.pdf", "ingest.clipper_preview", "ingest.clipper_save",
				"ingest.batch", "ingest.enrich",
			},
		},
		{
			tool: "cite",
			ops: []string{
				"cite.styles", "cite.format", "cite.inline", "cite.export", "cite.register_csl",
			},
		},
		{
			tool: "zotero",
			ops: []string{
				"zotero.discover", "zotero.preview", "zotero.migrate",
			},
		},
	}
	for _, sp := range specs {
		client.RegisterAdapter(&coreToolAdapter{
			bridge: b,
			tool:   sp.tool,
			ops:    sp.ops,
		})
	}
}

type coreToolAdapter struct {
	bridge *CoreBridge
	tool   string
	ops    []string
}

func (a *coreToolAdapter) Name() string         { return a.tool }
func (a *coreToolAdapter) Operations() []string { return append([]string(nil), a.ops...) }

func (a *coreToolAdapter) Capability(ctx context.Context) ToolCapability {
	if !a.bridge.Available() {
		return ToolCapability{
			ProtocolVersion: ProtocolVersion,
			Tool:            a.tool,
			ToolVersion:     "unavailable",
			Operations:      a.Operations(),
			Available:       false,
			Details:         map[string]any{"reason": "paperforge-core binary not found"},
		}
	}
	caps, err := a.bridge.Capabilities(ctx)
	if err == nil {
		if c, ok := caps[a.tool]; ok {
			return c
		}
	}
	return ToolCapability{
		ProtocolVersion:  ProtocolVersion,
		Tool:             a.tool,
		ToolVersion:      "0.1.0",
		Operations:       a.Operations(),
		Available:        true,
		SupportsProgress: true,
		SupportsCancel:   true,
		Details:          map[string]any{"program": a.bridge.BinaryPath(), "transport": "stdio-ndjson"},
	}
}

func (a *coreToolAdapter) Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if req.JobID == "" && exec != nil {
		req.JobID = exec.JobID
	}
	return a.bridge.Run(ctx, req, func(ev Event) {
		if exec != nil && ev.Stage != "run" {
			exec.Emit(ev.Stage, ev.State, ev.Payload)
		}
	})
}

// --- Typed Go Convenience Wrappers Over Protocol 0.1.0 ---

func decodeMetadataField[T any](res RunResult, key string) (T, error) {
	var zero T
	if err := res.Err(); err != nil {
		return zero, err
	}
	rawVal, ok := res.Metadata[key]
	if !ok || rawVal == nil {
		return zero, nil
	}
	b, err := json.Marshal(rawVal)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return zero, err
	}
	return out, nil
}

// ListPapers queries papers from Rust `library.list`.
func (b *CoreBridge) ListPapers(ctx context.Context, opts library.ListOptions) ([]library.Paper, error) {
	req := NewRequest("library.list").
		WithInput("query", opts.Query).
		WithInput("folder_id", opts.FolderID).
		WithInput("smart_view", opts.SmartView).
		WithInput("has_pdf_only", opts.HasPDFOnly).
		WithInput("language", opts.Language).
		WithInput("min_year", opts.MinYear).
		WithInput("max_year", opts.MaxYear).
		WithInput("limit", opts.Limit).
		WithInput("offset", opts.Offset)
	res := b.Run(ctx, req, nil)
	return decodeMetadataField[[]library.Paper](res, "papers")
}

// GetPaper fetches a hydrated Paper via `library.get`.
func (b *CoreBridge) GetPaper(ctx context.Context, id string) (*library.Paper, error) {
	res := b.Run(ctx, NewRequest("library.get").WithInput("id", id), nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// ResolvePaper resolves an ID, CiteKey, alias, DOI, PMID, arXiv, or SHA-256 via `library.resolve`.
func (b *CoreBridge) ResolvePaper(ctx context.Context, keyOrAlias string) (*library.Paper, error) {
	res := b.Run(ctx, NewRequest("library.resolve").WithInput("key", keyOrAlias), nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// UpsertPaper inserts or updates a Paper via `library.upsert`.
func (b *CoreBridge) UpsertPaper(ctx context.Context, p library.Paper) (*library.Paper, error) {
	res := b.Run(ctx, NewRequest("library.upsert").WithInput("paper", p), nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// PinCiteKey updates/locks a paper's CiteKey via `library.pin_cite_key`.
func (b *CoreBridge) PinCiteKey(ctx context.Context, paperID, citeKey string, pinned bool) (*library.Paper, error) {
	req := NewRequest("library.pin_cite_key").
		WithInput("paper_id", paperID).
		WithInput("cite_key", citeKey).
		WithInput("pinned", pinned)
	res := b.Run(ctx, req, nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// OrgTree fetches folders, memberships, and smart-view counters via `library.org_tree`.
func (b *CoreBridge) OrgTree(ctx context.Context) (library.OrgTree, error) {
	res := b.Run(ctx, NewRequest("library.org_tree"), nil)
	return decodeMetadataField[library.OrgTree](res, "org_tree")
}

// CreateFolder creates a project folder via `library.create_folder`.
func (b *CoreBridge) CreateFolder(ctx context.Context, name, parentID, color string) (library.Folder, error) {
	req := NewRequest("library.create_folder").
		WithInput("name", name).
		WithInput("parent_id", parentID).
		WithInput("color", color)
	res := b.Run(ctx, req, nil)
	return decodeMetadataField[library.Folder](res, "folder")
}

// DeleteFolder deletes a project folder via `library.delete_folder`.
func (b *CoreBridge) DeleteFolder(ctx context.Context, folderID string) error {
	res := b.Run(ctx, NewRequest("library.delete_folder").WithInput("folder_id", folderID), nil)
	return res.Err()
}

// AssignPapers assigns/removes papers from a folder via `library.assign_papers`.
func (b *CoreBridge) AssignPapers(ctx context.Context, folderID string, addIDs, removeIDs []string) error {
	if len(addIDs) > 0 {
		req := NewRequest("library.assign_papers").
			WithInput("folder_id", folderID).
			WithInput("paper_ids", addIDs).
			WithOption("remove", false)
		if err := b.Run(ctx, req, nil).Err(); err != nil {
			return err
		}
	}
	if len(removeIDs) > 0 {
		req := NewRequest("library.assign_papers").
			WithInput("folder_id", folderID).
			WithInput("paper_ids", removeIDs).
			WithOption("remove", true)
		if err := b.Run(ctx, req, nil).Err(); err != nil {
			return err
		}
	}
	return nil
}

// FindDuplicates scans 4-level duplicate candidates via `library.find_duplicates`.
func (b *CoreBridge) FindDuplicates(ctx context.Context) ([]library.DedupCandidate, error) {
	res := b.Run(ctx, NewRequest("library.find_duplicates"), nil)
	return decodeMetadataField[[]library.DedupCandidate](res, "duplicates")
}

// IgnoreDuplicate suppresses a duplicate pair via `library.ignore_duplicate`.
func (b *CoreBridge) IgnoreDuplicate(ctx context.Context, idA, idB, reason string) error {
	req := NewRequest("library.ignore_duplicate").
		WithInput("paper_a", idA).
		WithInput("paper_b", idB).
		WithInput("reason", reason)
	return b.Run(ctx, req, nil).Err()
}

// MergePapers performs an ACID lossless merge via `library.merge`.
func (b *CoreBridge) MergePapers(ctx context.Context, primaryID, secondaryID string) (*library.Paper, error) {
	req := NewRequest("library.merge").
		WithInput("primary_id", primaryID).
		WithInput("secondary_id", secondaryID)
	res := b.Run(ctx, req, nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// ListBibExports lists auto-synced .bib targets via `library.bib_exports`.
func (b *CoreBridge) ListBibExports(ctx context.Context) ([]library.BibExportTarget, error) {
	res := b.Run(ctx, NewRequest("library.bib_exports"), nil)
	return decodeMetadataField[[]library.BibExportTarget](res, "exports")
}

// RegisterBibExport binds a folder (or whole library) to auto-sync a .bib file.
func (b *CoreBridge) RegisterBibExport(ctx context.Context, folderID, outputPath string) (library.BibExportTarget, error) {
	req := NewRequest("library.register_bib_export").
		WithInput("folder_id", folderID).
		WithInput("output_path", outputPath)
	res := b.Run(ctx, req, nil)
	return decodeMetadataField[library.BibExportTarget](res, "export")
}

// FormattedCitation bundles Plain/Markdown/HTML/RTF bibliography renderings from `cite.format`.
type FormattedCitation struct {
	StyleID  string `json:"style_id"`
	Plain    string `json:"plain"`
	Markdown string `json:"markdown"`
	HTML     string `json:"html"`
	RTF      string `json:"rtf"`
}

// FormatCitation formats one or more paper IDs via Rust `cite.format`.
func (b *CoreBridge) FormatCitation(ctx context.Context, paperIDs []string, styleID string) (FormattedCitation, error) {
	req := NewRequest("cite.format").
		WithInput("paper_ids", paperIDs).
		WithOption("style", styleID).
		WithOption("all_formats", true)
	res := b.Run(ctx, req, nil)
	if err := res.Err(); err != nil {
		return FormattedCitation{}, err
	}
	out := FormattedCitation{StyleID: styleID}
	if s, ok := res.Metadata["plain"].(string); ok {
		out.Plain = s
	}
	if s, ok := res.Metadata["markdown"].(string); ok {
		out.Markdown = s
	}
	if s, ok := res.Metadata["html"].(string); ok {
		out.HTML = s
	}
	if s, ok := res.Metadata["rtf"].(string); ok {
		out.RTF = s
	}
	return out, nil
}

// ExportCitations exports BibTeX/RIS/CSL-JSON/EndNote via Rust `cite.export`.
func (b *CoreBridge) ExportCitations(ctx context.Context, paperIDs []string, format string) (string, error) {
	req := NewRequest("cite.export").
		WithInput("paper_ids", paperIDs).
		WithOption("format", format)
	res := b.Run(ctx, req, nil)
	if err := res.Err(); err != nil {
		return "", err
	}
	if s, ok := res.Metadata["content"].(string); ok {
		return s, nil
	}
	return "", nil
}

// IngestPDF ingests a local PDF file via Rust `ingest.pdf`.
func (b *CoreBridge) IngestPDF(ctx context.Context, pdfPath, folderID string, mode library.ArchiveMode, skipRemote bool) (RunResult, error) {
	req := NewRequest("ingest.pdf").
		WithInput("path", pdfPath).
		WithOption("folder_id", folderID).
		WithOption("archive_mode", string(mode)).
		WithOption("skip_remote", skipRemote)
	res := b.Run(ctx, req, nil)
	return res, res.Err()
}

// IngestBatch ingests DOI/BibTeX/RIS/CSL-JSON/EndNote/reference-list text via Rust `ingest.batch`.
func (b *CoreBridge) IngestBatch(ctx context.Context, rawText, folderID string, skipRemote bool) (RunResult, error) {
	req := NewRequest("ingest.batch").
		WithInput("text", rawText).
		WithOption("folder_id", folderID).
		WithOption("skip_remote", skipRemote)
	res := b.Run(ctx, req, nil)
	return res, res.Err()
}

// PreviewClipper previews a Clipper web page via Rust `ingest.clipper_preview`.
func (b *CoreBridge) PreviewClipper(ctx context.Context, pageURL, rawHTML string) (RunResult, error) {
	req := NewRequest("ingest.clipper_preview").
		WithInput("url", pageURL).
		WithInput("html", rawHTML)
	res := b.Run(ctx, req, nil)
	return res, res.Err()
}

// SaveClipper saves a Clipper web page via Rust `ingest.clipper_save`.
func (b *CoreBridge) SaveClipper(ctx context.Context, pageURL, rawHTML, folderID string, tags []string, forceDup, skipRemote bool) (RunResult, error) {
	req := NewRequest("ingest.clipper_save").
		WithInput("url", pageURL).
		WithInput("html", rawHTML).
		WithOption("folder_id", folderID).
		WithOption("tags", tags).
		WithOption("force_duplicate", forceDup).
		WithOption("skip_remote", skipRemote)
	res := b.Run(ctx, req, nil)
	return res, res.Err()
}

// EnrichPaper backfills missing bibliographic fields via Rust `ingest.enrich`.
func (b *CoreBridge) EnrichPaper(ctx context.Context, paperID string) (*library.Paper, error) {
	res := b.Run(ctx, NewRequest("ingest.enrich").WithInput("paper_id", paperID), nil)
	return decodeMetadataField[*library.Paper](res, "paper")
}

// DiscoverZotero auto-detects Zotero data directories via Rust `zotero.discover`.
func (b *CoreBridge) DiscoverZotero(ctx context.Context) (RunResult, error) {
	res := b.Run(ctx, NewRequest("zotero.discover"), nil)
	return res, res.Err()
}

// PreviewZotero previews a Zotero data directory lock-free via Rust `zotero.preview`.
func (b *CoreBridge) PreviewZotero(ctx context.Context, dataDir string) (RunResult, error) {
	req := NewRequest("zotero.preview").WithInput("data_dir", dataDir)
	res := b.Run(ctx, req, nil)
	return res, res.Err()
}

// MigrateZotero migrates a Zotero library losslessly via Rust `zotero.migrate`.
func (b *CoreBridge) MigrateZotero(ctx context.Context, dataDir string, mode library.ArchiveMode, onEvent func(Event)) (RunResult, error) {
	req := NewRequest("zotero.migrate").
		WithInput("data_dir", dataDir).
		WithOption("archive_mode", string(mode)).
		WithOption("preserve_bbt_cite_keys", true)
	res := b.Run(ctx, req, onEvent)
	return res, res.Err()
}
