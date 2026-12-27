package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EmbedRequest matches PaperForge-embed/src/serve.rs ServeRequest.
// Valid ops: ping | doctor | models | index | search | relations | shutdown.
type EmbedRequest struct {
	ID        string `json:"id,omitempty"`
	Op        string `json:"op"`
	DB        string `json:"db,omitempty"`
	Query     string `json:"query,omitempty"`
	Mode      string `json:"mode,omitempty"`
	DocID     string `json:"doc_id,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	MaxPerDoc int    `json:"max_per_doc,omitempty"`
	Rewrite   bool   `json:"rewrite,omitempty"`
	Rerank    bool   `json:"rerank,omitempty"`
	Provider  string `json:"provider,omitempty"`
	ModelDir  string `json:"model_dir,omitempty"`
	Model     string `json:"model,omitempty"`
}

// EmbedErrorInfo matches PaperForge-embed/src/protocol.rs ErrorInfo.
type EmbedErrorInfo struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Stage       string `json:"stage,omitempty"`
	Retryable   bool   `json:"retryable"`
	Remediation string `json:"remediation,omitempty"`
}

func (e *EmbedErrorInfo) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("embed %s: %s", e.Code, e.Message)
}

// EmbedRunResult matches PaperForge-embed/src/protocol.rs RunResult.
type EmbedRunResult struct {
	ID              string          `json:"id,omitempty"`
	ProtocolVersion string          `json:"protocol_version"`
	Tool            string          `json:"tool"`
	ToolVersion     string          `json:"tool_version"`
	JobID           string          `json:"job_id"`
	Status          string          `json:"status"`
	Metrics         map[string]any  `json:"metrics,omitempty"`
	Warnings        []string        `json:"warnings,omitempty"`
	Error           *EmbedErrorInfo `json:"error,omitempty"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
}

// EmbedSearchResponse is the parsed metadata payload for `op: "search"`.
type EmbedSearchResponse struct {
	Query           string      `json:"query"`
	ExpandedVariant []string    `json:"expanded_variants,omitempty"`
	Mode            string      `json:"mode"`
	Hits            []SearchHit `json:"hits"`
	DurationUS      int64       `json:"duration_us,omitempty"`
}

// EmbedOptions configures how EmbedClient spawns `paperforge-embed serve --stdio`.
type EmbedOptions struct {
	BinaryPath string
	DBPath     string
	Provider   string // defaults to "model2vec"
	ModelDir   string
	Model      string
}

// EmbedClient manages a warm `paperforge-embed serve --stdio` NDJSON connection
// for sub-2ms BM25 + Model2Vec hybrid retrieval and document similarity.
type EmbedClient struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	dbPath   string
	provider string

	writeMu sync.Mutex
	reqSeq  atomic.Uint64

	pendMu  sync.Mutex
	pending map[string]chan EmbedRunResult
	closed  bool
	readErr error
	doneCh  chan struct{}
}

// StartEmbed spawns `paperforge-embed serve --stdio` keeping tokenizer, embeddings,
// and SQLite WAL hot across requests.
func StartEmbed(opts EmbedOptions) (*EmbedClient, error) {
	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = "paperforge-embed"
	}
	provider := strings.TrimSpace(opts.Provider)
	if provider == "" {
		provider = "model2vec"
	}
	args := []string{"serve", "--stdio", "--provider", provider}
	if db := strings.TrimSpace(opts.DBPath); db != "" {
		args = append(args, "--db", db)
	}
	if md := strings.TrimSpace(opts.ModelDir); md != "" {
		args = append(args, "--model-dir", md)
	}
	if m := strings.TrimSpace(opts.Model); m != "" {
		args = append(args, "--model", m)
	}

	cmd := exec.Command(bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("embed stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("embed stdout pipe: %w", err)
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start paperforge-embed: %w", err)
	}

	c := NewEmbedClientFromPipes(stdin, stdout, opts.DBPath, provider)
	c.cmd = cmd
	return c, nil
}

// NewEmbedClientFromPipes constructs an EmbedClient over custom stdio streams for testing.
func NewEmbedClientFromPipes(stdin io.WriteCloser, stdout io.ReadCloser, dbPath, provider string) *EmbedClient {
	c := &EmbedClient{
		stdin:    stdin,
		stdout:   stdout,
		dbPath:   dbPath,
		provider: provider,
		pending:  make(map[string]chan EmbedRunResult),
		doneCh:   make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *EmbedClient) readLoop() {
	defer close(c.doneCh)
	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var res EmbedRunResult
		if err := json.Unmarshal([]byte(line), &res); err != nil {
			continue
		}
		key := res.ID
		if key == "" {
			key = res.JobID
		}
		c.pendMu.Lock()
		ch, ok := c.pending[key]
		if ok {
			delete(c.pending, key)
		}
		c.pendMu.Unlock()
		if ok {
			ch <- res
			close(ch)
		}
	}

	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.pendMu.Lock()
	c.closed = true
	c.readErr = err
	for k, ch := range c.pending {
		delete(c.pending, k)
		close(ch)
	}
	c.pendMu.Unlock()
}

