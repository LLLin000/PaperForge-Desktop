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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var jobIDCounter atomic.Uint64

// RunOptions configures per-run timeout, event streaming, environment overrides,
// working directory, and artifact hashing.
type RunOptions struct {
	Timeout          time.Duration
	OnEvent          func(Event)
	EventFile        string
	Env              map[string]string
	Cwd              string
	SkipArtifactHash bool
}

// ExecutionContext is passed into ToolAdapter.Run and manages monotonic event
// sequencing, JSONL event logging, elapsed timing, and environment merging.
type ExecutionContext struct {
	JobID string
	Tool  string
	Emit  func(stage, state string, payload map[string]any)
	Opts  RunOptions

	toolVersion string
	defaultEnv  map[string]string
	startedAt   time.Time

	emitMu    sync.Mutex
	seq       uint64
	eventFile *os.File
	eventBuf  *bufio.Writer
}

func newExecutionContext(tool, toolVersion, jobID string, opts RunOptions, defaultEnv map[string]string) (*ExecutionContext, error) {
	ec := &ExecutionContext{
		JobID:       jobID,
		Tool:        tool,
		Opts:        opts,
		toolVersion: toolVersion,
		defaultEnv:  defaultEnv,
		startedAt:   time.Now(),
	}
	if strings.TrimSpace(opts.EventFile) != "" {
		parent := filepath.Dir(opts.EventFile)
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return nil, fmt.Errorf("create event_file directory: %w", err)
			}
		}
		f, err := os.OpenFile(opts.EventFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open event_file %s: %w", opts.EventFile, err)
		}
		ec.eventFile = f
		ec.eventBuf = bufio.NewWriter(f)
	}
	ec.Emit = ec.emit
	return ec, nil
}

func (ec *ExecutionContext) emit(stage, state string, payload map[string]any) {
	if ec == nil {
		return
	}
	redacted := RedactSecrets(payload)

	ec.emitMu.Lock()
	ec.seq++
	ev := Event{
		ProtocolVersion: ProtocolVersion,
		Tool:            ec.Tool,
		JobID:           ec.JobID,
		Seq:             ec.seq,
		Timestamp:       time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Stage:           stage,
		State:           state,
		Payload:         redacted,
	}
	if ec.eventBuf != nil {
		if raw, err := json.Marshal(ev); err == nil {
			_, _ = ec.eventBuf.Write(raw)
			_ = ec.eventBuf.WriteByte('\n')
			_ = ec.eventBuf.Flush()
		}
	}
	cb := ec.Opts.OnEvent
	ec.emitMu.Unlock()

	if cb != nil {
		cb(ev)
	}
}

func (ec *ExecutionContext) close() {
	if ec == nil {
		return
	}
	ec.emitMu.Lock()
	defer ec.emitMu.Unlock()
	if ec.eventBuf != nil {
		_ = ec.eventBuf.Flush()
		ec.eventBuf = nil
	}
	if ec.eventFile != nil {
		_ = ec.eventFile.Close()
		ec.eventFile = nil
	}
}

// ElapsedMS returns wall-clock milliseconds since execution started.
func (ec *ExecutionContext) ElapsedMS() int64 {
	if ec == nil || ec.startedAt.IsZero() {
		return 0
	}
	return time.Since(ec.startedAt).Milliseconds()
}

// MergedEnv merges process environment, client DefaultEnv, RunOptions.Env, and
// extra adapter-scoped variables (later layers win cleanly without duplicates).
func (ec *ExecutionContext) MergedEnv(extra map[string]string) []string {
	type envEntry struct {
		key string
		val string
	}
	entries := make([]envEntry, 0, len(os.Environ())+len(extra))
	index := make(map[string]int)

	normKey := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	set := func(k, v string) {
		nk := normKey(k)
		if idx, exists := index[nk]; exists {
			entries[idx] = envEntry{key: k, val: v}
			return
		}
		index[nk] = len(entries)
		entries = append(entries, envEntry{key: k, val: v})
	}

	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			set(k, v)
		}
	}
	if ec != nil {
		for k, v := range ec.defaultEnv {
			set(k, v)
		}
		for k, v := range ec.Opts.Env {
			set(k, v)
		}
	}
	for k, v := range extra {
		set(k, v)
	}

	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.key + "=" + e.val
	}
	return out
}

// ArtifactForFile builds a file Artifact respecting Opts.SkipArtifactHash.
func (ec *ExecutionContext) ArtifactForFile(role, path, mediaType string, meta map[string]any) (Artifact, error) {
	skip := ec != nil && ec.Opts.SkipArtifactHash
	return buildArtifact(role, path, mediaType, meta, skip)
}

