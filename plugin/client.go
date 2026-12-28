package plugin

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
)

// ProtocolVersion is the PaperForge SDK wire version spoken with `paperforge-core`.
const ProtocolVersion = "0.1.0"

// CoreClientOptions configures the lazy persistent stdio NDJSON client talking
// to Rust `paperforge-core serve --stdio --vault <vaultDir>`.
type CoreClientOptions struct {
	BinaryPath string
	VaultDir   string
	Env        map[string]string
}

// ListPapersOptions filters `library.list` queries.
type ListPapersOptions struct {
	Query             string `json:"query,omitempty"`
	FolderID          string `json:"folder_id,omitempty"`
	FolderSource      string `json:"folder_source,omitempty"`
	IncludeSubfolders bool   `json:"include_subfolders,omitempty"`
	SmartView         string `json:"smart_view,omitempty"`
	HasPDFOnly        bool   `json:"has_pdf_only,omitempty"`
	UnreadOnly        bool   `json:"unread_only,omitempty"`
	StarredOnly       bool   `json:"starred_only,omitempty"`
	MissingPDFOnly    bool   `json:"missing_pdf_only,omitempty"`
	SortBy            string `json:"sort_by,omitempty"`
	Language          string `json:"language,omitempty"`
	Limit             int    `json:"limit,omitempty"`
	Offset            int    `json:"offset,omitempty"`
}

// ToolRequest is a PaperForge Protocol 0.1.0 operation envelope.
type ToolRequest struct {
	ProtocolVersion string         `json:"protocol_version"`
	Operation       string         `json:"operation"`
	Input           map[string]any `json:"input"`
	OutputDir       string         `json:"output_dir,omitempty"`
	Options         map[string]any `json:"options"`
	Metadata        map[string]any `json:"metadata"`
	JobID           string         `json:"job_id,omitempty"`
}