// Call executes an arbitrary ServeRequest against the warm embed server.
func (c *EmbedClient) Call(ctx context.Context, req EmbedRequest) (EmbedRunResult, error) {
	if req.ID == "" {
		req.ID = fmt.Sprintf("emb-%d", c.reqSeq.Add(1))
	}
	if req.DB == "" && c.dbPath != "" {
		req.DB = c.dbPath
	}

	raw, err := json.Marshal(req)
	if err != nil {
		return EmbedRunResult{}, fmt.Errorf("marshal embed request: %w", err)
	}
	raw = append(raw, '\n')

	ch := make(chan EmbedRunResult, 1)
	c.pendMu.Lock()
	if c.closed {
		rerr := c.readErr
		c.pendMu.Unlock()
		return EmbedRunResult{}, fmt.Errorf("embed connection closed: %w", rerr)
	}
	c.pending[req.ID] = ch
	c.pendMu.Unlock()

	c.writeMu.Lock()
	_, werr := c.stdin.Write(raw)
	c.writeMu.Unlock()
	if werr != nil {
		c.pendMu.Lock()
		delete(c.pending, req.ID)
		c.pendMu.Unlock()
		return EmbedRunResult{}, fmt.Errorf("write embed request: %w", werr)
	}

	select {
	case res, ok := <-ch:
		if !ok {
			c.pendMu.Lock()
			rerr := c.readErr
			c.pendMu.Unlock()
			return EmbedRunResult{}, fmt.Errorf("embed stream terminated: %w", rerr)
		}
		if res.Status == "failed" {
			if res.Error != nil {
				return res, res.Error
			}
			return res, fmt.Errorf("embed op %q failed", req.Op)
		}
		return res, nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, req.ID)
		c.pendMu.Unlock()
		return EmbedRunResult{}, ctx.Err()
	}
}

// Ping checks liveness of the warm embed server (`op: "ping"`).
func (c *EmbedClient) Ping(ctx context.Context) error {
	_, err := c.Call(ctx, EmbedRequest{Op: "ping"})
	return err
}

// Search runs hybrid/BM25/vector retrieval (`op: "search"`).
func (c *EmbedClient) Search(ctx context.Context, query, mode string, limit int, rerank bool) (EmbedSearchResponse, error) {
	if strings.TrimSpace(mode) == "" {
		mode = "hybrid"
	}
	if limit <= 0 {
		limit = 10
	}
	res, err := c.Call(ctx, EmbedRequest{
		Op:        "search",
		Query:     query,
		Mode:      mode,
		Limit:     limit,
		MaxPerDoc: 2,
		Rerank:    rerank,
	})
	if err != nil {
		return EmbedSearchResponse{}, err
	}
	var meta EmbedSearchResponse
	if len(res.Metadata) > 0 {
		if err := json.Unmarshal(res.Metadata, &meta); err != nil {
			return EmbedSearchResponse{}, fmt.Errorf("decode embed search metadata: %w", err)
		}
	}
	if dur, ok := res.Metrics["duration_us"].(float64); ok {
		meta.DurationUS = int64(dur)
	}
	return meta, nil
}

// Relations returns semantically related documents for docID (`op: "relations"`).
func (c *EmbedClient) Relations(ctx context.Context, docID string, limit int) ([]RelationHit, error) {
	if limit <= 0 {
		limit = 10
	}
	res, err := c.Call(ctx, EmbedRequest{
		Op:    "relations",
		DocID: docID,
		Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	var meta struct {
		Relations []RelationHit `json:"relations"`
	}
	if len(res.Metadata) > 0 {
		if err := json.Unmarshal(res.Metadata, &meta); err != nil {
			return nil, fmt.Errorf("decode embed relations metadata: %w", err)
		}
	}
	return meta.Relations, nil
}

// Close sends `op: "shutdown"` cleanly and releases pipes/process handles.
func (c *EmbedClient) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _ = c.Call(ctx, EmbedRequest{Op: "shutdown"})
	_ = c.stdin.Close()
	select {
	case <-c.doneCh:
	case <-time.After(1500 * time.Millisecond):
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
	return nil
}