// ArtifactForExistingFile returns (artifact, true, nil) if path is an existing file.
func (ec *ExecutionContext) ArtifactForExistingFile(role, path, mediaType string, meta map[string]any) (Artifact, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Artifact{}, false, nil
		}
		return Artifact{}, false, err
	}
	if info.IsDir() {
		return Artifact{}, false, nil
	}
	art, err := ec.ArtifactForFile(role, path, mediaType, meta)
	if err != nil {
		return Artifact{}, false, err
	}
	return art, true, nil
}

// ArtifactForDir builds an inode/directory Artifact for an existing directory.
func (ec *ExecutionContext) ArtifactForDir(role, path string, meta map[string]any) (Artifact, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Artifact{}, err
	}
	if !info.IsDir() {
		return Artifact{}, fmt.Errorf("expected directory for artifact %q: %s", role, path)
	}
	return buildArtifact(role, path, directoryMediaType, meta, true)
}

// Finish constructs a normalized RunResult populated with execution metadata.
func (ec *ExecutionContext) Finish(
	status string,
	artifacts []Artifact,
	metrics map[string]any,
	warnings []string,
	errInfo *ErrorInfo,
	metadata map[string]any,
) RunResult {
	if artifacts == nil {
		artifacts = []Artifact{}
	}
	if metrics == nil {
		metrics = map[string]any{}
	}
	metrics["duration_ms"] = ec.ElapsedMS()
	return RunResult{
		ProtocolVersion: ProtocolVersion,
		Tool:            ec.Tool,
		ToolVersion:     ec.toolVersion,
		JobID:           ec.JobID,
		Status:          status,
		Artifacts:       artifacts,
		Metrics:         metrics,
		Warnings:        warnings,
		Error:           errInfo,
		Metadata:        metadata,
	}
}

// ReadEvents reads a JSONL event file produced by ExecutionContext.
func ReadEvents(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var events []Event
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, readErr := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var ev Event
			if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
				return nil, fmt.Errorf("parse event line: %w", err)
			}
			events = append(events, ev)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	return events, nil
}

// ToolAdapter is the pluggable composition contract implemented by both external
// CLI tools (ocr, trans, fetch, embed) and native in-process tools (library,
// ingest, cite, zotero, etc.).
type ToolAdapter interface {
	Name() string
	Operations() []string
	Capability(ctx context.Context) ToolCapability
	Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult
}

// ClientOptions configures binary overrides, enabled built-ins, custom adapters,
// and default environment variables for NewClient.
type ClientOptions struct {
	OCRBin       string
	TransBin     string
	FetchBin     string
	EmbedBin     string
	EnabledTools []string
	Adapters     []ToolAdapter
	DefaultEnv   map[string]string
}

type registeredAdapter struct {
	adapter ToolAdapter
	gen     uint64
}

// Client is the thread-safe Protocol 0.1.0 composition client for PaperForge Desktop.
type Client struct {
	mu           sync.RWMutex
	adapters     map[string]registeredAdapter
	capabilities map[string]ToolCapability
	nextGen      uint64
	defaultEnv   map[string]string
}

// NewClient constructs a Client with default CLI adapters (ocr, trans, fetch,
// embed) plus any custom/in-process adapters supplied in opts.
func NewClient(opts ClientOptions) *Client {
	c := &Client{
		adapters:     make(map[string]registeredAdapter),
		capabilities: make(map[string]ToolCapability),
		defaultEnv:   make(map[string]string, len(opts.DefaultEnv)),
	}
	for k, v := range opts.DefaultEnv {
		c.defaultEnv[k] = v
	}

	isEnabled := func(tool string) bool {
		if len(opts.EnabledTools) == 0 {
			return true
		}
		return slices.Contains(opts.EnabledTools, tool)
	}

	if isEnabled("ocr") {
		bin := resolveBinary(opts.OCRBin, "PAPERFORGE_OCR_BIN", "paperforge-ocr")
		c.RegisterAdapter(NewOCRAdapter(bin))
	}
	if isEnabled("trans") {
		bin := resolveBinary(opts.TransBin, "PAPERFORGE_TRANS_BIN", "paperforge-trans")
		c.RegisterAdapter(NewTransAdapter(bin))
	}
	if isEnabled("fetch") {
		bin := resolveBinary(opts.FetchBin, "PAPERFORGE_FETCH_BIN", "paperforge-fetch")
		c.RegisterAdapter(NewFetchAdapter(bin))
	}
	if isEnabled("embed") {
		bin := resolveBinary(opts.EmbedBin, "PAPERFORGE_EMBED_BIN", "paperforge-embed")
		c.RegisterAdapter(NewEmbedAdapter(bin))
	}

	for _, adapter := range opts.Adapters {
		if adapter != nil {
			c.RegisterAdapter(adapter)
		}
	}
	return c
}