// ErrorInfo carries structured protocol errors from `paperforge-core`.
type ErrorInfo struct {
	Code        string         `json:"code"`
	Message     string         `json:"message"`
	Stage       string         `json:"stage,omitempty"`
	Retryable   bool           `json:"retryable,omitempty"`
	Remediation string         `json:"remediation,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

func (e *ErrorInfo) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Artifact mirrors a Protocol 0.1.0 artifact descriptor.
type Artifact struct {
	Role      string         `json:"role"`
	Path      string         `json:"path"`
	MediaType string         `json:"media_type"`
	Bytes     *uint64        `json:"bytes,omitempty"`
	SHA256    string         `json:"sha256,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// RunResult is the unified Protocol 0.1.0 result envelope.
type RunResult struct {
	ProtocolVersion string         `json:"protocol_version"`
	Tool            string         `json:"tool"`
	ToolVersion     string         `json:"tool_version"`
	JobID           string         `json:"job_id"`
	Status          string         `json:"status"`
	Artifacts       []Artifact     `json:"artifacts"`
	Metrics         map[string]any `json:"metrics,omitempty"`
	Warnings        []string       `json:"warnings,omitempty"`
	Error           *ErrorInfo     `json:"error"`
	Metadata        map[string]any `json:"metadata,omitempty"`
}

// IsOK reports whether the operation succeeded or partially succeeded.
func (r RunResult) IsOK() bool {
	return r.Status == "succeeded" || r.Status == "partial"
}

// Err returns nil if IsOK(), otherwise an error describing the failure.
func (r RunResult) Err() error {
	if r.IsOK() {
		return nil
	}
	if r.Error != nil {
		return r.Error
	}
	return fmt.Errorf("%s run %s", r.Tool, r.Status)
}

// Event is a streaming Protocol 0.1.0 progress event emitted on stdout NDJSON.
type Event struct {
	ProtocolVersion string         `json:"protocol_version"`
	Tool            string         `json:"tool"`
	JobID           string         `json:"job_id"`
	Seq             uint64         `json:"seq"`
	Timestamp       string         `json:"timestamp"`
	Stage           string         `json:"stage"`
	State           string         `json:"state"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// ToolCapability advertises an adapter's operations and availability.
type ToolCapability struct {
	ProtocolVersion  string         `json:"protocol_version"`
	Tool             string         `json:"tool"`
	ToolVersion      string         `json:"tool_version"`
	Operations       []string       `json:"operations"`
	Available        bool           `json:"available"`
	SupportsProgress bool           `json:"supports_progress"`
	SupportsCancel   bool           `json:"supports_cancel"`
	Details          map[string]any `json:"details,omitempty"`
}

type wireRequest struct {
	ID      string       `json:"id"`
	Method  string       `json:"method"` // "ping" | "capabilities" | "run" | "cancel"
	Request *ToolRequest `json:"request,omitempty"`
	JobID   string       `json:"job_id,omitempty"`
}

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
			filepath.Join(wd, "..", "target", "release", exeName),
			filepath.Join(wd, "..", "target", "debug", exeName),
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

// CoreClient maintains a lazy-spawning persistent stdio NDJSON session to
// `paperforge-core serve --stdio --vault <vaultDir>`. Constructing a CoreClient
// starts zero goroutines and spawns zero child processes until the first call.
type CoreClient struct {
	opts  CoreClientOptions
	bin   string
	reqID atomic.Uint64

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	waitDone chan struct{}
	pending  map[string]*pendingCall
	closed   bool
}

// NewCoreClient creates a lazy stdio NDJSON client for `paperforge-core`.
func NewCoreClient(opts CoreClientOptions) *CoreClient {
	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = DiscoverCoreBinary()
	}
	return &CoreClient{
		opts:    opts,
		bin:     bin,
		pending: make(map[string]*pendingCall),
	}
}

// BinaryPath returns the resolved `paperforge-core` path (empty when absent).
func (c *CoreClient) BinaryPath() string { return c.bin }

// Available reports whether a `paperforge-core` binary was located.
func (c *CoreClient) Available() bool { return c.bin != "" }

// Running reports whether a child `paperforge-core` process is currently spawned.
func (c *CoreClient) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cmd != nil && c.stdin != nil
}

func (c *CoreClient) startLocked() error {
	if c.bin == "" {
		return errors.New("paperforge-core binary not found")
	}
	args := []string{"serve", "--stdio"}
	if v := strings.TrimSpace(c.opts.VaultDir); v != "" {
		args = append(args, "--vault", v)
	}
	cmd := exec.Command(c.bin, args...)
	configureProcess(cmd)
	if len(c.opts.Env) > 0 {
		env := os.Environ()
		for k, v := range c.opts.Env {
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
	c.cmd = cmd
	c.stdin = stdin
	c.waitDone = waitDone
	go c.readLoop(cmd, stdout, waitDone)
	return nil
}

func (c *CoreClient) readLoop(cmd *exec.Cmd, stdout io.Reader, waitDone chan struct{}) {
	defer close(waitDone)
	br := bufio.NewReaderSize(stdout, 256*1024)
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var resp wireResponse
			if uerr := json.Unmarshal([]byte(trimmed), &resp); uerr == nil && resp.ID != "" {
				c.mu.Lock()
				call := c.pending[resp.ID]
				if resp.Type != "event" {
					delete(c.pending, resp.ID)
				}
				c.mu.Unlock()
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
	c.mu.Lock()
	if c.cmd == cmd {
		c.cmd = nil
		c.stdin = nil
		c.waitDone = nil
	}
	for id, call := range c.pending {
		select {
		case call.doneCh <- wireResponse{Type: "result", ID: id, Error: "paperforge-core connection closed"}:
		default:
		}
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

// Close gracefully terminates the child `paperforge-core` process if running.
func (c *CoreClient) Close() error {
	c.mu.Lock()
	c.closed = true
	stdin := c.stdin
	cmd := c.cmd
	waitDone := c.waitDone
	c.stdin = nil
	c.cmd = nil
	c.waitDone = nil
	c.mu.Unlock()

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

func (c *CoreClient) send(ctx context.Context, req wireRequest, onEvent func(Event)) (wireResponse, error) {
	if req.ID == "" {
		req.ID = fmt.Sprintf("pf-%d", c.reqID.Add(1))
	}
	call := &pendingCall{
		onEvent: onEvent,
		doneCh:  make(chan wireResponse, 1),
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return wireResponse{}, errors.New("core client closed")
	}
	if c.cmd == nil || c.stdin == nil {
		if err := c.startLocked(); err != nil {
			c.mu.Unlock()
			return wireResponse{}, err
		}
	}
	c.pending[req.ID] = call
	raw, err := json.Marshal(req)
	if err != nil {
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return wireResponse{}, err
	}
	raw = append(raw, '\n')
	if _, werr := c.stdin.Write(raw); werr != nil {
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return wireResponse{}, werr
	}
	c.mu.Unlock()

	select {
	case resp := <-call.doneCh:
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, req.ID)
		if req.Request != nil && req.Request.JobID != "" && c.stdin != nil {
			cancelMsg, _ := json.Marshal(wireRequest{
				ID:     fmt.Sprintf("cancel-%d", c.reqID.Add(1)),
				Method: "cancel",
				JobID:  req.Request.JobID,
			})
			_, _ = c.stdin.Write(append(cancelMsg, '\n'))
		}
		c.mu.Unlock()
		return wireResponse{}, ctx.Err()
	}
}

// Ping verifies liveness and returns the `paperforge-core` version.
func (c *CoreClient) Ping(ctx context.Context) (string, error) {
	resp, err := c.send(ctx, wireRequest{Method: "ping"}, nil)
	if err != nil {
		return "", err
	}
	return resp.Version, nil
}

// Capabilities returns the advertised Protocol 0.1.0 tool capabilities.
func (c *CoreClient) Capabilities(ctx context.Context) (map[string]ToolCapability, error) {
	resp, err := c.send(ctx, wireRequest{Method: "capabilities"}, nil)
	if err != nil {
		return nil, err
	}
	if resp.Capabilities == nil {
		return map[string]ToolCapability{}, nil
	}
	return resp.Capabilities, nil
}

// Run executes a single Protocol 0.1.0 ToolRequest against `paperforge-core`.
func (c *CoreClient) Run(ctx context.Context, op string, input, options map[string]any, onEvent func(Event)) (RunResult, error) {
	return c.RunWithOutputDir(ctx, op, input, options, "", onEvent)
}

// RunWithOutputDir executes a single Protocol 0.1.0 ToolRequest with an optional output_dir.
func (c *CoreClient) RunWithOutputDir(ctx context.Context, op string, input, options map[string]any, outputDir string, onEvent func(Event)) (RunResult, error) {
	if input == nil {
		input = map[string]any{}
	}
	if options == nil {
		options = map[string]any{}
	}
	jobID := fmt.Sprintf("job-%d", c.reqID.Add(1))
	req := ToolRequest{
		ProtocolVersion: ProtocolVersion,
		Operation:       op,
		Input:           input,
		OutputDir:       strings.TrimSpace(outputDir),
		Options:         options,
		Metadata:        map[string]any{},
		JobID:           jobID,
	}
	resp, err := c.send(ctx, wireRequest{Method: "run", Request: &req, JobID: jobID}, onEvent)
	if err != nil {
		return RunResult{}, err
	}
	if resp.Result == nil {
		return RunResult{}, errors.New("empty result from paperforge-core")
	}
	return *resp.Result, resp.Result.Err()
}

func decodeField[T any](res RunResult, key string) (T, error) {
	var zero T
	if res.Metadata == nil {
		return zero, nil
	}
	val, ok := res.Metadata[key]
	if !ok || val == nil {
		return zero, nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, err
	}
	return out, nil
}

// ListPapers queries papers via `library.list`.
func (c *CoreClient) ListPapers(ctx context.Context, opts ListPapersOptions) ([]Paper, error) {
	res, err := c.Run(ctx, "library.list", map[string]any{
		"query":              opts.Query,
		"folder_id":          opts.FolderID,
		"folder_source":      opts.FolderSource,
		"include_subfolders": opts.IncludeSubfolders,
		"smart_view":         opts.SmartView,
		"has_pdf_only":       opts.HasPDFOnly,
		"unread_only":        opts.UnreadOnly,
		"starred_only":       opts.StarredOnly,
		"missing_pdf_only":   opts.MissingPDFOnly,
		"sort_by":            opts.SortBy,
		"language":           opts.Language,
		"limit":              opts.Limit,
		"offset":             opts.Offset,
	}, nil, nil)
	if err != nil {
		return nil, err
	}
	papers, err := decodeField[[]Paper](res, "papers")
	if err != nil {
		return nil, err
	}
	for i := range papers {
		papers[i].Hydrate()
	}
	return papers, nil
}

// UpsertPaper creates or updates a bibliographic record via `library.upsert`.
func (c *CoreClient) UpsertPaper(ctx context.Context, paper Paper) (Paper, error) {
	res, err := c.Run(ctx, "library.upsert", map[string]any{"paper": paper}, nil, nil)
	if err != nil {
		return Paper{}, err
	}
	saved, err := decodeField[Paper](res, "paper")
	if err != nil {
		return Paper{}, err
	}
	saved.Hydrate()
	return saved, nil
}

// GetPaper fetches one hydrated paper via `library.get`.
func (c *CoreClient) GetPaper(ctx context.Context, id string) (*Paper, error) {
	res, err := c.Run(ctx, "library.get", map[string]any{"id": id}, nil, nil)
	if err != nil {
		return nil, err
	}
	p, err := decodeField[*Paper](res, "paper")
	if err != nil {
		return nil, err
	}
	if p != nil {
		p.Hydrate()
	}
	return p, nil
}

// OrgTree fetches local + Zotero folders and memberships via `library.org_tree`.
func (c *CoreClient) OrgTree(ctx context.Context) (OrgTree, error) {
	res, err := c.Run(ctx, "library.org_tree", nil, nil, nil)
	if err != nil {
		return OrgTree{}, err
	}
	tree, err := decodeField[OrgTree](res, "org_tree")
	if err != nil {
		return OrgTree{}, err
	}
	if tree.Memberships == nil {
		tree.Memberships = map[string][]string{}
	}
	return tree, nil
}

// CreateFolder creates a local collection folder via `library.create_folder`.
func (c *CoreClient) CreateFolder(ctx context.Context, name, parentID, color string) (Folder, error) {
	return c.CreateFolderWithMeta(ctx, name, parentID, color, "local", "")
}

// CreateFolderWithMeta creates a collection folder with explicit source ("local"|"zotero")
// and optional external Zotero collection key.
func (c *CoreClient) CreateFolderWithMeta(ctx context.Context, name, parentID, color, source, externalKey string) (Folder, error) {
	res, err := c.Run(ctx, "library.create_folder", map[string]any{
		"name":         name,
		"parent_id":    parentID,
		"color":        color,
		"source":       source,
		"external_key": externalKey,
	}, nil, nil)
	if err != nil {
		return Folder{}, err
	}
	return decodeField[Folder](res, "folder")
}

// AssignPapers adds papers to folderID via `library.assign_papers`.
func (c *CoreClient) AssignPapers(ctx context.Context, folderID string, paperIDs []string) error {
	_, err := c.Run(ctx, "library.assign_papers", map[string]any{
		"folder_id": folderID,
		"paper_ids": paperIDs,
	}, map[string]any{"remove": false}, nil)
	return err
}

// UnassignPapers removes papers from folderID without deleting them from the library.
func (c *CoreClient) UnassignPapers(ctx context.Context, folderID string, paperIDs []string) error {
	_, err := c.Run(ctx, "library.unassign_papers", map[string]any{
		"folder_id": folderID,
		"paper_ids": paperIDs,
	}, nil, nil)
	return err
}

// SetFlags updates unread/starred flags via `library.set_flags`.
func (c *CoreClient) SetFlags(ctx context.Context, paperID string, unread, starred *bool) error {
	in := map[string]any{"paper_id": paperID}
	if unread != nil {
		in["unread"] = *unread
	}
	if starred != nil {
		in["starred"] = *starred
	}
	_, err := c.Run(ctx, "library.set_flags", in, nil, nil)
	return err
}

// NoteGet loads a paper's pure-Markdown note via `library.note_get`.
func (c *CoreClient) NoteGet(ctx context.Context, paperID string) (PaperNote, error) {
	res, err := c.Run(ctx, "library.note_get", map[string]any{"paper_id": paperID}, nil, nil)
	if err != nil {
		return PaperNote{}, err
	}
	return decodeField[PaperNote](res, "note")
}

// NoteSave saves a paper's pure-Markdown note via `library.note_save`.
func (c *CoreClient) NoteSave(ctx context.Context, paperID, content string) (PaperNote, error) {
	res, err := c.Run(ctx, "library.note_save", map[string]any{
		"paper_id": paperID,
		"content":  content,
	}, nil, nil)
	if err != nil {
		return PaperNote{}, err
	}
	return decodeField[PaperNote](res, "note")
}

// AnnotationsList lists all annotations for a paper via `library.annotations_list`.
func (c *CoreClient) AnnotationsList(ctx context.Context, paperID string) ([]Annotation, error) {
	res, err := c.Run(ctx, "library.annotations_list", map[string]any{"paper_id": paperID}, nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeField[[]Annotation](res, "annotations")
}

// AnnotationUpsert creates or updates one annotation via `library.annotation_upsert`
// and appends a back-anchored blockquote to `<vault>/notes/<citekey>.md`.
func (c *CoreClient) AnnotationUpsert(ctx context.Context, annot Annotation) (Annotation, error) {
	return c.AnnotationUpsertWithSync(ctx, annot, true)
}

// AnnotationUpsertWithSync creates or updates one annotation via `library.annotation_upsert`
// with explicit control over whether Rust also appends to the Markdown note.
func (c *CoreClient) AnnotationUpsertWithSync(ctx context.Context, annot Annotation, syncToNote bool) (Annotation, error) {
	res, err := c.Run(ctx, "library.annotation_upsert", map[string]any{
		"paper_id":   annot.PaperID,
		"annotation": annot,
	}, map[string]any{"sync_to_note": syncToNote}, nil)
	if err != nil {
		return Annotation{}, err
	}
	return decodeField[Annotation](res, "annotation")
}

// AnnotationDelete removes an annotation by ID via `library.annotation_delete`.
func (c *CoreClient) AnnotationDelete(ctx context.Context, paperID, annotID string) error {
	_, err := c.Run(ctx, "library.annotation_delete", map[string]any{
		"paper_id":      paperID,
		"annotation_id": annotID,
	}, nil, nil)
	return err
}

// DeletePaper permanently removes a paper from PaperForge's local library via `library.delete`.
// Never modifies or deletes items inside an external Zotero database.
func (c *CoreClient) DeletePaper(ctx context.Context, paperID string) error {
	_, err := c.Run(ctx, "library.delete", map[string]any{"id": paperID}, nil, nil)
	return err
}

// RenameFolder renames a local collection folder (and optionally updates its accent color)
// via `library.rename_folder`.
func (c *CoreClient) RenameFolder(ctx context.Context, folderID, name, color string) (Folder, error) {
	in := map[string]any{
		"folder_id": folderID,
		"name":      name,
	}
	if strings.TrimSpace(color) != "" {
		in["color"] = strings.TrimSpace(color)
	}
	res, err := c.Run(ctx, "library.rename_folder", in, nil, nil)
	if err != nil {
		return Folder{}, err
	}
	return decodeField[Folder](res, "folder")
}

// DeleteFolder removes a local collection folder via `library.delete_folder`
// without deleting papers in the library (child folders are re-parented).
func (c *CoreClient) DeleteFolder(ctx context.Context, folderID string) error {
	_, err := c.Run(ctx, "library.delete_folder", map[string]any{"folder_id": folderID}, nil, nil)
	return err
}

// AddAttachment attaches a local PDF or supplementary file to paperID via `library.add_attachment`.
func (c *CoreClient) AddAttachment(ctx context.Context, paperID, srcPath, role, mode string) (Attachment, error) {
	if strings.TrimSpace(role) == "" {
		role = "main_pdf"
	}
	if strings.TrimSpace(mode) == "" {
		mode = "link"
	}
	res, err := c.Run(ctx, "library.add_attachment", map[string]any{
		"paper_id": paperID,
		"path":     srcPath,
		"role":     role,
		"mode":     mode,
	}, nil, nil)
	if err != nil {
		return Attachment{}, err
	}
	return decodeField[Attachment](res, "attachment")
}

// FindDuplicates scans the library for suspected duplicate paper pairs via `library.find_duplicates`.
func (c *CoreClient) FindDuplicates(ctx context.Context) ([]DedupCandidate, error) {
	res, err := c.Run(ctx, "library.find_duplicates", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeField[[]DedupCandidate](res, "duplicates")
}

// IgnoreDuplicate marks a candidate duplicate pair as intentionally distinct via `library.ignore_duplicate`.
func (c *CoreClient) IgnoreDuplicate(ctx context.Context, primaryID, secondaryID, reason string) error {
	_, err := c.Run(ctx, "library.ignore_duplicate", map[string]any{
		"primary_id":   primaryID,
		"secondary_id": secondaryID,
		"reason":       reason,
	}, nil, nil)
	return err
}

// MergePapers losslessly merges secondaryID into primaryID via `library.merge`.
func (c *CoreClient) MergePapers(ctx context.Context, primaryID, secondaryID string) (Paper, error) {
	res, err := c.Run(ctx, "library.merge", map[string]any{
		"primary_id":   primaryID,
		"secondary_id": secondaryID,
	}, nil, nil)
	if err != nil {
		return Paper{}, err
	}
	merged, err := decodeField[Paper](res, "paper")
	if err != nil {
		return Paper{}, err
	}
	merged.Hydrate()
	return merged, nil
}

// RegisterBibExport registers an automatic `.bib` export target via `library.register_bib_export`.
func (c *CoreClient) RegisterBibExport(ctx context.Context, folderID, outputPath string) (BibExportTarget, error) {
	in := map[string]any{"output_path": outputPath}
	if strings.TrimSpace(folderID) != "" {
		in["folder_id"] = strings.TrimSpace(folderID)
	}
	res, err := c.Run(ctx, "library.register_bib_export", in, nil, nil)
	if err != nil {
		return BibExportTarget{}, err
	}
	return decodeField[BibExportTarget](res, "export")
}

// Search executes unified zero-syntax paper + evidence search via `library.search`
// (falling back cleanly to `library.list` if an older backend does not expose `library.search`).
func (c *CoreClient) Search(ctx context.Context, query string, limit int) (SearchBundle, error) {
	if limit <= 0 {
		limit = 20
	}
	res, err := c.Run(ctx, "library.search", map[string]any{
		"query": query,
		"limit": limit,
	}, nil, nil)
	if err != nil {
		papers, listErr := c.ListPapers(ctx, ListPapersOptions{Query: query, Limit: limit})
		if listErr != nil {
			return SearchBundle{}, err
		}
		return SearchBundle{
			Papers:                papers,
			DetectedDOI:           DetectDOI(query),
			OnlineLookupAvailable: strings.TrimSpace(query) != "",
		}, nil
	}
	bundle, decErr := decodeField[SearchBundle](res, "bundle")
	if decErr == nil && (len(bundle.Papers) > 0 || len(bundle.Evidence) > 0 || bundle.DetectedDOI != "") {
		return bundle, nil
	}
	papers, _ := decodeField[[]Paper](res, "papers")
	evidence, _ := decodeField[[]EvidenceHit](res, "evidence")
	return SearchBundle{
		Papers:                papers,
		Evidence:              evidence,
		DetectedDOI:           DetectDOI(query),
		OnlineLookupAvailable: strings.TrimSpace(query) != "",
	}, nil
}

// FormatCitation formats one or more papers via `cite.format`.
func (c *CoreClient) FormatCitation(ctx context.Context, paperIDs []string, styleID string) (FormattedCitation, error) {
	res, err := c.Run(ctx, "cite.format",
		map[string]any{"paper_ids": paperIDs},
		map[string]any{"style": styleID, "all_formats": true},
		nil,
	)
	if err != nil {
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

// ZoteroDiscover auto-detects Zotero data directories via `zotero.discover`.
func (c *CoreClient) ZoteroDiscover(ctx context.Context) (string, []ZoteroProfile, error) {
	res, err := c.Run(ctx, "zotero.discover", nil, nil, nil)
	if err != nil {
		return "", nil, err
	}
	rec, _ := res.Metadata["recommended_dir"].(string)
	profiles, _ := decodeField[[]ZoteroProfile](res, "profiles")
	return rec, profiles, nil
}

// ZoteroSync performs lock-free read-only Zotero sync via `zotero.sync` (with fallback
// to `zotero.migrate` for older Protocol 0.1.0 backends).
func (c *CoreClient) ZoteroSync(ctx context.Context, dataDir, pdfMode string, onEvent func(Event)) (ZoteroSyncReport, error) {
	if strings.TrimSpace(pdfMode) == "" {
		pdfMode = "link"
	}
	res, err := c.Run(ctx, "zotero.sync",
		map[string]any{"data_dir": dataDir},
		map[string]any{"archive_mode": pdfMode, "preserve_bbt_cite_keys": true},
		onEvent,
	)
	if err != nil {
		res, err = c.Run(ctx, "zotero.migrate",
			map[string]any{"data_dir": dataDir},
			map[string]any{"archive_mode": pdfMode, "preserve_bbt_cite_keys": true},
			onEvent,
		)
		if err != nil {
			return ZoteroSyncReport{}, err
		}
	}
	return decodeField[ZoteroSyncReport](res, "report")
}

// IngestFile imports a local `.pdf`, `.bib`, `.ris`, or `.nbib` file via
// `ingest.pdf` or `ingest.batch`.
func (c *CoreClient) IngestFile(ctx context.Context, path, folderID, archiveMode string) (RunResult, error) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if ext == ".bib" || ext == ".ris" || ext == ".nbib" || ext == ".enw" || ext == ".json" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return RunResult{}, err
		}
		return c.IngestText(ctx, string(raw), folderID)
	}
	if strings.TrimSpace(archiveMode) == "" {
		archiveMode = "link"
	}
	return c.Run(ctx, "ingest.pdf",
		map[string]any{"path": path},
		map[string]any{"folder_id": folderID, "archive_mode": archiveMode},
		nil,
	)
}

// IngestText imports pasted DOI / PMID / arXiv / CSTR / BibTeX / RIS text via `ingest.batch`.
func (c *CoreClient) IngestText(ctx context.Context, rawText, folderID string) (RunResult, error) {
	return c.Run(ctx, "ingest.batch",
		map[string]any{"text": rawText},
		map[string]any{"folder_id": folderID},
		nil,
	)
}

// SearchOnline queries OpenAlex & Crossref via `ingest.search_online` for free-text candidate papers.
func (c *CoreClient) SearchOnline(ctx context.Context, query string, limit int) ([]OnlineCandidate, error) {
	if limit <= 0 {
		limit = 8
	}
	res, err := c.Run(ctx, "ingest.search_online",
		map[string]any{"query": query},
		map[string]any{"limit": limit},
		nil,
	)
	if err != nil {
		return nil, err
	}
	cands, err := decodeField[[]OnlineCandidate](res, "results")
	if err != nil {
		return nil, err
	}
	for i := range cands {
		cands[i].Paper.Hydrate()
	}
	return cands, nil
}

// OCRParse executes Protocol 0.1.0 `ocr.parse` through `paperforge-core`'s OCR adapter,
// streaming live stage events to onEvent and returning the parsed bundle artifact paths.
func (c *CoreClient) OCRParse(ctx context.Context, pdfPath, outputDir string, opts OCRParseOptions, onEvent func(Event)) (OCRParseResult, error) {
	options := map[string]any{}
	if p := strings.TrimSpace(opts.Provider); p != "" {
		options["provider"] = p
	}
	if len(opts.ProviderConfig) > 0 {
		options["provider_config"] = opts.ProviderConfig
	}
	if d := strings.TrimSpace(opts.DocID); d != "" {
		options["doc_id"] = d
	}
	if opts.ExportMarkdown {
		options["export_markdown"] = true
	}

	res, err := c.RunWithOutputDir(ctx, "ocr.parse",
		map[string]any{"path": pdfPath},
		options,
		outputDir,
		onEvent,
	)
	if err != nil {
		return OCRParseResult{}, err
	}

	out := OCRParseResult{
		Warnings: append([]string(nil), res.Warnings...),
	}
	if s, ok := res.Metadata["bundle_dir"].(string); ok {
		out.BundleDir = s
	}
	if out.BundleDir == "" {
		out.BundleDir = strings.TrimSpace(outputDir)
	}
	if v, ok := res.Metadata["page_count"].(float64); ok {
		out.PageCount = int(v)
	}
	if v, ok := res.Metadata["block_count"].(float64); ok {
		out.BlockCount = int(v)
	}
	if v, ok := res.Metadata["figure_count"].(float64); ok {
		out.FigureCount = int(v)
	}
	if v, ok := res.Metadata["table_count"].(float64); ok {
		out.TableCount = int(v)
	}
	for _, art := range res.Artifacts {
		switch art.Role {
		case "document_bundle":
			if out.BundleDir == "" {
				out.BundleDir = art.Path
			}
		case "markdown":
			out.MarkdownPath = art.Path
		case "ocr_ir":
			out.IRPath = art.Path
		}
	}
	if out.MarkdownPath == "" && out.BundleDir != "" {
		cand := filepath.Join(out.BundleDir, "exports", "fulltext.md")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			out.MarkdownPath = cand
		}
	}
	return out, nil
}

// PDFDoctor probes local libpdfium rendering capability via `pdf.doctor`.
func (c *CoreClient) PDFDoctor(ctx context.Context) (PDFDoctorReport, error) {
	res, err := c.Run(ctx, "pdf.doctor", nil, nil, nil)
	if err != nil {
		return PDFDoctorReport{Available: false, Message: err.Error()}, err
	}
	rep, decErr := decodeField[PDFDoctorReport](res, "doctor")
	if decErr != nil {
		return PDFDoctorReport{}, decErr
	}
	return rep, nil
}

// PDFRenderPage renders one page of a PDF to PNG in memory via `pdf.render_page`.
func (c *CoreClient) PDFRenderPage(ctx context.Context, pdfPath string, page, widthPx int, paperTheme string) (PDFRenderPage, error) {
	if page < 1 {
		page = 1
	}
	if widthPx <= 0 {
		widthPx = 1200
	}
	if strings.TrimSpace(paperTheme) == "" {
		paperTheme = "dark"
	}
	res, err := c.Run(ctx, "pdf.render_page",
		map[string]any{"path": pdfPath, "page": page},
		map[string]any{"width_px": widthPx, "paper_theme": paperTheme},
		nil,
	)
	if err != nil {
		return PDFRenderPage{}, err
	}
	if nested, nerr := decodeField[PDFRenderPage](res, "render"); nerr == nil && (nested.PNGBase64 != "" || nested.PageCount > 0) {
		return nested, nil
	}
	raw, merr := json.Marshal(res.Metadata)
	if merr != nil {
		return PDFRenderPage{}, merr
	}
	var out PDFRenderPage
	if uerr := json.Unmarshal(raw, &out); uerr != nil {
		return PDFRenderPage{}, uerr
	}
	return out, nil
}