// RegisterAdapter plugs in (or replaces) a ToolAdapter by Name() and invalidates
// any cached capability for that tool.
func (c *Client) RegisterAdapter(a ToolAdapter) {
	if a == nil || strings.TrimSpace(a.Name()) == "" {
		return
	}
	name := a.Name()
	c.mu.Lock()
	c.nextGen++
	c.adapters[name] = registeredAdapter{adapter: a, gen: c.nextGen}
	delete(c.capabilities, name)
	c.mu.Unlock()
}

// RegisteredTools returns the sorted list of registered tool names.
func (c *Client) RegisteredTools() []string {
	c.mu.RLock()
	out := make([]string, 0, len(c.adapters))
	for name := range c.adapters {
		out = append(out, name)
	}
	c.mu.RUnlock()
	sort.Strings(out)
	return out
}

// InvalidateCapability clears cached capability discovery for tool.
func (c *Client) InvalidateCapability(tool string) {
	c.mu.Lock()
	delete(c.capabilities, tool)
	c.mu.Unlock()
}

// InvalidateAllCapabilities clears cached capability discovery for all tools.
func (c *Client) InvalidateAllCapabilities() {
	c.mu.Lock()
	clear(c.capabilities)
	c.mu.Unlock()
}

// SetToolBinary updates the executable path for a built-in CLI tool (ocr, trans,
// fetch, embed) and invalidates its cached capability.
func (c *Client) SetToolBinary(tool, path string) error {
	var adapter ToolAdapter
	switch tool {
	case "ocr":
		adapter = NewOCRAdapter(path)
	case "trans":
		adapter = NewTransAdapter(path)
	case "fetch":
		adapter = NewFetchAdapter(path)
	case "embed":
		adapter = NewEmbedAdapter(path)
	default:
		return fmt.Errorf("cannot set binary for non-builtin tool %q; use RegisterAdapter instead", tool)
	}
	c.RegisterAdapter(adapter)
	return nil
}

// Capability lazily probes (with a 5s bounded timeout) and caches the capability
// of one registered tool without probing any other tool.
func (c *Client) Capability(ctx context.Context, tool string) (ToolCapability, bool) {
	c.mu.RLock()
	if cap, ok := c.capabilities[tool]; ok {
		c.mu.RUnlock()
		return cap, true
	}
	entry, ok := c.adapters[tool]
	c.mu.RUnlock()
	if !ok {
		return ToolCapability{}, false
	}
	return c.resolveCapability(ctx, tool, entry), true
}

// Capabilities lazily probes and returns capabilities for all registered tools.
func (c *Client) Capabilities(ctx context.Context) map[string]ToolCapability {
	tools := c.RegisteredTools()
	out := make(map[string]ToolCapability, len(tools))
	for _, tool := range tools {
		if cap, ok := c.Capability(ctx, tool); ok {
			out[tool] = cap
		}
	}
	return out
}

func (c *Client) resolveCapability(ctx context.Context, tool string, entry registeredAdapter) ToolCapability {
	c.mu.RLock()
	if cap, ok := c.capabilities[tool]; ok {
		c.mu.RUnlock()
		return cap
	}
	c.mu.RUnlock()

	if ctx == nil {
		ctx = context.Background()
	}
	pCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	cap := entry.adapter.Capability(pCtx)
	if cap.ProtocolVersion == "" {
		cap.ProtocolVersion = ProtocolVersion
	}
	if cap.Tool == "" {
		cap.Tool = tool
	}
	if cap.Operations == nil {
		ops := entry.adapter.Operations()
		if ops == nil {
			ops = []string{}
		}
		cap.Operations = ops
	}

	if ctx.Err() == nil {
		c.mu.Lock()
		if current, ok := c.adapters[tool]; ok && current.gen == entry.gen {
			c.capabilities[tool] = cap
		}
		c.mu.Unlock()
	}
	return cap
}

// Run dispatches one ToolRequest through its registered ToolAdapter, enforcing
// Protocol 0.1.0 validation, lazy capability checks, timeouts, duration_ms
// metrics, and a guaranteed terminal `stage: "run"` event.
func (c *Client) Run(ctx context.Context, req ToolRequest, opts RunOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	tool, verb, hasDot := strings.Cut(req.Operation, ".")
	jobID := strings.TrimSpace(req.JobID)
	if jobID == "" {
		jobID = generateJobID()
	}

	c.mu.RLock()
	defaultEnvCopy := make(map[string]string, len(c.defaultEnv))
	for k, v := range c.defaultEnv {
		defaultEnvCopy[k] = v
	}
	var entry registeredAdapter
	var found bool
	if hasDot && tool != "" && verb != "" {
		entry, found = c.adapters[tool]
	}
	c.mu.RUnlock()

	execCtx, err := newExecutionContext(tool, "", jobID, opts, defaultEnvCopy)
	if err != nil {
		_, errInfo := classifyStartError(err, tool)
		return RunResult{
			ProtocolVersion: ProtocolVersion,
			Tool:            tool,
			JobID:           jobID,
			Status:          StatusFailed,
			Artifacts:       []Artifact{},
			Metrics:         map[string]any{"duration_ms": int64(0)},
			Error:           errInfo,
		}
	}
	defer execCtx.close()

	emitTerminal := func(res RunResult) RunResult {
		if res.ProtocolVersion == "" {
			res.ProtocolVersion = ProtocolVersion
		}
		if res.Tool == "" {
			res.Tool = tool
		}
		if res.JobID == "" {
			res.JobID = jobID
		}
		if res.Artifacts == nil {
			res.Artifacts = []Artifact{}
		}
		if res.Metrics == nil {
			res.Metrics = map[string]any{}
		}
		res.Metrics["duration_ms"] = execCtx.ElapsedMS()

		state := EventFailed
		switch res.Status {
		case StatusSucceeded, StatusPartial:
			state = EventDone
		case StatusCancelled:
			state = EventCancelled
		}
		payload := map[string]any{
			"status":    res.Status,
			"artifacts": len(res.Artifacts),
		}
		if res.Error != nil {
			payload["error"] = res.Error
		}
		execCtx.Emit("run", state, payload)
		return res
	}

	if !hasDot || tool == "" || verb == "" || !found {
		errInfo := &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("unsupported operation %q", req.Operation),
			Stage:   tool,
		}
		return emitTerminal(execCtx.Finish(StatusFailed, nil, nil, nil, errInfo, nil))
	}

	// Fast-reject operations unknown to the adapter before probing external binaries.
	declaredOps := entry.adapter.Operations()
	if len(declaredOps) > 0 && !slices.Contains(declaredOps, req.Operation) {
		errInfo := &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("operation %q is not supported by %s", req.Operation, tool),
			Stage:   tool,
		}
		return emitTerminal(execCtx.Finish(StatusFailed, nil, nil, nil, errInfo, nil))
	}

	cap := c.resolveCapability(ctx, tool, entry)
	execCtx.toolVersion = cap.ToolVersion

	if !cap.Available {
		reason := "tool executable was not found"
		if r, ok := cap.Details["reason"].(string); ok && strings.TrimSpace(r) != "" {
			reason = r
		}
		errInfo := &ErrorInfo{
			Code:        ErrNotInstalled,
			Message:     fmt.Sprintf("%s is unavailable: %s", tool, reason),
			Stage:       tool,
			Remediation: "Install the tool or configure its executable path.",
			Details:     cloneShallowMap(cap.Details),
		}
		return emitTerminal(execCtx.Finish(StatusFailed, nil, nil, nil, errInfo, nil))
	}

	if len(cap.Operations) > 0 && !slices.Contains(cap.Operations, req.Operation) {
		errInfo := &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("operation %q is not supported by %s %s", req.Operation, tool, cap.ToolVersion),
			Stage:   tool,
		}
		return emitTerminal(execCtx.Finish(StatusFailed, nil, nil, nil, errInfo, nil))
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	res := entry.adapter.Run(runCtx, req, execCtx)
	res.ProtocolVersion = ProtocolVersion
	res.Tool = tool
	if res.ToolVersion == "" {
		res.ToolVersion = cap.ToolVersion
	}
	res.JobID = jobID
	if res.Status == "" {
		if res.Error != nil {
			res.Status = StatusFailed
		} else {
			res.Status = StatusSucceeded
		}
	}
	return emitTerminal(res)
}

// Compose executes steps sequentially through Client.Run, stopping on the first
// failed or cancelled step and returning all results collected so far.
func (c *Client) Compose(ctx context.Context, steps []ToolRequest, opts RunOptions) ([]RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([]RunResult, 0, len(steps))
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		res := c.Run(ctx, step, opts)
		results = append(results, res)
		if !res.IsOK() {
			return results, res.Err()
		}
	}
	return results, nil
}

func generateJobID() string {
	seq := jobIDCounter.Add(1)
	return fmt.Sprintf("%x%x%x", os.Getpid(), time.Now().UnixNano(), seq)
}

// resolveBinary searches explicit override -> env var -> ~/.paperforge/bin ->
// executable sibling directory -> PATH -> bare baseName fallback.
func resolveBinary(explicit, envVar, baseName string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if envVar != "" {
		if trimmed := strings.TrimSpace(os.Getenv(envVar)); trimmed != "" {
			return trimmed
		}
	}

	exeName := baseName
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(exeName), ".exe") {
		exeName += ".exe"
	}

	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".paperforge", "bin", exeName))
	}
	if selfExe, err := os.Executable(); err == nil && selfExe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(selfExe), exeName))
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return baseName
}
